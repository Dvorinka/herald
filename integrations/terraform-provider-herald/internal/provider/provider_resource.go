package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type providerResource struct{ client *Client }

func newProviderResource() resource.Resource { return &providerResource{} }

type providerModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Type            types.String `tfsdk:"type"`
	Region          types.String `tfsdk:"region"`
	Host            types.String `tfsdk:"host"`
	Port            types.Int64  `tfsdk:"port"`
	Security        types.String `tfsdk:"security"`
	AccessKeyID     types.String `tfsdk:"access_key_id"`
	SecretAccessKey types.String `tfsdk:"secret_access_key"`
	ServerToken     types.String `tfsdk:"server_token"`
	WebhookUsername types.String `tfsdk:"webhook_username"`
	WebhookPassword types.String `tfsdk:"webhook_password"`
	APIKey          types.String `tfsdk:"api_key"`
	APIToken        types.String `tfsdk:"api_token"`
	AccountID       types.String `tfsdk:"account_id"`
	PublicKey       types.String `tfsdk:"public_key"`
	SigningKey      types.String `tfsdk:"signing_key"`
	ProjectID       types.String `tfsdk:"project_id"`
	Domain          types.String `tfsdk:"domain"`
	Username        types.String `tfsdk:"username"`
	Password        types.String `tfsdk:"password"`
	MessageStream   types.String `tfsdk:"message_stream"`
	CredentialsSet  types.Bool   `tfsdk:"credentials_set"`
	CreatedAt       types.String `tfsdk:"created_at"`
	UpdatedAt       types.String `tfsdk:"updated_at"`
}

func (r *providerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_provider"
}

func (r *providerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	secret := func(desc string) schema.Attribute {
		return schema.StringAttribute{Optional: true, Sensitive: true, Description: desc}
	}
	resp.Schema = schema.Schema{
		Description: "An outbound email provider with encrypted credentials. Secret attributes are write-only: herald never returns them and reads keep the last configured value in state.",
		Attributes: map[string]schema.Attribute{
			"id":                schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":              schema.StringAttribute{Required: true},
			"type":              schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"region":            schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"host":              schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"port":              schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}},
			"security":          schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"access_key_id":     secret("SES access key id."),
			"secret_access_key": secret("SES secret access key."),
			"server_token":      secret("Postmark server token."),
			"webhook_username":  secret("Provider event webhook Basic Auth username."),
			"webhook_password":  secret("Provider event webhook Basic Auth password."),
			"api_key":           secret("Mailgun, Brevo or Scaleway API key."),
			"api_token":         secret("Cloudflare API token."),
			"account_id":        secret("Cloudflare account id."),
			"public_key":        secret("SendGrid event webhook verification key."),
			"signing_key":       secret("Mailgun webhook signing key."),
			"project_id":        secret("Scaleway project id."),
			"domain":            secret("Mailgun sending domain."),
			"username":          secret("SMTP username."),
			"password":          secret("SMTP password."),
			"message_stream":    schema.StringAttribute{Optional: true, Description: "Postmark message stream."},
			"credentials_set":   schema.BoolAttribute{Computed: true},
			"created_at":        schema.StringAttribute{Computed: true},
			"updated_at":        schema.StringAttribute{Computed: true},
		},
	}
}

func (r *providerResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client, _ = req.ProviderData.(*Client)
	}
}

func providerBody(m providerModel, create bool) map[string]any {
	body := map[string]any{"name": m.Name.ValueString()}
	if create {
		body["type"] = m.Type.ValueString()
	}
	optString(body, "region", m.Region)
	optString(body, "host", m.Host)
	optInt(body, "port", m.Port)
	optString(body, "security", m.Security)
	optString(body, "access_key_id", m.AccessKeyID)
	optString(body, "secret_access_key", m.SecretAccessKey)
	optString(body, "server_token", m.ServerToken)
	optString(body, "webhook_username", m.WebhookUsername)
	optString(body, "webhook_password", m.WebhookPassword)
	optString(body, "api_key", m.APIKey)
	optString(body, "api_token", m.APIToken)
	optString(body, "account_id", m.AccountID)
	optString(body, "public_key", m.PublicKey)
	optString(body, "signing_key", m.SigningKey)
	optString(body, "project_id", m.ProjectID)
	optString(body, "domain", m.Domain)
	optString(body, "username", m.Username)
	optString(body, "password", m.Password)
	optString(body, "message_stream", m.MessageStream)
	return body
}

func fillProviderResponse(m map[string]any, out *providerModel) {
	out.ID = decodeString(m, "id")
	out.Name = decodeString(m, "name")
	out.Type = decodeString(m, "type")
	out.Region = decodeString(m, "region")
	out.Host = decodeString(m, "host")
	out.Port = decodeInt(m, "port")
	out.Security = decodeString(m, "security")
	out.CredentialsSet = decodeBool(m, "credentials_set")
	out.CreatedAt = decodeString(m, "created_at")
	out.UpdatedAt = decodeString(m, "updated_at")
}

func (r *providerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan providerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.post(ctx, "/v1/providers", providerBody(plan, true))
	if err != nil {
		addDiag(&resp.Diagnostics, "Create provider failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode provider", err)
		return
	}
	out := plan
	fillProviderResponse(m, &out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

func (r *providerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state providerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.get(ctx, "/v1/providers/"+escapePath(state.ID.ValueString()))
	if isNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addDiag(&resp.Diagnostics, "Read provider", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode provider", err)
		return
	}
	fillProviderResponse(m, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *providerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan providerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.patch(ctx, "/v1/providers/"+escapePath(plan.ID.ValueString()), providerBody(plan, false))
	if err != nil {
		addDiag(&resp.Diagnostics, "Update provider failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode provider", err)
		return
	}
	fillProviderResponse(m, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *providerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state providerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.del(ctx, "/v1/providers/"+escapePath(state.ID.ValueString())); err != nil && !isNotFound(err) {
		addDiag(&resp.Diagnostics, "Delete provider", err)
	}
}

func (r *providerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

var _ resource.ResourceWithImportState = (*providerResource)(nil)
