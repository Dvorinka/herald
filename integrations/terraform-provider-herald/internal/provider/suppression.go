package provider

import (
	"context"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
)

type suppressionResource struct{}

func newSuppressionResource() resource { return &suppressionResource{} }

func (r *suppressionResource) typeName() string { return "herald_suppression" }

var suppressionSchema = newBlockSchema(
	"A project suppression (address or domain). Suppressions are immutable; changing any field replaces the entry.",
	[]schemaAttr{
		{Name: "id", Type: typeString, Computed: true, UseState: true},
		{Name: "type", Type: typeString, Optional: true, Computed: true, Replace: true, UseState: true},
		{Name: "address", Type: typeString, Optional: true, Replace: true},
		{Name: "domain", Type: typeString, Optional: true, Replace: true},
		{Name: "reason", Type: typeString, Required: true, Replace: true},
		{Name: "notes", Type: typeString, Optional: true, Replace: true},
		{Name: "created_at", Type: typeString, Computed: true},
	},
)

func (r *suppressionResource) schema() blockSchema { return suppressionSchema }

func fillSuppression(m map[string]any, out object) {
	out.setField("id", decodeString(m, "id"))
	out.setField("type", decodeString(m, "type"))
	out.setField("address", decodeString(m, "address"))
	out.setField("domain", decodeString(m, "domain"))
	out.setField("reason", decodeString(m, "reason"))
	out.setField("notes", decodeString(m, "notes"))
	out.setField("created_at", decodeString(m, "created_at"))
}

func (r *suppressionResource) Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic) {
	body := map[string]any{"reason": plan.str("reason")}
	plan.optString(body, "type", "type")
	plan.optString(body, "address", "address")
	plan.optString(body, "domain", "domain")
	plan.optString(body, "notes", "notes")
	raw, err := client.post(ctx, "/v1/suppressions", body)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Create suppression failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode suppression", err)}
	}
	out := cloneObject(plan)
	fillSuppression(m, out)
	return out, nil
}

func (r *suppressionResource) Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic) {
	raw, err := client.get(ctx, "/v1/suppressions/"+escapePath(state.str("id")))
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Read suppression", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode suppression", err)}
	}
	out := cloneObject(state)
	fillSuppression(m, out)
	return &out, nil
}

func (r *suppressionResource) Update(_ context.Context, _ *Client, plan, _ object) (object, []tfplugin6.Diagnostic) {
	// All attributes require replacement.
	return cloneObject(plan), nil
}

func (r *suppressionResource) Delete(ctx context.Context, client *Client, state object) []tfplugin6.Diagnostic {
	if err := client.del(ctx, "/v1/suppressions/"+escapePath(state.str("id"))); err != nil && !isNotFound(err) {
		return []tfplugin6.Diagnostic{diagFromErr("Delete suppression", err)}
	}
	return nil
}
