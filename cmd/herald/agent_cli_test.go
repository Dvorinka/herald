package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentCLIFormattingAndPagination(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("cursor") == "" {
			_, _ = w.Write([]byte(`{"data":[{"id":"dom_1","name":"a.example","meta":{"region":"eu"}},{"id":"dom_2","name":"b.example","meta":{"region":"us"}}],"next_cursor":"p2"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"dom_3","name":"c.example","meta":{"region":"eu"}}]}`))
	}))
	defer srv.Close()

	env := func(k string) string {
		switch k {
		case "HERALD_API_URL":
			return srv.URL
		case "HERALD_API_KEY":
			return "hk_test_1234567890"
		case "HERALD_CONFIG_PATH":
			return filepath.Join(t.TempDir(), "profiles.json")
		}
		return ""
	}

	var buf bytes.Buffer
	if handled, err := runGenericCLI(context.Background(), []string{"domains", "list", "--all", "--fields", "id,meta.region", "-o", "jsonl"}, env, &buf, srv.Client()); !handled || err != nil {
		t.Fatalf("jsonl run: handled=%v err=%v", handled, err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 paginated calls, got %d", calls)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"dom_1"`) || !strings.Contains(lines[0], `"meta.region":"eu"`) {
		t.Fatalf("unexpected jsonl output:\n%s", buf.String())
	}

	buf.Reset()
	if handled, err := runGenericCLI(context.Background(), []string{"domains", "list", "--all", "-q"}, env, &buf, srv.Client()); !handled || err != nil {
		t.Fatalf("quiet run: handled=%v err=%v", handled, err)
	}
	if strings.TrimSpace(buf.String()) != "dom_1\ndom_2\ndom_3" {
		t.Fatalf("unexpected quiet output: %q", buf.String())
	}

	buf.Reset()
	if handled, err := runGenericCLI(context.Background(), []string{"domains", "list", "--fields", "id,name", "-o", "table"}, env, &buf, srv.Client()); !handled || err != nil {
		t.Fatalf("table run: handled=%v err=%v", handled, err)
	}
	if !strings.Contains(buf.String(), "id") || !strings.Contains(buf.String(), "dom_1") {
		t.Fatalf("unexpected table output:\n%s", buf.String())
	}

	buf.Reset()
	if handled, err := runGenericCLI(context.Background(), []string{"domains", "list", "--fields", "id", "-o", "yaml"}, env, &buf, srv.Client()); !handled || err != nil {
		t.Fatalf("yaml run: handled=%v err=%v", handled, err)
	}
	if !strings.Contains(buf.String(), "data:") || !strings.Contains(buf.String(), "id: dom_1") {
		t.Fatalf("unexpected yaml output:\n%s", buf.String())
	}
}

func TestAgentCLISchemaStatusSetupListen(t *testing.T) {
	// 1. Offline schema dump.
	var buf bytes.Buffer
	if err := schemaCLI([]string{"domains", "--output", "json"}, &buf); err != nil {
		t.Fatalf("schemaCLI: %v", err)
	}
	var sch struct {
		Count int `json:"count"`
		Data  []struct {
			Command string `json:"command"`
		} `json:"data"`
	}
	if err := json.Unmarshal(buf.Bytes(), &sch); err != nil || sch.Count == 0 {
		t.Fatalf("invalid schema output: err=%v count=%d", err, sch.Count)
	}

	// 2. Status + setup + webhooks listen against mock HTTP server.
	var gotSig, gotID, gotBody string
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotSig = r.Header.Get("webhook-signature")
		gotID = r.Header.Get("webhook-id")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/readyz":
			_, _ = w.Write([]byte(`{"status":"ready"}`))
		case "/v1/dashboard/bootstrap":
			_, _ = w.Write([]byte(`{"queue_depth":2,"counts":{"domains":1,"providers":1,"emails":5}}`))
		case "/v1/instance/posture":
			_, _ = w.Write([]byte(`{"controls":{"tls_pq_mode":"hybrid"}}`))
		case "/v1/events/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("id: evt_42\ndata: {\"type\":\"email.sent\"}\n\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	env := func(k string) string {
		switch k {
		case "HERALD_API_URL":
			return srv.URL
		case "HERALD_API_KEY":
			return "hk_test_setupkey"
		case "HERALD_CONFIG_PATH":
			return cfgPath
		}
		return ""
	}

	buf.Reset()
	if err := statusCLI(context.Background(), []string{"--json"}, env, &buf, srv.Client()); err != nil {
		t.Fatalf("statusCLI: %v", err)
	}
	if !strings.Contains(buf.String(), `"tls_pq_mode":"hybrid"`) {
		t.Fatalf("statusCLI missing posture: %s", buf.String())
	}

	buf.Reset()
	if err := setupCLI(context.Background(), []string{"--url", srv.URL, "--project", "acme", "--non-interactive", "--json"}, env, &buf, srv.Client()); err != nil {
		t.Fatalf("setupCLI: %v", err)
	}
	if !strings.Contains(buf.String(), `"ok":true`) {
		t.Fatalf("setupCLI unexpected output: %s", buf.String())
	}

	// Non-loopback forward rejected without --allow-remote.
	if err := webhooksListenCLI(context.Background(), []string{"--forward", "https://evil.example/hook"}, env, &buf, srv.Client()); err == nil {
		t.Fatal("expected non-loopback forward URL to be rejected")
	}

	buf.Reset()
	if err := webhooksListenCLI(context.Background(), []string{"--forward", receiver.URL, "--secret", "whsec_test", "--once"}, env, &buf, srv.Client()); err != nil {
		t.Fatalf("webhooksListenCLI: %v", err)
	}
	if gotID != "evt_42" || !strings.HasPrefix(gotSig, "v1,") || !strings.Contains(gotBody, "email.sent") {
		t.Fatalf("forwarded webhook mismatch: id=%q sig=%q body=%q", gotID, gotSig, gotBody)
	}
}
