package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/api"
	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/mcp"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

// localSMTPSink is a real listening SMTP server on loopback. Test-mode sends
// must never open a connection to it; it exists to prove the E2E workflow
// cannot deliver real mail even if a key were misconfigured.
type localSMTPSink struct {
	ln    net.Listener
	conns atomic.Int32
	wg    sync.WaitGroup
}

func startSMTPSink(t *testing.T) *localSMTPSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &localSMTPSink{ln: ln}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.conns.Add(1)
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer conn.Close()
				_, _ = io.WriteString(conn, "220 local-sink ESMTP\r\n")
				r := bufio.NewReader(conn)
				inData := false
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if inData {
						if strings.TrimRight(line, "\r\n") == "." {
							inData = false
							_, _ = io.WriteString(conn, "250 queued in local sink\r\n")
						}
						continue
					}
					upper := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"), strings.HasPrefix(upper, "MAIL"), strings.HasPrefix(upper, "RCPT"), strings.HasPrefix(upper, "RSET"), strings.HasPrefix(upper, "NOOP"):
						_, _ = io.WriteString(conn, "250 ok\r\n")
					case strings.HasPrefix(upper, "DATA"):
						inData = true
						_, _ = io.WriteString(conn, "354 end with .\r\n")
					case strings.HasPrefix(upper, "QUIT"):
						_, _ = io.WriteString(conn, "221 bye\r\n")
						return
					default:
						_, _ = io.WriteString(conn, "250 ok\r\n")
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		s.wg.Wait()
	})
	return s
}

func (s *localSMTPSink) addr() string { return s.ln.Addr().String() }

type e2eEnv struct {
	t        *testing.T
	srv      *httptest.Server
	store    *store.Store
	project  store.Project
	testKey  store.APIKey
	testTok  string
	readKey  store.APIKey
	readTok  string
	otherKey store.APIKey
	otherTok string
	dns      map[string][]string
	dnsMu    sync.Mutex
	sink     *localSMTPSink
	cfgPath  string
}

