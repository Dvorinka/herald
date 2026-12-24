package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type suppressionResource struct{ client *Client }

func newSuppressionResource() resource.Resource { return &suppressionResource{} }

type suppressionModel struct {
	ID        types.String `tfsdk:"id"`
	Type      types.String `tfsdk:"type"`
	Address   types.String `tfsdk:"address"`
	Domain    types.String `tfsdk:"domain"`
	Reason    types.String `tfsdk:"reason"`
	Notes     types.String `tfsdk:"notes"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func (r *suppressionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_suppression"
}

func (r *suppressionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		Description: "A project suppression (address or domain). Suppressions are immutable; changing any field replaces the entry.",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"type":       schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: append(replace, stringplanmodifier.UseStateForUnknown())},
			"address":    schema.StringAttribute{Optional: true, PlanModifiers: replace},
			"domain":     schema.StringAttribute{Optional: true, PlanModifiers: replace},
			"reason":     schema.StringAttribute{Required: true, PlanModifiers: replace},
			"notes":      schema.StringAttribute{Optional: true, PlanModifiers: replace},
			"created_at": schema.StringAttribute{Computed: true},
		},
	}
}

func (r *suppressionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client, _ = req.ProviderData.(*Client)
	}
}

func fillSuppression(m map[string]any, out *suppressionModel) {
	out.ID = decodeString(m, "id")
	out.Type = decodeString(m, "type")
	out.Address = decodeString(m, "address")
	out.Domain = decodeString(m, "domain")
	out.Reason = decodeString(m, "reason")
	out.Notes = decodeString(m, "notes")
	out.CreatedAt = decodeString(m, "created_at")
}

func (r *suppressionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan suppressionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"reason": plan.Reason.ValueString()}
	optString(body, "type", plan.Type)
	optString(body, "address", plan.Address)
	optString(body, "domain", plan.Domain)
	optString(body, "notes", plan.Notes)
	raw, err := r.client.post(ctx, "/v1/suppressions", body)
	if err != nil {
		addDiag(&resp.Diagnostics, "Create suppression failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode suppression", err)
		return
	}
	out := plan
	fillSuppression(m, &out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}

func (r *suppressionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state suppressionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.get(ctx, "/v1/suppressions/"+escapePath(state.ID.ValueString()))
	if isNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addDiag(&resp.Diagnostics, "Read suppression", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode suppression", err)
		return
	}
	fillSuppression(m, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *suppressionResource) Update(_ context.Context, _ resource.UpdateRequest, _ *resource.UpdateResponse) {
	// All attributes require replacement.
}

func (r *suppressionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state suppressionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.del(ctx, "/v1/suppressions/"+escapePath(state.ID.ValueString())); err != nil && !isNotFound(err) {
		addDiag(&resp.Diagnostics, "Delete suppression", err)
	}
}

func (r *suppressionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

var _ resource.ResourceWithImportState = (*suppressionResource)(nil)
