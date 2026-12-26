package api

import (
	"bytes"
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

func TestMCPResponseWriterBounded(t *testing.T) {
	mw := &memoryResponseWriter{header: http.Header{}, limit: 1024}
	chunk := bytes.Repeat([]byte("x"), 256)
	for i := 0; i < 20; i++ {
		n, err := mw.Write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if mw.buf.Len() != 1024 || mw.buf.Cap() > 4096 || !mw.overflow {
		t.Fatalf("buffer len=%d cap=%d overflow=%v, want capped around 1024 and overflow true", mw.buf.Len(), mw.buf.Cap(), mw.overflow)
	}
	engine := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("z"), 4096))
	})
	c := &routerMCPClient{engine: engine, headers: http.Header{}, remoteAddr: "127.0.0.1:1", clientName: "herald-mcp/http"}
	_, body, err := c.do(context.Background(), http.MethodGet, "/v1/test", nil, nil, nil, 1024)
	if err == nil || !strings.Contains(err.Error(), "response exceeds 1024 bytes") {
		t.Fatalf("do err = %v, want response exceeds 1024 bytes", err)
	}
	if body != nil {
		t.Fatalf("overflow body = %d bytes, want nil", len(body))
	}
}

func paddedPingJSON(size int) string {
	prefix := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"`
	suffix := `"}}`
	return prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix
}

func TestMCPStreamableHTTPBodyLimitsAndMediaType(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	postRaw := func(ct, body string) (*httptest.ResponseRecorder, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var env map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		return rec, env
	}
	// Media type is parsed, not prefix-matched; JSON with parameters is valid.
	rec, env := postRaw("application/json; charset=utf-8", `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if rec.Code != http.StatusOK || env["error"] != nil {
		t.Fatalf("json+charset ping = %d %s", rec.Code, rec.Body)
	}
	for _, ct := range []string{"application/jsonx", "application/json-patch+json", "text/plain", "application/json; charset"} {
		rec, _ := postRaw(ct, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("Content-Type %q = %d, want 415", ct, rec.Code)
		}
	}
	// Exactly 2 MiB is accepted and executed.
	rec, env = postRaw("application/json", paddedPingJSON(2<<20))
	if rec.Code != http.StatusOK || env["error"] != nil {
		t.Fatalf("2 MiB ping = %d %s", rec.Code, rec.Body)
	}
	// 2 MiB + 1 whose first 2 MiB is valid JSON is rejected with 413 and never executed.
	rec, env = postRaw("application/json", paddedPingJSON(2<<20)+" ")
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("2 MiB+1 = %d %s, want 413", rec.Code, rec.Body)
	}
	errObj, _ := env["error"].(map[string]any)
	if errObj == nil || errObj["code"] != float64(-32600) {
		t.Fatalf("2 MiB+1 envelope = %s, want JSON-RPC -32600 error", rec.Body)
	}
	if _, hasResult := env["result"]; hasResult {
		t.Fatalf("oversized request executed: %s", rec.Body)
	}
}

func TestMCPStreamableHTTPRateAndTouchSingleConsumption(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	d := deps(pool)
	d.RateLimitKeyPerMinute = 10
	d.RateLimitProjectPerMinute = 10
	project, _, keyPlain, err := d.Store.CreateProject(ctx, "probe", "Probe", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.Store.ListAPIKeys(ctx, project.ID)
	if err != nil || len(rows) == 0 {
		t.Fatalf("list keys: %v %v", rows, err)
	}
	keyID := rows[0].ID
	for _, q := range []string{
		`CREATE TABLE mcp_touch_statements (n int)`,
		`INSERT INTO mcp_touch_statements VALUES (0)`,
		`CREATE FUNCTION mcp_touch_bump() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF current_query() LIKE '%last_mcp_at%' THEN UPDATE mcp_touch_statements SET n=n+1; END IF; RETURN NULL; END $$`,
		`CREATE TRIGGER mcp_touch_statements_trg AFTER UPDATE ON api_keys FOR EACH STATEMENT EXECUTE FUNCTION mcp_touch_bump()`,
	} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatalf("trigger setup %q: %v", q, err)
		}
	}
	r := New(d)
	reset := func() {
		if _, err := pool.Exec(ctx, `UPDATE mcp_touch_statements SET n=0`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO rate_limit_buckets(subject,tokens,updated_at) VALUES ($1,10,now()),($2,10,now())
			ON CONFLICT (subject) DO UPDATE SET tokens=10, updated_at=now()`, "key:"+keyID, "project:"+project.ID); err != nil {
			t.Fatal(err)
		}
	}
	measure := func(label, body string) (int, float64, float64) {
		reset()
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+keyPlain)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", label, rec.Code, rec.Body)
		}
		var touches int
		if err := pool.QueryRow(ctx, `SELECT n FROM mcp_touch_statements`).Scan(&touches); err != nil {
			t.Fatal(err)
		}
		var keyTokens, projTokens float64
		if err := pool.QueryRow(ctx, `SELECT tokens FROM rate_limit_buckets WHERE subject=$1`, "key:"+keyID).Scan(&keyTokens); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT tokens FROM rate_limit_buckets WHERE subject=$1`, "project:"+project.ID).Scan(&projTokens); err != nil {
			t.Fatal(err)
		}
		return touches, 10 - keyTokens, 10 - projTokens
	}
	for _, tc := range []struct{ name, body string }{
		{"ping local", `{"jsonrpc":"2.0","id":1,"method":"ping"}`},
		{"tools/list local", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
		{"routed tools/call", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"domains","arguments":{"action":"list"}}}`},
		{"openapi resource routed unauthenticated", `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"herald://openapi"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			touches, keyUsed, projUsed := measure(tc.name, tc.body)
			if touches != 1 {
				t.Errorf("touches = %d, want 1 (one /mcp request stamps last_mcp_at once)", touches)
			}
			if keyUsed < 0.85 || keyUsed > 1.05 {
				t.Errorf("key rate tokens consumed = %.3f, want 1", keyUsed)
			}
			if projUsed < 0.85 || projUsed > 1.05 {
				t.Errorf("project rate tokens consumed = %.3f, want 1", projUsed)
			}
		})
	}
}

func TestMCPStreamableHTTPDashboardSessionAndResendLimitation(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	boot, me, eb := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated || eb.Error.Code != "" {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	projects, _ := me["projects"].([]any)
	if len(projects) != 1 {
		t.Fatalf("bootstrap projects = %v", me["projects"])
	}
	slug, _ := projects[0].(map[string]any)["slug"].(string)
	postSession := func(body string) (*httptest.ResponseRecorder, *mcpRPCResp) {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Host = "mail.example.test"
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: cookie})
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
		req.Header.Set("X-Herald-CSRF", csrf)
		req.Header.Set("Herald-Project", slug)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var resp *mcpRPCResp
		if rec.Code == http.StatusOK && rec.Body.Len() > 0 {
			var rr mcpRPCResp
			if err := json.Unmarshal(rec.Body.Bytes(), &rr); err != nil {
				t.Fatalf("decode session MCP response %q: %v", rec.Body.String(), err)
			}
			resp = &rr
		}
		return rec, resp
	}
	sessionTool := func(name string, args map[string]any) mcpToolResp {
		t.Helper()
		params, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
		rec, resp := postSession(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + string(params) + `}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("session %s status=%d body=%s", name, rec.Code, rec.Body)
		}
		if resp.Error != nil {
			t.Fatalf("session %s JSON-RPC error %d: %s", name, resp.Error.Code, resp.Error.Message)
		}
		var tr mcpToolResp
		if err := json.Unmarshal(resp.Result, &tr); err != nil {
			t.Fatalf("decode session tool result: %v", err)
		}
		return tr
	}
	// Native /v1 action works behind dashboard-session auth.
	native := sessionTool("domains", map[string]any{"action": "list"})
	if native.IsError {
		t.Fatalf("session native domains list failed: %+v", native.Content)
	}
	if native.StructuredContent["data"] == nil {
		t.Fatalf("session native domains list structured = %+v", native.StructuredContent)
	}
	// Native inbound attachment resolves /v1 (404 not_found), not /resend 401.
	att := sessionTool("inbound", map[string]any{"action": "attachment", "id": "in_missing", "part": "1"})
	if !att.IsError || !strings.Contains(att.Content[0].Text, "not_found") {
		t.Fatalf("session native inbound attachment = %+v, want native not_found", att)
	}
	// Resend-only actions stay API-key-only and fail clearly for sessions.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"domains", map[string]any{"action": "get", "id": "d_missing"}},
		{"emails", map[string]any{"action": "update", "id": "em_missing", "scheduled_at": "2030-01-01T00:00:00Z", "confirm": true}},
		{"broadcasts", map[string]any{"action": "update", "id": "bc_missing", "name": "Renamed", "confirm": true}},
	} {
		tr := sessionTool(tc.name, tc.args)
		if !tr.IsError || len(tr.Content) == 0 {
			t.Fatalf("session %v = %+v, want tool error for API-key-only /resend action", tc.args, tr)
		}
		text := tr.Content[0].Text
		if !strings.Contains(text, "API key") && !strings.Contains(text, "401") {
			t.Errorf("session %v error = %q, want API-key-only limitation", tc.args, text)
		}
	}
}

