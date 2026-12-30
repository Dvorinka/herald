package api

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type providerResponse struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Type           string  `json:"type"`
	Region         *string `json:"region"`
	Host           *string `json:"host"`
	Port           *int    `json:"port"`
	Security       *string `json:"security"`
	HELO           *string `json:"helo"`
	CredentialsSet bool    `json:"credentials_set"`
}

func createSMTPProvider(t *testing.T, r http.Handler, key string) providerResponse {
	t.Helper()
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "local relay", "type": "smtp", "host": "127.0.0.1", "port": 2525,
		"username": "relayuser", "password": "relay-secret-pw", "security": "none",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create smtp provider: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "relay-secret-pw") || strings.Contains(rec.Body.String(), "relayuser") {
		t.Fatalf("create provider response exposes credentials: %s", rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.ID == "" || out.Type != "smtp" || !out.CredentialsSet || out.Port == nil || *out.Port != 2525 {
		t.Fatalf("created provider: %+v", out)
	}
	return out
}

func TestProviderCredentialsAreEncryptedAndWriteOnly(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	created := createSMTPProvider(t, r, key)

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "local relay", "type": "smtp", "host": "127.0.0.1",
	}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "provider_exists") {
		t.Fatalf("duplicate provider name: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "GET", "/v1/providers", key, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "relay-secret-pw") || strings.Contains(rec.Body.String(), "relayuser") {
		t.Fatalf("list providers exposes credentials or failed: %d %s", rec.Code, rec.Body)
	}

	// The stored blob decrypts to the submitted credentials and is not plaintext.
	ctx := context.Background()
	var sealed []byte
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "relay-secret-pw") {
		t.Fatal("provider credentials are stored in plaintext")
	}
	plain, err := secret.Open(secret.Key{}, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalProviderCredentials(plain)
	if err != nil || creds.Username != "relayuser" || creds.Password != "relay-secret-pw" {
		t.Fatalf("stored credentials = %+v, %v", creds, err)
	}

	// Partial update replaces only the password; the username survives.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"password": "rotated-pw"}, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "rotated-pw") {
		t.Fatalf("patch provider: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, created.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, _ = secret.Open(secret.Key{}, sealed)
	creds, _ = store.UnmarshalProviderCredentials(plain)
	if creds.Username != "relayuser" || creds.Password != "rotated-pw" {
		t.Fatalf("after patch credentials = %+v", creds)
	}

	// The type cannot change under the same id.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"type": "ses"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("type change: %d %s", rec.Code, rec.Body)
	}

	// Clearing both credential fields reports no credentials set.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+created.ID, key, map[string]any{"username": "", "password": ""}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear credentials: %d %s", rec.Code, rec.Body)
	}
	var cleared providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil || cleared.CredentialsSet {
		t.Fatalf("cleared provider %+v, %v", cleared, err)
	}
}

func TestProviderValidationAndScopes(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "aws", "type": "ses", "region": "eu-west-1", "access_key_id": "AKIAEXAMPLE",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("ses provider without secret: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "relay", "type": "smtp",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("smtp provider without host: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "relay", "type": "pigeon", "host": "127.0.0.1",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown provider type: %d %s", rec.Code, rec.Body)
	}

	ctx := context.Background()
	_, _, sendKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", sendKey, map[string]any{
		"name": "relay", "type": "smtp", "host": "127.0.0.1",
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-scoped provider create: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers", sendKey, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-scoped provider list: %d %s", rec.Code, rec.Body)
	}
}

// probeServer is a minimal plain-SMTP listener for test-connection:
// greeting, EHLO, AUTH PLAIN against one credential pair, QUIT.
type probeServer struct {
	port     int
	mu       sync.Mutex
	commands []string
}

func (s *probeServer) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func startProbeServer(t *testing.T, username, password string) *probeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	_, portText, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	s := &probeServer{port: port}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn, username, password)
		}
	}()
	return s
}

