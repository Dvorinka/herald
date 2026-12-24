package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func configureResource(t *testing.T, r resource.Resource, client *Client) {
	t.Helper()
	c, ok := r.(resource.ResourceWithConfigure)
	if !ok {
		t.Fatalf("%T does not implement ResourceWithConfigure", r)
	}
	var resp resource.ConfigureResponse
	c.Configure(context.Background(), resource.ConfigureRequest{ProviderData: client}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("configure: %v", resp.Diagnostics)
	}
}

func schemaResp(t *testing.T, r resource.Resource) resource.SchemaResponse {
	t.Helper()
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp
}

func planFor(t *testing.T, r resource.Resource, m any) tfsdk.Plan {
	t.Helper()
	p := tfsdk.Plan{Schema: schemaResp(t, r).Schema}
	if d := p.Set(context.Background(), m); d.HasError() {
		t.Fatalf("plan set: %v", d)
	}
	return p
}

func stateFor(t *testing.T, r resource.Resource, m any) tfsdk.State {
	t.Helper()
	s := tfsdk.State{Schema: schemaResp(t, r).Schema}
	if d := s.Set(context.Background(), m); d.HasError() {
		t.Fatalf("state set: %v", d)
	}
	return s
}

func createRes(t *testing.T, r resource.Resource, client *Client, in, out any) {
	t.Helper()
	configureResource(t, r, client)
	schema := schemaResp(t, r).Schema
	resp := resource.CreateResponse{State: tfsdk.State{Schema: schema}}
	r.Create(context.Background(), resource.CreateRequest{Plan: planFor(t, r, in)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	if d := resp.State.Get(context.Background(), out); d.HasError() {
		t.Fatalf("create state get: %v", d)
	}
}

func readRes(t *testing.T, r resource.Resource, client *Client, in, out any) {
	t.Helper()
	configureResource(t, r, client)
	schema := schemaResp(t, r).Schema
	resp := resource.ReadResponse{State: tfsdk.State{Schema: schema}}
	r.Read(context.Background(), resource.ReadRequest{State: stateFor(t, r, in)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read: %v", resp.Diagnostics)
	}
	if resp.State.Raw.IsNull() {
		t.Fatalf("read removed resource unexpectedly")
	}
	if d := resp.State.Get(context.Background(), out); d.HasError() {
		t.Fatalf("read state get: %v", d)
	}
}

func readRemoved(t *testing.T, r resource.Resource, client *Client, state any) {
	t.Helper()
	configureResource(t, r, client)
	schema := schemaResp(t, r).Schema
	resp := resource.ReadResponse{State: tfsdk.State{Schema: schema}}
	r.Read(context.Background(), resource.ReadRequest{State: stateFor(t, r, state)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read after delete: %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Fatalf("read after delete did not remove state")
	}
}

func updateRes(t *testing.T, r resource.Resource, client *Client, plan, out any) {
	t.Helper()
	updateResWithState(t, r, client, plan, plan, out)
}

func updateResWithState(t *testing.T, r resource.Resource, client *Client, plan, priorState, out any) {
	t.Helper()
	configureResource(t, r, client)
	schema := schemaResp(t, r).Schema
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: schema}}
	r.Update(context.Background(), resource.UpdateRequest{
		Plan:  planFor(t, r, plan),
		State: stateFor(t, r, priorState),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	if d := resp.State.Get(context.Background(), out); d.HasError() {
		t.Fatalf("update state get: %v", d)
	}
}

func deleteRes(t *testing.T, r resource.Resource, client *Client, state any) {
	t.Helper()
	configureResource(t, r, client)
	schema := schemaResp(t, r).Schema
	resp := resource.DeleteResponse{State: tfsdk.State{Schema: schema}}
	r.Delete(context.Background(), resource.DeleteRequest{State: stateFor(t, r, state)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", resp.Diagnostics)
	}
}

func strList(t *testing.T, values ...string) types.List {
	t.Helper()
	l, d := types.ListValueFrom(context.Background(), types.StringType, values)
	if d.HasError() {
		t.Fatalf("list: %v", d)
	}
	return l
}

func TestProviderSchemaAndResources(t *testing.T) {
	p := New()
	var meta provider.MetadataResponse
	p.Metadata(context.Background(), provider.MetadataRequest{}, &meta)
	if meta.TypeName != "herald" {
		t.Fatalf("type name = %q", meta.TypeName)
	}
	names := map[string]bool{}
	for _, factory := range p.Resources(context.Background()) {
		r := factory()
		var resp resource.MetadataResponse
		r.Metadata(context.Background(), resource.MetadataRequest{ProviderTypeName: "herald"}, &resp)
		names[resp.TypeName] = true
		// Every resource schema must build and expose an id attribute.
		sr := schemaResp(t, r)
		if _, ok := sr.Schema.Attributes["id"]; !ok {
			t.Errorf("%s lacks id attribute", resp.TypeName)
		}
	}
	for _, want := range []string{
		"herald_domain", "herald_provider", "herald_api_key", "herald_webhook_endpoint",
		"herald_inbound_route", "herald_template", "herald_suppression",
	} {
		if !names[want] {
			t.Errorf("missing resource %s", want)
		}
	}

	var sr provider.SchemaResponse
	p.Schema(context.Background(), provider.SchemaRequest{}, &sr)
	if sr.Diagnostics.HasError() {
		t.Fatal(sr.Diagnostics)
	}
	if !sr.Schema.Attributes["api_key"].IsSensitive() {
		t.Fatal("api_key must be sensitive")
	}
	t.Setenv("HERALD_API_KEY", "")
	t.Setenv("HERALD_URL", "")
	objectType, ok := sr.Schema.Type().TerraformType(context.Background()).(tftypes.Object)
	if !ok {
		t.Fatalf("provider schema type = %T", sr.Schema.Type().TerraformType(context.Background()))
	}
	configRaw := func(endpoint, apiKey, project any) tfsdk.Config {
		return tfsdk.Config{
			Schema: sr.Schema,
			Raw: tftypes.NewValue(objectType, map[string]tftypes.Value{
				"endpoint": tftypes.NewValue(tftypes.String, endpoint),
				"api_key":  tftypes.NewValue(tftypes.String, apiKey),
				"project":  tftypes.NewValue(tftypes.String, project),
			}),
		}
	}
	var cr provider.ConfigureResponse
	p.Configure(context.Background(), provider.ConfigureRequest{Config: configRaw(nil, nil, nil)}, &cr)
	if !cr.Diagnostics.HasError() {
		t.Fatal("configure without api key should error")
	}

	cr = provider.ConfigureResponse{}
	p.Configure(context.Background(), provider.ConfigureRequest{Config: configRaw("http://herald.test", "hk_test", "acme")}, &cr)
	if cr.Diagnostics.HasError() {
		t.Fatalf("configure: %v", cr.Diagnostics)
	}
	client, ok := cr.ResourceData.(*Client)
	if !ok || client.BaseURL != "http://herald.test" || client.Project != "acme" || client.APIKey != "hk_test" {
		t.Fatalf("unexpected client: %#v", cr.ResourceData)
	}
}

func TestDomainResourceLifecycle(t *testing.T) {
	m := newMockHerald(t)
	r := newDomainResource()
	in := domainModel{
		ID: types.StringNull(), Name: types.StringValue("example.com"), Provider: types.StringNull(),
		ProviderID: types.StringNull(), Region: types.StringNull(), Sending: types.BoolNull(),
		Receiving: types.BoolNull(), Status: types.StringNull(), CreatedAt: types.StringNull(),
	}
	var out domainModel
	createRes(t, r, m.client, in, &out)
	if out.ID.ValueString() != "dom_001" || out.Status.ValueString() != "pending" || !out.Sending.ValueBool() || !out.Receiving.ValueBool() {
		t.Fatalf("create state: %+v", out)
	}
	body := m.bodies["POST /v1/domains"]
	if body["name"] != "example.com" || body["provider"] != nil {
		t.Fatalf("create body: %#v", body)
	}

	plan := out
	plan.Sending = types.BoolValue(false)
	var updated domainModel
	updateResWithState(t, r, m.client, plan, out, &updated)
	if updated.Sending.ValueBool() || updated.Name.ValueString() != "example.com" {
		t.Fatalf("update state: %+v", updated)
	}
	if got := m.bodies["PATCH /v1/domains/dom_001"]["sending"]; got != false {
		t.Fatalf("patch sending = %#v", got)
	}

	var read domainModel
	readRes(t, r, m.client, updated, &read)
	if read.ID != updated.ID || read.Status.ValueString() != "pending" {
		t.Fatalf("read state: %+v", read)
	}
	deleteRes(t, r, m.client, read)
	if _, ok := m.items["domains"]["dom_001"]; ok {
		t.Fatal("domain still stored after delete")
	}
	readRemoved(t, r, m.client, read)
}

func TestProviderResourceCredentialsAreWriteOnly(t *testing.T) {
	m := newMockHerald(t)
	r := newProviderResource()
	in := providerModel{
		ID: types.StringNull(), Name: types.StringValue("ses-prod"), Type: types.StringValue("ses"),
		Region: types.StringValue("eu-west-1"), Host: types.StringNull(), Port: types.Int64Null(),
		Security: types.StringNull(), AccessKeyID: types.StringValue("AKIAEXAMPLE"), SecretAccessKey: types.StringValue("super-secret"),
		ServerToken: types.StringNull(), WebhookUsername: types.StringNull(), WebhookPassword: types.StringNull(),
		APIKey: types.StringNull(), APIToken: types.StringNull(), AccountID: types.StringNull(), PublicKey: types.StringNull(),
		SigningKey: types.StringNull(), ProjectID: types.StringNull(), Domain: types.StringNull(), Username: types.StringNull(),
		Password: types.StringNull(), MessageStream: types.StringNull(), CredentialsSet: types.BoolNull(),
		CreatedAt: types.StringNull(), UpdatedAt: types.StringNull(),
	}
	var out providerModel
	createRes(t, r, m.client, in, &out)
	if out.ID.ValueString() != "pv_001" || out.Region.ValueString() != "eu-west-1" || !out.CredentialsSet.ValueBool() {
		t.Fatalf("create state: %+v", out)
	}
	if out.AccessKeyID.ValueString() != "AKIAEXAMPLE" || out.SecretAccessKey.ValueString() != "super-secret" {
		t.Fatalf("secrets not preserved in state: %+v", out)
	}
	body := m.bodies["POST /v1/providers"]
	if body["access_key_id"] != "AKIAEXAMPLE" || body["secret_access_key"] != "super-secret" || body["type"] != "ses" {
		t.Fatalf("create body: %#v", body)
	}
	// Mock never stored or returned credentials; reading must not clear state secrets.
	var read providerModel
	readRes(t, r, m.client, out, &read)
	if read.SecretAccessKey.ValueString() != "super-secret" || read.AccessKeyID.ValueString() != "AKIAEXAMPLE" {
		t.Fatalf("read lost secrets: %+v", read)
	}

	plan := read
	plan.Name = types.StringValue("ses-renamed")
	var updated providerModel
	updateRes(t, r, m.client, plan, &updated)
	if updated.Name.ValueString() != "ses-renamed" || updated.SecretAccessKey.ValueString() != "super-secret" {
		t.Fatalf("update state: %+v", updated)
	}
	patch := m.bodies["PATCH /v1/providers/pv_001"]
	if patch["name"] != "ses-renamed" || patch["type"] != nil {
		t.Fatalf("patch body: %#v", patch)
	}
	deleteRes(t, r, m.client, updated)
	readRemoved(t, r, m.client, updated)
}

func TestAPIKeyResourceLifecycle(t *testing.T) {
	m := newMockHerald(t)
	r := newAPIKeyResource()
	in := apiKeyModel{
		ID: types.StringNull(), Name: types.StringValue("ci"), Scopes: strList(t, "send", "read"),
		Mode: types.StringNull(), ExpiresAt: types.StringNull(), AllowedCIDRs: types.ListNull(types.StringType),
		Key: types.StringNull(), Prefix: types.StringNull(), CreatedAt: types.StringNull(),
		LastUsedAt: types.StringNull(), RevokedAt: types.StringNull(),
	}
	var out apiKeyModel
	createRes(t, r, m.client, in, &out)
	if out.ID.ValueString() != "ak_001" || out.Key.ValueString() != "hk_test_secret_123" || out.Mode.ValueString() != "live" || out.Prefix.ValueString() != "hk_test" {
		t.Fatalf("create state: %+v", out)
	}
	scopes, _ := stringList(context.Background(), out.Scopes)
	if strings.Join(scopes, ",") != "send,read" {
		t.Fatalf("scopes = %v", scopes)
	}
	body := m.bodies["POST /v1/api-keys"]
	if body["name"] != "ci" || body["mode"] != nil {
		t.Fatalf("create body: %#v", body)
	}
	var read apiKeyModel
	readRes(t, r, m.client, out, &read)
	if read.Key.ValueString() != "hk_test_secret_123" || read.Name.ValueString() != "ci" {
		t.Fatalf("read state: %+v", read)
	}
	deleteRes(t, r, m.client, read)
	if _, ok := m.items["api-keys"]["ak_001"]; ok {
		t.Fatal("api key still stored after delete")
	}
	readRemoved(t, r, m.client, read)
}

func TestWebhookEndpointLifecycle(t *testing.T) {
	m := newMockHerald(t)
	r := newWebhookEndpointResource()
	in := webhookEndpointModel{
		ID: types.StringNull(), URL: types.StringValue("https://hooks.example.com/herald"),
		Events: strList(t, "email.delivered", "email.bounced"), Description: types.StringNull(),
		InboundInclude: types.ListNull(types.StringType), Secret: types.StringNull(), Status: types.StringNull(),
		Waiting: types.Int64Null(), FailingSince: types.StringNull(), OldSecretExpires: types.StringNull(),
		DisableAt: types.StringNull(), CreatedAt: types.StringNull(),
	}
	var out webhookEndpointModel
	createRes(t, r, m.client, in, &out)
	if out.ID.ValueString() != "we_001" || out.Secret.ValueString() != "whsec_test_secret" || out.Status.ValueString() != "enabled" {
		t.Fatalf("create state: %+v", out)
	}
	body := m.bodies["POST /v1/webhook-endpoints"]
	if body["url"] != "https://hooks.example.com/herald" || body["inbound_include"] != nil {
		t.Fatalf("create body: %#v", body)
	}

	plan := out
	plan.Description = types.StringValue("production")
	plan.Events = strList(t, "email.*")
	plan.InboundInclude = strList(t, "parsed")
	var updated webhookEndpointModel
	updateRes(t, r, m.client, plan, &updated)
	if updated.Description.ValueString() != "production" || updated.Secret.ValueString() != "whsec_test_secret" {
		t.Fatalf("update state: %+v", updated)
	}
	patch := m.bodies["PATCH /v1/webhook-endpoints/we_001"]
	if patch["description"] != "production" || patch["url"] != "https://hooks.example.com/herald" {
		t.Fatalf("patch body: %#v", patch)
	}
	inc, _ := stringList(context.Background(), updated.InboundInclude)
	if strings.Join(inc, ",") != "parsed" {
		t.Fatalf("inbound_include = %v", inc)
	}
	var read webhookEndpointModel
	readRes(t, r, m.client, updated, &read)
	if read.Secret.ValueString() != "whsec_test_secret" {
		t.Fatalf("read lost secret: %+v", read)
	}
	deleteRes(t, r, m.client, read)
	readRemoved(t, r, m.client, read)
}

func TestInboundRouteLifecycle(t *testing.T) {
	m := newMockHerald(t)
	r := newInboundRouteResource()
	in := inboundRouteModel{
		ID: types.StringNull(), Name: types.StringValue("support"), Position: types.Int64Null(), Enabled: types.BoolNull(),
		ConditionRecipient: types.StringNull(), ConditionSender: types.StringValue("billing@example.com"),
		ConditionSenderDomain: types.StringNull(), ConditionSubjectContains: types.StringValue("invoice"),
		ConditionHeaderName: types.StringNull(), ConditionHeaderValue: types.StringNull(),
		Action: types.StringValue("forward"), EndpointID: types.StringNull(), ForwardTo: types.StringValue("ap@example.com"),
		CreatedAt: types.StringNull(), UpdatedAt: types.StringNull(),
	}
	var out inboundRouteModel
	createRes(t, r, m.client, in, &out)
	if out.ID.ValueString() != "inr_001" || !out.Enabled.ValueBool() || out.Position.ValueInt64() != 1 {
		t.Fatalf("create state: %+v", out)
	}
	if out.ConditionSender.ValueString() != "billing@example.com" || out.ConditionSubjectContains.ValueString() != "invoice" || out.ForwardTo.ValueString() != "ap@example.com" {
		t.Fatalf("create fields: %+v", out)
	}
	createBody := m.bodies["POST /v1/inbound-routes"]
	cond, _ := createBody["conditions"].(map[string]any)
	if cond["sender"] != "billing@example.com" || cond["subject_contains"] != "invoice" {
		t.Fatalf("create conditions: %#v", createBody)
	}
	if _, ok := createBody["position"]; ok {
		t.Fatalf("position should be omitted: %#v", createBody)
	}
	cfg, _ := createBody["action_config"].(map[string]any)
	if cfg["forward_to"] != "ap@example.com" {
		t.Fatalf("create action_config: %#v", createBody)
	}

	plan := out
	plan.Name = types.StringValue("support-webhook")
	plan.Action = types.StringValue("webhook")
	plan.EndpointID = types.StringValue("we_001")
	plan.ForwardTo = types.StringNull()
	plan.ConditionSender = types.StringNull()
	plan.ConditionSubjectContains = types.StringNull()
	plan.ConditionRecipient = types.StringValue("support@example.com")
	plan.ConditionHeaderName = types.StringValue("X-Tag")
	plan.ConditionHeaderValue = types.StringValue("vip")
	var updated inboundRouteModel
	updateRes(t, r, m.client, plan, &updated)
	if updated.Action.ValueString() != "webhook" || updated.EndpointID.ValueString() != "we_001" || !updated.ForwardTo.IsNull() || !updated.ConditionSender.IsNull() {
		t.Fatalf("update state: %+v", updated)
	}
	if updated.ConditionRecipient.ValueString() != "support@example.com" || updated.ConditionHeaderName.ValueString() != "X-Tag" || updated.Position.ValueInt64() != 1 {
		t.Fatalf("update fields: %+v", updated)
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
	var read inboundRouteModel
	readRes(t, r, m.client, updated, &read)
	if read.ConditionRecipient.String() != `"support@example.com"` && read.ConditionRecipient.ValueString() != "support@example.com" {
		t.Fatalf("read recipient: %+v", read)
	}
	deleteRes(t, r, m.client, read)
	readRemoved(t, r, m.client, read)
}

func TestTemplateResourceLifecycle(t *testing.T) {
	m := newMockHerald(t)
	r := newTemplateResource()
	in := templateModel{
		ID: types.StringNull(), Name: types.StringValue("welcome"), Subject: types.StringValue("Hi {{name}}"),
		Format: types.StringNull(), HTML: types.StringValue("<p>Hi {{name}}</p>"), Text: types.StringNull(),
		Version: types.Int64Null(), Variables: types.ListNull(types.StringType), CreatedAt: types.StringNull(), UpdatedAt: types.StringNull(),
	}
	var out templateModel
	createRes(t, r, m.client, in, &out)
	if out.ID.ValueString() != "tp_001" || out.Version.ValueInt64() != 1 || out.Format.ValueString() != "html" {
		t.Fatalf("create state: %+v", out)
	}
	vars, _ := stringList(context.Background(), out.Variables)
	if strings.Join(vars, ",") != "name" {
		t.Fatalf("variables = %v", vars)
	}
	body := m.bodies["POST /v1/templates"]
	if body["format"] != nil || body["html"] != "<p>Hi {{name}}</p>" || body["text"] != nil {
		t.Fatalf("create body: %#v", body)
	}

	plan := out
	plan.Subject = types.StringValue("Hello {{name}}")
	plan.HTML = types.StringValue("<p>Hello {{name}}</p>")
	plan.Text = types.StringValue("Hello {{name}}")
	var updated templateModel
	updateRes(t, r, m.client, plan, &updated)
	if updated.Version.ValueInt64() != 2 || updated.Subject.ValueString() != "Hello {{name}}" || updated.Text.ValueString() != "Hello {{name}}" {
		t.Fatalf("update state: %+v", updated)
	}
	if updated.Name.ValueString() != "welcome" {
		t.Fatalf("update lost name: %+v", updated)
	}
	patch := m.bodies["PATCH /v1/templates/tp_001"]
	if patch["subject"] != "Hello {{name}}" || patch["text"] != "Hello {{name}}" {
		t.Fatalf("patch body: %#v", patch)
	}
	var read templateModel
	readRes(t, r, m.client, updated, &read)
	if read.Version.ValueInt64() != 2 || read.HTML.ValueString() != "<p>Hello {{name}}</p>" {
		t.Fatalf("read state: %+v", read)
	}
	deleteRes(t, r, m.client, read)
	if _, ok := m.items["templates"]["tp_001"]; ok {
		t.Fatal("template still stored after delete")
	}
	readRemoved(t, r, m.client, read)
}

func TestSuppressionResourceLifecycle(t *testing.T) {
	m := newMockHerald(t)
	r := newSuppressionResource()
	in := suppressionModel{
		ID: types.StringNull(), Type: types.StringNull(), Address: types.StringValue("Bad@Example.com"),
		Domain: types.StringNull(), Reason: types.StringValue("manual block"), Notes: types.StringNull(),
		CreatedAt: types.StringNull(),
	}
	var out suppressionModel
	createRes(t, r, m.client, in, &out)
	if out.ID.ValueString() != "sup_001" || out.Type.ValueString() != "manual" || out.Address.ValueString() != "Bad@Example.com" || out.Reason.ValueString() != "manual block" {
		t.Fatalf("create state: %+v", out)
	}
	body := m.bodies["POST /v1/suppressions"]
	if body["address"] != "Bad@Example.com" || body["reason"] != "manual block" || body["type"] != nil {
		t.Fatalf("create body: %#v", body)
	}
	var read suppressionModel
	readRes(t, r, m.client, out, &read)
	if read.ID != out.ID || read.Type.ValueString() != "manual" {
		t.Fatalf("read state: %+v", read)
	}
	deleteRes(t, r, m.client, read)
	if _, ok := m.items["suppressions"]["sup_001"]; ok {
		t.Fatal("suppression still stored after delete")
	}
	readRemoved(t, r, m.client, read)
}
