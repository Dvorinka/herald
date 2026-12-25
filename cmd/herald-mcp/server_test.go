package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeHerald records what tools/call forwarded and answers with a canned
// body, so tests assert the exact method/path/query/headers/body herald
// would see without a real server or network beyond loopback.
type fakeHerald struct {
	status int
	body   string

	requests []fakeRequest
}

type fakeRequest struct {
	Method         string
	RequestURI     string
	Path           string
	Query          string
	Authorization  string
	Project        string
	IdempotencyKey string
	ContentType    string
	Body           string
}

func newFakeHerald(status int, body string) (*fakeHerald, *httptest.Server) {
	f := &fakeHerald{status: status, body: body}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.requests = append(f.requests, fakeRequest{
			Method:         r.Method,
			RequestURI:     r.RequestURI,
			Path:           r.URL.Path,
			Query:          r.URL.RawQuery,
			Authorization:  r.Header.Get("Authorization"),
			Project:        r.Header.Get("Herald-Project"),
			IdempotencyKey: r.Header.Get("Idempotency-Key"),
			ContentType:    r.Header.Get("Content-Type"),
			Body:           string(b),
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(f.body))
	}))
	return f, srv
}

func testConfig(base string) config {
	return config{baseURL: base, apiKey: "hk_live_testkey", project: "acme"}
}

// runSession feeds newline-delimited requests to a server over the fake and
// returns the raw response lines.
func runSession(t *testing.T, cfg config, input string) string {
	t.Helper()
	var out strings.Builder
	s := &server{client: newHeraldClient(cfg), stdin: strings.NewReader(input), stdout: &out}
	if err := s.serve(context.Background()); err != nil {
		t.Fatalf("serve: %v", err)
	}
	return out.String()
}

type rpcLine struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func parseLines(t *testing.T, out string) []rpcLine {
	t.Helper()
	var lines []rpcLine
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		var rl rpcLine
		if err := json.Unmarshal([]byte(l), &rl); err != nil {
			t.Fatalf("response line is not JSON: %q: %v", l, err)
		}
		lines = append(lines, rl)
	}
	return lines
}

type toolResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent json.RawMessage `json:"structuredContent"`
	IsError           bool            `json:"isError"`
}

func mustToolResult(t *testing.T, line rpcLine) toolResult {
	t.Helper()
	if line.Error != nil {
		t.Fatalf("expected tool result, got JSON-RPC error %d: %s", line.Error.Code, line.Error.Message)
	}
	var tr toolResult
	if err := json.Unmarshal(line.Result, &tr); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	return tr
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
		check   func(t *testing.T, c config)
	}{
		{
			name:    "missing key is fatal",
			env:     map[string]string{},
			wantErr: "HERALD_API_KEY is not set",
		},
		{
			name: "defaults",
			env:  map[string]string{"HERALD_API_KEY": "hk_live_x"},
			check: func(t *testing.T, c config) {
				if c.baseURL != "http://127.0.0.1:8080" {
					t.Errorf("baseURL = %q, want default", c.baseURL)
				}
				if c.project != "" {
					t.Errorf("project = %q, want empty", c.project)
				}
				if c.maxRawBytes != defaultMaxRawBytes {
					t.Errorf("maxRawBytes = %d, want %d", c.maxRawBytes, defaultMaxRawBytes)
				}
			},
		},
		{
			name: "base url trailing slash trimmed, project kept",
			env:  map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_BASE_URL": "https://mail.example.com/", "HERALD_PROJECT": "acme"},
			check: func(t *testing.T, c config) {
				if c.baseURL != "https://mail.example.com" {
					t.Errorf("baseURL = %q", c.baseURL)
				}
				if c.project != "acme" {
					t.Errorf("project = %q", c.project)
				}
			},
		},
		{
			name: "HERALD_API_URL fallback like herald send",
			env:  map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_API_URL": "http://localhost:9090"},
			check: func(t *testing.T, c config) {
				if c.baseURL != "http://localhost:9090" {
					t.Errorf("baseURL = %q", c.baseURL)
				}
			},
		},
		{
			name: "HERALD_MCP_MAX_RAW_BYTES custom",
			env:  map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_MCP_MAX_RAW_BYTES": "52428800"},
			check: func(t *testing.T, c config) {
				if c.maxRawBytes != 52428800 {
					t.Errorf("maxRawBytes = %d, want 52428800", c.maxRawBytes)
				}
			},
		},
		{
			name:    "invalid HERALD_MCP_MAX_RAW_BYTES non-int",
			env:     map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_MCP_MAX_RAW_BYTES": "abc"},
			wantErr: "HERALD_MCP_MAX_RAW_BYTES",
		},
		{
			name:    "invalid HERALD_MCP_MAX_RAW_BYTES non-positive",
			env:     map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_MCP_MAX_RAW_BYTES": "0"},
			wantErr: "HERALD_MCP_MAX_RAW_BYTES",
		},
		{
			name:    "invalid base url",
			env:     map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_BASE_URL": "ftp://x"},
			wantErr: "HERALD_BASE_URL",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadConfig(env(tc.env))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadConfig: %v", err)
			}
			tc.check(t, c)
		})
	}
}

