package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

type mcpRPCResp struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func mcpPost(t *testing.T, r http.Handler, token, body string) (*httptest.ResponseRecorder, *mcpRPCResp) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Host = "mail.example.test"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var resp *mcpRPCResp
	if rec.Code == http.StatusOK && rec.Body.Len() > 0 {
		var rr mcpRPCResp
		if err := json.Unmarshal(rec.Body.Bytes(), &rr); err != nil {
			t.Fatalf("decode MCP response %q: %v", rec.Body.String(), err)
		}
		resp = &rr
	}
	return rec, resp
}

type mcpToolResp struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent map[string]any `json:"structuredContent"`
	IsError           bool           `json:"isError"`
	Untrusted         bool           `json:"untrusted"`
}

func mcpToolCall(t *testing.T, r http.Handler, token, name string, args map[string]any) mcpToolResp {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
	rec, resp := mcpPost(t, r, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+string(params)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /mcp status=%d body=%s", rec.Code, rec.Body)
	}
	if resp.Error != nil {
		t.Fatalf("tool call %s/%v JSON-RPC error %d: %s", name, args, resp.Error.Code, resp.Error.Message)
	}
	var tr mcpToolResp
	if err := json.Unmarshal(resp.Result, &tr); err != nil {
		t.Fatalf("decode tool result: %v", err)
	}
	return tr
}

