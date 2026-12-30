package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/Dvorinka/herald/internal/surface"
)

func TestEveryCoverageCLICommandHasImplementation(t *testing.T) {
	spec := surface.MustLoad()
	cov := surface.MustCoverage()
	idx := surface.BuildCommands(spec, cov)
	known := map[string]bool{}
	for _, cmd := range idx.Commands {
		known[cmd.Text] = true
	}
	for _, extra := range []string{
		"send", "replay", "events tail", "events list", "doctor", "doctor direct",
		"login", "profiles list", "profiles use", "profiles remove",
		"completion bash", "completion zsh", "completion fish", "mcp install", "mcp serve",
		"config check", "version",
	} {
		known[extra] = true
	}
	for _, op := range spec.Operations {
		dec := cov.Operations[op.ID]
		if dec.Excluded != "" || dec.CLI == "" {
			continue
		}
		cmd := strings.Join(strings.Fields(strings.ToLower(dec.CLI)), " ")
		if !known[cmd] {
			t.Errorf("%s: CLI command %q has no implementation in the command index", op.ID, dec.CLI)
		}
	}
	// Every generated command is a <noun> <verb> (or nested noun) path.
	for _, cmd := range idx.Commands {
		if len(cmd.Words) < 2 {
			t.Errorf("command %q is not a <noun> <verb> path", cmd.Text)
		}
	}
}

type cliReq struct {
	method string
	path   string
	query  string
	auth   string
	proj   string
	client string
	idem   string
	body   string
}

func newCLIServer(t *testing.T, status int, body string) (*httptest.Server, *[]cliReq, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var reqs []cliReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := new(bytes.Buffer)
		b.ReadFrom(r.Body)
		mu.Lock()
		reqs = append(reqs, cliReq{
			method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
			auth: r.Header.Get("Authorization"), proj: r.Header.Get("Herald-Project"),
			client: r.Header.Get("X-Herald-Client"), idem: r.Header.Get("Idempotency-Key"), body: b.String(),
		})
		mu.Unlock()
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/instance/health") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"healthy"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	return srv, &reqs, &mu
}

func runWithEnv(t *testing.T, args []string, env map[string]string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(context.Background(), args, func(k string) string { return env[k] }, &out)
	return out.String(), err
}

func TestGenericCLIHelpDryRunConfirmAndExecution(t *testing.T) {
	srv, reqs, mu := newCLIServer(t, 201, `{"id":"em_1","status":"queued"}`)
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x", "HERALD_PROJECT": "acme"}

	// --help lists actions/flags and makes no request.
	out, err := runWithEnv(t, []string{"emails", "send", "--help"}, env)
	if err != nil {
		t.Fatalf("help: %v", err)
	}
	if !strings.Contains(out, "usage: herald emails send") || !strings.Contains(out, "--from") || !strings.Contains(out, "--idempotency-key") || !strings.Contains(out, "--yes") {
		t.Fatalf("help output = %q", out)
	}
	if len(*reqs) != 0 {
		t.Fatalf("help made a request: %+v", *reqs)
	}

	// Risky send without --yes fails with usage exit code and no request.
	_, err = runWithEnv(t, []string{"emails", "send", "--from", "a@b.co", "--to", "c@d.co", "--subject", "Hi", "--text", "hello"}, env)
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("missing --yes err = %v", err)
	}
	if exitCodeOf(err) != exitUsage {
		t.Errorf("missing --yes exit = %d, want %d", exitCodeOf(err), exitUsage)
	}
	if len(*reqs) != 0 {
		t.Fatalf("send without --yes reached server: %+v", *reqs)
	}

	// --dry-run prints a safe preview (no request, no execution) and masks secrets.
	out, err = runWithEnv(t, []string{"emails", "send", "--from", "a@b.co", "--to", "c@d.co,e@f.co", "--subject", "Hi", "--text", "hello", "--dry-run", "--json", "--data", `{"credentials":{"password":"topsecret"}}`}, env)
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if strings.Contains(out, "topsecret") {
		t.Fatalf("dry-run leaked secret: %s", out)
	}
	var prev map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &prev); err != nil {
		t.Fatalf("preview json = %q: %v", out, err)
	}
	if prev["dry_run"] != true || prev["executed"] != false || prev["method"] != "POST" || prev["path"] != "/v1/emails" {
		t.Fatalf("preview = %+v", prev)
	}
	if len(*reqs) != 0 {
		t.Fatalf("dry-run reached server: %+v", *reqs)
	}

	// With --yes the send executes with headers, fresh idempotency key and project override.
	out, err = runWithEnv(t, []string{"emails", "send", "--from", "a@b.co", "--to", "c@d.co,e@f.co", "--subject", "Hi", "--text", "hello", "--project", "other", "--yes"}, env)
	if err != nil {
		t.Fatalf("send --yes: %v", err)
	}
	if !strings.Contains(out, "em_1 queued") {
		t.Errorf("send output = %q", out)
	}
	mu.Lock()
	if len(*reqs) != 1 {
		t.Fatalf("requests = %d, want 1: %+v", len(*reqs), *reqs)
	}
	r := (*reqs)[0]
	mu.Unlock()
	if r.method != "POST" || r.path != "/v1/emails" {
		t.Errorf("request = %s %s", r.method, r.path)
	}
	if r.auth != "Bearer hk_live_x" || r.proj != "other" || r.idem == "" || !strings.HasPrefix(r.client, "herald-cli/") {
		t.Errorf("headers = %+v", r)
	}
	var payload map[string]any
	json.Unmarshal([]byte(r.body), &payload)
	if payload["subject"] != "Hi" || payload["text"] != "hello" {
		t.Errorf("payload = %v", payload)
	}
	if to, _ := payload["to"].([]any); len(to) != 2 {
		t.Errorf("to = %v", payload["to"])
	}
	if _, ok := payload["credentials"]; ok {
		// --data was not passed on this call
	}

	// JSON output is raw API JSON with stable field names.
	*reqs = nil
	srv2, reqs2, _ := newCLIServer(t, 200, `{"data":[{"id":"d_1","name":"mail.acme.test"}],"next_cursor":null}`)
	defer srv2.Close()
	env["HERALD_API_URL"] = srv2.URL
	out, err = runWithEnv(t, []string{"domains", "list", "--json"}, env)
	if err != nil {
		t.Fatalf("domains list: %v", err)
	}
	if !strings.Contains(out, `"id":"d_1"`) {
		t.Fatalf("domains --json out = %q", out)
	}
	out, err = runWithEnv(t, []string{"domains", "list"}, env)
	if err != nil || !strings.Contains(out, "d_1\tmail.acme.test") {
		t.Fatalf("domains human out = %q err=%v", out, err)
	}
	if len(*reqs2) != 2 || (*reqs2)[0].path != "/v1/domains" {
		t.Fatalf("domains requests = %+v", *reqs2)
	}
	// Path ids are escaped.
	_, err = runWithEnv(t, []string{"emails", "get", "em_a/b", "--json"}, env)
	if err != nil {
		t.Fatalf("email get escaped: %v", err)
	}
	// Keep compile-time references used.
	_ = base64.StdEncoding
	_ = fmt.Sprint
}