func TestRunMissingKeyFailsBeforeReadingStdin(t *testing.T) {
	var out, errOut strings.Builder
	err := run(context.Background(),
		func(k string) string { return "" },
		strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\"}\n"),
		&out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "HERALD_API_KEY") {
		t.Fatalf("err = %v, want missing-key error", err)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want no protocol output on startup failure", out.String())
	}
}

func TestInitializeNegotiates(t *testing.T) {
	tests := []struct {
		name   string
		params string
		want   string
	}{
		{"echoes supported 2024-11-05", `"protocolVersion":"2024-11-05"`, "2024-11-05"},
		{"echoes supported 2025-03-26", `"protocolVersion":"2025-03-26"`, "2025-03-26"},
		{"echoes latest", `"protocolVersion":"2025-06-18"`, "2025-06-18"},
		{"unknown future version advertises latest", `"protocolVersion":"2030-01-01"`, "2025-06-18"},
		{"no version advertises latest", ``, "2025-06-18"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			params := "{}"
			if tc.params != "" {
				params = "{" + tc.params + `,"capabilities":{},"clientInfo":{"name":"test","version":"1"}}`
			}
			input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":` + params + "}\n" +
				`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"
			// No server behind tools/list is needed: initialize never calls the API.
			out := runSession(t, testConfig("http://127.0.0.1:1"), input)
			lines := parseLines(t, out)
			if len(lines) != 1 {
				t.Fatalf("got %d responses, want 1 (notification must not be answered): %q", len(lines), out)
			}
			var res struct {
				ProtocolVersion string `json:"protocolVersion"`
				ServerInfo      struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"serverInfo"`
				Capabilities map[string]any `json:"capabilities"`
			}
			if lines[0].Error != nil {
				t.Fatalf("initialize error: %+v", lines[0].Error)
			}
			if err := json.Unmarshal(lines[0].Result, &res); err != nil {
				t.Fatalf("decode initialize result: %v", err)
			}
			if res.ProtocolVersion != tc.want {
				t.Errorf("protocolVersion = %q, want %q", res.ProtocolVersion, tc.want)
			}
			if res.ServerInfo.Name != "herald-mcp" {
				t.Errorf("serverInfo.name = %q, want herald-mcp", res.ServerInfo.Name)
			}
			if _, ok := res.Capabilities["tools"]; !ok {
				t.Errorf("capabilities missing tools: %v", res.Capabilities)
			}
		})
	}
}

