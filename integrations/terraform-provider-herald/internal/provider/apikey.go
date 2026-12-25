package provider

import (
	"context"
	"encoding/json"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
	"github.com/zclconf/go-cty/cty"
)

type apiKeyResource struct{}

func newAPIKeyResource() resource { return &apiKeyResource{} }

func (r *apiKeyResource) typeName() string { return "herald_api_key" }

var apiKeySchema = newBlockSchema(
	"A herald API key. The secret key is returned once at creation and stored in state; changing name, scopes, mode, expiry or CIDRs replaces the key.",
	[]schemaAttr{
		{Name: "id", Type: typeString, Computed: true, UseState: true},
		{Name: "name", Type: typeString, Required: true, Replace: true},
		{Name: "scopes", Type: typeStringList, Required: true, Replace: true},
		{Name: "mode", Type: typeString, Optional: true, Computed: true, Replace: true, UseState: true},
		{Name: "expires_at", Type: typeString, Optional: true, Replace: true},
		{Name: "allowed_cidrs", Type: typeStringList, Optional: true, Computed: true, Replace: true, UseState: true},
		{Name: "key", Type: typeString, Computed: true, Sensitive: true},
		{Name: "prefix", Type: typeString, Computed: true},
		{Name: "created_at", Type: typeString, Computed: true},
		{Name: "last_used_at", Type: typeString, Computed: true},
		{Name: "revoked_at", Type: typeString, Computed: true},
	},
)

func (r *apiKeyResource) schema() blockSchema { return apiKeySchema }

func fillAPIKey(m map[string]any, out object) {
	out.setField("id", decodeString(m, "id"))
	out.setField("name", decodeString(m, "name"))
	out.setField("scopes", decodeStringList(m, "scopes"))
	out.setField("mode", decodeString(m, "mode"))
	out.setField("allowed_cidrs", decodeStringList(m, "allowed_cidrs"))
	if out.isNull("key") {
		if k, ok := m["key"].(string); ok {
			out.setField("key", cty.StringVal(k))
		}
	}
	out.setField("prefix", decodeString(m, "prefix"))
	out.setField("created_at", decodeString(m, "created_at"))
	out.setField("last_used_at", decodeString(m, "last_used_at"))
	out.setField("expires_at", decodeString(m, "expires_at"))
	out.setField("revoked_at", decodeString(m, "revoked_at"))
}

func (r *apiKeyResource) Create(ctx context.Context, client *Client, plan object) (object, []tfplugin6.Diagnostic) {
	body := map[string]any{"name": plan.str("name")}
	if err := plan.optList(body, "scopes", "scopes"); err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Encode scopes", err)}
	}
	plan.optString(body, "mode", "mode")
	plan.optString(body, "expires_at", "expires_at")
	if err := plan.optList(body, "allowed_cidrs", "allowed_cidrs"); err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Encode allowed_cidrs", err)}
	}
	raw, err := client.post(ctx, "/v1/api-keys", body)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Create API key failed", err)}
	}
	m, err := decodeMap(raw)
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode API key", err)}
	}
	out := cloneObject(plan)
	fillAPIKey(m, out)
	return out, nil
}

func (r *apiKeyResource) Read(ctx context.Context, client *Client, state object) (*object, []tfplugin6.Diagnostic) {
	raw, err := client.get(ctx, "/v1/api-keys")
	if err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("List API keys", err)}
	}
	var list struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, []tfplugin6.Diagnostic{diagFromErr("Decode API keys", err)}
	}
	for _, m := range list.Data {
		if id, _ := m["id"].(string); id == state.str("id") {
			if revoked, _ := m["revoked_at"].(string); revoked != "" {
				return nil, nil
			}
			out := cloneObject(state)
			fillAPIKey(m, out)
			return &out, nil
		}
	}
	return nil, nil
}

func (r *apiKeyResource) Update(_ context.Context, _ *Client, plan, _ object) (object, []tfplugin6.Diagnostic) {
	// All mutable attributes require replacement.
	return cloneObject(plan), nil
}

func (r *apiKeyResource) Delete(ctx context.Context, client *Client, state object) []tfplugin6.Diagnostic {
	if err := client.del(ctx, "/v1/api-keys/"+escapePath(state.str("id"))); err != nil && !isNotFound(err) {
		return []tfplugin6.Diagnostic{diagFromErr("Revoke API key", err)}
	}
	return nil
}
