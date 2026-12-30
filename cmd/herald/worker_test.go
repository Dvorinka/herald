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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestServeFlags(t *testing.T) {
	cases := []struct {
		args     []string
		noWorker bool
		wantErr  bool
	}{
		{nil, false, false},
		{[]string{"--no-worker"}, true, false},
		{[]string{"--no-worker", "--no-worker"}, true, false},
		{[]string{"--bogus"}, false, true},
		{[]string{"serve"}, false, true},
	}
	for _, c := range cases {
		got, err := serveFlags(c.args)
		if c.wantErr && err == nil {
			t.Errorf("serveFlags(%v): want error, got noWorker=%v", c.args, got)
		}
		if !c.wantErr && (err != nil || got != c.noWorker) {
			t.Errorf("serveFlags(%v): got (%v, %v), want (%v, nil)", c.args, got, err, c.noWorker)
		}
	}
}

// TestWorkerProcessDrainsWithoutHTTP proves the split deployment end to end:
// `serve --no-worker` accepts and queues mail but neither attempts it nor
// delivers webhooks, then a bare `herald worker` process does both loops —
// and listens on no HTTP port.
func TestWorkerProcessDrainsWithoutHTTP(t *testing.T) {
	pool := testdb.New(t)
	databaseURL := scratchDatabaseURL(t, pool)

	tmp := t.TempDir()
	binary := filepath.Join(tmp, "herald")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := exec.Command("go", "build", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build herald: %v\n%s", err, redactKeys(string(out)))
	}

	common := map[string]string{
		"HERALD_DATABASE_URL":              databaseURL,
		"HERALD_SECRET_KEY":                base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
		"HERALD_OUTBOUND_PROVIDER":         "smtp",
		"HERALD_SMTP_HOST":                 "127.0.0.1",
		"HERALD_SMTP_PORT":                 "1", // nothing listens: attempts fail transiently, which is all we need to observe
		"HERALD_SMTP_SECURITY":             "none",
		"HERALD_WEBHOOK_PRIVATE_ALLOWLIST": "127.0.0.1",
		"HERALD_LOG_LEVEL":                 "error",
	}

	initCmd := exec.Command(binary, "init", "worker-smoke", "Worker Smoke")
	initCmd.Env = envWith(os.Environ(), map[string]string{"HERALD_DATABASE_URL": databaseURL})
	initOut, err := initCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("init smoke project: %v\n%s", err, redactKeys(string(initOut)))
	}
	adminKey := keyPattern.FindString(string(initOut))
	if adminKey == "" {
		t.Fatalf("init did not print an admin key: %s", redactKeys(string(initOut)))
	}
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO domains (id, project_id, name, status, dkim_private_encrypted, dkim_public_key)
		SELECT 'dom_worker_smoke', id, 'example.com', 'verified', '\x00'::bytea, 'test-public-key'
		FROM projects WHERE slug = 'worker-smoke'`); err != nil {
		t.Fatalf("seed verified sender domain: %v", err)
	}

	for _, args := range [][]string{{"serve", "--bogus"}, {"worker", "extra"}} {
		bad := exec.Command(binary, args...)
		bad.Env = envWith(os.Environ(), common)
		out, err := bad.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "herald worker") {
			t.Fatalf("%v: want usage error mentioning herald worker, got err=%v out=%s", args, err, redactKeys(string(out)))
		}
	}

	var hookHits atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hookHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hook.Close)

	start := func(args []string, addr string) (stop func(), done <-chan error, errs *lockedBuffer) {
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, binary, args...)
		buf := &lockedBuffer{}
		cmd.Stderr = buf
		env := map[string]string{}
		for k, v := range common {
			env[k] = v
		}
		env["HERALD_ADDR"] = addr
		cmd.Env = envWith(os.Environ(), env)
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatalf("start %v: %v", args, err)
		}
		d := make(chan error, 1)
		go func() { d <- cmd.Wait() }()
		t.Cleanup(func() {
			cancel()
			select {
			case <-d:
			case <-time.After(5 * time.Second):
				t.Errorf("%v did not stop", args)
			}
		})
		return cancel, d, buf
	}

	apiAddr := reserveAddr(t)
	_, apiDone, apiErr := start([]string{"serve", "--no-worker"}, apiAddr)
	baseURL := "http://" + apiAddr
	client := &http.Client{Timeout: 15 * time.Second}
	waitReady(t, client, baseURL, apiDone, apiErr)

	var endpoint struct {
		ID string `json:"id"`
	}
	postJSON(t, client, baseURL+"/v1/webhook-endpoints", adminKey, map[string]any{
		"url": hook.URL + "/hook", "events": []string{"email.*"},
	}, http.StatusCreated, &endpoint)
	if endpoint.ID == "" {
		t.Fatalf("webhook endpoint create returned no id")
	}

	var sent struct {
		ID string `json:"id"`
	}
	postJSON(t, client, baseURL+"/v1/emails", adminKey, map[string]any{
		"from": "Sender <sender@example.com>", "to": []string{"customer@example.com"},
		"subject": "Worker split", "text": "body",
	}, http.StatusAccepted, &sent)
	if sent.ID == "" {
		t.Fatalf("send returned no email id")
	}

	// API-only mode: queued, but no attempt and no webhook delivery. The
	// loops poll every second, so two seconds is long enough to catch a
	// serve that wrongly starts them anyway.
	time.Sleep(2 * time.Second)
	if n := hookHits.Load(); n != 0 {
		t.Fatalf("webhook delivered %d times while only the API was running", n)
	}
	if hasEventType(t, client, baseURL, adminKey, sent.ID, "email.attempted") {
		t.Fatalf("email was attempted while only the API was running")
	}

	workerAddr := reserveAddr(t)
	_, workerDone, workerErr := start([]string{"worker"}, workerAddr)

	probe := &http.Client{Timeout: 500 * time.Millisecond}
	if res, err := probe.Get("http://" + workerAddr + "/healthz"); err == nil {
		res.Body.Close()
		t.Fatalf("worker answered HTTP on %s; it must not listen", workerAddr)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		if hookHits.Load() > 0 && hasEventType(t, client, baseURL, adminKey, sent.ID, "email.attempted") {
			break
		}
		select {
		case err := <-workerDone:
			t.Fatalf("herald worker exited early: %v\n%s", err, redactKeys(workerErr.String()))
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker did not drain within 10s: hookHits=%d attempted=%v\n%s",
				hookHits.Load(), hasEventType(t, client, baseURL, adminKey, sent.ID, "email.attempted"), redactKeys(workerErr.String()))
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func hasEventType(t *testing.T, client *http.Client, baseURL, key, subjectID, typ string) bool {
	t.Helper()
	req, err := http.NewRequest("GET", fmt.Sprintf("%s/v1/events?subject_id=%s", baseURL, subjectID), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("list events: HTTP %d", res.StatusCode)
	}
	var body struct {
		Data []struct {
			Type string `json:"type"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatalf("decode events: %v", err)
	}
	for _, e := range body.Data {
		if e.Type == typ {
			return true
		}
	}
	return false
}
