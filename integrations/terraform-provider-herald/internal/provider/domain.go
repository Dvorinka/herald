package provider

import (
	"context"
	"encoding/json"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
)

type domainResource struct{}

func newDomainResource() resource { return &domainResource{} }

func (r *domainResource) typeName() string { return "herald_domain" }

var domainSchema = newBlockSchema(
	"A sending/receiving domain in a herald project.",
	[]schemaAttr{
		{Name: "id", Type: typeString, Computed: true, UseState: true},
		{Name: "name", Type: typeString, Required: true, Replace: true},
		{Name: "provider", Type: typeString, Optional: true, Computed: true, Replace: true, UseState: true},
		{Name: "provider_id", Type: typeString, Optional: true, Computed: true},
		{Name: "region", Type: typeString, Optional: true, Computed: true, Replace: true, UseState: true},
		{Name: "sending", Type: typeBool, Optional: true, Computed: true, UseState: true},
		{Name: "receiving", Type: typeBool, Optional: true, Computed: true, UseState: true},
		{Name: "status", Type: typeString, Computed: true},
		{Name: "created_at", Type: typeString, Computed: true},
	},
)

func (r *domainResource) schema() blockSchema { return domainSchema }

func fillDomain(m map[string]any, out object) {
	out.setField("id", decodeString(m, "id"))
	out.setField("name", decodeString(m, "name"))
	out.setField("provider", decodeString(m, "provider"))
	out.setField("provider_id", decodeString(m, "provider_id"))
	out.setField("region", decodeString(m, "region"))
	out.setField("sending", decodeBool(m, "sending"))
	out.setField("receiving", decodeBool(m, "receiving"))
	out.setField("status", decodeString(m, "status"))
	out.setField("created_at", decodeString(m, "created_at"))
}

func (r *domainResource) Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic) {
	body := map[string]any{"name": plan.str("name")}
	if plan.hasStr("provider") {
		body["provider"] = plan.str("provider")
	}
	if plan.hasStr("provider_id") {
		body["provider_id"] = plan.str("provider_id")
	}
	if plan.hasStr("region") {
		body["region"] = plan.str("region")
	}
	raw, err := client.post(ctx, "/v1/domains", body)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Create domain failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode domain", err)}
	}
	out := cloneObject(plan)
	fillDomain(m, out)
	sendingKnown := plan.known("sending")
	receivingKnown := plan.known("receiving")
	sendChanged := sendingKnown && !out["sending"].RawEquals(plan["sending"])
	recvChanged := receivingKnown && !out["receiving"].RawEquals(plan["receiving"])
	if sendChanged || recvChanged {
		patch := map[string]any{}
		if sendingKnown {
			patch["sending"] = plan.boolVal("sending")
		}
		if receivingKnown {
			patch["receiving"] = plan.boolVal("receiving")
		}
		if len(patch) > 0 {
			raw, err = client.patch(ctx, "/v1/domains/"+escapePath(out.str("id")), patch)
			if err != nil {
				return nil, []tfplugin6.Diagnostic{diagFromErr("Update domain switches", err)}
			}
			m, err = decodeMap(raw)
			if err != nil {
				return nil, []tfplugin6.Diagnostic{diagFromErr("Decode domain", err)}
			}
			fillDomain(m, out)
		}
	}
	return out, nil
}

func (r *domainResource) Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic) {
	raw, err := client.get(ctx, "/v1/domains")
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Read domains", err)}
	}
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode domains", err)}
	}
	for _, m := range list.Data {
		if id, _ := m["id"].(string); id == state.str("id") {
			out := cloneObject(state)
			fillDomain(m, out)
			return &out, nil
		}
	}
	return nil, nil
}

func (r *domainResource) Update(ctx context.Context, client *Client, plan, state object) (object, []tfplugin6.Diagnostic) {
	patch := map[string]any{}
	if attrChanged(plan["sending"], state["sending"]) {
		patch["sending"] = plan.boolVal("sending")
	}
	if attrChanged(plan["receiving"], state["receiving"]) {
		patch["receiving"] = plan.boolVal("receiving")
	}
	if attrChanged(plan["provider_id"], state["provider_id"]) {
		if !plan.known("provider_id") || plan.str("provider_id") == "" {
			patch["provider_id"] = nil
		} else {
			patch["provider_id"] = plan.str("provider_id")
		}
	}
	out := cloneObject(plan)
	if len(patch) > 0 {
		raw, err := client.patch(ctx, "/v1/domains/"+escapePath(plan.str("id")), patch)
		if err != nil {
			return nil, []tfplugin6.Diagnostic{diagFromErr("Update domain", err)}
		}
		m, err := decodeMap(raw)
		if err != nil {
			return nil, []tfplugin6.Diagnostic{diagFromErr("Decode domain", err)}
		}
		fillDomain(m, out)
	}
	return out, nil
}

func (r *domainResource) Delete(ctx context.Context, client *Client, state object) []tfplugin6.Diagnostic {
	if err := client.del(ctx, "/v1/domains/"+escapePath(state.str("id"))); err != nil && !isNotFound(err) {
		return []tfplugin6.Diagnostic{diagFromErr("Delete domain", err)}
	}
	return nil
}