func TestMCPResendOnlyAPIKeyActionAndUILink(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	created := mcpToolCall(t, r, key, "domains", map[string]any{"action": "create", "name": "ui.acme.test"})
	if created.IsError {
		t.Fatalf("create domain: %+v", created.Content)
	}
	id, _ := created.StructuredContent["id"].(string)
	if id == "" {
		t.Fatal("create domain missing id")
	}
	got := mcpToolCall(t, r, key, "domains", map[string]any{"action": "get", "id": id})
	if got.IsError {
		t.Fatalf("domains get via Resend-only API-key action: %+v", got.Content)
	}
	ui, _ := got.StructuredContent["ui_url"].(string)
	if !strings.HasSuffix(ui, "/domains/"+id) {
		t.Fatalf("ui_url = %q, want /domains/%s (not /overview)", ui, id)
	}
}

func TestResendAgentWriteAudited(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/resend/domains", key, map[string]any{"name": "resend-audit.acme.test"}, map[string]string{"X-Herald-Client": "herald-cli/1.0"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("resend create domain: %d %s", rec.Code, rec.Body)
	}
	entries, _ := listAudit(t, r, key, "type=agent.write&limit=20")
	found := false
	for _, e := range entries {
		data, _ := json.Marshal(e.Data)
		if strings.Contains(string(data), `"path":"/resend/domains"`) && strings.Contains(string(data), "herald-cli/1.0") {
			found = true
		}
	}
	if !found {
		t.Fatalf("agent write through /resend not audited: %+v", entries)
	}
}
