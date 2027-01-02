package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/integrations/terraform-provider-herald/internal/tfplugin6"
	"github.com/zclconf/go-cty/cty"
)

func configureProviderForTest(t *testing.T, m *mockHerald) *Provider {
	t.Helper()
	p := New()
	cfg := providerSchema.newObject()
	cfg.setStr("endpoint", m.server.URL)
	cfg.setStr("api_key", "testkey")
	cfg.setStr("project", "default")
	dv, err := providerSchema.encodeObject(cfg)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := p.ConfigureProvider(context.Background(), &tfplugin6.ConfigureProviderRequest{Config: dv})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Diagnostics) > 0 {
		t.Fatalf("configure: %v", resp.Diagnostics)
	}
	return p
}

func encodeObjectForTest(t *testing.T, s blockSchema, o object) tfplugin6.DynamicValue {
	t.Helper()
	dv, err := s.encodeObject(o)
	if err != nil {
		t.Fatal(err)
	}
	return dv
}

func decodeObjectForTest(t *testing.T, s blockSchema, dv *tfplugin6.DynamicValue) (object, bool) {
	t.Helper()
	if dv == nil {
		return nil, false
	}
	o, has, err := s.decodeObjectDynamicValue(*dv)
	if err != nil {
		t.Fatal(err)
	}
	return o, has
}

