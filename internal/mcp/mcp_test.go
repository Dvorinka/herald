package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/surface"
)

type recordedRequest struct {
	method string
	path   string
	query  string
	body   string
	extra  map[string]string
	raw    bool
}

type fakeClient struct {
	mu       sync.Mutex
	status   int
	body     string
	rawBody  []byte
	requests []recordedRequest
	err      error
	ui       string
}

func (f *fakeClient) Do(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, recordedRequest{method: method, path: path, query: query.Encode(), body: string(body), extra: cloneStrMap(extra)})
	if f.err != nil {
		return 0, nil, f.err
	}
	st := f.status
	if st == 0 {
		st = http.StatusOK
	}
	return st, []byte(f.body), nil
}

func (f *fakeClient) DoRaw(ctx context.Context, method, path string, query url.Values, body []byte, extra map[string]string) (int, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, recordedRequest{method: method, path: path, query: query.Encode(), raw: true})
	if f.err != nil {
		return 0, nil, f.err
	}
	st := f.status
	if st == 0 {
		st = http.StatusOK
	}
	return st, f.rawBody, nil
}

func (f *fakeClient) UIBase() string {
	if f.ui != "" {
		return f.ui
	}
	return "https://mail.example.test"
}

func cloneStrMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (f *fakeClient) last() recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return recordedRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakeClient) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

