package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestWebhookPublicKeysAndWellKnown(t *testing.T) {
	pool := testdb.New(t)
	_, priv1, kid1, err := pqc.GenerateMLDSA65()
	if err != nil {
		t.Fatal(err)
	}
	_, priv2, kid2, err := pqc.GenerateMLDSA65()
	if err != nil {
		t.Fatal(err)
	}
	kp1, err := pqc.ParseMLDSA65PrivateKey(priv1)
	if err != nil {
		t.Fatal(err)
	}
	kp2, err := pqc.ParseMLDSA65PrivateKey(priv2)
	if err != nil {
		t.Fatal(err)
	}

	d := deps(pool)
	d.WebhookPQKeys = []*pqc.MLDSAKeypair{kp1, kp2}
	r := New(d)

	// Unauthenticated discovery endpoint.
	req := httptest.NewRequest(http.MethodGet, "/.well-known/herald-webhook-keys.json", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("well-known status=%d body=%s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Fatalf("Cache-Control=%q want public, max-age=300", cc)
	}
	var wk struct {
		Algorithm string `json:"algorithm"`
		Context   string `json:"context"`
		Keys      []struct {
			KeyID     string `json:"key_id"`
			PublicKey string `json:"public_key"`
			Status    string `json:"status"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wk); err != nil {
		t.Fatal(err)
	}
	if wk.Algorithm != "ML-DSA-65" || wk.Context != "herald-webhook-v1" || len(wk.Keys) != 2 {
		t.Fatalf("unexpected well-known payload: %+v", wk)
	}
	if wk.Keys[0].KeyID != kid1 || wk.Keys[0].Status != "active" || wk.Keys[1].KeyID != kid2 || wk.Keys[1].Status != "previous" {
		t.Fatalf("unexpected key order/status: %+v", wk.Keys)
	}

	// Authenticated /v1/webhook-endpoints/public-keys requires webhooks:read.
	proj, _, _, err := d.Store.CreateProject(context.Background(), "pq-keys", "PQ Keys", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, readPlain, err := d.Store.CreateAPIKey(context.Background(), proj.ID, "wh-read", []apikey.Scope{apikey.WebhooksRead}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	rec2 := jsonRequest(t, r, "GET", "/v1/webhook-endpoints/public-keys", readPlain, nil, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("public-keys status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	_, sendPlain, err := d.Store.CreateAPIKey(context.Background(), proj.ID, "send-only", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	if rec3 := jsonRequest(t, r, "GET", "/v1/webhook-endpoints/public-keys", sendPlain, nil, nil); rec3.Code != http.StatusForbidden {
		t.Fatalf("send-only got %d want 403", rec3.Code)
	}
}

func TestAuditCheckpointAndVerifyPQ(t *testing.T) {
	pool := testdb.New(t)
	_, privEnc, kid, err := pqc.GenerateMLDSA65()
	if err != nil {
		t.Fatal(err)
	}
	kp, err := pqc.ParseMLDSA65PrivateKey(privEnc)
	if err != nil {
		t.Fatal(err)
	}
	d := deps(pool)
	d.AuditPQKey = kp
	r := New(d)

	proj, _, _, err := d.Store.CreateProject(context.Background(), "pq-aud", "PQ Audit", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, adminPlain, err := d.Store.CreateAPIKey(context.Background(), proj.ID, "admin", []apikey.Scope{apikey.Admin}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	pid := proj.ID
	if _, err := d.Store.AppendAuditRecord(context.Background(), store.AuditRecordInput{
		ProjectID: &pid, ActorType: "api_key", ActorID: "key_1", Action: "test.action", ResourceType: "project", ResourceID: proj.ID,
	}); err != nil {
		t.Fatal(err)
	}

	rec := jsonRequest(t, r, "GET", "/v1/audit-log/checkpoint", adminPlain, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("checkpoint status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cp struct {
		Seq        int64  `json:"seq"`
		RecordID   string `json:"record_id"`
		RecordHash string `json:"record_hash"`
		Count      int64  `json:"count"`
		SignedAt   string `json:"signed_at"`
		Signed     bool   `json:"signed"`
		KeyID      string `json:"key_id"`
		Signature  string `json:"signature"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cp); err != nil {
		t.Fatal(err)
	}
	if !cp.Signed || cp.Seq != 1 || cp.Count != 1 || cp.KeyID != kid {
		t.Fatalf("unexpected checkpoint: %+v", cp)
	}
	sig, err := base64.StdEncoding.DecodeString(cp.Signature)
	if err != nil {
		t.Fatal(err)
	}
	canonical, _ := json.Marshal(auditCheckpointPayload{
		Seq: cp.Seq, RecordID: cp.RecordID, RecordHash: cp.RecordHash, Count: cp.Count, SignedAt: cp.SignedAt,
	})
	if err := pqc.Verify(kp.Public, pqc.AuditCheckpointSignCtx, canonical, sig); err != nil {
		t.Fatalf("checkpoint signature failed: %v", err)
	}

	vRec := jsonRequest(t, r, "GET", "/v1/audit-log/verify", adminPlain, nil, nil)
	if vRec.Code != http.StatusOK {
		t.Fatalf("verify status=%d body=%s", vRec.Code, vRec.Body.String())
	}
	var vr map[string]any
	if err := json.Unmarshal(vRec.Body.Bytes(), &vr); err != nil {
		t.Fatal(err)
	}
	if vr["ok"] != true || vr["pq_signed"] != true || vr["pq_verified"] != true || vr["pq_key_id"] != kid {
		t.Fatalf("unexpected verify payload: %+v", vr)
	}
}

func TestSecuritySettingsAndRequireTOTPEnforcement(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.Posture = PostureConfig{SecurityControls: &SecurityControls{}}
	d.EncryptBodiesAtRestDefault = true
	_, privEnc, _, _ := pqc.GenerateMLDSA65()
	kp, _ := pqc.ParseMLDSA65PrivateKey(privEnc)
	d.AuditPQKey = kp
	d.WebhookPQKeys = []*pqc.MLDSAKeypair{kp}
	r := New(d)

	cookie, csrf := bootstrapSessionProject(t, d, r, "sec-ws")
	hdr := map[string]string{"Herald-Project": "sec-ws"}

	// SSRF rejected for loopback SIEM URL.
	recBad, _, ebBad := doSecSessionJSON(t, r, "PATCH", "/v1/settings/security", cookie, csrf, hdr, map[string]any{
		"siem_webhook_url": "http://127.0.0.1:9999/siem",
	})
	if recBad.Code != http.StatusBadRequest || ebBad.Error.Code != "invalid_url" {
		t.Fatalf("expected SSRF rejection, got %d code=%q body=%s", recBad.Code, ebBad.Error.Code, recBad.Body.String())
	}

	// Valid settings update stores encrypted write-only URL and emits audit event.
	recOK, out, _ := doSecSessionJSON(t, r, "PATCH", "/v1/settings/security", cookie, csrf, hdr, map[string]any{
		"require_totp":           true,
		"encrypt_bodies_at_rest": true,
		"siem_enabled":           true,
		"siem_webhook_url":       "https://93.184.216.34/ingest",
	})
	if recOK.Code != http.StatusOK {
		t.Fatalf("patch security status=%d body=%s", recOK.Code, recOK.Body.String())
	}
	if out["siem_webhook_set"] != true || out["require_totp"] != true || out["instance_encrypt_bodies_at_rest"] != true {
		t.Fatalf("unexpected security settings: %+v", out)
	}
	if strings.Contains(recOK.Body.String(), "93.184.216.34") {
		t.Fatalf("SIEM webhook URL leaked in response: %s", recOK.Body.String())
	}

	// require_totp now blocks project routes with 403 totp_required, while /v1/me stays accessible.
	recBlocked, _, ebBlocked := doSession(t, r, "GET", "/v1/emails", cookie, csrf, hdr)
	if recBlocked.Code != http.StatusForbidden || ebBlocked.Error.Code != "totp_required" {
		t.Fatalf("expected 403 totp_required, got %d code=%q", recBlocked.Code, ebBlocked.Error.Code)
	}
	recMe, _, _ := doSession(t, r, "GET", "/v1/me", cookie, csrf, nil)
	if recMe.Code != http.StatusOK {
		t.Fatalf("/v1/me should remain open for TOTP enrollment, got %d", recMe.Code)
	}

	// Posture reports new PQ control booleans.
	var userID string
	_ = pool.QueryRow(context.Background(), `SELECT id FROM users LIMIT 1`).Scan(&userID)
	_, _ = pool.Exec(context.Background(), `UPDATE users SET totp_enabled_at = now() WHERE id = $1`, userID)
	recPosture, postureBody, _ := doSession(t, r, "GET", "/v1/instance/posture", cookie, csrf, hdr)
	if recPosture.Code != http.StatusOK {
		t.Fatalf("posture status=%d body=%s", recPosture.Code, recPosture.Body.String())
	}
	sc := postureBody["security_controls"].(map[string]any)
	if sc["webhook_pq_signing_configured"] != true || sc["audit_pq_signing_configured"] != true || sc["encrypt_bodies_at_rest_default"] != true {
		t.Fatalf("unexpected security_controls: %+v", sc)
	}
}

func doSecSessionJSON(t *testing.T, r http.Handler, method, path, cookie, csrf string, extraHeaders map[string]string, body any) (*httptest.ResponseRecorder, map[string]any, errorBody) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "herald_session", Value: cookie})
	}
	if csrf != "" {
		req.AddCookie(&http.Cookie{Name: "herald_csrf", Value: csrf})
		req.Header.Set("X-Herald-CSRF", csrf)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var m map[string]any
	var eb errorBody
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	_ = json.Unmarshal(rec.Body.Bytes(), &eb)
	return rec, m, eb
}

func mergeMaps(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}