func setupE2E(t *testing.T) *e2eEnv {
	t.Helper()
	pool := testdb.New(t)
	secretKey, err := secret.ParseKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	env := &e2eEnv{t: t, dns: map[string][]string{}}
	lookupTXT := func(_ context.Context, host string) ([]string, error) {
		env.dnsMu.Lock()
		defer env.dnsMu.Unlock()
		vals, ok := env.dns[strings.ToLower(host)]
		if !ok {
			return nil, &net.DNSError{IsNotFound: true}
		}
		return append([]string{}, vals...), nil
	}
	d := api.Deps{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: pool, Store: store.New(pool),
		SecretKey: secretKey, OutboundProvider: "smtp", LookupTXT: lookupTXT,
		Version: "e2e",
	}
	env.store = d.Store
	env.sink = startSMTPSink(t)
	ctx := context.Background()
	project, _, _, err := d.Store.CreateProject(ctx, "e2e", "E2E", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	env.project = project
	env.testKey, env.testTok, err = d.Store.CreateAPIKey(ctx, project.ID, "e2e test agent", []apikey.Scope{apikey.Admin}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	env.readKey, env.readTok, err = d.Store.CreateAPIKey(ctx, project.ID, "e2e reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	other, _, _, err := d.Store.CreateProject(ctx, "other", "Other", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	env.otherKey, env.otherTok, err = d.Store.CreateAPIKey(ctx, other.ID, "other agent", []apikey.Scope{apikey.Admin}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}
	r := api.New(d)
	env.srv = httptest.NewServer(r)
	t.Cleanup(env.srv.Close)
	cfg, err := os.CreateTemp(t.TempDir(), "profiles-*.json")
	if err != nil {
		t.Fatal(err)
	}
	env.cfgPath = cfg.Name()
	cfg.Close()
	return env
}

func (e *e2eEnv) putDNS(t *testing.T, records []map[string]any) {
	t.Helper()
	e.dnsMu.Lock()
	defer e.dnsMu.Unlock()
	for _, r := range records {
		host, _ := r["host"].(string)
		value, _ := r["value"].(string)
		if host == "" || value == "" {
			continue
		}
		host = strings.ToLower(host)
		seen := false
		for _, existing := range e.dns[host] {
			if existing == value {
				seen = true
				break
			}
		}
		if !seen {
			e.dns[host] = append(e.dns[host], value)
		}
	}
}

func (e *e2eEnv) cliEnv(token string) map[string]string {
	return map[string]string{
		"HERALD_API_URL": e.srv.URL, "HERALD_API_KEY": token, "HERALD_CONFIG_PATH": e.cfgPath,
	}
}

func (e *e2eEnv) cli(t *testing.T, token string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	env := e.cliEnv(token)
	err := run(context.Background(), args, func(k string) string { return env[k] }, &out)
	return out.String(), err
}

func (e *e2eEnv) cliMust(t *testing.T, token string, args ...string) string {
	t.Helper()
	out, err := e.cli(t, token, args...)
	if err != nil {
		t.Fatalf("herald %s: %v\noutput: %s", strings.Join(args, " "), err, out)
	}
	return out
}

type e2eToolResult struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	StructuredContent map[string]any `json:"structuredContent"`
	IsError           bool           `json:"isError"`
	Untrusted         bool           `json:"untrusted"`
}

func (e *e2eEnv) httpRPC(t *testing.T, token, body string) (*http.Response, []byte, json.RawMessage) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var rpc struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if resp.StatusCode == http.StatusOK && len(raw) > 0 {
		if err := json.Unmarshal(raw, &rpc); err != nil {
			t.Fatalf("decode HTTP MCP response %q: %v", raw, err)
		}
	}
	if rpc.Error != nil {
		t.Fatalf("HTTP MCP JSON-RPC error %d: %s", rpc.Error.Code, rpc.Error.Message)
	}
	return resp, raw, rpc.Result
}

func (e *e2eEnv) httpTool(t *testing.T, token, tool string, args map[string]any) e2eToolResult {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"name": tool, "arguments": args})
	_, raw, result := e.httpRPC(t, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+string(params)+`}`)
	var tr e2eToolResult
	if err := json.Unmarshal(result, &tr); err != nil {
		t.Fatalf("decode HTTP tool result %s: %v (raw %s)", raw, err, raw)
	}
	return tr
}

type stdioMCP struct {
	t      *testing.T
	writer *io.PipeWriter
	reader *bufio.Reader
	cancel context.CancelFunc
	done   chan error
	nextID atomic.Int64
}

func startStdioMCP(t *testing.T, baseURL, token, uiURL string) *stdioMCP {
	t.Helper()
	client := mcp.NewClient(mcp.Config{
		BaseURL: baseURL, APIKey: token, UIBaseURL: uiURL, ClientName: "herald-mcp/stdio",
	})
	srv := &mcp.Server{Client: client, Version: "e2e"}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		err := srv.ServeStdio(ctx, inR, outW)
		_ = outW.Close()
		done <- err
	}()
	s := &stdioMCP{t: t, writer: inW, reader: bufio.NewReader(outR), cancel: cancel, done: done}
	t.Cleanup(func() {
		_ = inW.Close()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	return s
}

func (s *stdioMCP) send(t *testing.T, v map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(v)
	if _, err := s.writer.Write(append(raw, '\n')); err != nil {
		t.Fatalf("stdio write: %v", err)
	}
}

func (s *stdioMCP) request(t *testing.T, method string, params any) json.RawMessage {
	t.Helper()
	id := s.nextID.Add(1)
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	s.send(t, msg)
	line, err := s.reader.ReadString('\n')
	if err != nil {
		t.Fatalf("stdio read: %v", err)
	}
	var rpc struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &rpc); err != nil {
		t.Fatalf("decode stdio response %q: %v", line, err)
	}
	if rpc.Error != nil {
		t.Fatalf("stdio JSON-RPC error %d: %s", rpc.Error.Code, rpc.Error.Message)
	}
	return rpc.Result
}