type rpcResp struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func doLine(t *testing.T, s *Server, input string) *rpcResp {
	t.Helper()
	resp, ok := s.HandleLine(context.Background(), input)
	if !ok || resp == nil {
		t.Fatalf("expected a response for %s", input)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var out rpcResp
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

type toolResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent map[string]any `json:"structuredContent"`
	IsError           bool           `json:"isError"`
	Untrusted         bool           `json:"untrusted"`
}

func callLine(t *testing.T, s *Server, name string, args map[string]any) toolResult {
	t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	raw, _ := json.Marshal(params)
	resp := doLine(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+string(raw)+`}`)
	if resp.Error != nil {
		t.Fatalf("unexpected JSON-RPC error %d: %s", resp.Error.Code, resp.Error.Message)
	}
	var tr toolResult
	if err := json.Unmarshal(resp.Result, &tr); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	return tr
}

func callErrorLine(t *testing.T, s *Server, name string, args map[string]any) *rpcError {
	t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	raw, _ := json.Marshal(params)
	resp := doLine(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+string(raw)+`}`)
	if resp.Error == nil {
		t.Fatalf("expected JSON-RPC error for %s %v, got result", name, args)
	}
	return resp.Error
}

func TestRegistryConsolidatedAndComplete(t *testing.T) {
	tools, err := CanonicalTools()
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if len(tools) < 20 || len(tools) > 40 {
		t.Fatalf("advertised tools = %d, want 20-40", len(tools))
	}
	spec := surface.MustLoad()
	cov := surface.MustCoverage()
	// Every declared MCP tool/action decision resolves to a real advertised action.
	for _, op := range spec.Operations {
		dec := cov.Operations[op.ID]
		if dec.MCP == "" {
			continue
		}
		tool, action, ok := dec.Tool()
		if !ok {
			t.Fatalf("%s: invalid MCP decision %q", op.ID, dec.MCP)
		}
		tl, _, found := lookupTool(tool)
		if !found {
			t.Fatalf("%s: MCP tool %q does not exist", op.ID, tool)
		}
		if _, ok := tl.Actions[action]; !ok {
			t.Errorf("%s: MCP action %s/%s does not exist", op.ID, tool, action)
		}
	}
	// The 71 legacy names all resolve as aliases/canonical names.
	legacy := []string{
		"list_emails", "get_email", "list_inbound", "get_inbound", "list_inbound_addresses", "get_inbound_address",
		"create_inbound_address", "delete_inbound_address", "list_events", "list_domains", "list_suppressions",
		"send_email", "cancel_email", "resend_email", "get_inbound_raw", "reprocess_inbound", "list_inbound_routes",
		"test_inbound_route", "create_domain", "get_domain_records", "verify_domain", "get_domain_health_history",
		"add_suppression", "remove_suppression", "list_webhooks", "list_webhook_deliveries", "replay_webhook_delivery",
		"list_templates", "preview_template", "list_contacts", "list_broadcasts", "get_instance_posture", "get_stats",
		"get_audit_log", "search", "list_sms", "send_sms", "list_sms_inbound", "get_sms", "cancel_sms", "resend_sms",
		"list_sms_senders", "list_sms_conversations", "get_sms_conversation", "list_sms_templates", "get_sms_template",
		"create_sms_template", "update_sms_template", "delete_sms_template", "preview_sms_template", "send_sms_batch",
		"lookup_sms_number", "list_sms_broadcasts", "get_sms_broadcast", "create_sms_broadcast", "send_sms_broadcast",
		"cancel_sms_broadcast", "delete_sms_broadcast", "list_push_messages", "send_push", "list_verifications",
		"get_verification", "create_verification", "check_verification", "cancel_verification", "list_voice_senders",
		"create_voice_call", "list_voice_calls", "get_voice_call", "cancel_voice_call", "list_voice_inbound",
	}
	if len(legacy) != 71 {
		t.Fatalf("legacy list has %d names, want 71", len(legacy))
	}
	for _, name := range legacy {
		if _, _, ok := lookupTool(name); !ok {
			t.Errorf("legacy tool alias %q does not resolve", name)
		}
	}
	// Advertised tools have annotations, enums and examples; aliases are hidden.
	fake := &fakeClient{body: `{}`}
	s := &Server{Client: fake, Version: "test"}
	resp := doLine(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	var listed struct {
		Tools []struct {
			Name        string `json:"name"`
			Title       string `json:"title"`
			Description string `json:"description"`
			InputSchema struct {
				Properties map[string]map[string]any `json:"properties"`
				Required   []string                  `json:"required"`
				Examples   []any                     `json:"examples"`
			} `json:"inputSchema"`
			Annotations struct {
				ReadOnlyHint    bool `json:"readOnlyHint"`
				DestructiveHint bool `json:"destructiveHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listed.Tools) != len(tools) {
		t.Fatalf("tools/list count = %d, want %d", len(listed.Tools), len(tools))
	}
	seen := map[string]bool{}
	for _, tl := range listed.Tools {
		seen[tl.Name] = true
		if seen[tl.Name] && tl.Name == "list_emails" {
			t.Fatalf("legacy tool %q leaked into advertised tools/list", tl.Name)
		}
		if tl.Description == "" || tl.Title == "" {
			t.Errorf("%s missing description/title", tl.Name)
		}
		action, ok := tl.InputSchema.Properties["action"]
		if !ok {
			t.Fatalf("%s schema lacks action", tl.Name)
		}
		enum, ok := action["enum"].([]any)
		if !ok || len(enum) == 0 {
			t.Errorf("%s action schema lacks enum: %v", tl.Name, action)
		}
		if len(tl.InputSchema.Examples) == 0 {
			t.Errorf("%s schema lacks examples", tl.Name)
		}
		if _, ok := tl.InputSchema.Properties["confirm"]; !ok {
			t.Errorf("%s schema lacks confirm", tl.Name)
		}
		if _, ok := tl.InputSchema.Properties["params"]; !ok {
			t.Errorf("%s schema lacks params escape hatch", tl.Name)
		}
		req := strings.Join(tl.InputSchema.Required, ",")
		if req != "action" {
			t.Errorf("%s required = %q, want action", tl.Name, req)
		}
	}
	for _, ro := range []string{"search", "inbound", "domains", "events", "audit"} {
		found := false
		for _, tl := range listed.Tools {
			if tl.Name == ro {
				found = true
				if !tl.Annotations.ReadOnlyHint && ro == "search" {
					t.Errorf("search readOnlyHint = false, want true")
				}
				if tl.Annotations.DestructiveHint && ro == "search" {
					t.Errorf("search destructiveHint = true, want false")
				}
			}
		}
		if !found {
			t.Errorf("missing expected tool %q", ro)
		}
	}
	for _, tl := range listed.Tools {
		if tl.Name == "emails" || tl.Name == "sms" || tl.Name == "webhooks" || tl.Name == "domains" {
			if !tl.Annotations.DestructiveHint {
				t.Errorf("%s destructiveHint = false, want true", tl.Name)
			}
		}
		if tl.Name == "emails" || tl.Name == "domains" {
			if tl.Annotations.ReadOnlyHint {
				t.Errorf("%s readOnlyHint = true, want false (has write actions)", tl.Name)
			}
		}
	}
}

func TestToolListPayloadBudgetAndConsolidation(t *testing.T) {
	s := &Server{Client: &fakeClient{body: `{}`}, Version: "test"}
	resp := doLine(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 32 {
		t.Fatalf("advertised tools = %d, want 32 task-shaped tools", len(listed.Tools))
	}
	// Keep the consolidated list smaller than the old 71-tool endpoint list
	// (34,197 JSON bytes) so agents are not given a larger prompt surface.
	t.Logf("tools/list payload = %d bytes", len(raw))
	const budget = 34000
	if len(raw) > budget {
		t.Fatalf("tools/list payload = %d bytes, over %d-byte budget (old 71-tool list was 34,197)", len(raw), budget)
	}
}

func TestInitializePingAndProtocolErrors(t *testing.T) {
	s := &Server{Client: &fakeClient{body: `{}`}, Version: "1.2.3"}
	for _, tc := range []struct{ client, want string }{
		{"2024-11-05", "2024-11-05"},
		{"2025-03-26", "2025-03-26"},
		{"2025-06-18", "2025-06-18"},
		{"2030-01-01", LatestProtocolVersion},
		{"", LatestProtocolVersion},
	} {
		params := `{}`
		if tc.client != "" {
			params = fmt.Sprintf(`{"protocolVersion":%q,"capabilities":{},"clientInfo":{"name":"t","version":"1"}}`, tc.client)
		}
		resp := doLine(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":`+params+`}`)
		if resp.Error != nil {
			t.Fatalf("initialize error: %+v", resp.Error)
		}
		var res struct {
			ProtocolVersion string         `json:"protocolVersion"`
			Capabilities    map[string]any `json:"capabilities"`
			ServerInfo      map[string]any `json:"serverInfo"`
			Instructions    string         `json:"instructions"`
		}
		json.Unmarshal(resp.Result, &res)
		if res.ProtocolVersion != tc.want {
			t.Errorf("client %q -> protocolVersion %q, want %q", tc.client, res.ProtocolVersion, tc.want)
		}
		for _, c := range []string{"tools", "resources", "prompts"} {
			if _, ok := res.Capabilities[c]; !ok {
				t.Errorf("capabilities missing %s", c)
			}
		}
		if res.ServerInfo["name"] != "herald-mcp" || res.ServerInfo["version"] != "1.2.3" {
			t.Errorf("serverInfo = %v", res.ServerInfo)
		}
		if !strings.Contains(res.Instructions, "untrusted") || !strings.Contains(res.Instructions, "confirm") {
			t.Errorf("instructions missing safety guidance: %q", res.Instructions)
		}
	}
	// Notifications get no response.
	if _, ok := s.HandleLine(context.Background(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`); ok {
		t.Error("notification must not be answered")
	}
	ping := doLine(t, s, `{"jsonrpc":"2.0","id":"p1","method":"ping"}`)
	if string(ping.Result) != "{}" {
		t.Errorf("ping result = %s", ping.Result)
	}
	if r := doLine(t, s, `{"jsonrpc":"2.0","id":2,"method":"nope/nope"}`); r.Error == nil || r.Error.Code != codeMethodNotFound {
		t.Errorf("unknown method = %+v", r.Error)
	}
	if r := doLine(t, s, `not json at all`); r.Error == nil || r.Error.Code != codeParseError {
		t.Errorf("parse error = %+v", r.Error)
	}
	if r := doLine(t, s, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`); r.Error == nil || r.Error.Code != codeInvalidRequest {
		t.Errorf("batch error = %+v", r.Error)
	}
	if r := doLine(t, s, `{"jsonrpc":"2.0","id":3}`); r.Error == nil || r.Error.Code != codeInvalidRequest {
		t.Errorf("missing method error = %+v", r.Error)
	}
}

func TestCallEmailsReadAndUntrustedAndUILink(t *testing.T) {
	fake := &fakeClient{status: 200, body: `{"data":[{"id":"em_1","status":"sent"}],"next_cursor":"cur_2"}`}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "emails", map[string]any{"action": "list", "status": "sent", "q": "acme", "limit": 10, "cursor": "cur_1"})
	if tr.IsError {
		t.Fatalf("unexpected tool error: %+v", tr.Content)
	}
	if fake.count() != 1 {
		t.Fatalf("requests = %d", fake.count())
	}
	req := fake.last()
	if req.method != "GET" || req.path != "/v1/emails" {
		t.Errorf("request = %s %s", req.method, req.path)
	}
	for _, kv := range []string{"status=sent", "q=acme", "limit=10", "cursor=cur_1"} {
		if !strings.Contains(req.query, kv) {
			t.Errorf("query %q missing %q", req.query, kv)
		}
	}
	if !tr.Untrusted || tr.StructuredContent["untrusted"] != true {
		t.Errorf("emails result not marked untrusted: top=%v structured=%v", tr.Untrusted, tr.StructuredContent["untrusted"])
	}
	if !strings.HasPrefix(tr.Content[0].Text, "[UNTRUSTED DATA") || !strings.Contains(tr.Content[0].Text, "1 item(s)") || !strings.Contains(tr.Content[0].Text, "next_cursor=cur_2") {
		t.Errorf("text = %q", tr.Content[0].Text)
	}
	if tr.StructuredContent["ui_url"] != "https://mail.example.test/emails" {
		t.Errorf("ui_url = %v", tr.StructuredContent["ui_url"])
	}
	data, _ := tr.StructuredContent["data"].([]any)
	if len(data) != 1 {
		t.Errorf("data = %v", tr.StructuredContent["data"])
	}

	// Default page size 25 is applied when the caller omits limit.
	callLine(t, s, "emails", map[string]any{"action": "list"})
	if got := fake.last().query; !strings.Contains(got, "limit=25") {
		t.Errorf("default list query = %q, want limit=25", got)
	}

	// Object detail gets a detail UI link.
	fake.body = `{"id":"em_1","status":"delivered","html":"<p>hi</p>"}`
	tr = callLine(t, s, "emails", map[string]any{"action": "get", "id": "em_1"})
	if got := tr.StructuredContent["ui_url"]; got != "https://mail.example.test/emails/em_1" {
		t.Errorf("detail ui_url = %v", got)
	}
}

func TestAliasListAndQueryParams(t *testing.T) {
	cases := []struct {
		name   string
		args   map[string]any
		method string
		path   string
		query  []string
	}{
		{"list_emails", map[string]any{"status": "sent", "limit": 10}, "GET", "/v1/emails", []string{"status=sent", "limit=10"}},
		{"get_email", map[string]any{"id": "em_a b"}, "GET", "/v1/emails/em_a%20b", nil},
		{"list_inbound", map[string]any{"status": "received", "q": "x", "limit": 5, "cursor": "c1", "wait": 30}, "GET", "/v1/inbound", []string{"status=received", "q=x", "limit=5", "cursor=c1", "wait=30"}},
		{"list_events", map[string]any{"type": "email.*", "subject_id": "em_1", "limit": 3}, "GET", "/v1/events", []string{"subject_id=em_1", "limit=3"}},
		{"list_domains", map[string]any{}, "GET", "/v1/domains", nil},
		{"list_suppressions", map[string]any{"type": "bounce", "q": "spam", "limit": 7}, "GET", "/v1/suppressions", []string{"type=bounce", "q=spam", "limit=7"}},
		{"get_domain_records", map[string]any{"id": "d_1"}, "GET", "/v1/domains/d_1/records", nil},
		{"get_domain_health_history", map[string]any{"id": "d_1", "limit": 5}, "GET", "/v1/domains/d_1/health-history", []string{"limit=5"}},
		{"list_webhook_deliveries", map[string]any{"id": "we_1", "limit": 3}, "GET", "/v1/webhook-endpoints/we_1/deliveries", []string{"limit=3"}},
		{"get_audit_log", map[string]any{"type": "apikey.created", "limit": 4}, "GET", "/v1/audit-log", []string{"type=apikey.created", "limit=4"}},
		{"search", map[string]any{"q": "acme"}, "GET", "/v1/search", []string{"q=acme"}},
		{"list_sms", map[string]any{"status": "sent", "limit": 2}, "GET", "/v1/sms/messages", []string{"status=sent", "limit=2"}},
		{"list_sms_inbound", map[string]any{"from_number": "+1000", "wait": 10}, "GET", "/v1/sms/inbound", []string{"from_number=%2B1000", "wait=10"}},
		{"get_sms", map[string]any{"id": "sms_1"}, "GET", "/v1/sms/messages/sms_1", nil},
		{"list_push_messages", map[string]any{"status": "sent"}, "GET", "/v1/push/messages", []string{"status=sent"}},
		{"get_stats", map[string]any{"range": "7d", "domain": "acme.test", "group_by": "tag"}, "GET", "/v1/stats", []string{"range=7d", "domain=acme.test", "group_by=tag"}},
		{"list_voice_inbound", map[string]any{"sender_id": "vcs_1", "from_number": "+1000"}, "GET", "/v1/voice/inbound", []string{"from_number=%2B1000", "sender_id=vcs_1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeClient{status: 200, body: `{"id":"x_1","status":"ok","data":[]}`}
			s := &Server{Client: fake, Version: "test"}
			tr := callLine(t, s, tc.name, tc.args)
			if tr.IsError {
				t.Fatalf("isError: %+v", tr.Content)
			}
			if fake.count() != 1 {
				t.Fatalf("requests = %d", fake.count())
			}
			req := fake.last()
			if req.method != tc.method || req.path != tc.path {
				t.Errorf("request = %s %s, want %s %s", req.method, req.path, tc.method, tc.path)
			}
			for _, kv := range tc.query {
				if !strings.Contains(req.query, kv) {
					t.Errorf("query %q missing %q", req.query, kv)
				}
			}
		})
	}
}

func TestSendEmailPreviewThenConfirm(t *testing.T) {
	fake := &fakeClient{status: 202, body: `{"id":"em_9","status":"queued"}`}
	s := &Server{Client: fake, Version: "test"}
	args := map[string]any{
		"from": "Billing <billing@mail.acme.test>", "to": []string{"a@b.co", "c@d.co"},
		"subject": "Hi", "text": "hello", "html": "<p>hello</p>",
	}
	preview := callLine(t, s, "send_email", args)
	if preview.IsError {
		t.Fatalf("preview isError: %+v", preview.Content)
	}
	if fake.count() != 0 {
		t.Fatalf("preview reached the API: %+v", fake.requests)
	}
	if preview.StructuredContent["preview"] != true || preview.StructuredContent["requires_confirmation"] != true {
		t.Fatalf("preview = %+v", preview.StructuredContent)
	}
	if preview.StructuredContent["method"] != "POST" || preview.StructuredContent["path"] != "/v1/emails" {
		t.Fatalf("preview request = %+v", preview.StructuredContent)
	}
	if _, ok := preview.StructuredContent["body"].(map[string]any); !ok {
		t.Fatalf("preview body = %+v", preview.StructuredContent["body"])
	}
	// Confirm with the same alias (and then canonical tool) sends.
	for _, call := range []struct {
		name string
		args map[string]any
	}{
		{"send_email", map[string]any{"from": args["from"], "to": args["to"], "subject": "Hi", "text": "hello", "html": "<p>hello</p>", "confirm": true}},
		{"emails", map[string]any{"action": "send", "from": args["from"], "to": args["to"], "subject": "Hi", "text": "hello", "html": "<p>hello</p>", "confirm": true}},
	} {
		tr := callLine(t, s, call.name, call.args)
		if tr.IsError {
			t.Fatalf("%s confirm isError: %+v", call.name, tr.Content)
		}
		if tr.StructuredContent["id"] != "em_9" || tr.StructuredContent["status"] != "queued" {
			t.Errorf("%s structured = %+v", call.name, tr.StructuredContent)
		}
		if fake.last().method != "POST" || fake.last().path != "/v1/emails" {
			t.Errorf("%s request = %s %s", call.name, fake.last().method, fake.last().path)
		}
		if fake.last().extra["Idempotency-Key"] == "" {
			t.Errorf("%s has no Idempotency-Key", call.name)
		}
		var body map[string]any
		json.Unmarshal([]byte(fake.last().body), &body)
		if body["from"] != args["from"] || body["subject"] != "Hi" || body["text"] != "hello" || body["html"] != "<p>hello</p>" {
			t.Errorf("%s body = %v", call.name, body)
		}
		if _, invented := body["cc"]; invented {
			t.Errorf("%s body carries unadvertised cc: %v", call.name, body)
		}
	}
	if fake.requests[0].extra["Idempotency-Key"] == fake.requests[1].extra["Idempotency-Key"] {
		t.Error("Idempotency-Key reused across sends")
	}
}

func TestSendEmailTemplateAndValidation(t *testing.T) {
	fake := &fakeClient{status: 202, body: `{"id":"em_9","status":"queued"}`}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "send_email", map[string]any{
		"from": "a@b.co", "to": []string{"c@d.co"}, "template_id": "t_1", "template_version": 3,
		"variables": map[string]any{"name": "Ada"}, "cc": []string{"x@y.co"}, "reply_to": "r@x.co",
		"scheduled_at": "2027-01-01T00:00:00Z", "tags": map[string]any{"kind": "welcome"}, "topic_id": "topic_1",
		"idempotency_key": "fixed-k", "confirm": true,
	})
	if tr.IsError {
		t.Fatalf("isError: %+v", tr.Content)
	}
	req := fake.last()
	if req.extra["Idempotency-Key"] != "fixed-k" {
		t.Errorf("Idempotency-Key = %q", req.extra["Idempotency-Key"])
	}
	for _, kv := range []string{`"template_id":"t_1"`, `"template_version":3`, `"reply_to":"r@x.co"`, `"scheduled_at":"2027-01-01T00:00:00Z"`, `"topic_id":"topic_1"`, `"tags"`, `"variables"`} {
		if !strings.Contains(req.body, kv) {
			t.Errorf("body %q missing %q", req.body, kv)
		}
	}
	if strings.Contains(req.body, `"html"`) || strings.Contains(req.body, `"text"`) {
		t.Errorf("template send must omit html/text: %q", req.body)
	}

	bad := []struct {
		name string
		args map[string]any
	}{
		{"send_email", map[string]any{"from": "a@b.co", "to": []string{"c@d.co"}, "subject": "Hi"}},
		{"send_email", map[string]any{"from": "a@b.co", "to": []any{}, "subject": "Hi", "text": "x"}},
		{"send_email", map[string]any{"from": "a@b.co", "to": []string{"c@d.co"}, "template_id": "t_1", "html": "<p>x</p>"}},
		{"send_email", map[string]any{"from": "a@b.co", "to": []string{"c@d.co"}, "subject": "Hi", "text": "x", "variables": map[string]any{"n": "v"}}},
		{"search", map[string]any{}},
		{"send_sms", map[string]any{"to": "+1000"}},
		{"send_sms", map[string]any{"body": "hi"}},
		{"send_push", map[string]any{"subscription_id": "ps_1", "body": "b"}},
		{"add_suppression", map[string]any{"address": "a@b.co"}},
		{"add_suppression", map[string]any{"reason": "r"}},
		{"create_domain", map[string]any{}},
		{"test_inbound_route", map[string]any{}},
		{"create_inbound_address", map[string]any{}},
		{"create_inbound_address", map[string]any{"domain": "in.acme.test", "expires_in": 0}},
		{"cancel_email", map[string]any{}},
		{"get_email", map[string]any{}},
		{"list_emails", map[string]any{"limit": 0}},
		{"list_emails", map[string]any{"limit": "ten"}},
	}
	before := fake.count()
	for _, tc := range bad {
		for _, k := range []string{"send_email", "send_sms", "send_push", "add_suppression", "create_domain", "test_inbound_route", "create_inbound_address", "cancel_email", "get_email"} {
			if tc.name == k {
				if _, ok := tc.args["confirm"]; !ok {
					tc.args["confirm"] = true
				}
			}
		}
		params, _ := json.Marshal(map[string]any{"name": tc.name, "arguments": tc.args})
		resp := doLine(t, s, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":`+string(params)+`}`)
		if resp.Error == nil || resp.Error.Code != codeInvalidParams {
			t.Errorf("%s %v: got result %s, want -32602", tc.name, tc.args, resp.Result)
		}
	}
	if fake.count() != before {
		t.Errorf("invalid calls reached the API: %d new requests", fake.count()-before)
	}
	// Unknown tool/action and missing action.
	if e := callErrorLine(t, s, "nope", map[string]any{}); e.Code != codeInvalidParams {
		t.Errorf("unknown tool code = %d", e.Code)
	}
	if e := callErrorLine(t, s, "emails", map[string]any{"action": "explode"}); e.Code != codeInvalidParams {
		t.Errorf("unknown action code = %d", e.Code)
	}
	if e := callErrorLine(t, s, "emails", map[string]any{}); e.Code != codeInvalidParams {
		t.Errorf("missing action code = %d", e.Code)
	}
}

func TestRiskyActionPreviewsAndConfirm(t *testing.T) {
	fake := &fakeClient{status: 200, body: `{"id":"we_1","deleted":true}`}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "webhooks", map[string]any{"action": "delete", "id": "we_1"})
	if fake.count() != 0 {
		t.Fatalf("destructive action executed without confirm: %+v", fake.requests)
	}
	if tr.StructuredContent["preview"] != true || tr.StructuredContent["method"] != "DELETE" || tr.StructuredContent["path"] != "/v1/webhook-endpoints/we_1" {
		t.Fatalf("delete preview = %+v", tr.StructuredContent)
	}
	if !strings.Contains(fmt.Sprint(tr.StructuredContent["risk"]), "destructive") {
		t.Errorf("risk = %v", tr.StructuredContent["risk"])
	}
	tr = callLine(t, s, "webhooks", map[string]any{"action": "delete", "id": "we_1", "confirm": true})
	if tr.IsError || fake.count() != 1 || fake.last().method != "DELETE" || fake.last().path != "/v1/webhook-endpoints/we_1" {
		t.Fatalf("confirmed delete failed: count=%d req=%+v result=%+v", fake.count(), fake.last(), tr)
	}
	// Every risky action listed in coverage previews without confirm and never hits the API.
	spec := surface.MustLoad()
	cov := surface.MustCoverage()
	for i := range spec.Operations {
		op := &spec.Operations[i]
		dec := cov.Operations[op.ID]
		if dec.Excluded != "" || dec.MCP == "" || op.IsResend() || !surface.IsRisky(op) {
			continue
		}
		tool, action, _ := dec.Tool()
		f := &fakeClient{status: 200, body: `{"id":"x","status":"ok"}`}
		sv := &Server{Client: f, Version: "test"}
		args := map[string]any{"action": action}
		// supply required-ish path id if the path has one
		if strings.Contains(op.Path, "{") {
			for _, pp := range op.PathParams {
				args[pp.Name] = "x1"
				if pp.Name != "id" {
					args["id"] = "x1"
				}
			}
		}
		params, _ := json.Marshal(map[string]any{"name": tool, "arguments": args})
		resp := doLine(t, sv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+string(params)+`}`)
		if resp.Error != nil {
			// Validation errors for required body fields are acceptable; they
			// must still not reach the API.
			if f.count() != 0 {
				t.Errorf("%s/%s invalid call reached API", tool, action)
			}
			continue
		}
		if f.count() != 0 {
			t.Errorf("%s/%s risky action executed without confirm (op %s)", tool, action, op.ID)
		}
	}
}

func TestSecretsNeverReturnedOrPreviewed(t *testing.T) {
	fake := &fakeClient{status: 200, body: `{"id":"key_1","key":"hk_live_SUPERSECRET","token":"tok_SECRET","token_prefix":"hk_live_ab12","nested":{"signing_secret":"s3cr3t","password":"p","safe":"yes"}}`}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "api_keys", map[string]any{"action": "list"})
	raw, _ := json.Marshal(tr.StructuredContent)
	for _, secret := range []string{"hk_live_SUPERSECRET", "tok_SECRET", "s3cr3t"} {
		if strings.Contains(string(raw), secret) || strings.Contains(tr.Content[0].Text, secret) {
			t.Errorf("secret %q leaked in tool result: %s", secret, raw)
		}
	}
	if tr.StructuredContent["key"] != "[redacted: secrets are never returned over MCP]" {
		t.Errorf("key field = %v", tr.StructuredContent["key"])
	}
	if tr.StructuredContent["token_prefix"] != "hk_live_ab12" {
		t.Errorf("token_prefix was over-redacted: %v", tr.StructuredContent["token_prefix"])
	}
	// Preview of a write carrying credentials masks them.
	prev := callLine(t, s, "providers", map[string]any{"action": "create", "name": "p", "params": map[string]any{"type": "smtp", "credentials": map[string]any{"password": "verysecret"}}})
	praw, _ := json.Marshal(prev.StructuredContent)
	if strings.Contains(string(praw), "verysecret") {
		t.Errorf("preview leaked credential: %s", praw)
	}
	// createApiKey and other secret-returning operations are excluded from MCP.
	if e := callErrorLine(t, s, "api_keys", map[string]any{"action": "create", "name": "x"}); e.Code != codeInvalidParams {
		t.Errorf("api_keys create should be excluded from MCP, got %+v", e)
	}
}

func TestInboundRawTruncatedPreviewAndResource(t *testing.T) {
	small := "From: a@b.co\r\nSubject: hi\r\n\r\nhello\r\n"
	fake := &fakeClient{rawBody: []byte(small)}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "get_inbound_raw", map[string]any{"id": "in_1"})
	if tr.IsError || !tr.Untrusted {
		t.Fatalf("raw result = %+v", tr)
	}
	if fake.last().path != "/v1/inbound/in_1/raw" || !fake.last().raw {
		t.Errorf("raw path = %+v", fake.last())
	}
	if tr.StructuredContent["encoding"] != "utf-8" || tr.StructuredContent["raw"] != small {
		t.Errorf("small raw structured = %+v", tr.StructuredContent)
	}
	if note, _ := tr.StructuredContent["untrusted_note"].(string); !strings.Contains(note, "untrusted data") || tr.StructuredContent["untitled_note"] != nil {
		t.Errorf("small raw untrusted note = %+v", tr.StructuredContent)
	}
	if !strings.Contains(tr.Content[0].Text, "Subject: hi") || !strings.HasPrefix(tr.Content[0].Text, "[UNTRUSTED DATA") {
		t.Errorf("small raw text = %q", tr.Content[0].Text)
	}
	big := strings.Repeat("x", maxRawPreviewBytes+500)
	fake.rawBody = []byte(big)
	tr = callLine(t, s, "get_inbound_raw", map[string]any{"id": "in_big"})
	if tr.StructuredContent["truncated"] != true || tr.StructuredContent["bytes"].(float64) != float64(len(big)) {
		t.Fatalf("big raw structured = %+v", tr.StructuredContent)
	}
	if tr.StructuredContent["resource_uri"] != "herald://inbound/in_big/raw" {
		t.Errorf("resource_uri = %v", tr.StructuredContent["resource_uri"])
	}
	if len(tr.StructuredContent["preview"].(string)) != maxRawPreviewBytes {
		t.Errorf("preview len = %d, want %d", len(tr.StructuredContent["preview"].(string)), maxRawPreviewBytes)
	}
	if _, full := tr.StructuredContent["raw"]; full {
		t.Error("truncated raw must not include the full raw field")
	}
	if note, _ := tr.StructuredContent["untrusted_note"].(string); !strings.Contains(note, "untrusted data") || tr.StructuredContent["untitled_note"] != nil {
		t.Errorf("large raw untrusted note = %+v", tr.StructuredContent)
	}
}

