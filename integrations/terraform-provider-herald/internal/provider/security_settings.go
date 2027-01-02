package provider

import (
	"context"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
	"github.com/zclconf/go-cty/cty"
)

type securitySettingsResource struct{}

func newSecuritySettingsResource() resource { return &securitySettingsResource{} }

func (r *securitySettingsResource) typeName() string { return "herald_security_settings" }

var securitySettingsSchema = newBlockSchema(
	"Project enterprise security policy (GET/PATCH /v1/settings/security). Destroying removes it from Terraform state without weakening project security.",
	[]schemaAttr{
		{Name: "id", Type: typeString, Computed: true, UseState: true},
		{Name: "require_totp", Type: typeBool, Optional: true, Computed: true, UseState: true},
		{Name: "encrypt_bodies_at_rest", Type: typeBool, Optional: true, Computed: true, UseState: true},
		{Name: "instance_encrypt_bodies_at_rest", Type: typeBool, Computed: true},
		{Name: "siem_enabled", Type: typeBool, Optional: true, Computed: true, UseState: true},
		{Name: "siem_webhook_url", Type: typeString, Optional: true, Sensitive: true},
		{Name: "siem_webhook_set", Type: typeBool, Computed: true},
	},
)

func (r *securitySettingsResource) schema() blockSchema { return securitySettingsSchema }

func fillSecuritySettings(m map[string]any, out object) {
	out.setField("id", cty.StringVal("security"))
	out.setField("require_totp", decodeBool(m, "require_totp"))
	out.setField("encrypt_bodies_at_rest", decodeBool(m, "encrypt_bodies_at_rest"))
	out.setField("instance_encrypt_bodies_at_rest", decodeBool(m, "instance_encrypt_bodies_at_rest"))
	out.setField("siem_enabled", decodeBool(m, "siem_enabled"))
	out.setField("siem_webhook_set", decodeBool(m, "siem_webhook_set"))
}

func securitySettingsBody(plan object) map[string]any {
	body := map[string]any{}
	if plan.known("require_totp") {
		body["require_totp"] = plan.boolVal("require_totp")
	}
	if plan.known("encrypt_bodies_at_rest") {
		body["encrypt_bodies_at_rest"] = plan.boolVal("encrypt_bodies_at_rest")
	}
	if plan.known("siem_enabled") {
		body["siem_enabled"] = plan.boolVal("siem_enabled")
	}
	if plan.known("siem_webhook_url") {
		body["siem_webhook_url"] = plan.str("siem_webhook_url")
	}
	return body
}

func (r *securitySettingsResource) Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic) {
	return r.Update(ctx, client, plan, plan)
}

func (r *securitySettingsResource) Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic) {
	raw, err := client.get(ctx, "/v1/settings/security")
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Read security settings", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode security settings", err)}
	}
	out := cloneObject(state)
	fillSecuritySettings(m, out)
	return &out, nil
}

func (r *securitySettingsResource) Update(ctx context.Context, client *Client, plan, _ object) (object, []tfplugin6.Diagnostic) {
	body := securitySettingsBody(plan)
	var raw []byte
	var err error
	if len(body) > 0 {
		raw, err = client.patch(ctx, "/v1/settings/security", body)
	} else {
		raw, err = client.get(ctx, "/v1/settings/security")
	}
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Update security settings failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode security settings", err)}
	}
	out := cloneObject(plan)
	fillSecuritySettings(m, out)
	return out, nil
}

func (r *securitySettingsResource) Delete(context.Context, *Client, object) []tfplugin6.Diagnostic {
	// Detach from state without weakening live project security policy.
	return nil
}