func TestGenericCLIDestructiveNeedsYesAndSupportsDryRun(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	if _, err := runWithEnv(t, []string{"domains", "delete", "d_1"}, env); err == nil || exitCodeOf(err) != exitUsage || !strings.Contains(err.Error(), "destructive") {
		t.Fatalf("delete without --yes err=%v code=%d", err, exitCodeOf(err))
	}
	out, err := runWithEnv(t, []string{"domains", "delete", "d_1", "--dry-run", "--json"}, env)
	if err != nil {
		t.Fatalf("delete dry-run: %v", err)
	}
	if !strings.Contains(out, `"dry_run":true`) || !strings.Contains(out, `"method":"DELETE"`) {
		t.Fatalf("delete dry-run out = %q", out)
	}
	mu.Lock()
	if len(calls) != 0 {
		mu.Unlock()
		t.Fatalf("delete executed without --yes: %v", calls)
	}
	mu.Unlock()
	out, err = runWithEnv(t, []string{"domains", "delete", "d_1", "--yes"}, env)
	if err != nil {
		t.Fatalf("delete --yes: %v", err)
	}
	if strings.TrimSpace(out) != "ok" {
		t.Errorf("delete output = %q, want ok", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || calls[0] != "DELETE /v1/domains/d_1" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestGenericCLIRawInboundAndWebhookDryRun(t *testing.T) {
	rawPayload := "From: a@b.co\r\nSubject: hi\r\n\r\nhello\r\n"
	var mu sync.Mutex
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/raw"):
			_, _ = w.Write([]byte(rawPayload))
		case strings.HasSuffix(r.URL.Path, "/replay"):
			json.NewDecoder(r.Body).Decode(&gotBody)
			json.NewEncoder(w).Encode(map[string]any{"matched": 3, "replayed": 0, "truncated": false, "dry_run": true})
		default:
			mu.Lock()
			mu.Unlock()
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	out, err := runWithEnv(t, []string{"inbound", "raw", "in_1"}, env)
	if err != nil || out != rawPayload {
		t.Fatalf("raw out=%q err=%v", out, err)
	}
	out, err = runWithEnv(t, []string{"inbound", "raw", "in_1", "--json"}, env)
	if err != nil {
		t.Fatalf("raw --json: %v", err)
	}
	var decoded struct {
		ID        string `json:"id"`
		RawBase64 string `json:"raw_base64"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &decoded); err != nil || decoded.ID != "in_1" {
		t.Fatalf("raw json = %q err=%v", out, err)
	}
	b, _ := base64.StdEncoding.DecodeString(decoded.RawBase64)
	if string(b) != rawPayload {
		t.Fatalf("decoded raw = %q", b)
	}
	// webhooks replay --dry-run exercises the API's safe dry_run field without --yes.
	out, err = runWithEnv(t, []string{"webhooks", "replay", "we_1", "--status", "failed", "--dry-run", "--json"}, env)
	if err != nil {
		t.Fatalf("replay dry-run: %v", err)
	}
	if !strings.Contains(out, `"matched":3`) {
		t.Fatalf("replay dry-run output = %q", out)
	}
	if gotBody["status"] != "failed" || gotBody["dry_run"] != true {
		t.Fatalf("replay dry-run body = %v", gotBody)
	}
	if _, err := runWithEnv(t, []string{"webhooks", "replay", "we_1"}, env); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("replay without dry-run/yes err = %v", err)
	}
}

func TestProfilesLoginUseRemoveAndTokenStdin(t *testing.T) {
	srv, reqs, mu := newCLIServer(t, 200, `{"data":[]}`)
	defer srv.Close()
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	env := map[string]string{"HERALD_CONFIG_PATH": cfgPath}
	oldStdin := cliStdin
	cliStdin = strings.NewReader("hk_live_profile_secret\n")
	defer func() { cliStdin = oldStdin }()

	out, err := runWithEnv(t, []string{"login", "--url", srv.URL, "--profile", "prod", "--project", "acme", "--json"}, env)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if strings.Contains(out, "hk_live_profile_secret") {
		t.Fatalf("login output leaked token: %q", out)
	}
	st, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("profiles file mode = %o, want 600", st.Mode().Perm())
	}
	// Profiles list shows metadata, never the token.
	out, err = runWithEnv(t, []string{"profiles", "list", "--json"}, env)
	if err != nil {
		t.Fatalf("profiles list: %v", err)
	}
	if !strings.Contains(out, `"profile":"prod"`) || !strings.Contains(out, `"current":true`) || strings.Contains(out, "hk_live_profile_secret") {
		t.Fatalf("profiles list out = %q", out)
	}
	// Without env, commands resolve the current profile and auth with its token.
	out, err = runWithEnv(t, []string{"domains", "list", "--json"}, env)
	if err != nil {
		t.Fatalf("profile command: %v", err)
	}
	if !strings.Contains(out, `"data":[]`) {
		t.Fatalf("domains out = %q", out)
	}
	mu.Lock()
	last := (*reqs)[len(*reqs)-1]
	mu.Unlock()
	if last.auth != "Bearer hk_live_profile_secret" || last.proj != "acme" || !strings.HasPrefix(last.client, "herald-cli/") {
		t.Fatalf("profile request = %+v", last)
	}
	// Second profile + --profile override selects it.
	oldStdin = strings.NewReader("hk_live_stage_token\n")
	cliStdin = oldStdin
	if _, err := runWithEnv(t, []string{"login", "--url", srv.URL, "--profile", "stage"}, env); err != nil {
		t.Fatalf("login second: %v", err)
	}
	if _, err := runWithEnv(t, []string{"profiles", "use", "prod"}, env); err != nil {
		t.Fatalf("profiles use: %v", err)
	}
	if _, err := runWithEnv(t, []string{"--profile", "stage", "domains", "list", "--json"}, env); err != nil {
		t.Fatalf("--profile override: %v", err)
	}
	mu.Lock()
	last = (*reqs)[len(*reqs)-1]
	mu.Unlock()
	if last.auth != "Bearer hk_live_stage_token" {
		t.Fatalf("profile override auth = %q, want stage token", last.auth)
	}
	// Token as an argument is refused explicitly.
	if _, err := runWithEnv(t, []string{"login", "--token", "hk_live_secret"}, env); err == nil || !strings.Contains(err.Error(), "never pass a token") {
		t.Fatalf("--token err = %v", err)
	}
	// Removing a profile needs --yes.
	if _, err := runWithEnv(t, []string{"profiles", "remove", "stage"}, env); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("profiles remove without --yes err = %v", err)
	}
	if _, err := runWithEnv(t, []string{"profiles", "remove", "stage", "--yes"}, env); err != nil {
		t.Fatalf("profiles remove --yes: %v", err)
	}
	if _, err := runWithEnv(t, []string{"profiles", "list"}, env); err != nil {
		t.Fatalf("profiles list after remove: %v", err)
	}
	// No token anywhere: auth exit code and actionable message.
	oldStdin = strings.NewReader("")
	cliStdin = oldStdin
	_, err = runWithEnv(t, []string{"domains", "list"}, map[string]string{"HERALD_CONFIG_PATH": filepath.Join(t.TempDir(), "none.json")})
	if err == nil || exitCodeOf(err) != exitAuth || !strings.Contains(err.Error(), "herald login") {
		t.Fatalf("missing token err=%v code=%d", err, exitCodeOf(err))
	}
}

func TestDoctorServerCheck(t *testing.T) {
	srv, _, _ := newCLIServer(t, 200, `{"data":[]}`)
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_x"}
	out, err := runWithEnv(t, []string{"doctor", "--json"}, env)
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	var report struct {
		OK     bool `json:"ok"`
		Checks []struct {
			Name string
			OK   bool
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if !report.OK || len(report.Checks) == 0 {
		t.Fatalf("doctor report = %s", out)
	}
	// 401 from a revoked key fails doctor.
	bad, _, _ := newCLIServer(t, http.StatusUnauthorized, `{"error":{"code":"unauthorized","message":"bad"}}`)
	defer bad.Close()
	// instance health path is intercepted by the helper as 200; make a custom server for 401.
	authFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(200)
			return
		}
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"nope"}}`))
	}))
	defer authFail.Close()
	env["HERALD_API_URL"] = authFail.URL
	out, err = runWithEnv(t, []string{"doctor", "--json"}, env)
	if err == nil || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("doctor 401 err=%v out=%s", err, out)
	}
	if exitCodeOf(err) != exitAuth {
		t.Errorf("doctor 401 exit = %d, want %d", exitCodeOf(err), exitAuth)
	}
}

