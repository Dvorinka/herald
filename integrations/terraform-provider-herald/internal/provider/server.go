package provider

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
	"github.com/zclconf/go-cty/cty"
)

// resource is one managed Terraform resource implementation.
type resource interface {
	typeName() string
	schema() blockSchema
	Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic)
	Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic)
	Update(ctx context.Context, client *Client, plan, state object) (object, []tfplugin6.Diagnostic)
	Delete(ctx context.Context, client *Client, state object) []tfplugin6.Diagnostic
}

var _ tfplugin6.Server = (*Provider)(nil)

// Provider is the clean-room Terraform provider server for herald.
type Provider struct {
	mu        sync.RWMutex
	client    *Client
	resources map[string]resource
	cancel    context.CancelFunc
}

func New() *Provider {
	res := []resource{
		newDomainResource(),
		newProviderResource(),
		newAPIKeyResource(),
		newWebhookEndpointResource(),
		newInboundRouteResource(),
		newTemplateResource(),
		newSuppressionResource(),
		newSecuritySettingsResource(),
	}
	byType := make(map[string]resource, len(res))
	for _, r := range res {
		byType[r.typeName()] = r
	}
	return &Provider{resources: byType}
}

// SetCancel registers a stop callback invoked by StopProvider.
func (p *Provider) SetCancel(cancel context.CancelFunc) {
	p.mu.Lock()
	p.cancel = cancel
	p.mu.Unlock()
}

var providerSchema = providerSchemaDef()

func (p *Provider) resource(name string) resource { return p.resources[name] }

func (p *Provider) configuredClient() *Client {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.client
}

func diagError(summary, detail string) tfplugin6.Diagnostic {
	return tfplugin6.Diagnostic{Severity: tfplugin6.SeverityError, Summary: summary, Detail: detail}
}

func diagFromErr(summary string, err error) tfplugin6.Diagnostic {
	return diagError(summary, err.Error())
}

func hasError(diags []tfplugin6.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == tfplugin6.SeverityError {
			return true
		}
	}
	return false
}

func (p *Provider) GetMetadata(context.Context) (*tfplugin6.GetMetadataResponse, error) {
	names := make([]string, 0, len(p.resources))
	for name := range p.resources {
		names = append(names, name)
	}
	// Stable order for deterministic metadata.
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	return &tfplugin6.GetMetadataResponse{Resources: names}, nil
}

func (p *Provider) GetProviderSchema(context.Context) (*tfplugin6.GetProviderSchemaResponse, error) {
	schemas := make(map[string]tfplugin6.Schema, len(p.resources))
	for name, r := range p.resources {
		schemas[name] = r.schema().wireSchema()
	}
	return &tfplugin6.GetProviderSchemaResponse{
		Provider:        providerSchema.wireSchema(),
		ResourceSchemas: schemas,
	}, nil
}

func (p *Provider) GetResourceIdentitySchemas(context.Context) (*tfplugin6.GetResourceIdentitySchemasResponse, error) {
	return &tfplugin6.GetResourceIdentitySchemasResponse{}, nil
}

func (p *Provider) ValidateProviderConfig(context.Context, *tfplugin6.ValidateProviderConfigRequest) (*tfplugin6.ValidateProviderConfigResponse, error) {
	return &tfplugin6.ValidateProviderConfigResponse{}, nil
}

func (p *Provider) ValidateResourceConfig(_ context.Context, req *tfplugin6.ValidateResourceConfigRequest) (*tfplugin6.ValidateResourceConfigResponse, error) {
	resp := &tfplugin6.ValidateResourceConfigResponse{}
	if p.resource(req.TypeName) == nil {
		resp.Diagnostics = append(resp.Diagnostics, diagError("Unknown resource type", fmt.Sprintf("herald provider does not support %q", req.TypeName)))
	}
	return resp, nil
}

func (p *Provider) ValidateDataResourceConfig(_ context.Context, req *tfplugin6.ValidateDataResourceConfigRequest) (*tfplugin6.ValidateDataResourceConfigResponse, error) {
	return &tfplugin6.ValidateDataResourceConfigResponse{Diagnostics: []tfplugin6.Diagnostic{
		diagError("Unknown data source", fmt.Sprintf("herald provider has no data source %q", req.TypeName)),
	}}, nil
}

func envFromObject(o object, attr, env, fallback string) string {
	if o.known(attr) && strings.TrimSpace(o.str(attr)) != "" {
		return strings.TrimSpace(o.str(attr))
	}
	if e := strings.TrimSpace(os.Getenv(env)); e != "" {
		return e
	}
	return fallback
}