func TestPingAndUnknownMethod(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":"p1","method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"nope/nope"}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{}}`,
		`not json at all`,
	}, "\n") + "\n"
	out := runSession(t, testConfig("http://127.0.0.1:1"), input)
	lines := parseLines(t, out)
	if len(lines) != 3 {
		t.Fatalf("got %d responses (ping, unknown method, parse error), want 3: %q", len(lines), out)
	}
	if string(lines[0].Result) != "{}" {
		t.Errorf("ping result = %s, want {}", lines[0].Result)
	}
	if string(lines[0].ID) != `"p1"` {
		t.Errorf("ping id echoed = %s", lines[0].ID)
	}
	if lines[1].Error == nil || lines[1].Error.Code != -32601 {
		t.Errorf("unknown method error = %+v, want -32601", lines[1].Error)
	}
	if lines[2].Error == nil || lines[2].Error.Code != -32700 {
		t.Errorf("malformed line error = %+v, want -32700 parse error, server must survive it", lines[2].Error)
	}
}

func TestToolsList(t *testing.T) {
	out := runSession(t, testConfig("http://127.0.0.1:1"),
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\",\"params\":{}}\n")
	lines := parseLines(t, out)
	if len(lines) != 1 || lines[0].Error != nil {
		t.Fatalf("tools/list failed: %s", out)
	}
	var res struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			InputSchema struct {
				Type       json.RawMessage            `json:"type"`
				Properties map[string]json.RawMessage `json:"properties"`
				Required   []string                   `json:"required"`
			} `json:"inputSchema"`
			Annotations struct {
				ReadOnlyHint bool `json:"readOnlyHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(lines[0].Result, &res); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	want := map[string]bool{
		"list_emails": true, "get_email": true, "list_inbound": true, "get_inbound": true,
		"list_events": true, "list_domains": true, "list_suppressions": true, "send_email": true,
		"cancel_email": true, "resend_email": true, "get_inbound_raw": true, "reprocess_inbound": true,
		"list_inbound_routes": true, "test_inbound_route": true, "create_domain": true,
		"get_domain_records": true, "verify_domain": true, "get_domain_health_history": true,
		"add_suppression": true, "remove_suppression": true, "list_webhooks": true,
		"list_webhook_deliveries": true, "replay_webhook_delivery": true, "list_templates": true,
		"preview_template": true, "list_contacts": true, "list_broadcasts": true,
		"get_stats": true, "get_audit_log": true, "search": true, "list_sms": true,
		"send_sms": true, "list_sms_inbound": true, "get_sms": true, "cancel_sms": true,
		"resend_sms": true, "list_sms_senders": true, "list_sms_conversations": true,
		"get_sms_conversation": true, "list_push_messages": true, "send_push": true,
		"list_inbound_addresses": true, "get_inbound_address": true, "create_inbound_address": true, "delete_inbound_address": true,
		"list_sms_templates": true, "get_sms_template": true, "create_sms_template": true,
		"update_sms_template": true, "delete_sms_template": true, "preview_sms_template": true,
		"send_sms_batch": true, "lookup_sms_number": true, "list_sms_broadcasts": true,
		"get_sms_broadcast": true, "create_sms_broadcast": true, "send_sms_broadcast": true,
		"cancel_sms_broadcast": true, "delete_sms_broadcast": true, "get_instance_posture": true,
		"list_verifications": true, "get_verification": true, "create_verification": true, "check_verification": true, "cancel_verification": true,
		"list_voice_senders": true, "create_voice_call": true, "list_voice_calls": true,
		"get_voice_call": true, "cancel_voice_call": true, "list_voice_inbound": true,
	}
	wantReadOnly := map[string]bool{
		"list_emails": true, "get_email": true, "list_inbound": true, "get_inbound": true,
		"get_inbound_raw": true, "list_inbound_routes": true, "test_inbound_route": true,
		"list_events": true, "list_domains": true, "get_domain_records": true,
		"get_domain_health_history": true, "list_suppressions": true, "list_webhooks": true,
		"list_webhook_deliveries": true, "list_templates": true, "preview_template": true,
		"list_contacts": true, "list_broadcasts": true, "get_stats": true, "get_instance_posture": true, "get_audit_log": true,
		"search": true, "list_sms": true, "list_sms_inbound": true, "get_sms": true,
		"list_sms_senders": true, "list_sms_conversations": true, "get_sms_conversation": true,
		"list_push_messages":     true,
		"list_inbound_addresses": true, "get_inbound_address": true,
		"list_sms_templates": true, "get_sms_template": true, "preview_sms_template": true,
		"lookup_sms_number": true, "list_sms_broadcasts": true, "get_sms_broadcast": true,
		"list_verifications": true, "get_verification": true,
		"list_voice_senders": true, "list_voice_calls": true, "get_voice_call": true, "list_voice_inbound": true,
	}
	if len(res.Tools) != len(want) {
		t.Fatalf("got %d tools, want %d", len(res.Tools), len(want))
	}
	byName := map[string]int{}
	for i, tool := range res.Tools {
		if !want[tool.Name] {
			t.Errorf("unexpected tool %q", tool.Name)
		}
		byName[tool.Name] = i
		if string(tool.InputSchema.Type) != `"object"` {
			t.Errorf("%s inputSchema.type = %s, want object", tool.Name, tool.InputSchema.Type)
		}
		if tool.Description == "" {
			t.Errorf("%s has no description", tool.Name)
		}
		wantRO := wantReadOnly[tool.Name]
		if tool.Annotations.ReadOnlyHint != wantRO {
			t.Errorf("%s readOnlyHint = %v, want %v", tool.Name, tool.Annotations.ReadOnlyHint, wantRO)
		}
	}
	for name := range want {
		if _, ok := byName[name]; !ok {
			t.Errorf("missing tool %q", name)
		}
	}
	// Required fields mirror the API contract.
	for _, tc := range []struct {
		tool string
		want []string
	}{
		{"get_email", []string{"id"}},
		{"get_inbound", []string{"id"}},
		{"send_email", []string{"from", "to"}}, // subject is required only without template_id
		{"search", []string{"q"}},
		{"send_push", []string{"subscription_id", "title", "body"}},
		{"add_suppression", []string{"reason"}},
	} {
		got := res.Tools[byName[tc.tool]].InputSchema.Required
		for _, r := range tc.want {
			found := false
			for _, g := range got {
				if g == r {
					found = true
				}
			}
			if !found {
				t.Errorf("%s required = %v, want containing %q", tc.tool, got, r)
			}
		}
	}
	// list_emails status enum mirrors the API enum, including in_flight.
	rawStatus := res.Tools[byName["list_emails"]].InputSchema.Properties["status"]
	for _, v := range []string{`"sent"`, `"in_flight"`, `"bounced"`} {
		if !strings.Contains(string(rawStatus), v) {
			t.Errorf("list_emails status schema %s missing %s", rawStatus, v)
		}
	}
	// send_email recipients are a string array of 1..50 per SendEmailRequest.
	rawTo := string(res.Tools[byName["send_email"]].InputSchema.Properties["to"])
	if !strings.Contains(rawTo, `"array"`) || !strings.Contains(rawTo, `"string"`) {
		t.Errorf("send_email to schema = %s, want string array", rawTo)
	}
}

