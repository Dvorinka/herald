package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/testdb"
)

var keyPattern = regexp.MustCompile(`hk_(?:live|test)_[a-z2-7]+`)

func TestCloudflareWorkerToHeraldEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatalf("node is required for the reference Cloudflare Worker end-to-end test: %v", err)
	}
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

	initCmd := exec.Command(binary, "init", "smoke", "Smoke")
	initCmd.Env = envWith(os.Environ(), map[string]string{"HERALD_DATABASE_URL": databaseURL})
	initOut, err := initCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("init smoke project: %v\n%s", err, redactKeys(string(initOut)))
	}
	adminKey := keyPattern.FindString(string(initOut))
	if adminKey == "" {
		t.Fatalf("init smoke project did not print an admin key: %s", redactKeys(string(initOut)))
	}

	addr := reserveAddr(t)
	ctx, stop := context.WithCancel(context.Background())
	server := exec.CommandContext(ctx, binary, "serve")
	var serverErr lockedBuffer
	server.Stderr = &serverErr
	server.Env = envWith(os.Environ(), map[string]string{
		"HERALD_DATABASE_URL":      databaseURL,
		"HERALD_ADDR":              addr,
		"HERALD_LOG_LEVEL":         "error",
		"HERALD_SECRET_KEY":        base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)),
		"HERALD_OUTBOUND_PROVIDER": "smtp",
		"HERALD_SMTP_HOST":         "127.0.0.1",
		"HERALD_SMTP_PORT":         "1",
		"HERALD_SMTP_SECURITY":     "none",
	})
	if err := server.Start(); err != nil {
		t.Fatalf("start herald: %v", err)
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Wait() }()
	t.Cleanup(func() {
		stop()
		select {
		case <-serverDone:
		case <-time.After(5 * time.Second):
			t.Errorf("herald did not stop")
		}
	})

	baseURL := "http://" + addr
	// Generous enough for a -race server sharing Postgres with the parallel
	// package test binaries; the assertions below still check every reply.
	client := &http.Client{Timeout: 15 * time.Second}
	waitReady(t, client, baseURL, serverDone, &serverErr)

	inboundKey := createScopedKey(t, client, baseURL, adminKey, "worker-push", []string{"inbound"})
	readKey := createScopedKey(t, client, baseURL, adminKey, "operator-read", []string{"read"})
	raw := []byte("From: Sender <sender@example.com>\r\nTo: inbound@example.com\r\nSubject: Worker end-to-end\r\nDate: Thu, 10 Dec 2026 10:00:00 +0000\r\nMessage-ID: <worker-e2e@example.com>\r\n\r\nbody bytes \x01\xff\r\n")

	first := pushWithWorker(t, baseURL, inboundKey, raw)
	if first.ID == "" || first.R2Writes != 1 || first.BackupBase64 != base64.StdEncoding.EncodeToString(raw) {
		t.Fatalf("first worker push did not preserve and accept the raw message: %+v", first)
	}
	second := pushWithWorker(t, baseURL, inboundKey, raw)
	if second.ID != first.ID || second.R2Writes != 1 || second.BackupBase64 != first.BackupBase64 {
		t.Fatalf("byte-identical worker retry was not absorbed: first %+v second %+v", first, second)
	}
	retryID, retryDuplicate := postInboundJSON(t, client, baseURL, inboundKey, raw)
	if retryID != first.ID || !retryDuplicate {
		t.Fatalf("JSON retry contract: id=%q duplicate=%v, want id=%q duplicate=true", retryID, retryDuplicate, first.ID)
	}

	req, err := http.NewRequest("GET", baseURL+"/v1/inbound/"+first.ID+"/raw", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+readKey)
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("read raw inbound: %v", err)
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read raw response: %v", err)
	}
	if res.StatusCode != http.StatusOK || !bytes.Equal(got, raw) || !strings.HasPrefix(res.Header.Get("Content-Type"), "message/rfc822") {
		t.Fatalf("raw retrieval: status=%d type=%q byte_identical=%v", res.StatusCode, res.Header.Get("Content-Type"), bytes.Equal(got, raw))
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type workerPushResult struct {
	ID           string `json:"id"`
	R2Writes     int    `json:"r2Writes"`
	BackupBase64 string `json:"backupBase64"`
}

func pushWithWorker(t *testing.T, baseURL, inboundKey string, raw []byte) workerPushResult {
	t.Helper()
	cmd := exec.Command("node", filepath.Join("..", "..", "examples", "cloudflare-email-worker", "herald-smoke.mjs"))
	cmd.Env = envWith(os.Environ(), map[string]string{
		"HERALD_BASE_URL":    baseURL,
		"HERALD_INBOUND_KEY": inboundKey,
		"SMOKE_RAW_B64":      base64.StdEncoding.EncodeToString(raw),
	})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("reference worker push: %v\n%s", err, redactKeys(string(out)))
	}
	line := bytes.TrimSpace(out)
	var result workerPushResult
	if err := json.Unmarshal(line, &result); err != nil {
		t.Fatalf("reference worker output is not smoke JSON: %v\n%s", err, redactKeys(string(out)))
	}
	return result
}

