package provider

import (
	"context"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
)

type templateResource struct{}

func newTemplateResource() resource { return &templateResource{} }

func (r *templateResource) typeName() string { return "herald_template" }

var templateSchema = newBlockSchema(
	"A versioned email template. Updates append a new version; changing the name replaces the template.",
	[]schemaAttr{
		{Name: "id", Type: typeString, Computed: true, UseState: true},
		{Name: "name", Type: typeString, Required: true, Replace: true},
		{Name: "subject", Type: typeString, Required: true},
		{Name: "format", Type: typeString, Optional: true, Computed: true, UseState: true, Description: "html (default) or mjml."},
		{Name: "html", Type: typeString, Optional: true, Description: "HTML body, or MJML source when format is mjml."},
		{Name: "text", Type: typeString, Optional: true, Description: "Plain-text body. Set an empty string to clear it."},
		{Name: "version", Type: typeInt, Computed: true, UseState: true},
		{Name: "variables", Type: typeStringList, Computed: true, UseState: true},
		{Name: "created_at", Type: typeString, Computed: true},
		{Name: "updated_at", Type: typeString, Computed: true},
	},
)

func (r *templateResource) schema() blockSchema { return templateSchema }

func fillTemplate(m map[string]any, out object) {
	out.setField("id", decodeString(m, "id"))
	out.setField("name", decodeString(m, "name"))
	out.setField("subject", decodeString(m, "subject"))
	out.setField("format", decodeString(m, "format"))
	out.setField("html", decodeString(m, "html"))
	out.setField("text", decodeString(m, "text"))
	out.setField("version", decodeInt(m, "version"))
	out.setField("variables", decodeStringList(m, "variables"))
	out.setField("created_at", decodeString(m, "created_at"))
	out.setField("updated_at", decodeString(m, "updated_at"))
}

func (r *templateResource) Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic) {
	body := map[string]any{"name": plan.str("name"), "subject": plan.str("subject")}
	plan.optString(body, "format", "format")
	plan.optString(body, "html", "html")
	plan.optString(body, "text", "text")
	raw, err := client.post(ctx, "/v1/templates", body)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Create template failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode template", err)}
	}
	out := cloneObject(plan)
	fillTemplate(m, out)
	return out, nil
}

func (r *templateResource) Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic) {
	raw, err := client.get(ctx, "/v1/templates/"+escapePath(state.str("id")))
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Read template", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode template", err)}
	}
	out := cloneObject(state)
	fillTemplate(m, out)
	return &out, nil
}

func (r *templateResource) Update(ctx context.Context, client *Client, plan, _ object) (object, []tfplugin6.Diagnostic) {
	body := map[string]any{"subject": plan.str("subject")}
	plan.optString(body, "format", "format")
	plan.optString(body, "html", "html")
	plan.optString(body, "text", "text")
	raw, err := client.patch(ctx, "/v1/templates/"+escapePath(plan.str("id")), body)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Update template failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode template", err)}
	}
	out := cloneObject(plan)
	fillTemplate(m, out)
	return out, nil
}

func (r *templateResource) Delete(ctx context.Context, client *Client, state object) []tfplugin6.Diagnostic {
	if err := client.del(ctx, "/v1/templates/"+escapePath(state.str("id"))); err != nil && !isNotFound(err) {
		return []tfplugin6.Diagnostic{diagFromErr("Delete template", err)}
	}
	return nil
}