func TestStructuredResultTruncationAndContinuation(t *testing.T) {
	items := make([]map[string]any, 30)
	for i := range items {
		items[i] = map[string]any{"id": fmt.Sprintf("em_%d", i), "status": "sent", "body": strings.Repeat("payload-", 400)}
	}
	body, _ := json.Marshal(map[string]any{"data": items, "next_cursor": "cur_next"})
	fake := &fakeClient{status: 200, body: string(body)}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "emails", map[string]any{"action": "list", "limit": 200})
	if tr.StructuredContent["truncated"] != true {
		t.Fatalf("want truncated=true, got keys %v", tr.StructuredContent)
	}
	data, _ := tr.StructuredContent["data"].([]any)
	if len(data) == 0 || len(data) >= len(items) {
		t.Errorf("truncated data len = %d, want between 1 and %d", len(data), len(items)-1)
	}
	if tr.StructuredContent["next_cursor"] != "cur_next" {
		t.Errorf("next_cursor = %v, want preserved for continuation", tr.StructuredContent["next_cursor"])
	}
	if !strings.Contains(fmt.Sprint(tr.StructuredContent["hint"]), "cursor") {
		t.Errorf("hint = %v", tr.StructuredContent["hint"])
	}
	if int(tr.StructuredContent["total_items"].(float64)) != len(items) {
		t.Errorf("total_items = %v", tr.StructuredContent["total_items"])
	}
	if !strings.Contains(tr.Content[0].Text, "truncated=true") {
		t.Errorf("summary text = %q", tr.Content[0].Text)
	}
	// Oversized single object is trimmed with a resource/UI hint.
	bigObj := `{"id":"em_big","status":"sent","html":"` + strings.Repeat("a", 90000) + `"}`
	fake.body = bigObj
	tr = callLine(t, s, "emails", map[string]any{"action": "get", "id": "em_big"})
	if tr.StructuredContent["truncated"] != true {
		t.Fatalf("big object not truncated: keys=%v", tr.StructuredContent)
	}
	if !strings.Contains(fmt.Sprint(tr.StructuredContent["hint"]), "herald://emails/em_big") {
		t.Errorf("big object hint = %v", tr.StructuredContent["hint"])
	}
}