func postInboundJSON(t *testing.T, client *http.Client, baseURL, inboundKey string, raw []byte) (string, bool) {
	t.Helper()
	var accepted struct {
		ID        string `json:"id"`
		Duplicate bool   `json:"duplicate"`
	}
	postJSON(t, client, baseURL+"/v1/inbound", inboundKey, map[string]any{
		"raw":        base64.StdEncoding.EncodeToString(raw),
		"recipients": []string{"inbound@example.com"},
	}, http.StatusAccepted, &accepted)
	return accepted.ID, accepted.Duplicate
}

func createScopedKey(t *testing.T, client *http.Client, baseURL, adminKey, name string, scopes []string) string {
	t.Helper()
	var created struct {
		Key string `json:"key"`
	}
	postJSON(t, client, baseURL+"/v1/api-keys", adminKey, map[string]any{
		"name":   name,
		"scopes": scopes,
	}, http.StatusCreated, &created)
	if created.Key == "" {
		t.Fatalf("create %s key response did not contain the one-time key", name)
	}
	return created.Key
}

func postJSON(t *testing.T, client *http.Client, url, key string, input any, wantStatus int, output any) {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer res.Body.Close()
	responseBody, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read POST %s response: %v", url, err)
	}
	if res.StatusCode != wantStatus {
		t.Fatalf("POST %s: HTTP %d: %s", url, res.StatusCode, redactKeys(string(responseBody)))
	}
	if err := json.Unmarshal(responseBody, output); err != nil {
		t.Fatalf("POST %s response is not the expected JSON: %v", url, err)
	}
}

func waitReady(t *testing.T, client *http.Client, baseURL string, serverDone <-chan error, serverErr *lockedBuffer) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := client.Get(baseURL + "/readyz")
		if err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return
			}
		}
		select {
		case err := <-serverDone:
			t.Fatalf("herald exited before readyz: %v\n%s", err, redactKeys(serverErr.String()))
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("herald was not ready within 10s\n%s", redactKeys(serverErr.String()))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func reserveAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release reserved port: %v", err)
	}
	return addr
}

func scratchDatabaseURL(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	u, err := url.Parse(os.Getenv("HERALD_DATABASE_URL"))
	if err != nil {
		t.Fatal("HERALD_DATABASE_URL is not a valid URL")
	}
	u.Path = "/" + pool.Config().ConnConfig.Database
	return u.String()
}

func envWith(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := overrides[name]; !replaced {
			out = append(out, entry)
		}
	}
	for name, value := range overrides {
		out = append(out, name+"="+value)
	}
	return out
}

func redactKeys(s string) string {
	return keyPattern.ReplaceAllString(s, "hk_REDACTED")
}
