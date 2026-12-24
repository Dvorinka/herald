package provider

import (
	"context"
	"os"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ provider.Provider = (*HeraldProvider)(nil)

type HeraldProvider struct{}

func New() provider.Provider { return &HeraldProvider{} }

type providerConfigModel struct {
	Endpoint types.String `tfsdk:"endpoint"`
	APIKey   types.String `tfsdk:"api_key"`
	Project  types.String `tfsdk:"project"`
}

func (p *HeraldProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "herald"
}

func (p *HeraldProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage herald workspaces: domains, providers, API keys, webhook endpoints, inbound routes, templates and suppressions.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{Optional: true, Description: "herald API base URL (default HERALD_URL or http://localhost:8080)."},
			"api_key":  schema.StringAttribute{Optional: true, Sensitive: true, Description: "herald API key hk_... (default HERALD_API_KEY)."},
			"project":  schema.StringAttribute{Optional: true, Description: "Project slug sent as Herald-Project (default HERALD_PROJECT; omit for the key's inferred workspace)."},
		},
	}
}

func envOr(v types.String, env, fallback string) string {
	if !v.IsNull() && !v.IsUnknown() && strings.TrimSpace(v.ValueString()) != "" {
		return strings.TrimSpace(v.ValueString())
	}
	if e := strings.TrimSpace(os.Getenv(env)); e != "" {
		return e
	}
	return fallback
}

func (p *HeraldProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerConfigModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	endpoint := envOr(cfg.Endpoint, "HERALD_URL", "http://localhost:8080")
	key := envOr(cfg.APIKey, "HERALD_API_KEY", "")
	project := envOr(cfg.Project, "HERALD_PROJECT", "")
	if key == "" {
		resp.Diagnostics.AddError("Missing herald API key", "Set provider api_key or HERALD_API_KEY.")
		return
	}
	client := &Client{BaseURL: endpoint, APIKey: key, Project: project}
	resp.ResourceData = client
	resp.DataSourceData = client
}

func (p *HeraldProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newDomainResource,
		newProviderResource,
		newAPIKeyResource,
		newWebhookEndpointResource,
		newInboundRouteResource,
		newTemplateResource,
		newSuppressionResource,
	}
}

func (p *HeraldProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return nil
}

func addDiag(diags *diag.Diagnostics, summary string, err error) {
	diags.AddError(summary, err.Error())
}