func TestToolsCallListEmails(t *testing.T) {
	fake, srv := newFakeHerald(200, `{"data":[{"id":"em_1","status":"sent"}],"next_cursor":"cur_2"}`)
	defer srv.Close()
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_emails","arguments":{"status":"sent","q":"acme","limit":10,"cursor":"cur_1"}}}` + "\n"
	out := runSession(t, testConfig(srv.URL), input)
	lines := parseLines(t, out)
	if len(lines) != 1 {
		t.Fatalf("got %d responses: %q", len(lines), out)
	}
	tr := mustToolResult(t, lines[0])
	if tr.IsError {
		t.Fatalf("unexpected tool error: %+v", tr.Content)
	}
	if len(fake.requests) != 1 {
		t.Fatalf("fake saw %d requests, want 1", len(fake.requests))
	}
	r := fake.requests[0]
	if r.Method != "GET" || r.Path != "/v1/emails" {
		t.Errorf("request = %s %s, want GET /v1/emails", r.Method, r.Path)
	}
	for _, kv := range []string{"status=sent", "q=acme", "limit=10", "cursor=cur_1"} {
		if !strings.Contains(r.Query, kv) {
			t.Errorf("query %q missing %q", r.Query, kv)
		}
	}
	if r.Authorization != "Bearer hk_live_testkey" {
		t.Errorf("Authorization = %q", r.Authorization)
	}
	if r.Project != "acme" {
		t.Errorf("Herald-Project = %q, want acme (from HERALD_PROJECT)", r.Project)
	}
	if len(tr.Content) != 1 || !strings.Contains(tr.Content[0].Text, "1 item(s)") || !strings.Contains(tr.Content[0].Text, "next_cursor=cur_2") {
		t.Errorf("text summary = %+v", tr.Content)
	}
	var structured struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(tr.StructuredContent, &structured); err != nil || len(structured.Data) != 1 || structured.Data[0].ID != "em_1" {
		t.Errorf("structuredContent = %s (err %v)", tr.StructuredContent, err)
	}
}

func TestToolsCallSendEmail(t *testing.T) {
	fake, srv := newFakeHerald(202, `{"id":"em_9","status":"queued"}`)
	defer srv.Close()
	call := `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"send_email","arguments":{"from":"Billing <billing@mail.acme.test>","to":["a@b.co","c@d.co"],"subject":"Hi","text":"hello","html":"<p>hello</p>"}}}`
	input := fmt.Sprintf(call, 1) + "\n" + fmt.Sprintf(call, 2) + "\n"
	out := runSession(t, testConfig(srv.URL), input)
	lines := parseLines(t, out)
	if len(lines) != 2 {
		t.Fatalf("got %d responses: %q", len(lines), out)
	}
	for i, line := range lines {
		tr := mustToolResult(t, line)
		if tr.IsError {
			t.Fatalf("call %d isError: %+v", i, tr.Content)
		}
		if len(tr.Content) != 1 || tr.Content[0].Text != "em_9 queued" {
			t.Errorf("call %d summary = %+v, want \"em_9 queued\"", i, tr.Content)
		}
	}
	if len(fake.requests) != 2 {
		t.Fatalf("fake saw %d requests, want 2", len(fake.requests))
	}
	for i, r := range fake.requests {
		if r.Method != "POST" || r.Path != "/v1/emails" {
			t.Errorf("request %d = %s %s, want POST /v1/emails", i, r.Method, r.Path)
		}
		if r.ContentType != "application/json" {
			t.Errorf("request %d Content-Type = %q", i, r.ContentType)
		}
		if r.IdempotencyKey == "" {
			t.Errorf("request %d has no Idempotency-Key", i)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
			t.Fatalf("request %d body not JSON: %v", i, err)
		}
		if body["from"] != "Billing <billing@mail.acme.test>" || body["subject"] != "Hi" || body["text"] != "hello" || body["html"] != "<p>hello</p>" {
			t.Errorf("request %d body = %v", i, body)
		}
		to, _ := body["to"].([]any)
		if len(to) != 2 || to[0] != "a@b.co" || to[1] != "c@d.co" {
			t.Errorf("request %d to = %v", i, body["to"])
		}
		if _, invented := body["cc"]; invented {
			t.Errorf("request %d body carries unadvertised field cc: %v", i, body)
		}
	}
	if fake.requests[0].IdempotencyKey == fake.requests[1].IdempotencyKey {
		t.Errorf("Idempotency-Key reused across calls: %q", fake.requests[0].IdempotencyKey)
	}
}

