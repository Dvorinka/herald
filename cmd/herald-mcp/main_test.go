package main

import (
	"context"
	"strings"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if _, err := loadConfig(env(map[string]string{})); err == nil || !strings.Contains(err.Error(), "HERALD_API_KEY") {
		t.Fatalf("missing key err = %v", err)
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_BASE_URL": "ftp://x"})); err == nil || !strings.Contains(err.Error(), "HERALD_BASE_URL") {
		t.Fatalf("bad base url err = %v", err)
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_API_KEY": "hk_live_x", "HERALD_MCP_MAX_RAW_BYTES": "0"})); err == nil || !strings.Contains(err.Error(), "HERALD_MCP_MAX_RAW_BYTES") {
		t.Fatalf("bad raw cap err = %v", err)
	}
	c, err := loadConfig(env(map[string]string{
		"HERALD_API_KEY": "hk_live_x", "HERALD_API_URL": "http://localhost:9090/", "HERALD_PROJECT": "acme",
		"HERALD_MCP_MAX_RAW_BYTES": "52428800", "HERALD_UI_URL": "https://mail.example.com/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.baseURL != "http://localhost:9090" || c.apiKey != "hk_live_x" || c.project != "acme" || c.maxRawBytes != 52428800 || c.uiBaseURL != "https://mail.example.com" {
		t.Fatalf("config = %+v", c)
	}
}

func TestRunMissingKeyFailsBeforeStdinAndStdioServes(t *testing.T) {
	var out, errOut strings.Builder
	if err := run(context.Background(), func(string) string { return "" }, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out, &errOut); err == nil || !strings.Contains(err.Error(), "HERALD_API_KEY") {
		t.Fatalf("err = %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want protocol silence on startup failure", out.String())
	}
	env := map[string]string{"HERALD_API_KEY": "hk_live_dummy", "HERALD_BASE_URL": "http://127.0.0.1:1"}
	out.Reset()
	errOut.Reset()
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"
	if err := run(context.Background(), func(k string) string { return env[k] }, strings.NewReader(input), &out, &errOut); err != nil {
		t.Fatalf("run stdio: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2: %q", len(lines), out.String())
	}
	if !strings.Contains(lines[1], `"tools"`) || !strings.Contains(lines[1], `"emails"`) {
		t.Fatalf("tools/list line = %s", lines[1])
	}
}
