package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type apiKeyResource struct{ client *Client }

func newAPIKeyResource() resource.Resource { return &apiKeyResource{} }

type apiKeyModel struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Scopes       types.List   `tfsdk:"scopes"`
	Mode         types.String `tfsdk:"mode"`
	ExpiresAt    types.String `tfsdk:"expires_at"`
	AllowedCIDRs types.List   `tfsdk:"allowed_cidrs"`
	Key          types.String `tfsdk:"key"`
	Prefix       types.String `tfsdk:"prefix"`
	CreatedAt    types.String `tfsdk:"created_at"`
	LastUsedAt   types.String `tfsdk:"last_used_at"`
	RevokedAt    types.String `tfsdk:"revoked_at"`
}

func (r *apiKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_key"
}

func (r *apiKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replaceString := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	replaceList := []planmodifier.List{listplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A herald API key. The secret key is returned once at creation and stored in state; changing name, scopes, mode, expiry or CIDRs replaces the key.",
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":          schema.StringAttribute{Required: true, PlanModifiers: replaceString},
			"scopes":        schema.ListAttribute{ElementType: types.StringType, Required: true, PlanModifiers: replaceList},
			"mode":          schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: append(replaceString, stringplanmodifier.UseStateForUnknown())},
			"expires_at":    schema.StringAttribute{Optional: true, PlanModifiers: replaceString},
			"allowed_cidrs": schema.ListAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: append(replaceList, listplanmodifier.UseStateForUnknown())},
			"key":           schema.StringAttribute{Computed: true, Sensitive: true},
			"prefix":        schema.StringAttribute{Computed: true},
			"created_at":    schema.StringAttribute{Computed: true},
			"last_used_at":  schema.StringAttribute{Computed: true},
			"revoked_at":    schema.StringAttribute{Computed: true},
		},
	}
}

func (r *apiKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client, _ = req.ProviderData.(*Client)
	}
}

func fillAPIKey(ctx context.Context, m map[string]any, out *apiKeyModel) {
	out.ID = decodeString(m, "id")
	out.Name = decodeString(m, "name")
	out.Scopes = fillStringList(ctx, m, "scopes")
	out.Mode = decodeString(m, "mode")
	out.AllowedCIDRs = fillStringList(ctx, m, "allowed_cidrs")
	if out.Key.IsNull() || out.Key.IsUnknown() {
		if k, ok := m["key"].(string); ok {
			out.Key = types.StringValue(k)
		}
	}
	out.Prefix = decodeString(m, "prefix")
	out.CreatedAt = decodeString(m, "created_at")
	out.LastUsedAt = decodeString(m, "last_used_at")
	out.ExpiresAt = decodeString(m, "expires_at")
	out.RevokedAt = decodeString(m, "revoked_at")
}

func (r *apiKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan apiKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"name": plan.Name.ValueString()}
	if err := optList(ctx, body, "scopes", plan.Scopes); err != nil {
		addDiag(&resp.Diagnostics, "Encode scopes", err)
		return
	}
	optString(body, "mode", plan.Mode)
	optString(body, "expires_at", plan.ExpiresAt)
	if err := optList(ctx, body, "allowed_cidrs", plan.AllowedCIDRs); err != nil {
		addDiag(&resp.Diagnostics, "Encode allowed_cidrs", err)
		return
	}
	raw, err := r.client.post(ctx, "/v1/api-keys", body)
	if err != nil {
		addDiag(&resp.Diagnostics, "Create API key failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode API key", err)
		return
	}
	out := plan
	fillAPIKey(ctx, m, &out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

func (r *apiKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.get(ctx, "/v1/api-keys")
	if err != nil {
		addDiag(&resp.Diagnostics, "List API keys", err)
		return
	}
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := jsonUnmarshal(raw, &list); err != nil {
		addDiag(&resp.Diagnostics, "Decode API keys", err)
		return
	}
	for _, m := range list.Data {
		if id, _ := m["id"].(string); id == state.ID.ValueString() {
			if revoked, _ := m["revoked_at"].(string); revoked != "" {
				resp.State.RemoveResource(ctx)
				return
			}
			fillAPIKey(ctx, m, &state)
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *apiKeyResource) Update(_ context.Context, _ resource.UpdateRequest, _ *resource.UpdateResponse) {
	// All mutable attributes require replacement.
}

func (r *apiKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state apiKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.del(ctx, "/v1/api-keys/"+escapePath(state.ID.ValueString())); err != nil && !isNotFound(err) {
		addDiag(&resp.Diagnostics, "Revoke API key", err)
	}
}

func (r *apiKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

var _ resource.ResourceWithImportState = (*apiKeyResource)(nil)