func TestToolsCallRemainingReads(t *testing.T) {
	tests := []struct {
		name     string
		args     string
		method   string
		path     string
		queryHas []string
	}{
		{"get_email", `{"id":"em_a/b"}`, "GET", "/v1/emails/em_a/b", nil},
		{"list_inbound", `{"status":"received","q":"x","limit":5,"cursor":"c1","wait":30}`, "GET", "/v1/inbound", []string{"status=received", "q=x", "limit=5", "cursor=c1", "wait=30"}},
		{"get_inbound", `{"id":"in_1"}`, "GET", "/v1/inbound/in_1", nil},
		{"list_events", `{"type":"email.*","subject_id":"em_1","limit":3}`, "GET", "/v1/events", []string{"subject_id=em_1", "limit=3"}},
		{"list_domains", `{}`, "GET", "/v1/domains", nil},
		{"list_suppressions", `{"type":"bounce","q":"spam","limit":7}`, "GET", "/v1/suppressions", []string{"type=bounce", "q=spam", "limit=7"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake, srv := newFakeHerald(200, `{"id":"one_1","status":"parsed"}`)
			defer srv.Close()
			input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.name + `","arguments":` + tc.args + `}}` + "\n"
			out := runSession(t, testConfig(srv.URL), input)
			lines := parseLines(t, out)
			if len(lines) != 1 {
				t.Fatalf("got %d responses: %q", len(lines), out)
			}
			tr := mustToolResult(t, lines[0])
			if tr.IsError {
				t.Fatalf("isError: %+v", tr.Content)
			}
			if len(fake.requests) != 1 {
				t.Fatalf("fake saw %d requests", len(fake.requests))
			}
			r := fake.requests[0]
			if r.Method != tc.method || r.Path != tc.path {
				t.Errorf("request = %s %s (uri %s), want %s %s", r.Method, r.Path, r.RequestURI, tc.method, tc.path)
			}
			// The escaped slash in the id must survive as %2F on the wire,
			// not become an extra path segment.
			if tc.name == "get_email" && !strings.Contains(r.RequestURI, "em_a%2Fb") {
				t.Errorf("RequestURI = %s, want em_a%%2Fb escaped id", r.RequestURI)
			}
			for _, kv := range tc.queryHas {
				if !strings.Contains(r.Query, kv) {
					t.Errorf("query %q missing %q", r.Query, kv)
				}
			}
			if tc.name == "list_events" && !strings.Contains(r.Query, "type=email.") {
				t.Errorf("query %q missing type filter", r.Query)
			}
		})
	}
}

func TestToolsCallWithoutProjectOmitsHeader(t *testing.T) {
	fake, srv := newFakeHerald(200, `{"data":[]}`)
	defer srv.Close()
	cfg := config{baseURL: srv.URL, apiKey: "hk_live_testkey"}
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_domains","arguments":{}}}` + "\n"
	out := runSession(t, cfg, input)
	lines := parseLines(t, out)
	mustToolResult(t, lines[0])
	if len(fake.requests) != 1 || fake.requests[0].Project != "" {
		t.Fatalf("Herald-Project must be omitted without HERALD_PROJECT, got %+v", fake.requests)
	}
}

func TestUpstreamErrorBecomesToolError(t *testing.T) {
	_, srv := newFakeHerald(403, `{"error":{"code":"forbidden","message":"This API key does not have the read scope.","request_id":"req_1"}}`)
	defer srv.Close()
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_emails","arguments":{}}}` + "\n"
	out := runSession(t, testConfig(srv.URL), input)
	lines := parseLines(t, out)
	if len(lines) != 1 {
		t.Fatalf("got %d responses: %q", len(lines), out)
	}
	if lines[0].Error != nil {
		t.Fatalf("upstream 4xx must be a tool result, not a JSON-RPC error: %+v", lines[0].Error)
	}
	tr := mustToolResult(t, lines[0])
	if !tr.IsError {
		t.Fatalf("isError = false, want true: %+v", tr)
	}
	text := tr.Content[0].Text
	for _, want := range []string{"403", "forbidden", "read scope", "req_1"} {
		if !strings.Contains(text, want) {
			t.Errorf("tool error text %q missing %q", text, want)
		}
	}
}

func TestNonJSONSuccessBecomesToolError(t *testing.T) {
	// Whatever is on the base URL is not the herald API (e.g. a dashboard
	// SPA answering 200 HTML): that must be a tool error, not a result
	// carrying a page of HTML to the model.
	_, srv := newFakeHerald(200, "<!doctype html><html><body>dashboard</body></html>")
	defer srv.Close()
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_domains","arguments":{}}}` + "\n"
	out := runSession(t, testConfig(srv.URL), input)
	lines := parseLines(t, out)
	tr := mustToolResult(t, lines[0])
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "non-JSON") {
		t.Errorf("want non-JSON tool error, got %+v", tr)
	}
}