func (p *Provider) ConfigureProvider(_ context.Context, req *tfplugin6.ConfigureProviderRequest) (*tfplugin6.ConfigureProviderResponse, error) {
	resp := &tfplugin6.ConfigureProviderResponse{}
	cfg, hasCfg, err := providerSchema.decodeObjectDynamicValue(req.Config)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Invalid provider configuration", err))
		return resp, nil
	}
	if !hasCfg {
		cfg = providerSchema.newObject()
	}
	endpoint := envFromObject(cfg, "endpoint", "HERALD_URL", "http://localhost:8080")
	key := envFromObject(cfg, "api_key", "HERALD_API_KEY", "")
	project := envFromObject(cfg, "project", "HERALD_PROJECT", "")
	if key == "" {
		resp.Diagnostics = append(resp.Diagnostics, diagError("Missing herald API key", "Set provider api_key or HERALD_API_KEY."))
		return resp, nil
	}
	client := &Client{BaseURL: endpoint, APIKey: key, Project: project}
	p.mu.Lock()
	p.client = client
	p.mu.Unlock()
	return resp, nil
}

func (p *Provider) ReadResource(ctx context.Context, req *tfplugin6.ReadResourceRequest) (*tfplugin6.ReadResourceResponse, error) {
	resp := &tfplugin6.ReadResourceResponse{}
	r := p.resource(req.TypeName)
	if r == nil {
		resp.Diagnostics = append(resp.Diagnostics, diagError("Unknown resource type", req.TypeName))
		return resp, nil
	}
	s := r.schema()
	state, hasState, err := s.decodeObjectDynamicValue(req.CurrentState)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Decode resource state", err))
		return resp, nil
	}
	if !hasState || objectIsNull(state) {
		state = s.newObject()
	}
	newState, diags := r.Read(ctx, p.configuredClient(), state)
	resp.Diagnostics = append(resp.Diagnostics, diags...)
	if hasError(resp.Diagnostics) {
		return resp, nil
	}
	if newState == nil {
		null := s.encodeNull()
		resp.NewState = &null
		return resp, nil
	}
	dv, err := s.encodeObject(*newState)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Encode resource state", err))
		return resp, nil
	}
	resp.NewState = &dv
	return resp, nil
}

func objectIsNull(o object) bool {
	for _, v := range o {
		if !v.IsNull() {
			return false
		}
	}
	return true
}

func (p *Provider) PlanResourceChange(ctx context.Context, req *tfplugin6.PlanResourceChangeRequest) (*tfplugin6.PlanResourceChangeResponse, error) {
	resp := &tfplugin6.PlanResourceChangeResponse{}
	r := p.resource(req.TypeName)
	if r == nil {
		resp.Diagnostics = append(resp.Diagnostics, diagError("Unknown resource type", req.TypeName))
		return resp, nil
	}
	s := r.schema()
	prior, hasPrior, err := s.decodeObjectDynamicValue(req.PriorState)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Decode prior state", err))
		return resp, nil
	}
	if hasPrior && objectIsNull(prior) {
		hasPrior = false
	}
	proposed, hasProposed, err := s.decodeObjectDynamicValue(req.ProposedNewState)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Decode proposed state", err))
		return resp, nil
	}
	if !hasProposed || objectIsNull(proposed) {
		null := s.encodeNull()
		resp.PlannedState = &null
		return resp, nil
	}
	cfg, hasCfg, err := s.decodeObjectDynamicValue(req.Config)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Decode configuration", err))
		return resp, nil
	}
	if !hasCfg {
		cfg = s.newObject()
	}
	planned := cloneObject(proposed)
	// Computed attributes with a null configuration value are planned as
	// unknown whenever the plan differs from prior state, so Terraform knows
	// the provider will supply them during apply.
	planDiffers := !hasPrior
	if hasPrior {
		for _, a := range s.attributes {
			if !planned[a.Name].RawEquals(prior[a.Name]) {
				planDiffers = true
				break
			}
		}
	}
	if planDiffers {
		for _, a := range s.attributes {
			if !a.Computed {
				continue
			}
			if cfg[a.Name].IsNull() {
				planned[a.Name] = cty.UnknownVal(a.Type)
			}
		}
	}
	if hasPrior {
		for _, a := range s.attributes {
			if !a.UseState {
				continue
			}
			if !!planned[a.Name].IsKnown() {
				continue
			}
			if !cfg[a.Name].IsKnown() {
				continue
			}
			planned[a.Name] = prior[a.Name]
		}
		for _, a := range s.attributes {
			if !a.Replace {
				continue
			}
			if attrChanged(planned[a.Name], prior[a.Name]) {
				resp.RequiresReplace = append(resp.RequiresReplace, tfplugin6.AttributePath{Steps: []string{a.Name}})
			}
		}
	}
	dv, err := s.encodeObject(planned)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Encode planned state", err))
		return resp, nil
	}
	resp.PlannedState = &dv
	return resp, nil
}

