package provider

import (
	"context"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
)

type providerResource struct{}

func newProviderResource() resource { return &providerResource{} }

func (r *providerResource) typeName() string { return "herald_provider" }

var providerResourceSchema = newBlockSchema(
	"An outbound email provider with encrypted credentials. Secret attributes are write-only: herald never returns them and reads keep the last configured value in state.",
	[]schemaAttr{
		{Name: "id", Type: typeString, Computed: true, UseState: true},
		{Name: "name", Type: typeString, Required: true},
		{Name: "type", Type: typeString, Required: true, Replace: true},
		{Name: "region", Type: typeString, Optional: true, Computed: true, UseState: true},
		{Name: "host", Type: typeString, Optional: true, Computed: true, UseState: true},
		{Name: "port", Type: typeInt, Optional: true, Computed: true, UseState: true},
		{Name: "security", Type: typeString, Optional: true, Computed: true, UseState: true},
		{Name: "access_key_id", Type: typeString, Optional: true, Sensitive: true, Description: "SES access key id."},
		{Name: "secret_access_key", Type: typeString, Optional: true, Sensitive: true, Description: "SES secret access key."},
		{Name: "server_token", Type: typeString, Optional: true, Sensitive: true, Description: "Postmark server token."},
		{Name: "webhook_username", Type: typeString, Optional: true, Sensitive: true, Description: "Provider event webhook Basic Auth username."},
		{Name: "webhook_password", Type: typeString, Optional: true, Sensitive: true, Description: "Provider event webhook Basic Auth password."},
		{Name: "api_key", Type: typeString, Optional: true, Sensitive: true, Description: "Mailgun, Brevo or Scaleway API key."},
		{Name: "api_token", Type: typeString, Optional: true, Sensitive: true, Description: "Cloudflare API token."},
		{Name: "account_id", Type: typeString, Optional: true, Sensitive: true, Description: "Cloudflare account id."},
		{Name: "public_key", Type: typeString, Optional: true, Sensitive: true, Description: "SendGrid event webhook verification key."},
		{Name: "signing_key", Type: typeString, Optional: true, Sensitive: true, Description: "Mailgun webhook signing key."},
		{Name: "project_id", Type: typeString, Optional: true, Sensitive: true, Description: "Scaleway project id."},
		{Name: "domain", Type: typeString, Optional: true, Sensitive: true, Description: "Mailgun sending domain."},
		{Name: "username", Type: typeString, Optional: true, Sensitive: true, Description: "SMTP username."},
		{Name: "password", Type: typeString, Optional: true, Sensitive: true, Description: "SMTP password."},
		{Name: "message_stream", Type: typeString, Optional: true, Description: "Postmark message stream."},
		{Name: "credentials_set", Type: typeBool, Computed: true},
		{Name: "created_at", Type: typeString, Computed: true},
		{Name: "updated_at", Type: typeString, Computed: true},
	},
)

func (r *providerResource) schema() blockSchema { return providerResourceSchema }

func providerBody(m object, create bool) map[string]any {
	body := map[string]any{"name": m.str("name")}
	if create {
		body["type"] = m.str("type")
	}
	m.optString(body, "region", "region")
	m.optString(body, "host", "host")
	m.optInt(body, "port", "port")
	m.optString(body, "security", "security")
	m.optString(body, "access_key_id", "access_key_id")
	m.optString(body, "secret_access_key", "secret_access_key")
	m.optString(body, "server_token", "server_token")
	m.optString(body, "webhook_username", "webhook_username")
	m.optString(body, "webhook_password", "webhook_password")
	m.optString(body, "api_key", "api_key")
	m.optString(body, "api_token", "api_token")
	m.optString(body, "account_id", "account_id")
	m.optString(body, "public_key", "public_key")
	m.optString(body, "signing_key", "signing_key")
	m.optString(body, "project_id", "project_id")
	m.optString(body, "domain", "domain")
	m.optString(body, "username", "username")
	m.optString(body, "password", "password")
	m.optString(body, "message_stream", "message_stream")
	return body
}

func fillProviderResponse(m map[string]any, out object) {
	out.setField("id", decodeString(m, "id"))
	out.setField("name", decodeString(m, "name"))
	out.setField("type", decodeString(m, "type"))
	out.setField("region", decodeString(m, "region"))
	out.setField("host", decodeString(m, "host"))
	out.setField("port", decodeInt(m, "port"))
	out.setField("security", decodeString(m, "security"))
	out.setField("credentials_set", decodeBool(m, "credentials_set"))
	out.setField("created_at", decodeString(m, "created_at"))
	out.setField("updated_at", decodeString(m, "updated_at"))
}

func (r *providerResource) Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic) {
	raw, err := client.post(ctx, "/v1/providers", providerBody(plan, true))
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Create provider failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode provider", err)}
	}
	out := cloneObject(plan)
	fillProviderResponse(m, out)
	return out, nil
}

func (r *providerResource) Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic) {
	raw, err := client.get(ctx, "/v1/providers/"+escapePath(state.str("id")))
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Read provider", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode provider", err)}
	}
	out := cloneObject(state)
	fillProviderResponse(m, out)
	return &out, nil
}

func (r *providerResource) Update(ctx context.Context, client *Client, plan, _ object) (object, []tfplugin6.Diagnostic) {
	raw, err := client.patch(ctx, "/v1/providers/"+escapePath(plan.str("id")), providerBody(plan, false))
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Update provider failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode provider", err)}
	}
	out := cloneObject(plan)
	fillProviderResponse(m, out)
	return out, nil
}

func (r *providerResource) Delete(ctx context.Context, client *Client, state object) []tfplugin6.Diagnostic {
	if err := client.del(ctx, "/v1/providers/"+escapePath(state.str("id"))); err != nil && !isNotFound(err) {
		return []tfplugin6.Diagnostic{diagFromErr("Delete provider", err)}
	}
	return nil
}