func TestUpstreamUnreachableBecomesToolError(t *testing.T) {
	dead, srv := newFakeHerald(200, `{}`)
	url := srv.URL
	srv.Close() // nothing listening now; loopback only
	_ = dead
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_domains","arguments":{}}}` + "\n"
	out := runSession(t, testConfig(url), input)
	lines := parseLines(t, out)
	tr := mustToolResult(t, lines[0])
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "is herald serving at") {
		t.Errorf("want clean unreachable tool error, got %+v", tr)
	}
	if strings.Contains(tr.Content[0].Text, "hk_live_testkey") {
		t.Errorf("tool error leaks the API key: %q", tr.Content[0].Text)
	}
}

func TestToolsCallArgumentErrors(t *testing.T) {
	tests := []struct {
		name   string
		params string
	}{
		{"unknown tool", `{"name":"nope","arguments":{}}`},
		{"missing id", `{"name":"get_email","arguments":{}}`},
		{"limit out of range", `{"name":"list_emails","arguments":{"limit":0}}`},
		{"limit wrong type", `{"name":"list_emails","arguments":{"limit":"ten"}}`},
		{"send without body", `{"name":"send_email","arguments":{"from":"a@b.co","to":["c@d.co"],"subject":"Hi"}}`},
		{"send without recipient", `{"name":"send_email","arguments":{"from":"a@b.co","to":[],"subject":"Hi","text":"x"}}`},
		{"send template with html", `{"name":"send_email","arguments":{"from":"a@b.co","to":["c@d.co"],"template_id":"t_1","html":"<p>x</p>"}}`},
		{"send variables without template", `{"name":"send_email","arguments":{"from":"a@b.co","to":["c@d.co"],"subject":"Hi","text":"x","variables":{"n":"v"}}}`},
		{"search without q", `{"name":"search","arguments":{}}`},
		{"send_sms without body", `{"name":"send_sms","arguments":{"to":"+1000"}}`},
		{"send_sms without recipient", `{"name":"send_sms","arguments":{"body":"hi"}}`},
		{"send_push missing title", `{"name":"send_push","arguments":{"subscription_id":"ps_1","body":"b"}}`},
		{"add_suppression without reason", `{"name":"add_suppression","arguments":{"address":"a@b.co"}}`},
		{"add_suppression without target", `{"name":"add_suppression","arguments":{"reason":"r"}}`},
		{"create_domain without name", `{"name":"create_domain","arguments":{}}`},
		{"test route without recipients", `{"name":"test_inbound_route","arguments":{}}`},
		{"create_inbound_address without target", `{"name":"create_inbound_address","arguments":{}}`},
		{"create_inbound_address bad expires_in", `{"name":"create_inbound_address","arguments":{"domain":"in.acme.test","expires_in":0}}`},
		{"cancel without id", `{"name":"cancel_email","arguments":{}}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake, srv := newFakeHerald(200, `{}`)
			defer srv.Close()
			input := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":` + tc.params + `}` + "\n"
			out := runSession(t, testConfig(srv.URL), input)
			lines := parseLines(t, out)
			if len(lines) != 1 || lines[0].Error == nil || lines[0].Error.Code != -32602 {
				t.Fatalf("want one -32602 response, got %q", out)
			}
			if len(fake.requests) != 0 {
				t.Errorf("invalid call still reached herald: %+v", fake.requests)
			}
		})
	}
}

