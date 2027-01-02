package provider

import (
	"context"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
	"github.com/zclconf/go-cty/cty"
)

type webhookEndpointResource struct{}

func newWebhookEndpointResource() resource { return &webhookEndpointResource{} }

func (r *webhookEndpointResource) typeName() string { return "herald_webhook_endpoint" }

var webhookEndpointSchema = newBlockSchema(
	"A signed webhook endpoint. The signing secret is returned at creation and kept in state for reads.",
	[]schemaAttr{
		{Name: "id", Type: typeString, Computed: true, UseState: true},
		{Name: "url", Type: typeString, Required: true},
		{Name: "events", Type: typeStringList, Required: true},
		{Name: "description", Type: typeString, Optional: true, Computed: true, UseState: true},
		{Name: "inbound_include", Type: typeStringList, Optional: true, Computed: true, UseState: true},
		{Name: "payload_format", Type: typeString, Optional: true, Computed: true, UseState: true},
		{Name: "custom_headers", Type: cty.Map(cty.String), Optional: true, Sensitive: true},
		{Name: "custom_header_names", Type: typeStringList, Computed: true},
		{Name: "secret", Type: typeString, Computed: true, Sensitive: true},
		{Name: "status", Type: typeString, Computed: true},
		{Name: "waiting", Type: typeInt, Computed: true, UseState: true},
		{Name: "failing_since", Type: typeString, Computed: true},
		{Name: "old_secret_expires_at", Type: typeString, Computed: true},
		{Name: "disable_at", Type: typeString, Computed: true},
		{Name: "created_at", Type: typeString, Computed: true},
	},
)

func (r *webhookEndpointResource) schema() blockSchema { return webhookEndpointSchema }

func fillWebhookEndpoint(m map[string]any, out object) {
	out.setField("id", decodeString(m, "id"))
	out.setField("url", decodeString(m, "url"))
	out.setField("events", decodeStringList(m, "events"))
	out.setField("description", decodeString(m, "description"))
	out.setField("inbound_include", decodeStringList(m, "inbound_include"))
	out.setField("payload_format", decodeString(m, "payload_format"))
	out.setField("custom_header_names", decodeStringList(m, "custom_header_names"))
	if out.isNull("secret") {
		if s, ok := m["secret"].(string); ok {
			out.setField("secret", cty.StringVal(s))
		}
	}
	out.setField("status", decodeString(m, "status"))
	out.setField("waiting", decodeInt(m, "waiting"))
	out.setField("failing_since", decodeString(m, "failing_since"))
	out.setField("old_secret_expires_at", decodeString(m, "old_secret_expires_at"))
	out.setField("disable_at", decodeString(m, "disable_at"))
	out.setField("created_at", decodeString(m, "created_at"))
}

func (r *webhookEndpointResource) Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic) {
	body := map[string]any{"url": plan.str("url")}
	if err := plan.optList(body, "events", "events"); err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Encode events", err)}
	}
	plan.optString(body, "description", "description")
	if err := plan.optList(body, "inbound_include", "inbound_include"); err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Encode inbound_include", err)}
	}
	plan.optString(body, "payload_format", "payload_format")
	if plan.known("custom_headers") {
		hm := map[string]string{}
		for it := plan["custom_headers"].ElementIterator(); it.Next(); {
			k, v := it.Element()
			if k.IsKnown() && !k.IsNull() && v.IsKnown() && !v.IsNull() {
				hm[k.AsString()] = v.AsString()
			}
		}
		body["custom_headers"] = hm
	}
	raw, err := client.post(ctx, "/v1/webhook-endpoints", body)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Create webhook endpoint failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode webhook endpoint", err)}
	}
	out := cloneObject(plan)
	fillWebhookEndpoint(m, out)
	return out, nil
}

func (r *webhookEndpointResource) Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic) {
	raw, err := client.get(ctx, "/v1/webhook-endpoints/"+escapePath(state.str("id")))
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Read webhook endpoint", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode webhook endpoint", err)}
	}
	out := cloneObject(state)
	fillWebhookEndpoint(m, out)
	return &out, nil
}

func (r *webhookEndpointResource) Update(ctx context.Context, client *Client, plan, _ object) (object, []tfplugin6.Diagnostic) {
	body := map[string]any{"url": plan.str("url")}
	if err := plan.optList(body, "events", "events"); err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Encode events", err)}
	}
	plan.optString(body, "description", "description")
	if err := plan.optList(body, "inbound_include", "inbound_include"); err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Encode inbound_include", err)}
	}
	plan.optString(body, "payload_format", "payload_format")
	if plan.known("custom_headers") {
		hm := map[string]string{}
		for it := plan["custom_headers"].ElementIterator(); it.Next(); {
			k, v := it.Element()
			if k.IsKnown() && !k.IsNull() && v.IsKnown() && !v.IsNull() {
				hm[k.AsString()] = v.AsString()
			}
		}
		body["custom_headers"] = hm
	}
	raw, err := client.patch(ctx, "/v1/webhook-endpoints/"+escapePath(plan.str("id")), body)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Update webhook endpoint failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode webhook endpoint", err)}
	}
	out := cloneObject(plan)
	fillWebhookEndpoint(m, out)
	return out, nil
}

func (r *webhookEndpointResource) Delete(ctx context.Context, client *Client, state object) []tfplugin6.Diagnostic {
	if err := client.del(ctx, "/v1/webhook-endpoints/"+escapePath(state.str("id"))); err != nil && !isNotFound(err) {
		return []tfplugin6.Diagnostic{diagFromErr("Delete webhook endpoint", err)}
	}
	return nil
}