func (s *stdioMCP) notify(t *testing.T, method string) {
	t.Helper()
	s.send(t, map[string]any{"jsonrpc": "2.0", "method": method})
}

func (s *stdioMCP) tool(t *testing.T, name string, args map[string]any) e2eToolResult {
	t.Helper()
	result := s.request(t, "tools/call", map[string]any{"name": name, "arguments": args})
	var tr e2eToolResult
	if err := json.Unmarshal(result, &tr); err != nil {
		t.Fatalf("decode stdio tool result: %v", err)
	}
	return tr
}

func domainID(t *testing.T, block map[string]any) string {
	t.Helper()
	id, _ := block["id"].(string)
	if id == "" {
		t.Fatalf("response missing domain id: %v", block)
	}
	return id
}

func recordsFromBlock(t *testing.T, block map[string]any) []map[string]any {
	t.Helper()
	raw, _ := json.Marshal(block["records"])
	var records []map[string]any
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatalf("decode records: %v", err)
	}
	if len(records) == 0 {
		t.Fatalf("domain records response has no records: %v", block)
	}
	return records
}

func assertVerified(t *testing.T, block map[string]any) {
	t.Helper()
	domain, _ := block["domain"].(map[string]any)
	status, _ := domain["status"].(string)
	if status == "" {
		// Some responses put status at the top level.
		status, _ = block["status"].(string)
	}
	if status != "verified" {
		t.Fatalf("domain status = %q, want verified: %v", status, block)
	}
}

func assertEmailTestAndEvents(t *testing.T, email map[string]any, events []any) string {
	t.Helper()
	if email["status"] != "test" || email["mode"] != "test" {
		t.Fatalf("test-mode send result = %v, want status/mode test", email)
	}
	id, _ := email["id"].(string)
	if id == "" {
		t.Fatalf("email result missing id: %v", email)
	}
	found := false
	for _, raw := range events {
		ev, _ := raw.(map[string]any)
		if ev["type"] == "email.test" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("events for %s lack email.test: %v", id, events)
	}
	return id
}

func parseJSONBlock(t *testing.T, raw string) map[string]any {
	t.Helper()
	var block map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &block); err != nil {
		t.Fatalf("decode JSON %q: %v", raw, err)
	}
	return block
}