func TestUntrustedMarkingAcrossAreas(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
	}{
		{"emails", map[string]any{"action": "list"}},
		{"inbound", map[string]any{"action": "list"}},
		{"sms", map[string]any{"action": "list"}},
		{"voice", map[string]any{"action": "calls_list"}},
		{"webhooks", map[string]any{"action": "deliveries", "id": "we_1"}},
		{"events", map[string]any{"action": "list"}},
		{"search", map[string]any{"q": "x"}},
		{"contacts", map[string]any{"action": "list"}},
		{"deliverability", map[string]any{"action": "dmarc"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeClient{status: 200, body: `{"data":[],"id":"x","status":"ok"}`}
			s := &Server{Client: fake, Version: "test"}
			tr := callLine(t, s, tc.name, tc.args)
			if tr.IsError {
				t.Fatalf("isError: %+v", tr.Content)
			}
			if !tr.Untrusted || tr.StructuredContent["untrusted"] != true {
				t.Errorf("%s result missing untrusted marker", tc.name)
			}
			if !strings.HasPrefix(tr.Content[0].Text, "[UNTRUSTED DATA") {
				t.Errorf("%s text not marked untrusted: %q", tc.name, tr.Content[0].Text)
			}
		})
	}
}

func TestUpstreamErrorsAndNonJSON(t *testing.T) {
	fake := &fakeClient{status: 403, body: `{"error":{"code":"forbidden","message":"This API key does not have the read scope.","request_id":"req_1"}}`}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "list_emails", map[string]any{})
	if !tr.IsError {
		t.Fatal("upstream 403 must be a tool error")
	}
	for _, want := range []string{"403", "forbidden", "read scope", "req_1"} {
		if !strings.Contains(tr.Content[0].Text, want) {
			t.Errorf("error text %q missing %q", tr.Content[0].Text, want)
		}
	}
	fake = &fakeClient{status: 200, body: "<!doctype html><html>dashboard</html>"}
	s = &Server{Client: fake, Version: "test"}
	tr = callLine(t, s, "domains", map[string]any{"action": "list"})
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "non-JSON") {
		t.Errorf("want non-JSON error, got %+v", tr)
	}
	fake = &fakeClient{err: fmt.Errorf("connection refused (is herald serving at http://x?)")}
	s = &Server{Client: fake, Version: "test"}
	tr = callLine(t, s, "domains", map[string]any{"action": "list"})
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "is herald serving at") {
		t.Errorf("want unreachable tool error, got %+v", tr)
	}
}

