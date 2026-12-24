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

type templateResource struct{ client *Client }

func newTemplateResource() resource.Resource { return &templateResource{} }

type templateModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Subject   types.String `tfsdk:"subject"`
	Format    types.String `tfsdk:"format"`
	HTML      types.String `tfsdk:"html"`
	Text      types.String `tfsdk:"text"`
	Version   types.Int64  `tfsdk:"version"`
	Variables types.List   `tfsdk:"variables"`
	CreatedAt types.String `tfsdk:"created_at"`
	UpdatedAt types.String `tfsdk:"updated_at"`
}

func (r *templateResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_template"
}

func (r *templateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A versioned email template. Updates append a new version; changing the name replaces the template.",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":       schema.StringAttribute{Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"subject":    schema.StringAttribute{Required: true},
			"format":     schema.StringAttribute{Optional: true, Computed: true, Description: "html (default) or mjml.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"html":       schema.StringAttribute{Optional: true, Description: "HTML body, or MJML source when format is mjml."},
			"text":       schema.StringAttribute{Optional: true, Description: "Plain-text body. Set an empty string to clear it."},
			"version":    schema.Int64Attribute{Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}},
			"variables":  schema.ListAttribute{ElementType: types.StringType, Computed: true, PlanModifiers: []planmodifier.List{listplanmodifier.UseStateForUnknown()}},
			"created_at": schema.StringAttribute{Computed: true},
			"updated_at": schema.StringAttribute{Computed: true},
		},
	}
}

func (r *templateResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData != nil {
		r.client, _ = req.ProviderData.(*Client)
	}
}

func fillTemplate(ctx context.Context, m map[string]any, out *templateModel) {
	out.ID = decodeString(m, "id")
	out.Name = decodeString(m, "name")
	out.Subject = decodeString(m, "subject")
	out.Format = decodeString(m, "format")
	out.HTML = decodeString(m, "html")
	out.Text = decodeString(m, "text")
	out.Version = decodeInt(m, "version")
	out.Variables = fillStringList(ctx, m, "variables")
	out.CreatedAt = decodeString(m, "created_at")
	out.UpdatedAt = decodeString(m, "updated_at")
}

func (r *templateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan templateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"name": plan.Name.ValueString(), "subject": plan.Subject.ValueString()}
	optString(body, "format", plan.Format)
	optString(body, "html", plan.HTML)
	optString(body, "text", plan.Text)
	raw, err := r.client.post(ctx, "/v1/templates", body)
	if err != nil {
		addDiag(&resp.Diagnostics, "Create template failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode template", err)
		return
	}
	fillTemplate(ctx, m, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *templateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state templateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	raw, err := r.client.get(ctx, "/v1/templates/"+escapePath(state.ID.ValueString()))
	if isNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addDiag(&resp.Diagnostics, "Read template", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode template", err)
		return
	}
	fillTemplate(ctx, m, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *templateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan templateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"subject": plan.Subject.ValueString()}
	optString(body, "format", plan.Format)
	optString(body, "html", plan.HTML)
	optString(body, "text", plan.Text)
	raw, err := r.client.patch(ctx, "/v1/templates/"+escapePath(plan.ID.ValueString()), body)
	if err != nil {
		addDiag(&resp.Diagnostics, "Update template failed", err)
		return
	}
	m, err := decodeMap(raw)
	if err != nil {
		addDiag(&resp.Diagnostics, "Decode template", err)
		return
	}
	fillTemplate(ctx, m, &plan)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *templateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state templateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.del(ctx, "/v1/templates/"+escapePath(state.ID.ValueString())); err != nil && !isNotFound(err) {
		addDiag(&resp.Diagnostics, "Delete template", err)
	}
}

func (r *templateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

var _ resource.ResourceWithImportState = (*templateResource)(nil)