func TestCompletionShells(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		out, err := runWithEnv(t, []string{"completion", shell}, map[string]string{})
		if err != nil {
			t.Fatalf("completion %s: %v", shell, err)
		}
		for _, want := range []string{"domains", "emails", "mcp", "login"} {
			if !strings.Contains(out, want) {
				t.Errorf("completion %s missing %q", shell, want)
			}
		}
	}
	if _, err := runWithEnv(t, []string{"completion", "pwsh"}, map[string]string{}); err == nil || exitCodeOf(err) != exitUsage {
		t.Fatalf("invalid shell err = %v", err)
	}
}

func TestMCPInstallAllClientsPreservesConfigAndDryRun(t *testing.T) {
	home := t.TempDir()
	xdg := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	env := map[string]string{"HERALD_API_KEY": "hk_live_install_secret", "HERALD_BASE_URL": "http://localhost:9090", "HERALD_PROJECT": "acme", "XDG_CONFIG_HOME": xdg}

	seed := map[string]string{
		"claude":   `{"theme":"dark","mcpServers":{"other":{"command":"x"}}}`,
		"cursor":   `{"mcpServers":{"other":{"command":"x"}}}`,
		"opencode": `{"theme":"x","mcp":{"other":{"type":"local","command":["a"]}}}`,
		"vscode":   `{"inputs":[],"servers":{"other":{"command":"x"}}}`,
		"codex":    "model = \"gpt\"\n\n[mcp_servers.other]\ncommand = \"x\"\n",
	}
	for _, client := range []string{"claude", "cursor", "opencode", "vscode", "codex"} {
		t.Run(client, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), client+"-config")
			if err := os.WriteFile(path, []byte(seed[client]), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := runWithEnv(t, []string{"mcp", "install", client, "--path", path, "--json"}, env)
			if err != nil {
				t.Fatalf("install: %v", err)
			}
			if strings.Contains(out, "hk_live_install_secret") {
				t.Fatalf("install output leaked token: %s", out)
			}
			var res struct {
				Client  string   `json:"client"`
				Path    string   `json:"path"`
				Changed bool     `json:"changed"`
				Written bool     `json:"written"`
				Diff    []string `json:"diff"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &res); err != nil {
				t.Fatalf("install json = %q: %v", out, err)
			}
			if res.Client != client || res.Path != path || !res.Changed || !res.Written || len(res.Diff) < 3 {
				t.Fatalf("install result = %+v", res)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			st, _ := os.Stat(path)
			if st.Mode().Perm() != 0o600 {
				t.Errorf("installed file mode = %o, want 600", st.Mode().Perm())
			}
			if strings.Contains(string(raw), "[redacted]") {
				t.Errorf("installed file contains redacted placeholders")
			}
			if client == "codex" {
				var root map[string]any
				if err := toml.Unmarshal(raw, &root); err != nil {
					t.Fatalf("codex toml: %v", err)
				}
				if root["model"] != "gpt" {
					t.Errorf("codex existing setting lost: %v", root)
				}
				servers, _ := root["mcp_servers"].(map[string]any)
				if _, ok := servers["other"]; !ok {
					t.Errorf("codex other server lost: %v", servers)
				}
				h, _ := servers["herald"].(map[string]any)
				if h == nil || h["command"] != "herald" {
					t.Errorf("codex herald server = %v", h)
				}
				envMap, _ := h["env"].(map[string]any)
				if envMap["HERALD_API_KEY"] != "hk_live_install_secret" || envMap["HERALD_BASE_URL"] != "http://localhost:9090" || envMap["HERALD_PROJECT"] != "acme" {
					t.Errorf("codex herald env = %v", envMap)
				}
			} else {
				var root map[string]any
				if err := json.Unmarshal(raw, &root); err != nil {
					t.Fatalf("json config: %v", err)
				}
				switch client {
				case "claude", "cursor":
					if client == "claude" && root["theme"] != "dark" {
						t.Errorf("claude existing theme lost: %v", root)
					}
					servers, _ := root["mcpServers"].(map[string]any)
					if _, ok := servers["other"]; !ok {
						t.Errorf("%s other server lost: %v", client, servers)
					}
					h, _ := servers["herald"].(map[string]any)
					envMap, _ := h["env"].(map[string]any)
					if h["command"] != "herald" || envMap["HERALD_API_KEY"] != "hk_live_install_secret" {
						t.Errorf("%s herald entry = %v", client, h)
					}
					args, _ := h["args"].([]any)
					if len(args) != 2 || args[0] != "mcp" || args[1] != "serve" {
						t.Errorf("%s args = %v", client, args)
					}
				case "opencode":
					if root["theme"] != "x" {
						t.Errorf("opencode theme lost: %v", root)
					}
					mcpSection, _ := root["mcp"].(map[string]any)
					if _, ok := mcpSection["other"]; !ok {
						t.Errorf("opencode other mcp lost")
					}
					h, _ := mcpSection["herald"].(map[string]any)
					if h["type"] != "local" || h["enabled"] != true {
						t.Errorf("opencode herald = %v", h)
					}
					cmd, _ := h["command"].([]any)
					if len(cmd) != 3 || cmd[0] != "herald" || cmd[1] != "mcp" || cmd[2] != "serve" {
						t.Errorf("opencode command = %v", cmd)
					}
					envMap, _ := h["environment"].(map[string]any)
					if envMap["HERALD_API_KEY"] != "hk_live_install_secret" {
						t.Errorf("opencode env = %v", envMap)
					}
				case "vscode":
					inputs, _ := root["inputs"].([]any)
					foundInput := false
					for _, in := range inputs {
						m, _ := in.(map[string]any)
						if m["id"] == "herald-api-key" {
							foundInput = m["type"] == "promptString" && m["password"] == true
						}
					}
					if !foundInput {
						t.Errorf("vscode password input missing: %v", root["inputs"])
					}
					servers, _ := root["servers"].(map[string]any)
					if _, ok := servers["other"]; !ok {
						t.Errorf("vscode other server lost")
					}
					h, _ := servers["herald"].(map[string]any)
					if h["type"] != "stdio" || h["command"] != "herald" {
						t.Errorf("vscode herald = %v", h)
					}
					vEnv, _ := h["env"].(map[string]any)
					if vEnv["HERALD_API_KEY"] != "${input:herald-api-key}" {
						t.Errorf("vscode env must reference the secret input: %v", vEnv)
					}
					if strings.Contains(string(raw), "hk_live_install_secret") {
						t.Errorf("vscode workspace config stores the API key in plaintext")
					}
				}
			}
			// Second install is a no-op that reports unchanged.
			out2, err := runWithEnv(t, []string{"mcp", "install", client, "--path", path, "--json"}, env)
			if err != nil {
				t.Fatalf("second install: %v", err)
			}
			var res2 struct {
				Changed bool `json:"changed"`
				Written bool `json:"written"`
			}
			json.Unmarshal([]byte(strings.TrimSpace(out2)), &res2)
			if res2.Changed || res2.Written {
				t.Errorf("second install changed=%v written=%v, want false/false", res2.Changed, res2.Written)
			}
			// Dry run on a new path writes nothing but shows the diff.
			dryPath := filepath.Join(t.TempDir(), "dry.json")
			out3, err := runWithEnv(t, []string{"mcp", "install", client, "--path", dryPath, "--dry-run"}, env)
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			if _, err := os.Stat(dryPath); !os.IsNotExist(err) {
				t.Errorf("dry run wrote %s", dryPath)
			}
			if !strings.Contains(out3, "dry run") || !strings.Contains(out3, "herald") || strings.Contains(out3, "hk_live_install_secret") {
				t.Errorf("dry run out = %q", out3)
			}
		})
	}

	// Default target paths under HOME/XDG are wired for each client.
	for _, tc := range []struct{ client, want string }{
		{"claude", filepath.Join(home, ".claude.json")},
		{"cursor", filepath.Join(home, ".cursor", "mcp.json")},
		{"codex", filepath.Join(home, ".codex", "config.toml")},
		{"opencode", filepath.Join(xdg, "opencode", "opencode.json")},
	} {
		if _, err := runWithEnv(t, []string{"mcp", "install", tc.client, "--json"}, env); err != nil {
			t.Fatalf("default install %s: %v", tc.client, err)
		}
		if _, err := os.Stat(tc.want); err != nil {
			t.Errorf("default install %s did not write %s: %v", tc.client, tc.want, err)
		}
	}
	if _, err := runWithEnv(t, []string{"mcp", "install", "unknown", "--json"}, env); err == nil || exitCodeOf(err) != exitUsage {
		t.Fatalf("unknown client err = %v", err)
	}
}

func TestMCPServeOverStdio(t *testing.T) {
	oldStdin := cliStdin
	cliStdin = strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n")
	defer func() { cliStdin = oldStdin }()
	env := map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_BASE_URL": "http://127.0.0.1:1"}
	out, err := runWithEnv(t, []string{"mcp", "serve"}, env)
	if err != nil {
		t.Fatalf("mcp serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("mcp serve lines = %d: %q", len(lines), out)
	}
	if !strings.Contains(lines[1], `"tools"`) || !strings.Contains(lines[1], `"emails"`) {
		t.Fatalf("tools/list line = %s", lines[1])
	}
	if strings.Contains(out, "hk_live_x") {
		t.Fatalf("stdio output leaked API key: %s", out)
	}
}

func TestCLIHelpIsSideEffectFreeAcrossCommands(t *testing.T) {
	srv, reqs, mu := newCLIServer(t, http.StatusOK, `{}`)
	defer srv.Close()
	badConfig := filepath.Join(t.TempDir(), "profiles.json")
	if err := os.WriteFile(badConfig, []byte(`{not valid json`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"HERALD_API_URL":     srv.URL,
		"HERALD_API_KEY":     "hk_live_help_secret",
		"HERALD_CONFIG_PATH": badConfig,
	}
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--help"}, "usage:"},
		{[]string{"-h"}, "usage:"},
		{[]string{"help"}, "usage:"},
		{[]string{"domains", "--help"}, "herald domains"},
		{[]string{"emails", "--help"}, "herald emails"},
		{[]string{"emails", "list", "--help"}, "usage: herald emails list"},
		{[]string{"emails", "send", "-h"}, "usage: herald emails send"},
		{[]string{"events", "tail", "--help"}, "herald events tail"},
		{[]string{"mcp", "install", "claude", "--help"}, "herald mcp install"},
		{[]string{"mcp", "install", "--help"}, "herald mcp install"},
		{[]string{"mcp", "serve", "--help"}, "herald mcp serve"},
		{[]string{"doctor", "--help"}, "herald doctor"},
		{[]string{"doctor", "direct", "--help"}, "herald doctor direct"},
		{[]string{"completion", "--help"}, "herald completion"},
		{[]string{"login", "--help"}, "herald login"},
		{[]string{"profiles", "--help"}, "herald profiles"},
		{[]string{"profiles", "list", "--help"}, "herald profiles list"},
		{[]string{"send", "--help"}, "herald send"},
		{[]string{"keys", "--help"}, "herald keys"},
		{[]string{"config", "check", "--help"}, "herald config check"},
		{[]string{"--profile", "prod", "emails", "send", "--help"}, "herald emails send"},
		{[]string{"domains", "help"}, "herald domains"},
		{[]string{"emails", "list", "help"}, "usage: herald emails list"},
		{[]string{"emails", "send", "help"}, "usage: herald emails send"},
		{[]string{"mcp", "install", "claude", "help"}, "herald mcp install"},
	}
	for _, tc := range cases {
		out, err := runWithEnv(t, tc.args, env)
		if err != nil {
			t.Fatalf("help %v: %v", tc.args, err)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("help %v output = %q, want %q", tc.args, out, tc.want)
		}
	}
	if got, _ := os.ReadFile(badConfig); string(got) != `{not valid json` {
		t.Errorf("help modified profile config: %q", got)
	}
	mu.Lock()
	if len(*reqs) != 0 {
		t.Fatalf("help made %d network requests: %+v", len(*reqs), *reqs)
	}
	mu.Unlock()
	// Every generated coverage command supports side-effect-free --help.
	spec := surface.MustLoad()
	cov := surface.MustCoverage()
	idx := surface.BuildCommands(spec, cov)
	for _, cmd := range idx.Commands {
		out, err := runWithEnv(t, append(append([]string{}, cmd.Words...), "--help"), env)
		if err != nil {
			t.Fatalf("help %q: %v", cmd.Text, err)
		}
		if !strings.Contains(out, "usage: herald "+cmd.Text) {
			t.Errorf("help %q output = %q", cmd.Text, out)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*reqs) != 0 {
		t.Fatalf("generated command help made network requests: %d", len(*reqs))
	}
}

func TestMCPInstallMasksOtherServerSecrets(t *testing.T) {
	env := map[string]string{
		"HERALD_API_KEY":  "hk_live_install_secret",
		"HERALD_BASE_URL": "http://localhost:9090",
		"HERALD_PROJECT":  "acme",
	}
	ghToken := "ghp_" + strings.Repeat("a", 24)
	openAIKey := "sk-proj-" + strings.Repeat("b", 20)
	jsonSeed := fmt.Sprintf(`{"mcpServers":{"other":{"command":"x","env":{"GITHUB_TOKEN":"%s","OPENAI_API_KEY":"%s"}}}}`, ghToken, openAIKey)
	tomlSeed := fmt.Sprintf("model = \"gpt\"\n\n[mcp_servers.other]\ncommand = \"x\"\n\n[mcp_servers.other.env]\nGITHUB_TOKEN = \"%s\"\nOPENAI_API_KEY = \"%s\"\n", ghToken, openAIKey)
	secrets := []string{ghToken, openAIKey, "hk_live_install_secret"}
	for _, tc := range []struct {
		client, seed string
	}{
		{"claude", jsonSeed},
		{"codex", tomlSeed},
	} {
		for _, dry := range []bool{true, false} {
			for _, asJSON := range []bool{true, false} {
				t.Run(tc.client+map[bool]string{true: "-dry", false: "-write"}[dry]+map[bool]string{true: "-json", false: "-text"}[asJSON], func(t *testing.T) {
					path := filepath.Join(t.TempDir(), "config")
					if err := os.WriteFile(path, []byte(tc.seed), 0o600); err != nil {
						t.Fatal(err)
					}
					args := []string{"mcp", "install", tc.client, "--path", path}
					if dry {
						args = append(args, "--dry-run")
					}
					if asJSON {
						args = append(args, "--json")
					}
					out, err := runWithEnv(t, args, env)
					if err != nil {
						t.Fatalf("install: %v", err)
					}
					for _, sec := range secrets {
						if strings.Contains(out, sec) {
							t.Fatalf("install output leaked %q: %s", sec, out)
						}
					}
					if !strings.Contains(out, "herald") {
						t.Errorf("install output missing herald change: %s", out)
					}
					raw, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if dry {
						if string(raw) != tc.seed {
							t.Errorf("dry-run modified config")
						}
					} else {
						if !strings.Contains(string(raw), secrets[0]) || !strings.Contains(string(raw), secrets[1]) {
							t.Errorf("normal install lost other server secrets")
						}
					}
				})
			}
		}
	}
}

func TestCLIStreamingDownloadsAboveOneMiB(t *testing.T) {
	payload := make([]byte, (2<<20)+123)
	for i := range payload {
		payload[i] = byte(i % 256)
	}
	var mu sync.Mutex
	var lastPath, lastQuery, lastCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastPath, lastQuery = r.URL.Path, r.URL.RawQuery
		mu.Unlock()
		ct := "application/octet-stream"
		switch {
		case r.URL.Path == "/v1/audit-log/export":
			ct = "application/x-ndjson"
		case (r.URL.Path == "/v1/suppressions" || r.URL.Path == "/v1/contacts") && r.URL.Query().Get("format") == "csv":
			ct = "text/csv; charset=utf-8"
		case strings.HasSuffix(r.URL.Path, "/recording"):
			ct = "audio/mpeg"
		case strings.Contains(r.URL.Path, "/attachments/"):
			ct = "application/octet-stream"
			w.Header().Set("Content-Disposition", `attachment; filename="big.bin"`)
		}
		mu.Lock()
		lastCT = ct
		mu.Unlock()
		w.Header().Set("Content-Type", ct)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	env := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_stream"}
	cases := []struct {
		name  string
		args  []string
		path  string
		query string
		ct    string
	}{
		{"emails attachment", []string{"emails", "attachment", "em_big", "0"}, "/v1/emails/em_big/attachments/0", "", "application/octet-stream"},
		{"inbound attachment", []string{"inbound", "attachment", "in_big", "2"}, "/v1/inbound/in_big/attachments/2", "", "application/octet-stream"},
		{"voice recording", []string{"voice", "calls", "recording", "vc_big"}, "/v1/voice/calls/vc_big/recording", "", "audio/mpeg"},
		{"audit export", []string{"audit", "export", "--format", "jsonl"}, "/v1/audit-log/export", "format=jsonl", "application/x-ndjson"},
		{"suppressions csv", []string{"suppressions", "list", "--format", "csv"}, "/v1/suppressions", "format=csv", "text/csv; charset=utf-8"},
		{"contacts csv", []string{"contacts", "list", "--format", "csv"}, "/v1/contacts", "format=csv", "text/csv; charset=utf-8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runWithEnv(t, tc.args, env)
			if err != nil {
				t.Fatalf("human download: %v", err)
			}
			if out != string(payload) {
				t.Fatalf("human bytes len=%d, want %d (prefix match=%v)", len(out), len(payload), strings.HasPrefix(out, string(payload[:64])))
			}
			mu.Lock()
			path, query, ct := lastPath, lastQuery, lastCT
			mu.Unlock()
			queryOK := query == tc.query
			if tc.query != "" {
				queryOK = strings.Contains(query, tc.query)
			}
			if path != tc.path || !queryOK || ct != tc.ct {
				t.Fatalf("request path=%q query=%q ct=%q, want %q containing %q %q", path, query, ct, tc.path, tc.query, tc.ct)
			}
			out, err = runWithEnv(t, append(append([]string{}, tc.args...), "--json"), env)
			if err != nil {
				t.Fatalf("json download: %v", err)
			}
			var wrapped struct {
				ContentType   string `json:"content_type"`
				Bytes         int    `json:"bytes"`
				ContentBase64 string `json:"content_base64"`
				Filename      string `json:"filename"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &wrapped); err != nil {
				t.Fatalf("json download output = %q: %v", out[:min(len(out), 200)], err)
			}
			if wrapped.Bytes != len(payload) || wrapped.ContentType != tc.ct {
				t.Fatalf("json download metadata = %+v, want bytes=%d ct=%q", wrapped, len(payload), tc.ct)
			}
			decoded, err := base64.StdEncoding.DecodeString(wrapped.ContentBase64)
			if err != nil || !bytes.Equal(decoded, payload) {
				t.Fatalf("json base64 decoded len=%d, want %d (err %v)", len(decoded), len(payload), err)
			}
			if strings.Contains(tc.path, "/attachments/") && wrapped.Filename != "big.bin" {
				t.Errorf("json filename = %q, want big.bin", wrapped.Filename)
			}
		})
	}
	// Non-2xx JSON errors are rejected and print nothing as binary.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"There is no attachment at that index."}}`))
	}))
	defer errSrv.Close()
	badEnv := map[string]string{"HERALD_API_URL": errSrv.URL, "HERALD_API_KEY": "hk_live_stream"}
	out, err := runWithEnv(t, []string{"emails", "attachment", "em_missing", "0"}, badEnv)
	if err == nil || exitCodeOf(err) != exitNotFound || !strings.Contains(err.Error(), "not_found") {
		t.Fatalf("missing attachment err = %v code=%d, want exitNotFound not_found", err, exitCodeOf(err))
	}
	if out != "" {
		t.Fatalf("missing attachment wrote stdout: %q", out)
	}
	// Stream-only operations must stream valid text/JSON/XML/HTML attachments too.
	for _, tc := range []struct {
		name, ct, filename string
		body               []byte
	}{
		{"text/plain", "text/plain; charset=utf-8", "notes.txt", []byte("From: notes\r\nhello\n")},
		{"text/html", "text/html; charset=utf-8", "note.html", []byte("<h1>hello</h1>")},
		{"application/xml", "application/xml", "note.xml", []byte("<note>hello</note>")},
		{"image/svg+xml", "image/svg+xml", "note.svg", []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>")},
		{"application/json", "application/json", "note.json", []byte(`{"hello":"world"}`)},
		{"application/vnd.api+json", "application/vnd.api+json", "note.api.json", []byte(`{"data":[]}`)},
	} {
		t.Run("mime "+tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.ct)
				w.Header().Set("Content-Disposition", `attachment; filename="`+tc.filename+`"`)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(tc.body)
			}))
			defer srv.Close()
			localEnv := map[string]string{"HERALD_API_URL": srv.URL, "HERALD_API_KEY": "hk_live_stream"}
			out, err := runWithEnv(t, []string{"emails", "attachment", "em_file", "0"}, localEnv)
			if err != nil {
				t.Fatalf("human stream: %v", err)
			}
			if out != string(tc.body) {
				t.Fatalf("human bytes = %q, want %q", out, tc.body)
			}
			out, err = runWithEnv(t, []string{"emails", "attachment", "em_file", "0", "--json"}, localEnv)
			if err != nil {
				t.Fatalf("json stream: %v", err)
			}
			var wrapped struct {
				ContentType   string `json:"content_type"`
				MediaType     string `json:"media_type"`
				Charset       string `json:"charset"`
				Filename      string `json:"filename"`
				Bytes         int    `json:"bytes"`
				ContentBase64 string `json:"content_base64"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &wrapped); err != nil {
				t.Fatalf("json stream output = %q: %v", out, err)
			}
			decoded, err := base64.StdEncoding.DecodeString(wrapped.ContentBase64)
			if err != nil || !bytes.Equal(decoded, tc.body) {
				t.Fatalf("json base64 = %v (err %v), want %q", decoded, err, tc.body)
			}
			if wrapped.ContentType != tc.ct || wrapped.Bytes != len(tc.body) || wrapped.Filename != tc.filename {
				t.Fatalf("json metadata = %+v, want ct=%q filename=%q bytes=%d", wrapped, tc.ct, tc.filename, len(tc.body))
			}
			if strings.Contains(tc.ct, "text/plain") && (wrapped.MediaType != "text/plain" || wrapped.Charset != "utf-8") {
				t.Errorf("text/plain media metadata = %+v", wrapped)
			}
		})
	}
}