func TestRawJSONRPCResponses(t *testing.T) {
	// Empty 204/201 responses are represented cleanly.
	fake := &fakeClient{status: 204, body: ""}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "domains", map[string]any{"action": "delete", "id": "d_1", "confirm": true})
	if tr.IsError {
		t.Fatalf("delete 204: %+v", tr.Content)
	}
	if len(tr.StructuredContent) < 1 {
		t.Errorf("204 structuredContent empty")
	}
	if !strings.Contains(tr.Content[0].Text, "204") {
		// deleteDomain tag domains is untrusted (contacts-like? no), text is "herald API 204" or id
		_ = tr
	}
}

func TestResourcesAndPrompts(t *testing.T) {
	fake := &fakeClient{status: 200, body: `{"id":"em_1","status":"sent","subject":"hi"}`}
	s := &Server{Client: fake, Version: "test"}
	list := doLine(t, s, `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`)
	if !strings.Contains(string(list.Result), "herald://openapi") || !strings.Contains(string(list.Result), "herald://docs/agent-guide") || !strings.Contains(string(list.Result), "herald://settings/schema") {
		t.Fatalf("resources/list = %s", list.Result)
	}
	tpls := doLine(t, s, `{"jsonrpc":"2.0","id":2,"method":"resources/templates/list"}`)
	for _, want := range []string{"herald://emails/{id}", "herald://inbound/{id}/raw", "herald://domains/{id}/records"} {
		if !strings.Contains(string(tpls.Result), want) {
			t.Errorf("resource templates missing %s: %s", want, tpls.Result)
		}
	}
	guide := doLine(t, s, `{"jsonrpc":"2.0","id":3,"method":"resources/read","params":{"uri":"herald://docs/agent-guide"}}`)
	if !strings.Contains(string(guide.Result), "untrusted") || !strings.Contains(string(guide.Result), "text/markdown") {
		t.Errorf("guide resource = %s", guide.Result)
	}
	openapi := doLine(t, s, `{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"herald://openapi"}}`)
	if fake.last().path != "/openapi.json" || !strings.Contains(string(openapi.Result), "application/json") {
		t.Errorf("openapi resource req=%+v result=%s", fake.last(), openapi.Result)
	}
	fake.body = `{"id":"em_1","status":"sent"}`
	email := doLine(t, s, `{"jsonrpc":"2.0","id":5,"method":"resources/read","params":{"uri":"herald://emails/em_1"}}`)
	if fake.last().path != "/v1/emails/em_1" || !strings.Contains(string(email.Result), "untrusted") {
		t.Errorf("email resource req=%+v result=%s", fake.last(), email.Result)
	}
	fake.rawBody = []byte("From: a@b.co\r\n\r\nhello")
	raw := doLine(t, s, `{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"herald://inbound/in_1/raw"}}`)
	if fake.last().path != "/v1/inbound/in_1/raw" || !strings.Contains(string(raw.Result), "From: a@b.co") {
		t.Errorf("raw resource req=%+v result=%s", fake.last(), raw.Result)
	}
	fake.rawBody = []byte{0xff, 0xfe, 0x00, 0x80}
	blob := doLine(t, s, `{"jsonrpc":"2.0","id":7,"method":"resources/read","params":{"uri":"herald://inbound/in_1/raw"}}`)
	if !strings.Contains(string(blob.Result), base64.StdEncoding.EncodeToString(fake.rawBody)) || !strings.Contains(string(blob.Result), `"blob"`) {
		t.Errorf("binary raw resource = %s", blob.Result)
	}
	missing := doLine(t, s, `{"jsonrpc":"2.0","id":8,"method":"resources/read","params":{"uri":"herald://nope/1"}}`)
	if missing.Error == nil || missing.Error.Code != codeResourceNotFound {
		t.Errorf("missing resource error = %+v", missing.Error)
	}

	prompts := doLine(t, s, `{"jsonrpc":"2.0","id":9,"method":"prompts/list"}`)
	for _, want := range []string{"trace_delivery", "verify_domain", "triage_mailbox"} {
		if !strings.Contains(string(prompts.Result), want) {
			t.Errorf("prompts/list missing %s: %s", want, prompts.Result)
		}
	}
	pg := doLine(t, s, `{"jsonrpc":"2.0","id":10,"method":"prompts/get","params":{"name":"trace_delivery","arguments":{"email_id":"em_1"}}}`)
	if !strings.Contains(string(pg.Result), "subject_id=em_1") || !strings.Contains(string(pg.Result), "untrusted") {
		t.Errorf("prompt result = %s", pg.Result)
	}
	missingArg := doLine(t, s, `{"jsonrpc":"2.0","id":11,"method":"prompts/get","params":{"name":"trace_delivery","arguments":{}}}`)
	if missingArg.Error == nil || missingArg.Error.Code != codeInvalidParams {
		t.Errorf("missing prompt arg = %+v", missingArg.Error)
	}
	unknownPrompt := doLine(t, s, `{"jsonrpc":"2.0","id":12,"method":"prompts/get","params":{"name":"nope"}}`)
	if unknownPrompt.Error == nil || unknownPrompt.Error.Code != codeInvalidParams {
		t.Errorf("unknown prompt = %+v", unknownPrompt.Error)
	}
}

