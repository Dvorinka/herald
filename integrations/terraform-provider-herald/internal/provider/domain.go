package provider

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func stringList(ctx context.Context, l types.List) ([]string, error) {
	if l.IsNull() || l.IsUnknown() {
		return nil, nil
	}
	var out []string
	if diags := l.ElementsAs(ctx, &out, false); diags.HasError() {
		return nil, fmt.Errorf("list elements: %v", diags)
	}
	return out, nil
}

func listOfStrings(ctx context.Context, values []string) (types.List, error) {
	if values == nil {
		return types.ListNull(types.StringType), nil
	}
	l, diags := types.ListValueFrom(ctx, types.StringType, values)
	if diags.HasError() {
		return types.ListNull(types.StringType), fmt.Errorf("list value: %v", diags)
	}
	return l, nil
}

// --- herald_domain --------------------------------------------------------

type domainResource struct{ client *Client }

func newDomainResource() resource.Resource { return &domainResource{} }

type domainModel struct {
	ID         types.String `tfsdk:"id"`
	Name       types.String `tfsdk:"name"`
	Provider   types.String `tfsdk:"provider"`
	ProviderID types.String `tfsdk:"provider_id"`
	Region     types.String `tfsdk:"region"`
	Sending    types.Bool   `tfsdk:"sending"`
	Receiving  types.Bool   `tfsdk:"receiving"`
	Status     types.String `tfsdk:"status"`
	CreatedAt  types.String `tfsdk:"created_at"`
}

func (r *domainResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_domain"
}

func (r *domainResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A sending/receiving domain in a herald project.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":        schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"provider":    schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}},
			"provider_id": schema.StringAttribute{Optional: true, Computed: true},
			"region":      schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}},
			"sending":     schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
			"receiving":   schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
			"status":      schema.StringAttribute{Computed: true},
			"created_at":  schema.StringAttribute{Computed: true},
		},
	}
}

func (r *domainResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *domainResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"name": plan.Name.ValueString()}
	if !plan.Provider.IsNull() && plan.Provider.ValueString() != "" {
		body["provider"] = plan.Provider.ValueString()
	}
	if !plan.ProviderID.IsNull() && plan.ProviderID.ValueString() != "" {
		body["provider_id"] = plan.ProviderID.ValueString()
	}
	if !plan.Region.IsNull() && plan.Region.ValueString() != "" {
		body["region"] = plan.Region.ValueString()
	}
	raw, err := r.client.post(ctx, "/v1/domains", body)
	if err != nil {
		addDiag(&resp.Diagnostics, "Create domain failed", err)
		return
	}
	var out domainModel
	if err := jsonUnmarshalDomain(raw, &out); err != nil {
		addDiag(&resp.Diagnostics, "Decode domain", err)
		return
	}
	if !plan.Sending.IsNull() && !plan.Sending.IsUnknown() && out.Sending != plan.Sending || !plan.Receiving.IsNull() && !plan.Receiving.IsUnknown() && out.Receiving != plan.Receiving {
		patch := map[string]any{}
		if !plan.Sending.IsNull() && !plan.Sending.IsUnknown() {
			patch["sending"] = plan.Sending.ValueBool()
		}
		if !plan.Receiving.IsNull() && !plan.Receiving.IsUnknown() {
			patch["receiving"] = plan.Receiving.ValueBool()
		}
		if len(patch) > 0 {
			raw, err = r.client.patch(ctx, "/v1/domains/"+escapePath(out.ID.ValueString()), patch)
			if err != nil {
				addDiag(&resp.Diagnostics, "Update domain switches", err)
				return
			}
			if err := jsonUnmarshalDomain(raw, &out); err != nil {
				addDiag(&resp.Diagnostics, "Decode domain", err)
				return
			}
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

func (r *domainResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.get(ctx, "/v1/domains")
	if err != nil {
		addDiag(&resp.Diagnostics, "Read domains", err)
		return
	}
	var list struct {
		Data []domainModel `json:"data"`
	}
	if err := decodeDomainList(raw, &list); err != nil {
		addDiag(&resp.Diagnostics, "Decode domains", err)
		return
	}
	for _, d := range list.Data {
		if d.ID == state.ID {
			resp.Diagnostics.Append(resp.State.Set(ctx, &d)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *domainResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state domainModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	patch := map[string]any{}
	if plan.Sending != state.Sending {
		patch["sending"] = plan.Sending.ValueBool()
	}
	if plan.Receiving != state.Receiving {
		patch["receiving"] = plan.Receiving.ValueBool()
	}
	if plan.ProviderID != state.ProviderID {
		if plan.ProviderID.IsNull() || plan.ProviderID.ValueString() == "" {
			patch["provider_id"] = nil
		} else {
			patch["provider_id"] = plan.ProviderID.ValueString()
		}
	}
	if len(patch) > 0 {
		raw, err := r.client.patch(ctx, "/v1/domains/"+escapePath(plan.ID.ValueString()), patch)
		if err != nil {
			addDiag(&resp.Diagnostics, "Update domain", err)
			return
		}
		if err := jsonUnmarshalDomain(raw, &plan); err != nil {
			addDiag(&resp.Diagnostics, "Decode domain", err)
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *domainResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state domainModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.del(ctx, "/v1/domains/"+escapePath(state.ID.ValueString())); err != nil && !isNotFound(err) {
		addDiag(&resp.Diagnostics, "Delete domain", err)
	}
}

func (r *domainResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// --- shared JSON decoders -------------------------------------------------

func decodeString(raw map[string]any, key string) types.String {
	if v, ok := raw[key].(string); ok {
		return types.StringValue(v)
	}
	return types.StringNull()
}

func decodeBool(raw map[string]any, key string) types.Bool {
	if v, ok := raw[key].(bool); ok {
		return types.BoolValue(v)
	}
	return types.BoolNull()
}

func decodeInt(raw map[string]any, key string) types.Int64 {
	if v, ok := raw[key].(float64); ok {
		return types.Int64Value(int64(v))
	}
	return types.Int64Null()
}

func unmarshalObject(raw []byte) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func jsonUnmarshalDomain(raw []byte, out *domainModel) error {
	m, err := unmarshalObject(raw)
	if err != nil {
		return err
	}
	fillDomain(m, out)
	return nil
}

func fillDomain(m map[string]any, out *domainModel) {
	out.ID = decodeString(m, "id")
	out.Name = decodeString(m, "name")
	out.Provider = decodeString(m, "provider")
	out.ProviderID = decodeString(m, "provider_id")
	out.Region = decodeString(m, "region")
	out.Sending = decodeBool(m, "sending")
	out.Receiving = decodeBool(m, "receiving")
	out.Status = decodeString(m, "status")
	out.CreatedAt = decodeString(m, "created_at")
}

func decodeDomainList(raw []byte, out *struct {
	Data []domainModel `json:"data"`
}) error {
	var envelope struct {
		Data []map[string]any `json:"data"`
	}
	if err := jsonUnmarshal(raw, &envelope); err != nil {
		return err
	}
	out.Data = make([]domainModel, 0, len(envelope.Data))
	for _, m := range envelope.Data {
		var d domainModel
		fillDomain(m, &d)
		out.Data = append(out.Data, d)
	}
	return nil
}

func ensureClient(c *Client) error {
	if c == nil || c.APIKey == "" {
		return fmt.Errorf("provider is not configured with an API key")
	}
	return nil
}

var _ resource.ResourceWithImportState = (*domainResource)(nil)
var _ = int64planmodifier.UseStateForUnknown
