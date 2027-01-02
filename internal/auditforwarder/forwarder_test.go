package auditforwarder

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestForwarderBatchesAndAdvancesCursorOnlyOn2xx(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()

	var key secret.Key
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	_, privEnc, keyID, err := pqc.GenerateMLDSA65()
	if err != nil {
		t.Fatal(err)
	}
	kp, err := pqc.ParseMLDSA65PrivateKey(privEnc)
	if err != nil {
		t.Fatal(err)
	}

	var status atomic.Int32
	status.Store(http.StatusInternalServerError)
	var receivedBody []byte
	var gotID, gotTS, gotHMAC, gotPQ, gotKeyID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedBody, _ = io.ReadAll(r.Body)
		gotID = r.Header.Get("webhook-id")
		gotTS = r.Header.Get("webhook-timestamp")
		gotHMAC = r.Header.Get("webhook-signature")
		gotPQ = r.Header.Get("webhook-signature-pq")
		gotKeyID = r.Header.Get("webhook-signature-pq-key-id")
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()

	proj, _, _, err := st.CreateProject(ctx, "siem-proj", "SIEM", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	sealedURL, err := secret.Seal(key, []byte(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := st.UpdateSecuritySettings(ctx, proj.ID, store.SecuritySettingsUpdate{
		SIEMEnabled:       &on,
		SIEMWebhookURLEnc: sealedURL,
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	f := New(st, nil, key, guard, WithPQSigningKey(kp))

	// First pass gets 500 -> cursor must remain 0.
	n, err := f.ProcessOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("expected 0 forwarded on 500, got n=%d err=%v", n, err)
	}
	ss, err := st.GetSecuritySettings(ctx, proj.ID)
	if err != nil || ss.SIEMLastSeq != 0 {
		t.Fatalf("cursor moved on failure: seq=%d err=%v", ss.SIEMLastSeq, err)
	}

	// Second pass gets 200 -> forwards and advances cursor, valid HMAC + ML-DSA-65.
	status.Store(http.StatusOK)
	n, err = f.ProcessOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 forwarded on 200, got n=%d err=%v", n, err)
	}
	ss, err = st.GetSecuritySettings(ctx, proj.ID)
	if err != nil || ss.SIEMLastSeq == 0 {
		t.Fatalf("cursor did not advance on 200: seq=%d err=%v", ss.SIEMLastSeq, err)
	}

	var env struct {
		Records []struct {
			Action string `json:"action"`
		} `json:"records"`
	}
	if err := json.Unmarshal(receivedBody, &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Records) != 1 || env.Records[0].Action != "settings.security_changed" {
		t.Fatalf("unexpected SIEM payload: %+v", env)
	}
	signed := append([]byte(gotID+"."+gotTS+"."), receivedBody...)
	sk := secret.DeriveScopedKey(key, proj.ID, "siem-hmac")
	mac := hmac.New(sha256.New, sk[:])
	mac.Write(signed)
	wantHMAC := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if gotHMAC != wantHMAC {
		t.Fatalf("HMAC mismatch: got %q want %q", gotHMAC, wantHMAC)
	}
	if gotKeyID != keyID {
		t.Fatalf("PQ key id mismatch: got %q want %q", gotKeyID, keyID)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(gotPQ, "mldsa65,"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pqc.Verify(kp.Public, pqc.WebhookSignatureCtx, signed, sig); err != nil {
		t.Fatalf("PQ verification failed: %v", err)
	}

	// Third pass has no new records.
	n, err = f.ProcessOnce(ctx)
	if err != nil || n != 0 {
		t.Fatalf("expected 0 on replay, got n=%d err=%v", n, err)
	}
}
