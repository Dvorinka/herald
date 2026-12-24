package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type webhookEndpointResource struct{ client *Client }

func newWebhookEndpointResource() resource.Resource { return &webhookEndpointResource{} }

type webhookEndpointModel struct {
	ID               types.String `tfsdk:"id"`
	URL              types.String `tfsdk:"url"`
	Events           types.List   `tfsdk:"events"`
	Description      types.String `tfsdk:"description"`
	InboundInclude   types.List   `tfsdk:"inbound_include"`
	Secret           types.String `tfsdk:"secret"`
	Status           types.String `tfsdk:"status"`
	Waiting          types.Int64  `tfsdk:"waiting"`
	FailingSince     types.String `tfsdk:"failing_since"`
	OldSecretExpires types.String `tfsdk:"old_secret_expires_at"`
	DisableAt        types.String `tfsdk:"disable_at"`
	CreatedAt        types.String `tfsdk:"created_at"`
}

func (r *webhookEndpointResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhook_endpoint"
}

func (r *webhookEndpointResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A signed webhook endpoint. The signing secret is returned at creation and kept in state for reads.",
		Attributes: map[string]schema.Attribute{
			"id":                    schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"url":                   schema.StringAttribute{Required: true},
			"events":                schema.ListAttribute{ElementType: types.StringType, Required: true},
			"description":           schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"inbound_include":       schema.ListAttribute{ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.List{listplanmodifier.UseStateForUnknown()}},
			"secret":                schema.StringAttribute{Computed: true, Sensitive: true},
			"status":                schema.StringAttribute{Computed: true},
			"waiting":               schema.Int64Attribute{Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}},
			"failing_since":         schema.StringAttribute{Computed: true},
			"old_secret_expires_at": schema.StringAttribute{Computed: true},
			"disable_at":            schema.StringAttribute{Computed: true},
			"created_at":            schema.StringAttribute{Computed: true},
		},
	}
}

func (r *webhookEndpointResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client, _ = req.ProviderData.(*Client)
	}
}

func fillWebhookEndpoint(ctx context.Context, m map[string]any, out *webhookEndpointModel) {
	out.ID = decodeString(m, "id")
	out.URL = decodeString(m, "url")
	out.Events = fillStringList(ctx, m, "events")
	out.Description = decodeString(m, "description")
	out.InboundInclude = fillStringList(ctx, m, "inbound_include")
	if out.Secret.IsNull() || out.Secret.IsUnknown() {
		if s, ok := m["secret"].(string); ok {
			out.Secret = types.StringValue(s)
		}
	}
	out.Status = decodeString(m, "status")
	out.Waiting = decodeInt(m, "waiting")
	out.FailingSince = decodeString(m, "failing_since")
	out.OldSecretExpires = decodeString(m, "old_secret_expires_at")
	out.DisableAt = decodeString(m, "disable_at")
	out.CreatedAt = decodeString(m, "created_at")
}

func (r *webhookEndpointResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan webhookEndpointModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"url": plan.URL.ValueString()}
	if err := optList(ctx, body, "events", plan.Events); err != nil {
		addDiag(&resp.Diagnostics, "Encode events", err)
		return
	}
	optString(body, "description", plan.Description)
	if err := optList(ctx, body, "inbound_include", plan.InboundInclude); err != nil {
		addDiag(&resp.Diagnostics, "Encode inbound_include", err)
		return
	}
	raw, err := r.client.post(ctx, "/v1/webhook-endpoints", body)
	if err != nil {
		addDiag(&resp.Diagnostics, "Create webhook endpoint failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode webhook endpoint", err)
		return
	}
	out := plan
	fillWebhookEndpoint(ctx, m, &out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

func (r *webhookEndpointResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state webhookEndpointModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.get(ctx, "/v1/webhook-endpoints/"+escapePath(state.ID.ValueString()))
	if isNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addDiag(&resp.Diagnostics, "Read webhook endpoint", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode webhook endpoint", err)
		return
	}
	fillWebhookEndpoint(ctx, m, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *webhookEndpointResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan webhookEndpointModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"url": plan.URL.ValueString()}
	if err := optList(ctx, body, "events", plan.Events); err != nil {
		addDiag(&resp.Diagnostics, "Encode events", err)
		return
	}
	optString(body, "description", plan.Description)
	if err := optList(ctx, body, "inbound_include", plan.InboundInclude); err != nil {
		addDiag(&resp.Diagnostics, "Encode inbound_include", err)
		return
	}
	raw, err := r.client.patch(ctx, "/v1/webhook-endpoints/"+escapePath(plan.ID.ValueString()), body)
	if err != nil {
		addDiag(&resp.Diagnostics, "Update webhook endpoint failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode webhook endpoint", err)
		return
	}
	fillWebhookEndpoint(ctx, m, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *webhookEndpointResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state webhookEndpointModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.del(ctx, "/v1/webhook-endpoints/"+escapePath(state.ID.ValueString())); err != nil && !isNotFound(err) {
		addDiag(&resp.Diagnostics, "Delete webhook endpoint", err)
	}
}

func (r *webhookEndpointResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

var _ resource.ResourceWithImportState = (*webhookEndpointResource)(nil)