func (s *probeServer) serve(conn net.Conn, username, password string) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	write := func(line string) { _, _ = fmt.Fprintf(conn, "%s\r\n", line) }
	write("220 localhost ESMTP")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		s.mu.Lock()
		s.commands = append(s.commands, line)
		s.mu.Unlock()
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			write("250 localhost")
		case strings.HasPrefix(upper, "AUTH PLAIN "):
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(line, "AUTH PLAIN ")))
			if err != nil {
				write("535 malformed PLAIN response")
			} else if string(decoded) == "\x00"+username+"\x00"+password {
				write("235 Authentication successful")
			} else {
				write("535 authentication failed")
			}
		case strings.HasPrefix(upper, "MAIL FROM:"), strings.HasPrefix(upper, "RCPT TO:"):
			write("250 OK")
		case strings.HasPrefix(upper, "DATA"):
			write("354 End data with <CR><LF>.<CR><LF>")
		case upper == "QUIT":
			write("221 Bye")
			return
		default:
			write("502 unsupported")
		}
	}
}

type providerTestResult struct {
	ProviderID string `json:"provider_id"`
	OK         bool   `json:"ok"`
	LatencyMS  int64  `json:"latency_ms"`
	Detail     string `json:"detail"`
}

func TestDirectProviderRowAndDomainSelection(t *testing.T) {
	d := deps(testdb.New(t)) // instance provider is smtp
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	// A direct provider needs no credentials and no host.
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "direct mx", "type": "direct", "helo": "mail.example.com",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create direct provider: %d %s", rec.Code, rec.Body)
	}
	var direct providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &direct); err != nil {
		t.Fatal(err)
	}
	if direct.Type != "direct" || direct.CredentialsSet || direct.HELO == nil || *direct.HELO != "mail.example.com" {
		t.Fatalf("direct provider: %+v", direct)
	}

	// HELO is patchable without any credential fields.
	rec = jsonRequest(t, r, "PATCH", "/v1/providers/"+direct.ID, key, map[string]any{"helo": "mx.example.com"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch direct provider: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &direct); err != nil {
		t.Fatal(err)
	}
	if direct.HELO == nil || *direct.HELO != "mx.example.com" {
		t.Fatalf("patched direct provider: %+v", direct)
	}

	// A domain selecting the direct row gets a herald DKIM keypair:
	// direct delivery signs with it, so SPF + DKIM records are required.
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "directdom.example.com", "provider_id": direct.ID,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain on direct row: %d %s", rec.Code, rec.Body)
	}
	var domain struct {
		ID              string  `json:"id"`
		Provider        *string `json:"provider"`
		ProviderID      *string `json:"provider_id"`
		RecordsRequired int     `json:"records_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &domain); err != nil {
		t.Fatal(err)
	}
	if domain.Provider == nil || *domain.Provider != "direct" || domain.ProviderID == nil || *domain.ProviderID != direct.ID || domain.RecordsRequired != 2 {
		t.Fatalf("domain on direct row: %+v", domain)
	}
	var privateKey []byte
	if err := d.DB.QueryRow(ctx, `SELECT dkim_private_encrypted FROM domains WHERE id = $1`, domain.ID).Scan(&privateKey); err != nil {
		t.Fatal(err)
	}
	if len(privateKey) == 0 {
		t.Fatal("direct-selected domain stored no herald DKIM key")
	}
}

func TestProviderTestConnection(t *testing.T) {
	d := deps(testdb.New(t))
	allowLocal, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d.WebhookGuard = allowLocal
	key := projectAndKey(t, d)
	r := New(d)
	probe := startProbeServer(t, "relayuser", "relay-secret-pw")

	create := func(name, password string, port int, withCreds bool) providerResponse {
		t.Helper()
		body := map[string]any{
			"name": name, "type": "smtp", "host": "127.0.0.1", "port": port, "security": "none",
		}
		if withCreds {
			body["username"] = "relayuser"
			body["password"] = password
		}
		rec := jsonRequest(t, r, "POST", "/v1/providers", key, body, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, rec.Code, rec.Body)
		}
		var out providerResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	test := func(p providerResponse, token string) (*httptest.ResponseRecorder, providerTestResult) {
		t.Helper()
		rec := jsonRequest(t, r, "POST", "/v1/providers/"+p.ID+"/test-connection", token, nil, nil)
		var out providerTestResult
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode test result: %v (%s)", err, rec.Body)
			}
		}
		return rec, out
	}

	// Happy path: stored credentials authenticate, and no mail is handed off.
	good := create("probe relay", "relay-secret-pw", probe.port, true)
	rec, out := test(good, key)
	if rec.Code != http.StatusOK || !out.OK || out.ProviderID != good.ID || out.Detail != "" {
		t.Fatalf("good test-connection: %d %+v %s", rec.Code, out, rec.Body)
	}
	seen := probe.seen()
	sawAuth := false
	for _, cmd := range seen {
		if strings.HasPrefix(strings.ToUpper(cmd), "MAIL FROM:") || strings.HasPrefix(strings.ToUpper(cmd), "DATA") {
			t.Fatalf("connection test sent mail commands: %#v", seen)
		}
		if strings.HasPrefix(cmd, "AUTH PLAIN ") {
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(cmd, "AUTH PLAIN ")))
			if err != nil || string(decoded) != "\x00relayuser\x00relay-secret-pw" {
				t.Fatalf("probe saw auth %q err=%v", decoded, err)
			}
			sawAuth = true
		}
	}
	if !sawAuth {
		t.Fatalf("probe never saw AUTH PLAIN: %#v", seen)
	}

	// Bad credentials: a 200 result with ok:false and the SMTP reply, never
	// the submitted password.
	bad := create("probe relay bad pw", "wrong-pass-xyz", probe.port, true)
	rec, out = test(bad, key)
	if rec.Code != http.StatusOK || out.OK || !strings.Contains(out.Detail, "535") {
		t.Fatalf("bad-creds test-connection: %d %+v %s", rec.Code, out, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "wrong-pass-xyz") || strings.Contains(rec.Body.String(), "relay-secret-pw") {
		t.Fatalf("test result exposes credentials: %s", rec.Body)
	}

	// Unreachable host: ok:false naming the dial failure.
	dead := create("probe relay dead", "", 1, false)
	rec, out = test(dead, key)
	if rec.Code != http.StatusOK || out.OK || !strings.Contains(out.Detail, "connect") {
		t.Fatalf("dead test-connection: %d %+v %s", rec.Code, out, rec.Body)
	}

	// Unknown id is a routing 404; a send-scoped key cannot probe.
	rec, _ = test(providerResponse{ID: "pv_doesnotexist"}, key)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_found") {
		t.Fatalf("unknown provider test: %d %s", rec.Code, rec.Body)
	}
	_, _, sendKey, err := d.Store.CreateProject(context.Background(), "globex", "Globex", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	rec, _ = test(good, sendKey)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("send-scoped test-connection: %d %s", rec.Code, rec.Body)
	}
}

func TestDomainSelectsProviderRow(t *testing.T) {
	d := deps(testdb.New(t)) // instance provider is smtp
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "aws ses", "type": "ses", "region": "eu-west-1",
		"access_key_id": "AKIAEXAMPLE", "secret_access_key": "ses-secret-value",
	}, nil)
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "ses-secret-value") || strings.Contains(rec.Body.String(), "AKIAEXAMPLE") {
		t.Fatalf("create ses provider: %d %s", rec.Code, rec.Body)
	}
	var sesProvider providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sesProvider); err != nil {
		t.Fatal(err)
	}

	// A domain may select the ses row even though the instance default is smtp.
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "sesdom.example.com", "provider_id": sesProvider.ID,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain with provider_id: %d %s", rec.Code, rec.Body)
	}
	var domain struct {
		ID              string  `json:"id"`
		Provider        *string `json:"provider"`
		ProviderID      *string `json:"provider_id"`
		Status          string  `json:"status"`
		RecordsRequired int     `json:"records_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &domain); err != nil {
		t.Fatal(err)
	}
	if domain.Provider == nil || *domain.Provider != "ses" || domain.ProviderID == nil || *domain.ProviderID != sesProvider.ID || domain.RecordsRequired != 1 {
		t.Fatalf("domain with provider row: %+v", domain)
	}
	var privateKey []byte
	if err := d.DB.QueryRow(ctx, `SELECT dkim_private_encrypted FROM domains WHERE id = $1`, domain.ID).Scan(&privateKey); err != nil {
		t.Fatal(err)
	}
	if privateKey != nil {
		t.Fatal("ses-selected domain stored herald key material")
	}

	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "mismatch.example.com", "provider": "smtp", "provider_id": sesProvider.ID,
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "provider_mismatch") {
		t.Fatalf("provider string disagreeing with row: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{
		"name": "missing.example.com", "provider_id": "pv_doesnotexist",
	}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_provider_id") {
		t.Fatalf("unknown provider_id: %d %s", rec.Code, rec.Body)
	}

	rec = jsonRequest(t, r, "DELETE", "/v1/providers/"+sesProvider.ID, key, nil, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "provider_in_use") {
		t.Fatalf("delete provider in use: %d %s", rec.Code, rec.Body)
	}

	// Clearing the selection falls back to the instance (smtp) provider and,
	// because the domain had no herald DKIM key, generates one.
	rec = jsonRequest(t, r, "PATCH", "/v1/domains/"+domain.ID, key, map[string]any{"provider_id": nil}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear domain provider: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &domain); err != nil {
		t.Fatal(err)
	}
	if domain.Provider == nil || *domain.Provider != "smtp" || domain.ProviderID != nil || domain.Status != "pending" {
		t.Fatalf("domain after clearing selection: %+v", domain)
	}
	if err := d.DB.QueryRow(ctx, `SELECT dkim_private_encrypted FROM domains WHERE id = $1`, domain.ID).Scan(&privateKey); err != nil {
		t.Fatal(err)
	}
	if len(privateKey) == 0 {
		t.Fatal("switching to smtp did not generate a DKIM key")
	}

	rec = jsonRequest(t, r, "DELETE", "/v1/providers/"+sesProvider.ID, key, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete freed provider: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers/"+sesProvider.ID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted provider: %d %s", rec.Code, rec.Body)
	}
}

func TestProviderBaseURLContainsNoInlineCredentials(t *testing.T) {
	for _, host := range []string{"https://user:pass@example.org", "https://example.org?token=value", "https://example.org/#token", "https://:443", "example.org"} {
		if validProviderBaseURL(&host) {
			t.Error("accepted invalid provider endpoint")
		}
	}
	valid := "https://api.example.org:8443/v1"
	if !validProviderBaseURL(&valid) {
		t.Fatal("valid override rejected")
	}
}

func TestProviderTestConnectionBlocksPrivateSMTP(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	probe := startProbeServer(t, "relayuser", "relay-secret-pw")
	rec := jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "internal smtp", "type": "smtp", "host": "127.0.0.1", "port": probe.port, "security": "none",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create smtp: %d %s", rec.Code, rec.Body)
	}
	var out providerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers/"+out.ID+"/test-connection", key, nil, nil)
	var res providerTestResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode test result: %v (%s)", err, rec.Body)
	}
	if rec.Code != http.StatusOK || res.OK || !strings.Contains(res.Detail, "private, local or non-public") {
		t.Fatalf("expected private SMTP probe to be blocked by netguard, got %d %+v", rec.Code, res)
	}
}
