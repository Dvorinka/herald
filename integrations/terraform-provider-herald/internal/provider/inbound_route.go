package provider

import (
	"context"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
)

type inboundRouteResource struct{}

func newInboundRouteResource() resource { return &inboundRouteResource{} }

func (r *inboundRouteResource) typeName() string { return "herald_inbound_route" }

var inboundRouteSchema = newBlockSchema(
	"An ordered inbound routing rule. Conditions are ANDed; an empty condition set matches every message.",
	[]schemaAttr{
		{Name: "id", Type: typeString, Computed: true, UseState: true},
		{Name: "name", Type: typeString, Required: true},
		{Name: "position", Type: typeInt, Optional: true, Computed: true, UseState: true},
		{Name: "enabled", Type: typeBool, Optional: true, Computed: true, UseState: true},
		{Name: "condition_recipient", Type: typeString, Optional: true},
		{Name: "condition_sender", Type: typeString, Optional: true},
		{Name: "condition_sender_domain", Type: typeString, Optional: true},
		{Name: "condition_subject_contains", Type: typeString, Optional: true},
		{Name: "condition_header_name", Type: typeString, Optional: true},
		{Name: "condition_header_value_contains", Type: typeString, Optional: true},
		{Name: "action", Type: typeString, Required: true},
		{Name: "endpoint_id", Type: typeString, Optional: true},
		{Name: "forward_to", Type: typeString, Optional: true},
		{Name: "created_at", Type: typeString, Computed: true},
		{Name: "updated_at", Type: typeString, Computed: true},
	},
)

func (r *inboundRouteResource) schema() blockSchema { return inboundRouteSchema }

func nonEmpty(m object, name string) (string, bool) {
	if !m.known(name) {
		return "", false
	}
	s := m.str(name)
	return s, s != ""
}

func routeConditions(m object) map[string]any {
	cond := map[string]any{}
	if v, ok := nonEmpty(m, "condition_recipient"); ok {
		cond["recipient"] = v
	}
	if v, ok := nonEmpty(m, "condition_sender"); ok {
		cond["sender"] = v
	}
	if v, ok := nonEmpty(m, "condition_sender_domain"); ok {
		cond["sender_domain"] = v
	}
	if v, ok := nonEmpty(m, "condition_subject_contains"); ok {
		cond["subject_contains"] = v
	}
	if name, ok := nonEmpty(m, "condition_header_name"); ok {
		header := map[string]any{"name": name}
		if v, ok := nonEmpty(m, "condition_header_value_contains"); ok {
			header["value_contains"] = v
		}
		cond["header"] = header
	}
	return cond
}

func routeActionConfig(m object) map[string]any {
	cfg := map[string]any{}
	switch m.str("action") {
	case "webhook":
		if v, ok := nonEmpty(m, "endpoint_id"); ok {
			cfg["endpoint_id"] = v
		}
	case "forward":
		if v, ok := nonEmpty(m, "forward_to"); ok {
			cfg["forward_to"] = v
		}
	}
	return cfg
}

func routeBody(m object, create bool) map[string]any {
	body := map[string]any{
		"name":       m.str("name"),
		"conditions": routeConditions(m),
		"action":     m.str("action"),
	}
	if create || m.known("position") {
		m.optInt(body, "position", "position")
	}
	if create || m.known("enabled") {
		m.optBool(body, "enabled", "enabled")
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

func fillInboundRoute(m map[string]any, out object) {
	out.setField("id", decodeString(m, "id"))
	out.setField("name", decodeString(m, "name"))
	out.setField("position", decodeInt(m, "position"))
	out.setField("enabled", decodeBool(m, "enabled"))
	cond := nestedMap(m, "conditions")
	out.setField("condition_recipient", decodeString(cond, "recipient"))
	out.setField("condition_sender", decodeString(cond, "sender"))
	out.setField("condition_sender_domain", decodeString(cond, "sender_domain"))
	out.setField("condition_subject_contains", decodeString(cond, "subject_contains"))
	header := nestedMap(cond, "header")
	out.setField("condition_header_name", decodeString(header, "name"))
	out.setField("condition_header_value_contains", decodeString(header, "value_contains"))
	out.setField("action", decodeString(m, "action"))
	cfg := nestedMap(m, "action_config")
	out.setField("endpoint_id", decodeString(cfg, "endpoint_id"))
	out.setField("forward_to", decodeString(cfg, "forward_to"))
	out.setField("created_at", decodeString(m, "created_at"))
	out.setField("updated_at", decodeString(m, "updated_at"))
}

func (r *inboundRouteResource) Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic) {
	raw, err := client.post(ctx, "/v1/inbound-routes", routeBody(plan, true))
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Create inbound route failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode inbound route", err)}
	}
	out := cloneObject(plan)
	fillInboundRoute(m, out)
	return out, nil
}

func (r *inboundRouteResource) Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic) {
	raw, err := client.get(ctx, "/v1/inbound-routes/"+escapePath(state.str("id")))
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Read inbound route", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode inbound route", err)}
	}
	out := cloneObject(state)
	fillInboundRoute(m, out)
	return &out, nil
}

func (r *inboundRouteResource) Update(ctx context.Context, client *Client, plan, _ object) (object, []tfplugin6.Diagnostic) {
	raw, err := client.patch(ctx, "/v1/inbound-routes/"+escapePath(plan.str("id")), routeBody(plan, false))
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Update inbound route failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode inbound route", err)}
	}
	out := cloneObject(plan)
	fillInboundRoute(m, out)
	return out, nil
}

func (r *inboundRouteResource) Delete(ctx context.Context, client *Client, state object) []tfplugin6.Diagnostic {
	if err := client.del(ctx, "/v1/inbound-routes/"+escapePath(state.str("id"))); err != nil && !isNotFound(err) {
		return []tfplugin6.Diagnostic{diagFromErr("Delete inbound route", err)}
	}
	return nil
}