func createViaProvider(t *testing.T, p *Provider, typeName string, cfg object) object {
	t.Helper()
	r := p.resource(typeName)
	s := r.schema()
	proposed := s.newObject()
	for _, a := range s.attributes {
		if v, ok := cfg[a.Name]; ok {
			proposed[a.Name] = v
		} else if a.Computed {
			proposed[a.Name] = cty.UnknownVal(a.Type)
		}
	}
	planResp, err := p.PlanResourceChange(context.Background(), &tfplugin6.PlanResourceChangeRequest{
		TypeName:         typeName,
		ProposedNewState: encodeObjectForTest(t, s, proposed),
		Config:           encodeObjectForTest(t, s, cfg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(planResp.Diagnostics) {
		t.Fatalf("plan create %s: %v", typeName, planResp.Diagnostics)
	}
	planned := planResp.PlannedState
	if planned == nil {
		t.Fatalf("plan create %s returned nil planned state", typeName)
	}
	applyResp, err := p.ApplyResourceChange(context.Background(), &tfplugin6.ApplyResourceChangeRequest{
		TypeName:     typeName,
		PlannedState: *planned,
		Config:       encodeObjectForTest(t, s, cfg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(applyResp.Diagnostics) {
		t.Fatalf("apply create %s: %v", typeName, applyResp.Diagnostics)
	}
	out, has := decodeObjectForTest(t, s, applyResp.NewState)
	if !has {
		t.Fatalf("apply create %s returned null state", typeName)
	}
	// A planned unknown must never survive into applied state.
	for _, a := range s.attributes {
		if !out[a.Name].IsKnown() {
			t.Fatalf("apply create %s left %s unknown", typeName, a.Name)
		}
	}
	return out
}

func planUpdateViaProvider(t *testing.T, p *Provider, typeName string, prior, cfg object) (object, []tfplugin6.AttributePath) {
	t.Helper()
	r := p.resource(typeName)
	s := r.schema()
	proposed := cloneObject(prior)
	for k, v := range cfg {
		proposed[k] = v
	}
	planResp, err := p.PlanResourceChange(context.Background(), &tfplugin6.PlanResourceChangeRequest{
		TypeName:         typeName,
		PriorState:       encodeObjectForTest(t, s, prior),
		ProposedNewState: encodeObjectForTest(t, s, proposed),
		Config:           encodeObjectForTest(t, s, cfg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(planResp.Diagnostics) {
		t.Fatalf("plan update %s: %v", typeName, planResp.Diagnostics)
	}
	planned, has := decodeObjectForTest(t, s, planResp.PlannedState)
	if !has {
		t.Fatalf("plan update %s returned null", typeName)
	}
	return planned, planResp.RequiresReplace
}

func applyUpdateViaProvider(t *testing.T, p *Provider, typeName string, prior, cfg object) object {
	t.Helper()
	r := p.resource(typeName)
	s := r.schema()
	planned, _ := planUpdateViaProvider(t, p, typeName, prior, cfg)
	applyResp, err := p.ApplyResourceChange(context.Background(), &tfplugin6.ApplyResourceChangeRequest{
		TypeName:     typeName,
		PriorState:   encodeObjectForTest(t, s, prior),
		PlannedState: encodeObjectForTest(t, s, planned),
		Config:       encodeObjectForTest(t, s, cfg),
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(applyResp.Diagnostics) {
		t.Fatalf("apply update %s: %v", typeName, applyResp.Diagnostics)
	}
	out, has := decodeObjectForTest(t, s, applyResp.NewState)
	if !has {
		t.Fatalf("apply update %s returned null", typeName)
	}
	return out
}

func readViaProvider(t *testing.T, p *Provider, typeName string, state object) (object, bool) {
	t.Helper()
	r := p.resource(typeName)
	s := r.schema()
	resp, err := p.ReadResource(context.Background(), &tfplugin6.ReadResourceRequest{
		TypeName:     typeName,
		CurrentState: encodeObjectForTest(t, s, state),
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(resp.Diagnostics) {
		t.Fatalf("read %s: %v", typeName, resp.Diagnostics)
	}
	return decodeObjectForTest(t, s, resp.NewState)
}

func deleteViaProvider(t *testing.T, p *Provider, typeName string, state object) {
	t.Helper()
	r := p.resource(typeName)
	s := r.schema()
	resp, err := p.ApplyResourceChange(context.Background(), &tfplugin6.ApplyResourceChangeRequest{
		TypeName:     typeName,
		PriorState:   encodeObjectForTest(t, s, state),
		PlannedState: s.encodeNull(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(resp.Diagnostics) {
		t.Fatalf("delete %s: %v", typeName, resp.Diagnostics)
	}
}

func stringListVal(values ...string) cty.Value {
	elems := make([]cty.Value, len(values))
	for i, v := range values {
		elems[i] = cty.StringVal(v)
	}
	return cty.ListVal(elems)
}

func TestProviderSchemaAndResources(t *testing.T) {
	p := New()
	meta, err := p.GetMetadata(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, name := range meta.Resources {
		names[name] = true
	}
	for _, want := range []string{
		"herald_domain", "herald_provider", "herald_api_key", "herald_webhook_endpoint",
		"herald_inbound_route", "herald_template", "herald_suppression", "herald_security_settings",
	} {
		if !names[want] {
			t.Errorf("missing resource %s", want)
		}
	}
	sr, err := p.GetProviderSchema(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sr.Diagnostics) > 0 {
		t.Fatal(sr.Diagnostics)
	}
	for name, schema := range sr.ResourceSchemas {
		foundID := false
		for _, a := range schema.Block.Attributes {
			if a.Name == "id" {
				foundID = true
			}
		}
		if !foundID {
			t.Errorf("%s lacks id attribute", name)
		}
	}
	providerAPIKeySensitive := false
	for _, a := range sr.Provider.Block.Attributes {
		if a.Name == "api_key" && a.Sensitive {
			providerAPIKeySensitive = true
		}
	}
	if !providerAPIKeySensitive {
		t.Fatal("provider api_key must be sensitive")
	}

	// Missing API key errors.
	t.Setenv("HERALD_API_KEY", "")
	t.Setenv("HERALD_URL", "")
	empty := providerSchema.newObject()
	dv, err := providerSchema.encodeObject(empty)
	if err != nil {
		t.Fatal(err)
	}
	cr, err := p.ConfigureProvider(context.Background(), &tfplugin6.ConfigureProviderRequest{Config: dv})
	if err != nil {
		t.Fatal(err)
	}
	if !hasError(cr.Diagnostics) {
		t.Fatal("configure without api key should error")
	}

	// Env fallback supplies URL and key.
	t.Setenv("HERALD_URL", "http://herald.test")
	t.Setenv("HERALD_API_KEY", "hk_env")
	cr, err = p.ConfigureProvider(context.Background(), &tfplugin6.ConfigureProviderRequest{Config: dv})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(cr.Diagnostics) {
		t.Fatalf("configure env: %v", cr.Diagnostics)
	}
	client := p.configuredClient()
	if client.BaseURL != "http://herald.test" || client.APIKey != "hk_env" || client.Project != "" {
		t.Fatalf("unexpected client: %#v", client)
	}

	// Explicit config overrides environment.
	cfg := providerSchema.newObject()
	cfg.setStr("endpoint", "http://explicit.test")
	cfg.setStr("api_key", "hk_explicit")
	cfg.setStr("project", "acme")
	dv, err = providerSchema.encodeObject(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cr, err = p.ConfigureProvider(context.Background(), &tfplugin6.ConfigureProviderRequest{Config: dv})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(cr.Diagnostics) {
		t.Fatalf("configure explicit: %v", cr.Diagnostics)
	}
	client = p.configuredClient()
	if client.BaseURL != "http://explicit.test" || client.APIKey != "hk_explicit" || client.Project != "acme" {
		t.Fatalf("unexpected explicit client: %#v", client)
	}

	if _, err := p.ValidateResourceConfig(context.Background(), &tfplugin6.ValidateResourceConfigRequest{TypeName: "nope"}); err != nil {
		t.Fatal(err)
	}
	vr, _ := p.ValidateResourceConfig(context.Background(), &tfplugin6.ValidateResourceConfigRequest{TypeName: "nope"})
	if !hasError(vr.Diagnostics) {
		t.Fatal("unknown resource should fail validation")
	}
}

func TestImportAndUpgradeState(t *testing.T) {
	p := New()
	for _, typeName := range []string{
		"herald_domain", "herald_provider", "herald_api_key", "herald_webhook_endpoint",
		"herald_inbound_route", "herald_template", "herald_suppression", "herald_security_settings",
	} {
		resp, err := p.ImportResourceState(context.Background(), &tfplugin6.ImportResourceStateRequest{TypeName: typeName, ID: "id_123"})
		if err != nil {
			t.Fatal(err)
		}
		if hasError(resp.Diagnostics) || len(resp.ImportedResources) != 1 {
			t.Fatalf("import %s: %+v", typeName, resp)
		}
		s := p.resource(typeName).schema()
		state, has := decodeObjectForTest(t, s, &resp.ImportedResources[0].State)
		if !has || state.str("id") != "id_123" {
			t.Fatalf("import %s state: %v", typeName, state)
		}
	}
	// UpgradeResourceState with a JSON state re-encodes to msgpack.
	s := p.resource("herald_suppression").schema()
	raw := []byte(`{"id":"sup_1","type":"manual","address":"a@example.com","domain":null,"reason":"manual","notes":null,"created_at":"2026-01-01T00:00:00Z"}`)
	resp, err := p.UpgradeResourceState(context.Background(), &tfplugin6.UpgradeResourceStateRequest{
		TypeName: "herald_suppression", RawState: tfplugin6.RawState{JSON: raw},
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(resp.Diagnostics) || resp.UpgradedState == nil {
		t.Fatalf("upgrade: %+v", resp)
	}
	state, has := decodeObjectForTest(t, s, resp.UpgradedState)
	if !has || state.str("id") != "sup_1" {
		t.Fatalf("upgraded state: %+v", state)
	}
}

func TestDomainResourceLifecycle(t *testing.T) {
	m := newMockHerald(t)
	p := configureProviderForTest(t, m)
	cfg := domainSchema.newObject()
	cfg.setStr("name", "example.com")

	out := createViaProvider(t, p, "herald_domain", cfg)
	if out.str("id") != "dom_001" || out.str("status") != "pending" || !out.boolVal("sending") || !out.boolVal("receiving") {
		t.Fatalf("create state: %v", out)
	}
	body := m.bodies["POST /v1/domains"]
	if body["name"] != "example.com" || body["provider"] != nil {
		t.Fatalf("create body: %#v", body)
	}

	planned, replaces := planUpdateViaProvider(t, p, "herald_domain", out, map[string]cty.Value{
		"sending": cty.BoolVal(false),
	})
	if len(replaces) != 0 {
		t.Fatalf("sending change scheduled replace: %v", replaces)
	}
	updated := applyUpdateViaProvider(t, p, "herald_domain", out, map[string]cty.Value{
		"sending": planned["sending"],
	})
	if updated.boolVal("sending") || updated.str("name") != "example.com" {
		t.Fatalf("update state: %v", updated)
	}
	if got := m.bodies["PATCH /v1/domains/dom_001"]["sending"]; got != false {
		t.Fatalf("patch sending = %#v", got)
	}
	// Changing name forces replace.
	_, replaces = planUpdateViaProvider(t, p, "herald_domain", updated, map[string]cty.Value{
		"name": cty.StringVal("renamed.example.com"),
	})
	if len(replaces) != 1 || len(replaces[0].Steps) != 1 || replaces[0].Steps[0] != "name" {
		t.Fatalf("name replace paths: %v", replaces)
	}

	read, ok := readViaProvider(t, p, "herald_domain", updated)
	if !ok || !read["id"].RawEquals(updated["id"]) || read.str("status") != "pending" {
		t.Fatalf("read state: %v", read)
	}
	deleteViaProvider(t, p, "herald_domain", read)
	if _, exists := m.items["domains"]["dom_001"]; exists {
		t.Fatal("domain still stored after delete")
	}
	if _, ok := readViaProvider(t, p, "herald_domain", read); ok {
		t.Fatal("read after delete should return null state")
	}
}

func TestProviderResourceCredentialsAreWriteOnly(t *testing.T) {
	m := newMockHerald(t)
	p := configureProviderForTest(t, m)
	cfg := providerResourceSchema.newObject()
	cfg.setStr("name", "ses-prod")
	cfg.setStr("type", "ses")
	cfg.setStr("region", "eu-west-1")
	cfg.setStr("access_key_id", "AKIAEXAMPLE")
	cfg.setStr("secret_access_key", "super-secret")

	out := createViaProvider(t, p, "herald_provider", cfg)
	if out.str("id") != "pv_001" || out.str("region") != "eu-west-1" || !out.boolVal("credentials_set") {
		t.Fatalf("create state: %v", out)
	}
	if out.str("access_key_id") != "AKIAEXAMPLE" || out.str("secret_access_key") != "super-secret" {
		t.Fatalf("secrets not preserved in state: %v", out)
	}
	body := m.bodies["POST /v1/providers"]
	if body["access_key_id"] != "AKIAEXAMPLE" || body["secret_access_key"] != "super-secret" || body["type"] != "ses" {
		t.Fatalf("create body: %#v", body)
	}
	read, ok := readViaProvider(t, p, "herald_provider", out)
	if !ok || read.str("secret_access_key") != "super-secret" || read.str("access_key_id") != "AKIAEXAMPLE" {
		t.Fatalf("read lost secrets: %v", read)
	}
	updated := applyUpdateViaProvider(t, p, "herald_provider", read, map[string]cty.Value{
		"name": cty.StringVal("ses-renamed"),
	})
	if updated.str("name") != "ses-renamed" || updated.str("secret_access_key") != "super-secret" {
		t.Fatalf("update state: %v", updated)
	}
	patch := m.bodies["PATCH /v1/providers/pv_001"]
	if patch["name"] != "ses-renamed" || patch["type"] != nil {
		t.Fatalf("patch body: %#v", patch)
	}
	// Changing type forces replace.
	planned, replaces := planUpdateViaProvider(t, p, "herald_provider", updated, map[string]cty.Value{
		"type": cty.StringVal("smtp"),
	})
	if len(replaces) != 1 || replaces[0].Steps[0] != "type" {
		t.Fatalf("type replace: %v", replaces)
	}
	_ = planned
	deleteViaProvider(t, p, "herald_provider", updated)
	if _, ok := readViaProvider(t, p, "herald_provider", updated); ok {
		t.Fatal("read after delete should return null state")
	}
}

func TestAPIKeyResourceLifecycle(t *testing.T) {
	m := newMockHerald(t)
	p := configureProviderForTest(t, m)
	cfg := apiKeySchema.newObject()
	cfg.setStr("name", "ci")
	cfg.setField("scopes", stringListVal("send", "read"))

	out := createViaProvider(t, p, "herald_api_key", cfg)
	if out.str("id") != "ak_001" || out.str("key") != "hk_test_secret_123" || out.str("mode") != "live" || out.str("prefix") != "hk_test" {
		t.Fatalf("create state: %v", out)
	}
	scopes := out.listVal("scopes")
	if strings.Join(scopes, ",") != "send,read" {
		t.Fatalf("scopes = %v", scopes)
	}
	body := m.bodies["POST /v1/api-keys"]
	if body["name"] != "ci" || body["mode"] != nil {
		t.Fatalf("create body: %#v", body)
	}
	read, ok := readViaProvider(t, p, "herald_api_key", out)
	if !ok || read.str("key") != "hk_test_secret_123" || read.str("name") != "ci" {
		t.Fatalf("read state: %v", read)
	}
	_, replaces := planUpdateViaProvider(t, p, "herald_api_key", read, map[string]cty.Value{
		"name": cty.StringVal("ci2"),
	})
	if len(replaces) != 1 || replaces[0].Steps[0] != "name" {
		t.Fatalf("api key replace: %v", replaces)
	}
	deleteViaProvider(t, p, "herald_api_key", read)
	if _, exists := m.items["api-keys"]["ak_001"]; exists {
		t.Fatal("api key still stored after delete")
	}
	if _, ok := readViaProvider(t, p, "herald_api_key", read); ok {
		t.Fatal("read after delete should return null")
	}
}

func TestWebhookEndpointLifecycle(t *testing.T) {
	m := newMockHerald(t)
	p := configureProviderForTest(t, m)
	cfg := webhookEndpointSchema.newObject()
	cfg.setStr("url", "https://hooks.example.com/herald")
	cfg.setField("events", stringListVal("email.delivered", "email.bounced"))

	out := createViaProvider(t, p, "herald_webhook_endpoint", cfg)
	if out.str("id") != "we_001" || out.str("secret") != "whsec_test_secret" || out.str("status") != "enabled" {
		t.Fatalf("create state: %v", out)
	}
	body := m.bodies["POST /v1/webhook-endpoints"]
	if body["url"] != "https://hooks.example.com/herald" || body["inbound_include"] != nil {
		t.Fatalf("create body: %#v", body)
	}
	planned, replaces := planUpdateViaProvider(t, p, "herald_webhook_endpoint", out, map[string]cty.Value{
		"description":     cty.StringVal("production"),
		"events":          stringListVal("email.*"),
		"inbound_include": stringListVal("parsed"),
		"payload_format":  cty.StringVal("slack"),
		"custom_headers":  cty.MapVal(map[string]cty.Value{"X-Env": cty.StringVal("prod")}),
	})
	if len(replaces) != 0 {
		t.Fatalf("webhook replace: %v", replaces)
	}
	updated := applyUpdateViaProvider(t, p, "herald_webhook_endpoint", out, map[string]cty.Value{
		"description":     planned["description"],
		"events":          planned["events"],
		"inbound_include": planned["inbound_include"],
		"payload_format":  planned["payload_format"],
		"custom_headers":  planned["custom_headers"],
	})
	if updated.str("description") != "production" || updated.str("secret") != "whsec_test_secret" || updated.str("payload_format") != "slack" {
		t.Fatalf("update state: %v", updated)
	}
	if names := updated.listVal("custom_header_names"); strings.Join(names, ",") != "X-Env" {
		t.Fatalf("custom_header_names = %v", names)
	}
	patch := m.bodies["PATCH /v1/webhook-endpoints/we_001"]
	if patch["description"] != "production" || patch["url"] != "https://hooks.example.com/herald" {
		t.Fatalf("patch body: %#v", patch)
	}
	if inc := updated.listVal("inbound_include"); strings.Join(inc, ",") != "parsed" {
		t.Fatalf("inbound_include = %v", inc)
	}
	read, ok := readViaProvider(t, p, "herald_webhook_endpoint", updated)
	if !ok || read.str("secret") != "whsec_test_secret" {
		t.Fatalf("read lost secret: %v", read)
	}
	deleteViaProvider(t, p, "herald_webhook_endpoint", read)
	if _, ok := readViaProvider(t, p, "herald_webhook_endpoint", read); ok {
		t.Fatal("read after delete should return null")
	}
}

func TestInboundRouteLifecycle(t *testing.T) {
	m := newMockHerald(t)
	p := configureProviderForTest(t, m)
	cfg := inboundRouteSchema.newObject()
	cfg.setStr("name", "support")
	cfg.setStr("condition_sender", "billing@example.com")
	cfg.setStr("condition_subject_contains", "invoice")
	cfg.setStr("action", "forward")
	cfg.setStr("forward_to", "ap@example.com")

	out := createViaProvider(t, p, "herald_inbound_route", cfg)
	if out.str("id") != "inr_001" || !out.boolVal("enabled") || out.intVal("position") != 1 {
		t.Fatalf("create state: %v", out)
	}
	if out.str("condition_sender") != "billing@example.com" || out.str("condition_subject_contains") != "invoice" || out.str("forward_to") != "ap@example.com" {
		t.Fatalf("create fields: %v", out)
	}
	createBody := m.bodies["POST /v1/inbound-routes"]
	cond, _ := createBody["conditions"].(map[string]any)
	if cond["sender"] != "billing@example.com" || cond["subject_contains"] != "invoice" {
		t.Fatalf("create conditions: %#v", createBody)
	}
	if _, ok := createBody["position"]; ok {
		t.Fatalf("position should be omitted: %#v", createBody)
	}
	cfgOut, _ := createBody["action_config"].(map[string]any)
	if cfgOut["forward_to"] != "ap@example.com" {
		t.Fatalf("create action_config: %#v", createBody)
	}

	updated := applyUpdateViaProvider(t, p, "herald_inbound_route", out, map[string]cty.Value{
		"name":                            cty.StringVal("support-webhook"),
		"action":                          cty.StringVal("webhook"),
		"endpoint_id":                     cty.StringVal("we_001"),
		"forward_to":                      cty.NullVal(cty.String),
		"condition_sender":                cty.NullVal(cty.String),
		"condition_subject_contains":      cty.NullVal(cty.String),
		"condition_recipient":             cty.StringVal("support@example.com"),
		"condition_header_name":           cty.StringVal("X-Tag"),
		"condition_header_value_contains": cty.StringVal("vip"),
	})
	if updated.str("action") != "webhook" || updated.str("endpoint_id") != "we_001" ||
		!updated["forward_to"].IsNull() || !updated["condition_sender"].IsNull() {
		t.Fatalf("update state: %v", updated)
	}
	if updated.str("condition_recipient") != "support@example.com" || updated.str("condition_header_name") != "X-Tag" || updated.intVal("position") != 1 {
		t.Fatalf("update fields: %v", updated)
	}
	patch := m.bodies["PATCH /v1/inbound-routes/inr_001"]
	patchCond, _ := patch["conditions"].(map[string]any)
	if patchCond["recipient"] != "support@example.com" || patchCond["sender"] != nil {
		t.Fatalf("patch conditions: %#v", patch)
	}
	header, _ := patchCond["header"].(map[string]any)
	if header["name"] != "X-Tag" || header["value_contains"] != "vip" {
		t.Fatalf("patch header: %#v", header)
	}
	patchCfg, _ := patch["action_config"].(map[string]any)
	if patchCfg["endpoint_id"] != "we_001" || patchCfg["forward_to"] != nil {
		t.Fatalf("patch action_config: %#v", patch)
	}
	read, ok := readViaProvider(t, p, "herald_inbound_route", updated)
	if !ok || read.str("condition_recipient") != "support@example.com" {
		t.Fatalf("read state: %v", read)
	}
	deleteViaProvider(t, p, "herald_inbound_route", read)
	if _, ok := readViaProvider(t, p, "herald_inbound_route", read); ok {
		t.Fatal("read after delete should return null")
	}
}

func TestTemplateResourceLifecycle(t *testing.T) {
	m := newMockHerald(t)
	p := configureProviderForTest(t, m)
	cfg := templateSchema.newObject()
	cfg.setStr("name", "welcome")
	cfg.setStr("subject", "Hi {{name}}")
	cfg.setStr("html", "<p>Hi {{name}}</p>")

	out := createViaProvider(t, p, "herald_template", cfg)
	if out.str("id") != "tp_001" || out.intVal("version") != 1 || out.str("format") != "html" {
		t.Fatalf("create state: %v", out)
	}
	if vars := out.listVal("variables"); strings.Join(vars, ",") != "name" {
		t.Fatalf("variables = %v", vars)
	}
	body := m.bodies["POST /v1/templates"]
	if body["format"] != nil || body["html"] != "<p>Hi {{name}}</p>" || body["text"] != nil {
		t.Fatalf("create body: %#v", body)
	}
	updated := applyUpdateViaProvider(t, p, "herald_template", out, map[string]cty.Value{
		"subject": cty.StringVal("Hello {{name}}"),
		"html":    cty.StringVal("<p>Hello {{name}}</p>"),
		"text":    cty.StringVal("Hello {{name}}"),
	})
	if updated.intVal("version") != 2 || updated.str("subject") != "Hello {{name}}" || updated.str("text") != "Hello {{name}}" {
		t.Fatalf("update state: %v", updated)
	}
	if updated.str("name") != "welcome" {
		t.Fatalf("update lost name: %v", updated)
	}
	patch := m.bodies["PATCH /v1/templates/tp_001"]
	if patch["subject"] != "Hello {{name}}" || patch["text"] != "Hello {{name}}" {
		t.Fatalf("patch body: %#v", patch)
	}
	_, replaces := planUpdateViaProvider(t, p, "herald_template", updated, map[string]cty.Value{
		"name": cty.StringVal("welcome2"),
	})
	if len(replaces) != 1 || replaces[0].Steps[0] != "name" {
		t.Fatalf("template name replace: %v", replaces)
	}
	read, ok := readViaProvider(t, p, "herald_template", updated)
	if !ok || read.intVal("version") != 2 || read.str("html") != "<p>Hello {{name}}</p>" {
		t.Fatalf("read state: %v", read)
	}
	deleteViaProvider(t, p, "herald_template", read)
	if _, exists := m.items["templates"]["tp_001"]; exists {
		t.Fatal("template still stored after delete")
	}
	if _, ok := readViaProvider(t, p, "herald_template", read); ok {
		t.Fatal("read after delete should return null")
	}
}

func TestSuppressionResourceLifecycle(t *testing.T) {
	m := newMockHerald(t)
	p := configureProviderForTest(t, m)
	cfg := suppressionSchema.newObject()
	cfg.setStr("address", "Bad@Example.com")
	cfg.setStr("reason", "manual block")

	out := createViaProvider(t, p, "herald_suppression", cfg)
	if out.str("id") != "sup_001" || out.str("type") != "manual" || out.str("address") != "Bad@Example.com" || out.str("reason") != "manual block" {
		t.Fatalf("create state: %v", out)
	}
	body := m.bodies["POST /v1/suppressions"]
	if body["address"] != "Bad@Example.com" || body["reason"] != "manual block" || body["type"] != nil {
		t.Fatalf("create body: %#v", body)
	}
	read, ok := readViaProvider(t, p, "herald_suppression", out)
	if !ok || !read["id"].RawEquals(out["id"]) || read.str("type") != "manual" {
		t.Fatalf("read state: %v", read)
	}
	_, replaces := planUpdateViaProvider(t, p, "herald_suppression", read, map[string]cty.Value{
		"reason": cty.StringVal("changed"),
	})
	if len(replaces) != 1 || replaces[0].Steps[0] != "reason" {
		t.Fatalf("suppression replace: %v", replaces)
	}
	deleteViaProvider(t, p, "herald_suppression", read)
	if _, exists := m.items["suppressions"]["sup_001"]; exists {
		t.Fatal("suppression still stored after delete")
	}
	if _, ok := readViaProvider(t, p, "herald_suppression", read); ok {
		t.Fatal("read after delete should return null")
	}
}

func TestUseStateForUnknownKeepsPriorComputedValue(t *testing.T) {
	p := New()
	r := p.resource("herald_domain")
	s := r.schema()
	prior := s.newObject()
	prior.setStr("id", "dom_9")
	prior.setStr("name", "example.com")
	prior.setStr("provider", "ses")
	prior.setStr("status", "verified")
	prior.setField("sending", cty.BoolVal(true))
	prior.setField("receiving", cty.BoolVal(true))
	prior.setField("region", cty.StringVal("us-east-1"))
	prior.setField("created_at", cty.StringVal("2026-01-01T00:00:00Z"))
	proposed := cloneObject(prior)
	proposed["id"] = cty.UnknownVal(cty.String)
	proposed["sending"] = cty.UnknownVal(cty.Bool)
	resp, err := p.PlanResourceChange(context.Background(), &tfplugin6.PlanResourceChangeRequest{
		TypeName:         "herald_domain",
		PriorState:       encodeObjectForTest(t, s, prior),
		ProposedNewState: encodeObjectForTest(t, s, proposed),
	})
	if err != nil {
		t.Fatal(err)
	}
	if hasError(resp.Diagnostics) {
		t.Fatal(resp.Diagnostics)
	}
	planned, has := decodeObjectForTest(t, s, resp.PlannedState)
	if !has || planned.str("id") != "dom_9" || !planned.boolVal("sending") {
		t.Fatalf("UseStateForUnknown not applied: id=%v sending=%v", planned["id"], planned["sending"])
	}
}

func TestSecuritySettingsLifecycle(t *testing.T) {
	m := newMockHerald(t)
	p := configureProviderForTest(t, m)
	cfg := securitySettingsSchema.newObject()
	cfg.setBool("require_totp", true)
	cfg.setBool("encrypt_bodies_at_rest", true)
	cfg.setBool("siem_enabled", true)
	cfg.setStr("siem_webhook_url", "https://siem.example.com/ingest")

	out := createViaProvider(t, p, "herald_security_settings", cfg)
	if out.str("id") != "security" || !out.boolVal("require_totp") || !out.boolVal("siem_webhook_set") {
		t.Fatalf("create security state: %v", out)
	}
	read, ok := readViaProvider(t, p, "herald_security_settings", out)
	if !ok || !read.boolVal("encrypt_bodies_at_rest") || !read.boolVal("siem_enabled") {
		t.Fatalf("read security state: %v", read)
	}
	updated := applyUpdateViaProvider(t, p, "herald_security_settings", read, map[string]cty.Value{
		"require_totp": cty.BoolVal(false),
	})
	if updated.boolVal("require_totp") {
		t.Fatalf("expected require_totp=false after update: %v", updated)
	}
	deleteViaProvider(t, p, "herald_security_settings", updated)
	if _, ok := readViaProvider(t, p, "herald_security_settings", updated); !ok {
		t.Fatal("security settings should remain readable after state delete")
	}
}
