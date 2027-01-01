package herald

import (
	"crypto/hmac"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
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