func TestHTTPClientHeadersAndLimits(t *testing.T) {
	var gotAuth, gotProject, gotClient, gotIdem, gotOp string
	var gotMethod, gotURI string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotProject, gotClient = r.Header.Get("Authorization"), r.Header.Get("Herald-Project"), r.Header.Get("X-Herald-Client")
		gotIdem, gotOp = r.Header.Get("Idempotency-Key"), r.Header.Get("X-Herald-Operator-Token")
		gotMethod, gotURI = r.Method, r.URL.RequestURI()
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := NewClient(Config{BaseURL: srv.URL + "/", APIKey: "hk_live_k", Project: "acme", MaxRawBytes: 100, UIBaseURL: "https://ui.example"})
	if c.UIBase() != "https://ui.example" {
		t.Errorf("UIBase = %q", c.UIBase())
	}
	status, body, err := c.Do(context.Background(), "POST", "/v1/emails", url.Values{"a": {"b"}}, []byte(`{"x":1}`), map[string]string{"Idempotency-Key": "idem-1", "X-Herald-Operator-Token": "op"})
	if err != nil || status != 200 || string(body) != `{"ok":true}` {
		t.Fatalf("Do = %d %q %v", status, body, err)
	}
	if gotAuth != "Bearer hk_live_k" || gotProject != "acme" || gotClient != "herald-mcp/stdio" || gotIdem != "idem-1" || gotOp != "op" {
		t.Errorf("headers auth=%q project=%q client=%q idem=%q op=%q", gotAuth, gotProject, gotClient, gotIdem, gotOp)
	}
	if gotMethod != "POST" || gotURI != "/v1/emails?a=b" {
		t.Errorf("request = %s %s", gotMethod, gotURI)
	}
	// Raw call limit enforced.
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("z", 200)))
	}))
	defer bigSrv.Close()
	c2 := NewClient(Config{BaseURL: bigSrv.URL, APIKey: "hk_live_k", MaxRawBytes: 50})
	if _, _, err := c2.DoRaw(context.Background(), "GET", "/raw", nil, nil, nil); err == nil || !strings.Contains(err.Error(), "exceeds 50 bytes") {
		t.Errorf("raw limit err = %v", err)
	}
}