func TestMCPStreamableHTTPAuthScopesTenantAndAudit(t *testing.T) {
	ctx := context.Background()
	d := deps(testdb.New(t))
	project, _, adminKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	adminKeyModel := adminKeyOf(t, d, project.ID, "First key")
	readKey, readPlain, err := d.Store.CreateAPIKey(ctx, project.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	testKey, testPlain, err := d.Store.CreateAPIKey(ctx, project.ID, "test-agent", []apikey.Scope{apikey.Admin}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin}); err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// Auth path: no token is 401, wrong token is 401, GET is 405.
	if rec, _ := mcpPost(t, r, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /mcp = %d %s", rec.Code, rec.Body)
	}
	if rec, _ := mcpPost(t, r, "hk_live_bogus", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad key /mcp = %d %s", rec.Code, rec.Body)
	}
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /mcp = %d, want 405", rec.Code)
	}

	// initialize returns protocol, capabilities, serverInfo and a session header.
	rec, resp := mcpPost(t, r, adminKey, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"1"}}}`)
	if rec.Code != http.StatusOK || resp == nil || resp.Error != nil {
		t.Fatalf("initialize = %d %s / %+v", rec.Code, rec.Body, resp)
	}
	if rec.Header().Get("Mcp-Session-Id") == "" {
		t.Error("initialize did not set Mcp-Session-Id")
	}
	var initRes struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
		ServerInfo      map[string]any `json:"serverInfo"`
	}
	if err := json.Unmarshal(resp.Result, &initRes); err != nil {
		t.Fatal(err)
	}
	if initRes.ProtocolVersion != "2025-06-18" || initRes.ServerInfo["name"] != "herald-mcp" {
		t.Fatalf("initialize result = %+v", initRes)
	}
	for _, capability := range []string{"tools", "resources", "prompts"} {
		if _, ok := initRes.Capabilities[capability]; !ok {
			t.Errorf("initialize capabilities missing %s", capability)
		}
	}
	// notifications/initialized returns 202 with no body.
	rec, _ = mcpPost(t, r, adminKey, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("notification response = %d %q, want 202 empty", rec.Code, rec.Body.String())
	}

	// tools/list advertises 20-40 canonical tools and hides legacy names.
	rec, resp = mcpPost(t, r, adminKey, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if rec.Code != http.StatusOK || resp.Error != nil {
		t.Fatalf("tools/list: %d %s", rec.Code, rec.Body)
	}
	var toolList struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &toolList); err != nil {
		t.Fatal(err)
	}
	if len(toolList.Tools) < 20 || len(toolList.Tools) > 40 {
		t.Fatalf("MCP advertises %d tools, want 20-40", len(toolList.Tools))
	}
	names := map[string]bool{}
	for _, tl := range toolList.Tools {
		names[tl.Name] = true
	}
	if names["list_emails"] || names["send_email"] {
		t.Fatalf("legacy tool names leaked into tools/list: %v", names)
	}
	if !names["emails"] || !names["domains"] || !names["inbound"] || !names["search"] {
		t.Fatalf("canonical tools missing: %v", names)
	}

	// Read token can read, cannot write, and last_mcp_at is stamped.
	tr := mcpToolCall(t, r, readPlain, "domains", map[string]any{"action": "list"})
	if tr.IsError {
		t.Fatalf("read-only domains list failed: %+v", tr.Content)
	}
	if tr.StructuredContent["data"] == nil {
		t.Fatalf("domains list structured = %+v", tr.StructuredContent)
	}
	tr = mcpToolCall(t, r, readPlain, "domains", map[string]any{"action": "create", "name": "denied.example.test", "confirm": true})
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "forbidden") {
		t.Fatalf("read-only create did not fail with forbidden: %+v", tr)
	}
	// A direct HTTP list with the admin key shows the read key's last_mcp_at.
	rec = jsonRequest(t, r, "GET", "/v1/api-keys", adminKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("api keys list: %d %s", rec.Code, rec.Body)
	}
	var keyList struct {
		Data []struct {
			ID        string  `json:"id"`
			LastMcpAt *string `json:"last_mcp_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &keyList); err != nil {
		t.Fatal(err)
	}
	var readSawTimestamp bool
	for _, k := range keyList.Data {
		if k.ID == readKey.ID {
			readSawTimestamp = k.LastMcpAt != nil && *k.LastMcpAt != ""
		}
	}
	if !readSawTimestamp {
		t.Fatalf("read key last_mcp_at not stamped: %+v", keyList.Data)
	}
	// The admin key was used for /mcp initialize above too.
	rec = jsonRequest(t, r, "GET", "/v1/api-keys", adminKey, nil, nil)
	json.Unmarshal(rec.Body.Bytes(), &keyList)
	for _, k := range keyList.Data {
		if k.ID == adminKeyModel.ID && (k.LastMcpAt == nil || *k.LastMcpAt == "") {
			t.Fatalf("admin key last_mcp_at not stamped")
		}
	}

	// Admin write through MCP works and is audited with the token identity.
	tr = mcpToolCall(t, r, adminKey, "domains", map[string]any{"action": "create", "name": "mcp.acme.test"})
	if tr.IsError {
		t.Fatalf("admin create domain via MCP failed: %+v", tr.Content)
	}
	domainID, _ := tr.StructuredContent["id"].(string)
	if domainID == "" {
		t.Fatalf("create domain result missing id: %+v", tr.StructuredContent)
	}
	// preview without confirm makes no change even for admin; confirm creates.
	tr = mcpToolCall(t, r, testPlain, "emails", map[string]any{"action": "send", "from": "a@mcp.acme.test", "to": []string{"b@example.test"}, "subject": "hi", "text": "hello"})
	if tr.IsError || tr.StructuredContent["preview"] != true {
		t.Fatalf("send without confirm should preview: %+v", tr)
	}
	tr = mcpToolCall(t, r, testPlain, "emails", map[string]any{"action": "send", "from": "a@mcp.acme.test", "to": []string{"b@example.test"}, "subject": "hi", "text": "hello", "confirm": true})
	if tr.IsError {
		t.Fatalf("confirmed send failed: %+v", tr.Content)
	}
	if !tr.Untrusted {
		t.Error("email result not marked untrusted")
	}
	emailID, _ := tr.StructuredContent["id"].(string)
	if emailID == "" {
		t.Fatalf("send result missing id: %+v", tr.StructuredContent)
	}
	ui, _ := tr.StructuredContent["ui_url"].(string)
	if !strings.HasPrefix(ui, "http://mail.example.test/emails") {
		t.Errorf("ui_url = %q, want host-based dashboard link", ui)
	}

	// Tenant isolation: globex creates a domain; acme cannot list or read it.
	globexKey := projectAndKeyNamed(t, d, "globex", "Globex")
	tr = mcpToolCall(t, r, globexKey, "domains", map[string]any{"action": "create", "name": "globex.test"})
	if tr.IsError {
		t.Fatalf("globex create failed: %+v", tr.Content)
	}
	globexDomain, _ := tr.StructuredContent["id"].(string)
	if globexDomain == "" {
		t.Fatalf("globex domain id missing")
	}
	tr = mcpToolCall(t, r, adminKey, "domains", map[string]any{"action": "list"})
	if tr.IsError {
		t.Fatalf("acme list failed: %+v", tr.Content)
	}
	listRaw, _ := json.Marshal(tr.StructuredContent["data"])
	if strings.Contains(string(listRaw), "globex.test") {
		t.Fatalf("cross-tenant domain leaked into acme list: %s", listRaw)
	}
	tr = mcpToolCall(t, r, adminKey, "domains", map[string]any{"action": "get", "id": globexDomain})
	if !tr.IsError || !strings.Contains(tr.Content[0].Text, "not_found") {
		t.Fatalf("cross-tenant domain get = %+v, want not_found tool error", tr)
	}
	// Asking for another project with Herald-Project fails at auth.
	params, _ := json.Marshal(map[string]any{"name": "domains", "arguments": map[string]any{"action": "list"}})
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":`+string(params)+`}`))
	req.Header.Set("Authorization", "Bearer "+adminKey)
	req.Header.Set("Herald-Project", "globex")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "project_mismatch") {
		t.Fatalf("cross-project header = %d %s, want 403 project_mismatch", rec.Code, rec.Body)
	}
	// Verify the acme send wrote an email.test event visible only to acme.
	tr = mcpToolCall(t, r, adminKey, "events", map[string]any{"action": "list", "subject_id": emailID})
	if tr.IsError {
		t.Fatalf("events list failed: %+v", tr.Content)
	}
	evRaw, _ := json.Marshal(tr.StructuredContent["data"])
	if !strings.Contains(string(evRaw), `"type":"email.test"`) {
		t.Fatalf("email.test event missing for %s: %s", emailID, evRaw)
	}

	// Audit log has agent.write rows with the token identity and request details.
	rec = jsonRequest(t, r, "GET", "/v1/audit-log?type=agent.write&limit=100", adminKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit log: %d %s", rec.Code, rec.Body)
	}
	var audit struct {
		Data []struct {
			Type          string         `json:"type"`
			ActorAPIKeyID *string        `json:"actor_api_key_id"`
			ActorUserName *string        `json:"actor_user_name"`
			Data          map[string]any `json:"data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &audit); err != nil {
		t.Fatal(err)
	}
	foundDomainWrite, foundEmailWrite := false, false
	for _, e := range audit.Data {
		if e.ActorAPIKeyID == nil {
			t.Errorf("agent.write has no actor_api_key_id: %+v", e)
			continue
		}
		if *e.ActorAPIKeyID != adminKeyModel.ID && *e.ActorAPIKeyID != readKey.ID && *e.ActorAPIKeyID != testKey.ID {
			t.Errorf("agent.write actor key id = %v, want a known acme key", *e.ActorAPIKeyID)
		}
		if e.ActorUserName != nil {
			t.Errorf("agent.write carried a user actor: %v", e.ActorUserName)
		}
		data, _ := json.Marshal(e.Data)
		if *e.ActorAPIKeyID == adminKeyModel.ID && strings.Contains(string(data), "herald-mcp/http") && strings.Contains(string(data), `"path":"/v1/domains"`) && strings.Contains(string(data), `"method":"POST"`) {
			foundDomainWrite = true
		}
		if *e.ActorAPIKeyID == testKey.ID && strings.Contains(string(data), "herald-mcp/http") && strings.Contains(string(data), `"path":"/v1/emails"`) {
			foundEmailWrite = true
		}
	}
	if !foundDomainWrite || !foundEmailWrite {
		t.Fatalf("agent.write rows missing expected MCP writes (domain=%v email=%v): %s", foundDomainWrite, foundEmailWrite, rec.Body)
	}
	// The audit view is project-scoped: globex admin sees only its own agent writes.
	rec = jsonRequest(t, r, "GET", "/v1/audit-log?type=agent.write", globexKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("globex audit: %d %s", rec.Code, rec.Body)
	}
	var globexAudit struct {
		Data []struct {
			ActorAPIKeyID *string `json:"actor_api_key_id"`
		} `json:"data"`
	}
	json.Unmarshal(rec.Body.Bytes(), &globexAudit)
	for _, e := range globexAudit.Data {
		if e.ActorAPIKeyID != nil && (*e.ActorAPIKeyID == adminKeyModel.ID || *e.ActorAPIKeyID == testKey.ID || *e.ActorAPIKeyID == readKey.ID) {
			t.Fatalf("acme agent audit row leaked into globex audit log")
		}
	}
}

func adminKeyOf(t *testing.T, d Deps, projectID, name string) struct{ ID string } {
	t.Helper()
	keys, err := d.Store.ListAPIKeys(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.Name == name {
			return struct{ ID string }{ID: k.ID}
		}
	}
	t.Fatalf("key %q not found", name)
	return struct{ ID string }{}
}

func projectAndKeyNamed(t *testing.T, d Deps, slug, name string) string {
	t.Helper()
	// Fetch the project id and mint a fresh admin key (no plaintext kept
	// from the earlier CreateProject call).
	var projectID string
	if err := d.DB.QueryRow(context.Background(), `SELECT id FROM projects WHERE slug = $1`, slug).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	_, plain, err := d.Store.CreateAPIKey(context.Background(), projectID, "globex-agent", []apikey.Scope{apikey.Admin}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

func TestMCPStreamableHTTPBadRequests(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	// Malformed JSON becomes a JSON-RPC parse error, not a crash.
	rec, resp := mcpPost(t, r, key, `not json`)
	if rec.Code != http.StatusOK || resp.Error == nil || resp.Error.Code != -32700 {
		t.Fatalf("malformed = %d %s", rec.Code, rec.Body)
	}
	// Batch rejected.
	rec, resp = mcpPost(t, r, key, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)
	if rec.Code != http.StatusOK || resp.Error == nil || resp.Error.Code != -32600 {
		t.Fatalf("batch = %d %s", rec.Code, rec.Body)
	}
	// Empty body -> 400 JSON-RPC error.
	rec, _ = mcpPost(t, r, key, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty body = %d", rec.Code)
	}
	// Unsupported content type -> 415.
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("content type = %d", rec.Code)
	}
	// Unknown tool is a JSON-RPC invalid params error.
	_, resp = mcpPost(t, r, key, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","arguments":{}}}`)
	if resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("unknown tool = %+v", resp)
	}
	// DELETE session returns 204.
	req = httptest.NewRequest(http.MethodDelete, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /mcp = %d", rec.Code)
	}
}