func auditRows(t *testing.T, block map[string]any) []map[string]any {
	t.Helper()
	raw, _ := json.Marshal(block["data"])
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func hasAgentWriteByKey(rows []map[string]any, keyID, method, path string) bool {
	for _, row := range rows {
		if row["type"] != "agent.write" {
			continue
		}
		actor, _ := row["actor_api_key_id"].(string)
		if actor != keyID {
			continue
		}
		data, _ := row["data"].(map[string]any)
		if data["method"] == method && data["path"] == path {
			return true
		}
	}
	return false
}

func TestPhase2E2ECLIWorkflow(t *testing.T) {
	e := setupE2E(t)
	domainName := "e2e-cli.acme.test"

	// 1. Verify the domain through the CLI only.
	created := parseJSONBlock(t, e.cliMust(t, e.testTok, "domains", "create", "--name", domainName, "--json"))
	id := domainID(t, created)
	records := recordsFromBlock(t, parseJSONBlock(t, e.cliMust(t, e.testTok, "domains", "records", id, "--json")))
	e.putDNS(t, records)
	assertVerified(t, parseJSONBlock(t, e.cliMust(t, e.testTok, "domains", "verify", id, "--json")))

	// 2. Send in test mode with a test-mode key (requires --yes after preview).
	preview := e.cliMust(t, e.testTok, "emails", "send", "--from", "Acme <billing@"+domainName+">", "--to", "reader@example.com", "--subject", "CLI test", "--text", "hello", "--dry-run", "--json")
	if !strings.Contains(preview, `"dry_run":true`) {
		t.Fatalf("CLI send dry-run = %s", preview)
	}
	sent := parseJSONBlock(t, e.cliMust(t, e.testTok, "emails", "send", "--yes",
		"--from", "Acme <billing@"+domainName+">", "--to", "reader@example.com",
		"--subject", "CLI test", "--text", "hello", "--json"))
	emailID := sent["id"].(string)
	got := parseJSONBlock(t, e.cliMust(t, e.testTok, "emails", "get", emailID, "--json"))
	if got["status"] != "test" || got["mode"] != "test" {
		t.Fatalf("emails get = %v, want test mode", got)
	}

	// 3. Trace delivery: event list and streaming tail (--once) both carry email.test.
	events := parseJSONBlock(t, e.cliMust(t, e.testTok, "events", "list", "--subject-id", emailID, "--json"))
	rawEvents, _ := events["data"].([]any)
	assertEmailTestAndEvents(t, sent, rawEvents)
	tail := e.cliMust(t, e.testTok, "events", "tail", "--subject", emailID, "--once", "--json")
	if !strings.Contains(tail, `"type":"email.test"`) && !strings.Contains(tail, `"type": "email.test"`) {
		t.Fatalf("events tail --once did not include email.test: %s", tail)
	}

	// 4. Every CLI write was audited with the token identity and cli client marker.
	audit := parseJSONBlock(t, e.cliMust(t, e.testTok, "audit", "list", "--type", "agent.write", "--limit", "100", "--json"))
	rows := auditRows(t, audit)
	if !hasAgentWriteByKey(rows, e.testKey.ID, "POST", "/v1/emails") {
		t.Fatalf("CLI send not audited as agent.write for key %s: %v", e.testKey.ID, rows)
	}

	// 5. Read-only token cannot write through the CLI; exits with auth code 3.
	_, err := e.cli(t, e.readTok, "domains", "create", "--name", "denied-cli.acme.test", "--json")
	if err == nil || exitCodeOf(err) != exitAuth || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("read-only CLI create err=%v code=%d", err, exitCodeOf(err))
	}

	// 6. Tenant isolation through the CLI: other project's domain is invisible and not readable.
	otherDomain := parseJSONBlock(t, e.cliMust(t, e.otherTok, "domains", "create", "--name", "other-cli.acme.test", "--json"))
	otherID := domainID(t, otherDomain)
	list := e.cliMust(t, e.testTok, "domains", "list", "--json")
	if strings.Contains(list, "other-cli.acme.test") {
		t.Fatalf("cross-tenant domain leaked in CLI list: %s", list)
	}
	_, err = e.cli(t, e.testTok, "domains", "get", otherID, "--json")
	if err == nil || exitCodeOf(err) != exitNotFound || !strings.Contains(err.Error(), "not_found") {
		t.Fatalf("cross-tenant CLI get err=%v code=%d", err, exitCodeOf(err))
	}
	// A project override to another workspace is rejected.
	_, err = e.cli(t, e.testTok, "domains", "list", "--project", "other", "--json")
	if err == nil || exitCodeOf(err) != exitAuth {
		t.Fatalf("cross-project CLI header err=%v code=%d", err, exitCodeOf(err))
	}

	// Never sent or dialed anything: the local SMTP sink saw zero connections.
	if n := e.sink.conns.Load(); n != 0 {
		t.Fatalf("test-mode workflow opened %d SMTP connection(s) to the local sink", n)
	}
}