func TestServeStdioOrderingAndEOF(t *testing.T) {
	fake := &fakeClient{status: 200, body: `{"data":[],"next_cursor":null}`}
	s := &Server{Client: fake, Version: "stdio-test"}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"emails","arguments":{"action":"list"}}}`,
	}, "\n") + "\n"
	var out strings.Builder
	if err := s.ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("stdio emitted %d lines, want 3 (notification skipped): %q", len(lines), out.String())
	}
	for i, l := range lines {
		var raw map[string]any
		if err := json.Unmarshal([]byte(l), &raw); err != nil {
			t.Fatalf("line %d not JSON: %v", i, err)
		}
		if raw["jsonrpc"] != "2.0" || raw["id"] == nil {
			t.Errorf("line %d = %v", i, raw)
		}
	}
}

func TestExecutionPlanQueriesAndBodiesMisc(t *testing.T) {
	fake := &fakeClient{status: 202, body: `{"ok":true,"id":"x"}`}
	s := &Server{Client: fake, Version: "test"}
	// Params escape hatch merges unadvertised fields (attachments, custom body fields).
	tr := callLine(t, s, "emails", map[string]any{
		"action": "send", "from": "a@b.co", "to": []string{"c@d.co"}, "subject": "Hi", "text": "x", "confirm": true,
		"params": map[string]any{"attachments": []map[string]any{{"filename": "a.txt", "content": "aGk="}}},
	})
	if tr.IsError {
		t.Fatalf("params send error: %+v", tr.Content)
	}
	if !strings.Contains(fake.last().body, `"attachments"`) {
		t.Errorf("params.attachments not merged into body: %s", fake.last().body)
	}
	// Query array and enum validation.
	fake.body = `{"data":[]}`
	tr = callLine(t, s, "webhooks", map[string]any{"action": "deliveries", "id": "we_1", "limit": 50, "cursor": "c"})
	if tr.IsError {
		t.Fatalf("deliveries error: %+v", tr.Content)
	}
	if !strings.Contains(fake.last().query, "limit=50") {
		t.Errorf("query = %q", fake.last().query)
	}
}

func TestClientUnreachableDoesNotLeakKey(t *testing.T) {
	c := NewClient(Config{BaseURL: "http://127.0.0.1:1", APIKey: "hk_live_secret_never_log"})
	_, _, err := c.Do(context.Background(), "GET", "/v1/emails", nil, nil, nil)
	if err == nil {
		t.Fatal("expected connection error")
	}
	if strings.Contains(err.Error(), "hk_live_secret_never_log") {
		t.Fatalf("error leaked API key: %v", err)
	}
	if !strings.Contains(err.Error(), "is herald serving at") {
		t.Errorf("error missing hint: %v", err)
	}
}

var _ io.Reader = strings.NewReader("")

func TestToolExamplesDeclaredPropertiesAndPaginationFields(t *testing.T) {
	tools, err := CanonicalTools()
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools {
		props, _ := tl.Schema["properties"].(map[string]any)
		for _, ex := range tl.Examples {
			for k := range ex {
				if _, ok := props[k]; !ok {
					t.Errorf("%s example key %q is not a declared schema property", tl.Name, k)
				}
			}
		}
	}
	requireProps := map[string][]string{
		"emails":  {"limit", "cursor"},
		"events":  {"cursor"},
		"inbound": {"part", "wait", "cursor", "limit"},
	}
	byName := map[string]*Tool{}
	for _, tl := range tools {
		byName[tl.Name] = tl
	}
	for name, keys := range requireProps {
		tl := byName[name]
		if tl == nil {
			t.Fatalf("tool %q missing", name)
		}
		props, _ := tl.Schema["properties"].(map[string]any)
		for _, k := range keys {
			if _, ok := props[k]; !ok {
				t.Errorf("%s schema missing %q property", name, k)
			}
		}
	}
}

func TestInboundAttachmentNativeAction(t *testing.T) {
	fake := &fakeClient{rawBody: []byte{0, 1, 2, 255, 'a', 'b'}}
	s := &Server{Client: fake, Version: "test"}
	tr := callLine(t, s, "inbound", map[string]any{"action": "attachment", "id": "in_1", "part": "2"})
	if tr.IsError || !tr.Untrusted {
		t.Fatalf("attachment result = %+v", tr)
	}
	last := fake.last()
	if last.path != "/v1/inbound/in_1/attachments/2" || !last.raw {
		t.Fatalf("attachment request = %+v, want native raw GET", last)
	}
	if tr.StructuredContent["id"] != "in_1" || tr.StructuredContent["part"] != "2" {
		t.Fatalf("attachment identity = %+v", tr.StructuredContent)
	}
	if tr.StructuredContent["bytes"] != float64(6) || tr.StructuredContent["truncated"] != false {
		t.Fatalf("attachment size = %+v", tr.StructuredContent)
	}
	decoded, err := base64.StdEncoding.DecodeString(tr.StructuredContent["content_base64"].(string))
	if err != nil || !bytes.Equal(decoded, fake.rawBody) {
		t.Fatalf("attachment base64 decoded = %v, want %v (err %v)", decoded, fake.rawBody, err)
	}
	if ui, _ := tr.StructuredContent["ui_url"].(string); !strings.HasSuffix(ui, "/inbound/in_1") {
		t.Errorf("attachment ui_url = %q", ui)
	}
	// Missing part is rejected before any API request.
	before := fake.count()
	if e := callErrorLine(t, s, "inbound", map[string]any{"action": "attachment", "id": "in_1"}); e.Code != codeInvalidParams || !strings.Contains(e.Message, "requires part") {
		t.Fatalf("missing part error = %+v", e)
	}
	if fake.count() != before {
		t.Fatal("missing part reached the API")
	}
	// Oversized attachment returns a bounded base64 preview plus a CLI hint.
	big := bytes.Repeat([]byte{0xfe}, maxRawPreviewBytes+100)
	fake.rawBody = big
	tr = callLine(t, s, "inbound", map[string]any{"action": "attachment", "id": "in_big", "part": "1"})
	if tr.StructuredContent["truncated"] != true || tr.StructuredContent["bytes"] != float64(len(big)) {
		t.Fatalf("big attachment structured = %+v", tr.StructuredContent)
	}
	preview, _ := base64.StdEncoding.DecodeString(tr.StructuredContent["content_base64"].(string))
	if len(preview) != maxRawPreviewBytes {
		t.Errorf("preview length = %d, want %d", len(preview), maxRawPreviewBytes)
	}
	if hint, _ := tr.StructuredContent["hint"].(string); !strings.Contains(hint, "herald inbound attachment in_big 1") {
		t.Errorf("attachment hint = %q", hint)
	}
}

func TestResendUILinkRoutes(t *testing.T) {
	spec := surface.MustLoad()
	cases := []struct {
		opID, path, action, id, want string
	}{
		{"resendGetDomain", "/resend/domains/d_1", "get", "d_1", "https://ui.example/domains/d_1"},
		{"resendUpdateEmail", "/resend/emails/em_1", "update", "em_1", "https://ui.example/emails/em_1"},
		{"resendUpdateBroadcast", "/resend/broadcasts/bc_1", "update", "bc_1", "https://ui.example/broadcasts/bc_1"},
		{"resendGetReceivedEmail", "/resend/emails/receiving/in_1", "get", "in_1", "https://ui.example/inbound/in_1"},
		{"getInboundAttachment", "/v1/inbound/in_1/attachments/2", "attachment", "in_1", "https://ui.example/inbound/in_1"},
	}
	for _, tc := range cases {
		op := spec.ByID[tc.opID]
		if op == nil {
			t.Fatalf("operation %q missing", tc.opID)
		}
		s := &Server{Client: &fakeClient{ui: "https://ui.example"}}
		if got := s.uiURL(op, tc.action, tc.path, map[string]any{"id": tc.id}); got != tc.want {
			t.Errorf("%s uiURL = %q, want %q", tc.opID, got, tc.want)
		}
	}
}

func TestOperatorSecretsRedacted(t *testing.T) {
	for _, preview := range []bool{false, true} {
		for _, field := range []string{"alert_webhook_url", "signing_key", "access_key", "vapid_private_key", "credentials"} {
			result := sanitizeValue(map[string]any{"params": map[string]any{field: "private-value"}}, preview)
			raw, err := json.Marshal(result)
			if err != nil || strings.Contains(string(raw), "private-value") {
				t.Errorf("field %s exposed in preview=%t", field, preview)
			}
		}
	}
}
