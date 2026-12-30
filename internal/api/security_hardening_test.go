package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSecurityHeadersAndDashboardCSP(t *testing.T) {
	d := deps(testdb.New(t))
	d.SecureCookies = true
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "GET", "/v1/domains", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/domains: %d %s", rec.Code, rec.Body)
	}
	for hdr, want := range map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Referrer-Policy":           "strict-origin-when-cross-origin",
		"Permissions-Policy":        "camera=(), microphone=(), geolocation=(), payment=(), usb=()",
		"Strict-Transport-Security": "max-age=31536000; includeSubDomains",
		"Cache-Control":             "no-store",
	} {
		if got := rec.Header().Get(hdr); got != want {
			t.Errorf("/v1/domains header %s = %q, want %q", hdr, got, want)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	dash := httptest.NewRecorder()
	r.ServeHTTP(dash, req)
	csp := dash.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("dashboard CSP = %q", csp)
	}
}

func TestAuditLogVerifyAndTamperDetection(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	if _, err := d.Store.AppendAuditRecord(ctx, store.AuditRecordInput{
		ActorType: "user", ActorID: "u_1", ActorName: "Alice", ActorIP: "127.0.0.1",
		Action: "auth.login.succeeded", ResourceType: "user", ResourceID: "u_1",
	}); err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, r, "GET", "/v1/audit-log/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify intact: %d %s", rec.Code, rec.Body)
	}
	var res struct {
		OK             bool   `json:"ok"`
		CheckedRecords int    `json:"checked_records"`
		Error          string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.CheckedRecords < 1 {
		t.Fatalf("expected ok=true checked>=1, got %+v", res)
	}

	if _, err := pool.Exec(ctx, `UPDATE audit_records SET actor_name = 'Mallory'`); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/audit-log/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify tampered: %d %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Error, "hash mismatch") {
		t.Fatalf("expected ok=false hash mismatch, got %+v", res)
	}
}