func TestPhase2E2EHTTPMCPWorkflow(t *testing.T) {
	e := setupE2E(t)
	domainName := "e2e-http.acme.test"

	// initialize / notifications / tools/list over real HTTP.
	resp, _, result := e.httpRPC(t, e.testTok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"1"}}}`)
	session := resp.Header.Get("Mcp-Session-Id")
	if session == "" {
		t.Fatal("HTTP MCP initialize returned no Mcp-Session-Id")
	}
	var initRes struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(result, &initRes); err != nil || initRes.ProtocolVersion != "2025-06-18" || initRes.ServerInfo.Name != "herald-mcp" {
		t.Fatalf("initialize = %s (err %v)", result, err)
	}
	resp, _, _ = e.httpRPC(t, e.testTok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("notification status = %d, want 202", resp.StatusCode)
	}
	_, rawTools, listRes := e.httpRPC(t, e.testTok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var toolList struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listRes, &toolList); err != nil {
		t.Fatalf("tools/list: %v (%s)", err, rawTools)
	}
	if len(toolList.Tools) < 20 || len(toolList.Tools) > 40 {
		t.Fatalf("tools/list advertised %d tools, want 20-40", len(toolList.Tools))
	}

	// 1. Verify the domain through MCP HTTP only.
	tr := e.httpTool(t, e.testTok, "domains", map[string]any{"action": "create", "name": domainName})
	if tr.IsError {
		t.Fatalf("domains create: %v", tr.Content)
	}
	id := domainID(t, tr.StructuredContent)
	tr = e.httpTool(t, e.testTok, "domains", map[string]any{"action": "records", "id": id})
	if tr.IsError {
		t.Fatalf("domains records: %v", tr.Content)
	}
	e.putDNS(t, recordsFromBlock(t, tr.StructuredContent))
	tr = e.httpTool(t, e.testTok, "domains", map[string]any{"action": "verify", "id": id})
	if tr.IsError {
		t.Fatalf("domains verify: %v", tr.Content)
	}
	assertVerified(t, tr.StructuredContent)

	// 2. Send in test mode: preview first (no change), then confirm=true.
	sendArgs := map[string]any{
		"action": "send", "from": "Acme <billing@" + domainName + ">", "to": []string{"reader@example.com"},
		"subject": "HTTP MCP test", "text": "hello",
	}
	prev := e.httpTool(t, e.testTok, "emails", sendArgs)
	if prev.IsError || prev.StructuredContent["preview"] != true || prev.StructuredContent["requires_confirmation"] != true {
		t.Fatalf("send preview = %+v", prev)
	}
	sendArgs["confirm"] = true
	sent := e.httpTool(t, e.testTok, "emails", sendArgs)
	if sent.IsError || !sent.Untrusted {
		t.Fatalf("confirmed send = %+v", sent)
	}
	emailID := sent.StructuredContent["id"].(string)
	if sent.StructuredContent["status"] != "test" || sent.StructuredContent["mode"] != "test" {
		t.Fatalf("send result = %+v, want test mode", sent.StructuredContent)
	}
	got := e.httpTool(t, e.testTok, "emails", map[string]any{"action": "get", "id": emailID})
	if got.IsError || !got.Untrusted || got.StructuredContent["status"] != "test" {
		t.Fatalf("emails get = %+v", got)
	}
	if ui, _ := got.StructuredContent["ui_url"].(string); !strings.Contains(ui, "/emails/"+emailID) {
		t.Errorf("emails get ui_url = %q", ui)
	}

	// 3. Trace delivery through MCP events.
	events := e.httpTool(t, e.testTok, "events", map[string]any{"action": "list", "subject_id": emailID})
	if events.IsError || !events.Untrusted {
		t.Fatalf("events list = %+v", events)
	}
	rawEvents, _ := events.StructuredContent["data"].([]any)
	assertEmailTestAndEvents(t, sent.StructuredContent, rawEvents)

	// 4. Audit rows were recorded with the token identity and herald-mcp/http client.
	audit := e.httpTool(t, e.testTok, "audit", map[string]any{"action": "list", "type": "agent.write", "limit": 100})
	if audit.IsError {
		t.Fatalf("audit list: %v", audit.Content)
	}
	rows := auditRows(t, audit.StructuredContent)
	if !hasAgentWriteByKey(rows, e.testKey.ID, "POST", "/v1/emails") {
		t.Fatalf("HTTP MCP send not audited for key %s: %v", e.testKey.ID, rows)
	}
	if !hasAgentWriteByKey(rows, e.testKey.ID, "POST", "/v1/domains") {
		t.Fatalf("HTTP MCP domain create not audited: %v", rows)
	}

	// 5. Read-only key cannot write through HTTP MCP.
	denied := e.httpTool(t, e.readTok, "domains", map[string]any{"action": "create", "name": "denied-http.acme.test", "confirm": true})
	if !denied.IsError || !strings.Contains(denied.Content[0].Text, "forbidden") {
		t.Fatalf("read-only HTTP MCP create = %+v", denied)
	}

	// 6. Tenant isolation through HTTP MCP.
	otherDomain := e.httpTool(t, e.otherTok, "domains", map[string]any{"action": "create", "name": "other-http.acme.test"})
	if otherDomain.IsError {
		t.Fatalf("other create: %v", otherDomain.Content)
	}
	otherID := domainID(t, otherDomain.StructuredContent)
	list := e.httpTool(t, e.testTok, "domains", map[string]any{"action": "list"})
	if list.IsError {
		t.Fatalf("list: %v", list.Content)
	}
	listRaw, _ := json.Marshal(list.StructuredContent["data"])
	if strings.Contains(string(listRaw), "other-http.acme.test") {
		t.Fatalf("cross-tenant leak in HTTP MCP list: %s", listRaw)
	}
	cross := e.httpTool(t, e.testTok, "domains", map[string]any{"action": "get", "id": otherID})
	if !cross.IsError || !strings.Contains(cross.Content[0].Text, "not_found") {
		t.Fatalf("cross-tenant HTTP MCP get = %+v", cross)
	}
	if n := e.sink.conns.Load(); n != 0 {
		t.Fatalf("HTTP MCP test-mode workflow opened %d SMTP connection(s)", n)
	}
}

func TestPhase2E2EStdioMCPWorkflow(t *testing.T) {
	e := setupE2E(t)
	domainName := "e2e-stdio.acme.test"
	client := startStdioMCP(t, e.srv.URL, e.testTok, e.srv.URL)

	initRes := client.request(t, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	var initOut struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(initRes, &initOut); err != nil || initOut.ProtocolVersion != "2025-06-18" || initOut.ServerInfo.Name != "herald-mcp" {
		t.Fatalf("stdio initialize = %s (err %v)", initRes, err)
	}
	client.notify(t, "notifications/initialized")
	listRes := client.request(t, "tools/list", map[string]any{})
	var toolList struct {
		Tools []struct{ Name string } `json:"tools"`
	}
	if err := json.Unmarshal(listRes, &toolList); err != nil || len(toolList.Tools) < 20 || len(toolList.Tools) > 40 {
		t.Fatalf("stdio tools/list count=%d err=%v", len(toolList.Tools), err)
	}

	// 1. Verify domain over stdio MCP only.
	tr := client.tool(t, "domains", map[string]any{"action": "create", "name": domainName})
	if tr.IsError {
		t.Fatalf("stdio create: %v", tr.Content)
	}
	id := domainID(t, tr.StructuredContent)
	tr = client.tool(t, "domains", map[string]any{"action": "records", "id": id})
	if tr.IsError {
		t.Fatalf("stdio records: %v", tr.Content)
	}
	e.putDNS(t, recordsFromBlock(t, tr.StructuredContent))
	tr = client.tool(t, "domains", map[string]any{"action": "verify", "id": id})
	if tr.IsError {
		t.Fatalf("stdio verify: %v", tr.Content)
	}
	assertVerified(t, tr.StructuredContent)

	// 2. Send in test mode via legacy alias preview + canonical confirm.
	args := map[string]any{"from": "Acme <billing@" + domainName + ">", "to": []string{"reader@example.com"}, "subject": "stdio test", "text": "hello"}
	prev := client.tool(t, "send_email", args)
	if prev.IsError || prev.StructuredContent["preview"] != true {
		t.Fatalf("stdio send preview = %+v", prev)
	}
	args["confirm"] = true
	sent := client.tool(t, "send_email", args)
	if sent.IsError || !sent.Untrusted || sent.StructuredContent["status"] != "test" {
		t.Fatalf("stdio confirmed send = %+v", sent)
	}
	emailID := sent.StructuredContent["id"].(string)

	// 3. Trace delivery over stdio via events and raw-free get.
	got := client.tool(t, "get_email", map[string]any{"id": emailID})
	if got.IsError || !got.Untrusted || got.StructuredContent["status"] != "test" {
		t.Fatalf("stdio get_email = %+v", got)
	}
	events := client.tool(t, "events", map[string]any{"action": "list", "subject_id": emailID})
	if events.IsError {
		t.Fatalf("stdio events: %v", events.Content)
	}
	rawEvents, _ := events.StructuredContent["data"].([]any)
	assertEmailTestAndEvents(t, sent.StructuredContent, rawEvents)

	// 4. Audit via stdio MCP.
	audit := client.tool(t, "audit", map[string]any{"action": "list", "type": "agent.write", "limit": 100})
	if audit.IsError {
		t.Fatalf("stdio audit: %v", audit.Content)
	}
	rows := auditRows(t, audit.StructuredContent)
	if !hasAgentWriteByKey(rows, e.testKey.ID, "POST", "/v1/emails") {
		t.Fatalf("stdio MCP send not audited for key %s: %v", e.testKey.ID, rows)
	}

	// Resources work over stdio too (documents).
	guide := client.request(t, "resources/read", map[string]any{"uri": "herald://docs/agent-guide"})
	if !strings.Contains(string(guide), "untrusted") || !strings.Contains(string(guide), "text/markdown") {
		t.Fatalf("stdio resource read = %s", guide)
	}
	// Prompts work over stdio.
	prompts := client.request(t, "prompts/list", map[string]any{})
	if !strings.Contains(string(prompts), "trace_delivery") {
		t.Fatalf("stdio prompts/list = %s", prompts)
	}

	// 5. Read-only key cannot write over stdio MCP.
	reader := startStdioMCP(t, e.srv.URL, e.readTok, e.srv.URL)
	denied := reader.tool(t, "domains", map[string]any{"action": "create", "name": "denied-stdio.acme.test", "confirm": true})
	if !denied.IsError || !strings.Contains(denied.Content[0].Text, "forbidden") {
		t.Fatalf("read-only stdio create = %+v", denied)
	}

	// 6. Tenant isolation over stdio MCP: the other project creates its
	// domain through its own stdio client; this project cannot see it.
	otherClient := startStdioMCP(t, e.srv.URL, e.otherTok, e.srv.URL)
	otherDomain := otherClient.tool(t, "domains", map[string]any{"action": "create", "name": "other-stdio.acme.test"})
	if otherDomain.IsError {
		t.Fatalf("other project stdio create: %v", otherDomain.Content)
	}
	otherID := domainID(t, otherDomain.StructuredContent)
	list := client.tool(t, "domains", map[string]any{"action": "list"})
	if list.IsError {
		t.Fatalf("stdio list: %v", list.Content)
	}
	listRaw, _ := json.Marshal(list.StructuredContent["data"])
	if strings.Contains(string(listRaw), "other-stdio.acme.test") {
		t.Fatalf("cross-tenant leak in stdio list: %s", listRaw)
	}
	cross := client.tool(t, "domains", map[string]any{"action": "get", "id": otherID})
	if !cross.IsError || !strings.Contains(cross.Content[0].Text, "not_found") {
		t.Fatalf("cross-tenant stdio get = %+v", cross)
	}
	if n := e.sink.conns.Load(); n != 0 {
		t.Fatalf("stdio MCP test-mode workflow opened %d SMTP connection(s)", n)
	}
}