func TestToolsCallExpanded(t *testing.T) {
	tests := []struct {
		name     string
		args     string
		method   string
		path     string
		queryHas []string
		bodyHas  []string
	}{
		{"cancel_email", `{"id":"em_1"}`, "POST", "/v1/emails/em_1/cancel", nil, nil},
		{"resend_email", `{"id":"em_1"}`, "POST", "/v1/emails/em_1/resend", nil, nil},
		{"reprocess_inbound", `{"id":"in_1"}`, "POST", "/v1/inbound/in_1/reprocess", nil, nil},
		{"list_inbound_routes", `{}`, "GET", "/v1/inbound-routes", nil, nil},
		{"list_inbound_addresses", `{}`, "GET", "/v1/inbound-addresses", nil, nil},
		{"get_inbound_address", `{"id":"in_a_1"}`, "GET", "/v1/inbound-addresses/in_a_1", nil, nil},
		{"create_inbound_address", `{"domain":"in.acme.test","expires_in":3600}`, "POST", "/v1/inbound-addresses", nil, []string{`"domain":"in.acme.test"`, `"expires_in":3600`}},
		{"delete_inbound_address", `{"id":"in_a_1"}`, "DELETE", "/v1/inbound-addresses/in_a_1", nil, nil},
		{"test_inbound_route", `{"recipients":["a@b.co"],"subject":"hi"}`, "POST", "/v1/inbound-routes/test", nil, []string{`"recipients"`, `"subject"`}},
		{"create_domain", `{"name":"mail.acme.test","provider":"smtp"}`, "POST", "/v1/domains", nil, []string{`"name":"mail.acme.test"`, `"provider":"smtp"`}},
		{"get_domain_records", `{"id":"d_1"}`, "GET", "/v1/domains/d_1/records", nil, nil},
		{"verify_domain", `{"id":"d_1"}`, "POST", "/v1/domains/d_1/verify", nil, nil},
		{"get_domain_health_history", `{"id":"d_1","limit":5}`, "GET", "/v1/domains/d_1/health-history", []string{"limit=5"}, nil},
		{"add_suppression", `{"type":"sms","address":"+1000","reason":"opted out"}`, "POST", "/v1/suppressions", nil, []string{`"type":"sms"`, `"reason":"opted out"`}},
		{"remove_suppression", `{"id":"s_1"}`, "DELETE", "/v1/suppressions/s_1", nil, nil},
		{"list_webhooks", `{}`, "GET", "/v1/webhook-endpoints", nil, nil},
		{"list_webhook_deliveries", `{"id":"we_1","limit":3}`, "GET", "/v1/webhook-endpoints/we_1/deliveries", []string{"limit=3"}, nil},
		{"replay_webhook_delivery", `{"id":"wd_1"}`, "POST", "/v1/webhook-deliveries/wd_1/replay", nil, nil},
		{"list_templates", `{}`, "GET", "/v1/templates", nil, nil},
		{"preview_template", `{"id":"t_1","variables":{"name":"Ada"},"version":2}`, "POST", "/v1/templates/t_1/preview", nil, []string{`"version":2`}},
		{"list_contacts", `{"q":"ada","limit":9}`, "GET", "/v1/contacts", []string{"q=ada", "limit=9"}, nil},
		{"list_broadcasts", `{}`, "GET", "/v1/broadcasts", nil, nil},
		{"get_stats", `{"range":"7d","domain":"acme.test","group_by":"tag"}`, "GET", "/v1/stats", []string{"range=7d", "domain=acme.test", "group_by=tag"}, nil},
		{"get_audit_log", `{"type":"apikey.created","limit":4}`, "GET", "/v1/audit-log", []string{"type=apikey.created", "limit=4"}, nil},
		{"search", `{"q":"acme"}`, "GET", "/v1/search", []string{"q=acme"}, nil},
		{"list_sms", `{"status":"sent","limit":2}`, "GET", "/v1/sms/messages", []string{"status=sent", "limit=2"}, nil},
		{"get_sms", `{"id":"sms_1"}`, "GET", "/v1/sms/messages/sms_1", nil, nil},
		{"cancel_sms", `{"id":"sms_1"}`, "POST", "/v1/sms/messages/sms_1/cancel", nil, nil},
		{"resend_sms", `{"id":"sms_1"}`, "POST", "/v1/sms/messages/sms_1/resend", nil, nil},
		{"list_sms_senders", `{}`, "GET", "/v1/sms/senders", nil, nil},
		{"list_sms_conversations", `{"q":"420","limit":10}`, "GET", "/v1/sms/conversations", []string{"q=420", "limit=10"}, nil},
		{"get_sms_conversation", `{"number":"+14155550101","limit":25}`, "GET", "/v1/sms/conversations/+14155550101", []string{"limit=25"}, nil},
		{"send_sms", `{"to":"+1000","body":"hi","idempotency_key":"sms-k"}`, "POST", "/v1/sms/messages", nil, []string{`"body":"hi"`}},
		{"list_sms_inbound", `{"from_number":"+1000","wait":10}`, "GET", "/v1/sms/inbound", []string{"from_number=%2B1000", "wait=10"}, nil},
		{"list_push_messages", `{"status":"sent"}`, "GET", "/v1/push/messages", []string{"status=sent"}, nil},
		{"send_push", `{"subscription_id":"ps_1","title":"t","body":"b","url":"/inbox"}`, "POST", "/v1/push/messages", nil, []string{`"subscription_id":"ps_1"`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake, srv := newFakeHerald(200, `{"id":"x_1","status":"ok","data":[]}`)
			defer srv.Close()
			input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tc.name + `","arguments":` + tc.args + `}}` + "\n"
			out := runSession(t, testConfig(srv.URL), input)
			lines := parseLines(t, out)
			if len(lines) != 1 {
				t.Fatalf("got %d responses: %q", len(lines), out)
			}
			tr := mustToolResult(t, lines[0])
			if tr.IsError {
				t.Fatalf("isError: %+v", tr.Content)
			}
			if len(fake.requests) != 1 {
				t.Fatalf("fake saw %d requests", len(fake.requests))
			}
			r := fake.requests[0]
			if r.Method != tc.method || r.Path != tc.path {
				t.Errorf("request = %s %s, want %s %s", r.Method, r.Path, tc.method, tc.path)
			}
			for _, kv := range tc.queryHas {
				if !strings.Contains(r.Query, kv) {
					t.Errorf("query %q missing %q", r.Query, kv)
				}
			}
			for _, kv := range tc.bodyHas {
				if !strings.Contains(r.Body, kv) {
					t.Errorf("body %q missing %q", r.Body, kv)
				}
			}
			if r.Authorization != "Bearer hk_live_testkey" {
				t.Errorf("Authorization = %q", r.Authorization)
			}
		})
	}
}