func TestPostureExposesSecurityWarningsAndControls(t *testing.T) {
	d := deps(testdb.New(t))
	d.Posture = PostureConfig{
		SecurityWarnings: []string{"test warning"},
		SecurityControls: &SecurityControls{StrictCallbackAuth: true, RateLimitsEnabled: true},
	}
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "GET", "/v1/instance/posture", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("posture: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		SecurityWarnings []string          `json:"security_warnings"`
		SecurityControls *SecurityControls `json:"security_controls"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.SecurityWarnings) != 1 || out.SecurityWarnings[0] != "test warning" {
		t.Fatalf("security_warnings = %v", out.SecurityWarnings)
	}
	if out.SecurityControls == nil || !out.SecurityControls.StrictCallbackAuth || !out.SecurityControls.RateLimitsEnabled {
		t.Fatalf("security_controls = %+v", out.SecurityControls)
	}
}

func TestMetricsExposeSecurityCounters(t *testing.T) {
	d := deps(testdb.New(t))
	m := NewMetrics()
	d.Metrics = m
	r := New(d)

	req := httptest.NewRequest(http.MethodGet, "/v1/domains", nil)
	req.Header.Set("Authorization", "Bearer hk_invalid_format")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad key status = %d", rec.Code)
	}
	m.RecordRateLimitRejection("session")
	m.RecordAuthFailure("not_in_allowlist") // must be ignored

	mReq := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	mRec := httptest.NewRecorder()
	r.ServeHTTP(mRec, mReq)
	body := mRec.Body.String()
	for _, want := range []string{
		`herald_auth_failures_total{reason="invalid_key"} 1`,
		`herald_rate_limit_rejections_total{surface="session"} 1`,
		`herald_ssrf_blocked_total `,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q", want)
		}
	}
	if strings.Contains(body, "not_in_allowlist") {
		t.Errorf("/metrics leaked unbounded label")
	}
}

func TestStrictCallbackAuthAndSMSCallbackSecretSealed(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.StrictCallbackAuth = true
	key := projectAndKey(t, d)
	r := New(d)
	ctx := context.Background()

	// Create SMS sender passing callback_secret inside config JSON; must be sealed
	// into credentials_encrypted and stripped from config_json.
	rec := jsonRequest(t, r, "POST", "/v1/sms/senders", key, map[string]any{
		"name": "vonage-sealed", "kind": "vonage", "from_number": "+14155550101",
		"credentials": map[string]any{"api_key": "k", "api_secret": "s"},
		"config":      map[string]any{"callback_secret": "top-secret-cb"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create vonage: %d %s", rec.Code, rec.Body)
	}
	var snd struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &snd); err != nil {
		t.Fatal(err)
	}
	var cfgRaw []byte
	if err := pool.QueryRow(ctx, `SELECT config_json FROM sms_senders WHERE id = $1`, snd.ID).Scan(&cfgRaw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cfgRaw), "top-secret-cb") || strings.Contains(string(cfgRaw), "callback_secret") {
		t.Fatalf("callback_secret persisted in plaintext config_json: %s", cfgRaw)
	}

	// Sealed callback_secret authenticates Vonage status callback.
	form := url.Values{"messageId": {"m1"}, "status": {"delivered"}}.Encode()
	badReq := httptest.NewRequest(http.MethodPost, "/v1/sms-gateway/vonage/"+snd.ID+"/status", strings.NewReader(form))
	badReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badRec := httptest.NewRecorder()
	r.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("vonage missing secret = %d, want 401", badRec.Code)
	}
	goodReq := httptest.NewRequest(http.MethodPost, "/v1/sms-gateway/vonage/"+snd.ID+"/status?secret=top-secret-cb", strings.NewReader(form))
	goodReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	goodRec := httptest.NewRecorder()
	r.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("vonage valid secret = %d %s, want 200", goodRec.Code, goodRec.Body)
	}

	// Unsigned provider webhook fails closed under StrictCallbackAuth=true.
	rec = jsonRequest(t, r, "POST", "/v1/providers", key, map[string]any{
		"name": "unsigned-mailgun", "type": "mailgun", "domain": "mg.example.com", "api_key": "key-123",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create mailgun: %d %s", rec.Code, rec.Body)
	}
	var prov struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &prov); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers/mailgun/webhook/"+prov.ID, "", map[string]any{}, nil)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "callback_auth_required") {
		t.Fatalf("unsigned mailgun under strict mode: %d %s", rec.Code, rec.Body)
	}
}

func TestOptInTokenSubkeyAndLegacyFallback(t *testing.T) {
	d := deps(testdb.New(t))
	var k1 secret.Key
	k1[0] = 0x42
	d.SecretKey = k1
	r := New(d)
	_ = r
	h := &handlers{secretKey: k1}

	claims := optintoken.Claims{Purpose: optintoken.PurposeOpen, ProjectID: "prj_1", EmailID: "em_1"}
	subTok := optintoken.Mint(h.tokenKey(), time.Hour, claims)
	if _, err := h.parseToken(subTok); err != nil {
		t.Fatalf("subkey token rejected: %v", err)
	}
	legacyTok := optintoken.Mint(k1[:], time.Hour, claims)
	if _, err := h.parseToken(legacyTok); err != nil {
		t.Fatalf("legacy raw-key token rejected: %v", err)
	}
	if safeNextPath("/ok\r\nLocation: https://evil.test") != "/" || safeNextPath(`/\\evil.test`) != "/" {
		t.Fatal("safeNextPath allowed control char or backslash")
	}
	if safeRedirectURL("javascript:alert(1)") || !safeRedirectURL("https://example.com/ok") {
		t.Fatal("safeRedirectURL validation wrong")
	}
}

func TestRouterMCPBlocksReservedHeaderOverrideAndPreservesClientIP(t *testing.T) {
	var gotAuth, gotClient, gotIP string
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotClient = r.Header.Get("X-Herald-Client")
		gotIP = r.RemoteAddr
		w.WriteHeader(http.StatusOK)
	})
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer hk_real")
	cl := &routerMCPClient{
		engine:     inner,
		headers:    hdr,
		remoteAddr: "203.0.113.9:0",
		clientName: "herald-mcp/http",
	}
	_, _, err := cl.Do(context.Background(), http.MethodGet, "/v1/domains", nil, nil, map[string]string{
		"Authorization":           "Bearer hk_spoof",
		"X-Herald-Client":         "spoof",
		"X-Herald-Operator-Token": "op",
		"Idempotency-Key":         "idem-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer hk_real" || gotClient != "herald-mcp/http" || gotIP != "203.0.113.9:0" {
		t.Fatalf("auth=%q client=%q ip=%q", gotAuth, gotClient, gotIP)
	}
	_ = apikey.Admin
}
