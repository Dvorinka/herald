package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSettingsCLISecretStdinAndArgvRefusal(t *testing.T) {
	var seenMethod, seenPath, seenBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethod = r.Method
		seenPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		seenBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/settings/instance":
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"settings":[{"key":"log_level","env_var":"HERALD_LOG_LEVEL","group":"observability","type":"enum","value":"warn","default":"info","source":"env","secret":false,"secret_set":false,"bootstrap_only":false,"hot_reloadable":true,"restart_required":false,"drifted":false,"description":"Log level"}],"env_sync":{"status":"synced"},"restart_required":false}`))
				return
			}
			_, _ = w.Write([]byte(`{"settings":[],"env_sync":{"status":"synced"},"restart_required":false,"dry_run":false,"changes":[]}`))
		case "/v1/settings/schema":
			_, _ = w.Write([]byte(`{"groups":[],"settings":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	env := func(k string) string {
		switch k {
		case "HERALD_API_URL":
			return srv.URL
		case "HERALD_API_KEY":
			return "hk_live_test"
		default:
			return ""
		}
	}

	// Refuse secret on argv.
	var out bytes.Buffer
	handled, err := settingsCLI(context.Background(), []string{"set", "smtp_password", "leaked-on-argv"}, env, &out, srv.Client())
	if !handled || err == nil || !strings.Contains(err.Error(), "--stdin") {
		t.Fatalf("expected argv secret refusal, handled=%v err=%v", handled, err)
	}

	// Accept secret via --stdin.
	origStdin := cliStdin
	cliStdin = strings.NewReader("safe-stdin-secret\n")
	t.Cleanup(func() { cliStdin = origStdin })
	out.Reset()
	handled, err = settingsCLI(context.Background(), []string{"set", "smtp_password", "--stdin", "--json"}, env, &out, srv.Client())
	if !handled || err != nil {
		t.Fatalf("stdin secret set failed: handled=%v err=%v", handled, err)
	}
	if seenMethod != http.MethodPatch || seenPath != "/v1/settings/instance" {
		t.Fatalf("unexpected request: %s %s", seenMethod, seenPath)
	}
	var payload struct {
		Values map[string]string `json:"values"`
	}
	if err := json.Unmarshal([]byte(seenBody), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Values["smtp_password"] != "safe-stdin-secret" {
		t.Fatalf("unexpected secret payload: %+v", payload)
	}

	// `settings list` and `settings get` work.
	out.Reset()
	if handled, err := settingsCLI(context.Background(), []string{"get", "log_level"}, env, &out, srv.Client()); !handled || err != nil || !strings.Contains(out.String(), "log_level=warn") {
		t.Fatalf("get failed: handled=%v err=%v out=%s", handled, err, out.String())
	}

	// Project sub-noun falls through to generic CLI.
	if handled, err := settingsCLI(context.Background(), []string{"retention", "get"}, env, &out, srv.Client()); handled || err != nil {
		t.Fatalf("expected retention to fall through, handled=%v err=%v", handled, err)
	}
}
