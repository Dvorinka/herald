package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type inboundRouteResource struct{ client *Client }

func newInboundRouteResource() resource.Resource { return &inboundRouteResource{} }

type inboundRouteModel struct {
	ID                       types.String `tfsdk:"id"`
	Name                     types.String `tfsdk:"name"`
	Position                 types.Int64  `tfsdk:"position"`
	Enabled                  types.Bool   `tfsdk:"enabled"`
	ConditionRecipient       types.String `tfsdk:"condition_recipient"`
	ConditionSender          types.String `tfsdk:"condition_sender"`
	ConditionSenderDomain    types.String `tfsdk:"condition_sender_domain"`
	ConditionSubjectContains types.String `tfsdk:"condition_subject_contains"`
	ConditionHeaderName      types.String `tfsdk:"condition_header_name"`
	ConditionHeaderValue     types.String `tfsdk:"condition_header_value_contains"`
	Action                   types.String `tfsdk:"action"`
	EndpointID               types.String `tfsdk:"endpoint_id"`
	ForwardTo                types.String `tfsdk:"forward_to"`
	CreatedAt                types.String `tfsdk:"created_at"`
	UpdatedAt                types.String `tfsdk:"updated_at"`
}

func (r *inboundRouteResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_inbound_route"
}

func (r *inboundRouteResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An ordered inbound routing rule. Conditions are ANDed; an empty condition set matches every message.",
		Attributes: map[string]schema.Attribute{
			"id":                              schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":                            schema.StringAttribute{Required: true},
			"position":                        schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}},
			"enabled":                         schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
			"condition_recipient":             schema.StringAttribute{Optional: true},
			"condition_sender":                schema.StringAttribute{Optional: true},
			"condition_sender_domain":         schema.StringAttribute{Optional: true},
			"condition_subject_contains":      schema.StringAttribute{Optional: true},
			"condition_header_name":           schema.StringAttribute{Optional: true},
			"condition_header_value_contains": schema.StringAttribute{Optional: true},
			"action":                          schema.StringAttribute{Required: true},
			"endpoint_id":                     schema.StringAttribute{Optional: true},
			"forward_to":                      schema.StringAttribute{Optional: true},
			"created_at":                      schema.StringAttribute{Computed: true},
			"updated_at":                      schema.StringAttribute{Computed: true},
		},
	}
}

func (r *inboundRouteResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client, _ = req.ProviderData.(*Client)
	}
}

func nonEmpty(v types.String) (string, bool) {
	if v.IsNull() || v.IsUnknown() {
		return "", false
	}
	s := v.ValueString()
	return s, s != ""
}

func routeConditions(m inboundRouteModel) map[string]any {
	cond := map[string]any{}
	if v, ok := nonEmpty(m.ConditionRecipient); ok {
		cond["recipient"] = v
	}
	if v, ok := nonEmpty(m.ConditionSender); ok {
		cond["sender"] = v
	}
	if v, ok := nonEmpty(m.ConditionSenderDomain); ok {
		cond["sender_domain"] = v
	}
	if v, ok := nonEmpty(m.ConditionSubjectContains); ok {
		cond["subject_contains"] = v
	}
	if name, ok := nonEmpty(m.ConditionHeaderName); ok {
		header := map[string]any{"name": name}
		if v, ok := nonEmpty(m.ConditionHeaderValue); ok {
			header["value_contains"] = v
		}
		cond["header"] = header
	}
	return cond
}

func routeActionConfig(m inboundRouteModel) map[string]any {
	cfg := map[string]any{}
	switch m.Action.ValueString() {
	case "webhook":
		if v, ok := nonEmpty(m.EndpointID); ok {
			cfg["endpoint_id"] = v
		}
	case "forward":
		if v, ok := nonEmpty(m.ForwardTo); ok {
			cfg["forward_to"] = v
		}
	}
	return cfg
}

func (r *inboundRouteResource) routeBody(m inboundRouteModel, create bool) map[string]any {
	body := map[string]any{
		"name":       m.Name.ValueString(),
		"conditions": routeConditions(m),
		"action":     m.Action.ValueString(),
	}
	if create || (!m.Position.IsNull() && !m.Position.IsUnknown()) {
		optInt(body, "position", m.Position)
	}
	if create || (!m.Enabled.IsNull() && !m.Enabled.IsUnknown()) {
		optBool(body, "enabled", m.Enabled)
	}
	if cfg := routeActionConfig(m); len(cfg) > 0 || !create {
		body["action_config"] = cfg
	}
	if create {
		if len(body["conditions"].(map[string]any)) == 0 {
			delete(body, "conditions")
		}
		if _, ok := body["action_config"]; !ok {
			delete(body, "action_config")
		}
	}
	return body
}

func fillInboundRoute(m map[string]any, out *inboundRouteModel) {
	out.ID = decodeString(m, "id")
	out.Name = decodeString(m, "name")
	out.Position = decodeInt(m, "position")
	out.Enabled = decodeBool(m, "enabled")
	cond := nestedMap(m, "conditions")
	out.ConditionRecipient = decodeString(cond, "recipient")
	out.ConditionSender = decodeString(cond, "sender")
	out.ConditionSenderDomain = decodeString(cond, "sender_domain")
	out.ConditionSubjectContains = decodeString(cond, "subject_contains")
	header := nestedMap(cond, "header")
	out.ConditionHeaderName = decodeString(header, "name")
	out.ConditionHeaderValue = decodeString(header, "value_contains")
	out.Action = decodeString(m, "action")
	cfg := nestedMap(m, "action_config")
	out.EndpointID = decodeString(cfg, "endpoint_id")
	out.ForwardTo = decodeString(cfg, "forward_to")
	out.CreatedAt = decodeString(m, "created_at")
	out.UpdatedAt = decodeString(m, "updated_at")
}

func (r *inboundRouteResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan inboundRouteModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.post(ctx, "/v1/inbound-routes", r.routeBody(plan, true))
	if err != nil {
		addDiag(&resp.Diagnostics, "Create inbound route failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode inbound route", err)
		return
	}
	out := plan
	fillInboundRoute(m, &out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

func (r *inboundRouteResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state inboundRouteModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.get(ctx, "/v1/inbound-routes/"+escapePath(state.ID.ValueString()))
	if isNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addDiag(&resp.Diagnostics, "Read inbound route", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode inbound route", err)
		return
	}
	fillInboundRoute(m, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *inboundRouteResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan inboundRouteModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.patch(ctx, "/v1/inbound-routes/"+escapePath(plan.ID.ValueString()), r.routeBody(plan, false))
	if err != nil {
		addDiag(&resp.Diagnostics, "Update inbound route failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode inbound route", err)
		return
	}
	fillInboundRoute(m, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *inboundRouteResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state inboundRouteModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.del(ctx, "/v1/inbound-routes/"+escapePath(state.ID.ValueString())); err != nil && !isNotFound(err) {
		addDiag(&resp.Diagnostics, "Delete inbound route", err)
	}
}

func (r *inboundRouteResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

var _ resource.ResourceWithImportState = (*inboundRouteResource)(nil)