func (p *Provider) ApplyResourceChange(ctx context.Context, req *tfplugin6.ApplyResourceChangeRequest) (*tfplugin6.ApplyResourceChangeResponse, error) {
	resp := &tfplugin6.ApplyResourceChangeResponse{}
	r := p.resource(req.TypeName)
	if r == nil {
		resp.Diagnostics = append(resp.Diagnostics, diagError("Unknown resource type", req.TypeName))
		return resp, nil
	}
	s := r.schema()
	prior, hasPrior, err := s.decodeObjectDynamicValue(req.PriorState)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Decode prior state", err))
		return resp, nil
	}
	if hasPrior && objectIsNull(prior) {
		hasPrior = false
	}
	planned, hasPlanned, err := s.decodeObjectDynamicValue(req.PlannedState)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Decode planned state", err))
		return resp, nil
	}
	if !hasPlanned || objectIsNull(planned) {
		var diags []tfplugin6.Diagnostic
		if hasPrior {
			diags = r.Delete(ctx, p.configuredClient(), prior)
		}
		resp.Diagnostics = append(resp.Diagnostics, diags...)
		if hasError(resp.Diagnostics) {
			return resp, nil
		}
		null := s.encodeNull()
		resp.NewState = &null
		return resp, nil
	}
	var out object
	var diags []tfplugin6.Diagnostic
	if !hasPrior {
		out, diags = r.Create(ctx, p.configuredClient(), planned)
	} else {
		out, diags = r.Update(ctx, p.configuredClient(), planned, prior)
	}
	resp.Diagnostics = append(resp.Diagnostics, diags...)
	if hasError(resp.Diagnostics) {
		return resp, nil
	}
	dv, err := s.encodeObject(out)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Encode resource state", err))
		return resp, nil
	}
	resp.NewState = &dv
	return resp, nil
}

func (p *Provider) ImportResourceState(_ context.Context, req *tfplugin6.ImportResourceStateRequest) (*tfplugin6.ImportResourceStateResponse, error) {
	resp := &tfplugin6.ImportResourceStateResponse{}
	r := p.resource(req.TypeName)
	if r == nil {
		resp.Diagnostics = append(resp.Diagnostics, diagError("Unknown resource type", req.TypeName))
		return resp, nil
	}
	s := r.schema()
	state := s.newObject()
	state.setStr("id", req.ID)
	dv, err := s.encodeObject(state)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Encode imported state", err))
		return resp, nil
	}
	resp.ImportedResources = []tfplugin6.ImportedResource{{TypeName: req.TypeName, State: dv}}
	return resp, nil
}

func (p *Provider) UpgradeResourceState(_ context.Context, req *tfplugin6.UpgradeResourceStateRequest) (*tfplugin6.UpgradeResourceStateResponse, error) {
	resp := &tfplugin6.UpgradeResourceStateResponse{}
	r := p.resource(req.TypeName)
	if r == nil {
		resp.Diagnostics = append(resp.Diagnostics, diagError("Unknown resource type", req.TypeName))
		return resp, nil
	}
	s := r.schema()
	if len(req.RawState.JSON) > 0 {
		dv, err := s.encodeDynamicValueFromJSON(req.RawState.JSON)
		if err != nil {
			resp.Diagnostics = append(resp.Diagnostics, diagFromErr("Upgrade resource state", err))
			return resp, nil
		}
		resp.UpgradedState = &dv
		return resp, nil
	}
	if len(req.RawState.Flatmap) == 0 {
		null := s.encodeNull()
		resp.UpgradedState = &null
		return resp, nil
	}
	resp.Diagnostics = append(resp.Diagnostics, diagError("Unsupported legacy state", "flatmap resource state is not supported by herald"))
	return resp, nil
}

func (s blockSchema) encodeDynamicValueFromJSON(raw []byte) (tfplugin6.DynamicValue, error) {
	v, err := s.decodeJSONValue(raw)
	if err != nil {
		return tfplugin6.DynamicValue{}, err
	}
	return s.encodeDynamicValue(v)
}

func (p *Provider) ReadDataSource(_ context.Context, req *tfplugin6.ReadDataSourceRequest) (*tfplugin6.ReadDataSourceResponse, error) {
	return &tfplugin6.ReadDataSourceResponse{Diagnostics: []tfplugin6.Diagnostic{
		diagError("Unknown data source", fmt.Sprintf("herald provider has no data source %q", req.TypeName)),
	}}, nil
}

func (p *Provider) GetFunctions(context.Context) (*tfplugin6.GetFunctionsResponse, error) {
	return &tfplugin6.GetFunctionsResponse{}, nil
}

func (p *Provider) StopProvider(context.Context) (*tfplugin6.StopProviderResponse, error) {
	p.mu.RLock()
	cancel := p.cancel
	p.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
	return &tfplugin6.StopProviderResponse{}, nil
}
