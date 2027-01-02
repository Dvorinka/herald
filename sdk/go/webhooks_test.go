package herald

import (
	"context"
	"crypto/hmac"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestVerifyWebhookDualSignature(t *testing.T) {
	priv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}
	pubEnc := WebhookPQPublicKeyPrefix + base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	secBytes := make([]byte, 32)
	_, _ = rand.Read(secBytes)
	secret := "whsec_" + base64.StdEncoding.EncodeToString(secBytes)

	msgID := "whd_test123"
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	body := []byte(`{"type":"email.sent","id":"ev_1"}`)
	signed := append([]byte(msgID+"."+ts+"."), body...)

	mac := hmac.New(sha256.New, secBytes)
	mac.Write(signed)
	hmacHeader := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))

	pqSig, err := priv.SignDeterministic(signed, &mldsa.Options{Context: WebhookPQContext})
	if err != nil {
		t.Fatal(err)
	}
	pqHeader := "mldsa65," + base64.StdEncoding.EncodeToString(pqSig)

	if err := VerifyWebhookDualSignature(secret, pubEnc, msgID, ts, body, hmacHeader, pqHeader, 5*time.Minute); err != nil {
		t.Fatalf("valid dual signature rejected: %v", err)
	}
	if err := VerifyWebhookPQSignature(pubEnc, msgID, ts, []byte(`{"type":"email.failed"}`), pqHeader, 5*time.Minute); err == nil {
		t.Fatal("expected tampered body to fail PQ signature verification")
	}
	other, _ := mldsa.GenerateKey(mldsa.MLDSA65())
	otherPub := WebhookPQPublicKeyPrefix + base64.RawURLEncoding.EncodeToString(other.PublicKey().Bytes())
	if err := VerifyWebhookPQSignature(otherPub, msgID, ts, body, pqHeader, 5*time.Minute); err == nil {
		t.Fatal("expected wrong public key to fail PQ signature verification")
	}
	wrongCtx, _ := priv.SignDeterministic(signed, &mldsa.Options{Context: "wrong-context"})
	if err := VerifyWebhookPQSignature(pubEnc, msgID, ts, body, fmt.Sprintf("mldsa65,%s", base64.StdEncoding.EncodeToString(wrongCtx)), 5*time.Minute); err == nil {
		t.Fatal("expected wrong context signature to fail verification")
	}
}

func TestSlice8SettingsAndConversationHelpers(t *testing.T) {
	seen := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/settings/security":
			_ = json.NewEncoder(w).Encode(map[string]any{"require_totp": true, "encrypt_bodies_at_rest": false, "instance_encrypt_bodies_at_rest": false, "siem_enabled": false, "siem_webhook_set": false})
		case "PATCH /v1/settings/security":
			_ = json.NewEncoder(w).Encode(map[string]any{"require_totp": true, "encrypt_bodies_at_rest": true, "instance_encrypt_bodies_at_rest": false, "siem_enabled": false, "siem_webhook_set": false})
		case "GET /v1/settings/instance":
			_ = json.NewEncoder(w).Encode(map[string]any{"settings": []any{}})
		case "PATCH /v1/settings/instance":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode instance patch: %v", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"settings": []any{}, "dry_run": false})
		case "POST /v1/sms/conversations/+420777000111/read":
			_ = json.NewEncoder(w).Encode(map[string]any{"peer_number": "+420777000111", "unread_count": 0, "updated": 2})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "hk_test")
	ctx := context.Background()
	sec, err := c.GetSecuritySettings(ctx)
	if err != nil || !sec.RequireTOTP {
		t.Fatalf("GetSecuritySettings: %+v err=%v", sec, err)
	}
	enc := true
	sec2, err := c.UpdateSecuritySettings(ctx, UpdateSecuritySettingsRequest{EncryptBodiesAtRest: &enc})
	if err != nil || !sec2.EncryptBodiesAtRest {
		t.Fatalf("UpdateSecuritySettings: %+v err=%v", sec2, err)
	}
	if _, err := c.ListInstanceSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateInstanceSetting(ctx, "tls_pq_mode", "hybrid"); err != nil {
		t.Fatal(err)
	}
	rd, err := c.MarkSMSConversationRead(ctx, "+420777000111")
	if err != nil || rd.Updated != 2 || rd.UnreadCount != 0 {
		t.Fatalf("MarkSMSConversationRead: %+v err=%v", rd, err)
	}
	if len(seen) != 5 {
		t.Fatalf("seen=%v", seen)
	}
}