func TestSendEmailTemplateAndExtras(t *testing.T) {
	fake, srv := newFakeHerald(202, `{"id":"em_9","status":"queued"}`)
	defer srv.Close()
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_email","arguments":{"from":"a@b.co","to":["c@d.co"],"template_id":"t_1","template_version":3,"variables":{"name":"Ada"},"cc":["x@y.co"],"reply_to":"r@x.co","scheduled_at":"2027-01-01T00:00:00Z","tags":{"kind":"welcome"},"topic_id":"topic_1","idempotency_key":"fixed-k"}}}` + "\n"
	out := runSession(t, testConfig(srv.URL), input)
	tr := mustToolResult(t, parseLines(t, out)[0])
	if tr.IsError {
		t.Fatalf("isError: %+v", tr.Content)
	}
	if len(fake.requests) != 1 {
		t.Fatalf("fake saw %d requests", len(fake.requests))
	}
	r := fake.requests[0]
	if r.IdempotencyKey != "fixed-k" {
		t.Errorf("Idempotency-Key = %q, want fixed-k", r.IdempotencyKey)
	}
	for _, kv := range []string{`"template_id":"t_1"`, `"template_version":3`, `"cc"`, `"reply_to":"r@x.co"`, `"scheduled_at":"2027-01-01T00:00:00Z"`, `"topic_id":"topic_1"`} {
		if !strings.Contains(r.Body, kv) {
			t.Errorf("body %q missing %q", r.Body, kv)
		}
	}
	if strings.Contains(r.Body, `"html"`) || strings.Contains(r.Body, `"text"`) {
		t.Errorf("template send must omit html/text: %q", r.Body)
	}
}

func TestOversizedResponseIsToolError(t *testing.T) {
	big := strings.Repeat("x", maxResponseBytes+1024)
	_, srv := newFakeHerald(200, big)
	defer srv.Close()
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_emails","arguments":{}}}` + "\n"
	out := runSession(t, testConfig(srv.URL), input)
	tr := mustToolResult(t, parseLines(t, out)[0])
	if !tr.IsError {
		t.Fatalf("isError=false, want explicit error for oversized body: %+v", tr)
	}
	text := ""
	if len(tr.Content) > 0 {
		text = tr.Content[0].Text
	}
	if !strings.Contains(text, "exceeds") {
		t.Fatalf("tool error text = %q, want exceeds", text)
	}
	// Raw downloads allow up to maxRawBytes (40 MiB default) so >10 MiB messages succeed.
	input2 := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_inbound_raw","arguments":{"id":"in_1"}}}` + "\n"
	out2 := runSession(t, testConfig(srv.URL), input2)
	tr2 := mustToolResult(t, parseLines(t, out2)[0])
	if tr2.IsError || len(tr2.Content) == 0 || len(tr2.Content[0].Text) != len(big) {
		t.Fatalf("raw >10 MiB under default maxRawBytes failed: isError=%v len=%d", tr2.IsError, len(tr2.Content[0].Text))
	}
	// Overflow above configured maxRawBytes must still fail explicitly.
	cfgSmall := testConfig(srv.URL)
	cfgSmall.maxRawBytes = 1024
	_, srvSmall := newFakeHerald(200, strings.Repeat("y", 2048))
	defer srvSmall.Close()
	cfgSmall.baseURL = srvSmall.URL
	out3 := runSession(t, cfgSmall, input2)
	tr3 := mustToolResult(t, parseLines(t, out3)[0])
	if !tr3.IsError || len(tr3.Content) == 0 || !strings.Contains(tr3.Content[0].Text, "exceeds 1024 bytes") {
		t.Fatalf("raw overflow want error with 'exceeds 1024 bytes', got %+v", tr3)
	}
}

func TestGetInboundRaw(t *testing.T) {
	_, srv := newFakeHerald(200, "From: a@b.co\r\nSubject: hi\r\n\r\nhello\r\n")
	defer srv.Close()
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_inbound_raw","arguments":{"id":"in_1"}}}` + "\n"
	out := runSession(t, testConfig(srv.URL), input)
	tr := mustToolResult(t, parseLines(t, out)[0])
	if tr.IsError || !strings.Contains(tr.Content[0].Text, "Subject: hi") {
		t.Fatalf("raw result = %+v", tr)
	}
	var structured map[string]any
	if err := json.Unmarshal(tr.StructuredContent, &structured); err != nil || structured["encoding"] != "utf-8" {
		t.Fatalf("structuredContent = %s err=%v", tr.StructuredContent, err)
	}
}
