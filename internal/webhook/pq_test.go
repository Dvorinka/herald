package webhook

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestDispatcherDualSignsWithMLDSA65(t *testing.T) {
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

	var gotID, gotTS, gotHMAC, gotPQ, gotKeyID string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotID = r.Header.Get("webhook-id")
		gotTS = r.Header.Get("webhook-timestamp")
		gotHMAC = r.Header.Get("webhook-signature")
		gotPQ = r.Header.Get("webhook-signature-pq")
		gotKeyID = r.Header.Get("webhook-signature-pq-key-id")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	proj, _, _, err := st.CreateProject(ctx, "pq-wh", "PQ Webhooks", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	secRaw := make([]byte, 32)
	_, _ = rand.Read(secRaw)
	whSecret := "whsec_" + base64.StdEncoding.EncodeToString(secRaw)
	sealed, err := secret.Seal(key, []byte(whSecret))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateWebhookEndpoint(ctx, proj.ID, srv.URL, "pq", []string{"email.*"}, nil, sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordEvent(ctx, proj.ID, "email.sent", "email", "em_pq", map[string]any{"detail": "sent"}); err != nil {
		t.Fatal(err)
	}

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(st, slog.New(slog.NewTextHandler(io.Discard, nil)), key, guard, WithPQSigningKey(kp))
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}

	if !strings.HasPrefix(gotHMAC, "v1,") {
		t.Fatalf("missing HMAC signature header: %q", gotHMAC)
	}
	if gotKeyID != keyID {
		t.Fatalf("webhook-signature-pq-key-id=%q want %q", gotKeyID, keyID)
	}
	sigB64, ok := strings.CutPrefix(gotPQ, "mldsa65,")
	if !ok {
		t.Fatalf("unexpected webhook-signature-pq header: %q", gotPQ)
	}
	sig, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		t.Fatalf("decode PQ sig: %v", err)
	}
	signed := append([]byte(gotID+"."+gotTS+"."), gotBody...)
	if err := pqc.Verify(kp.Public, pqc.WebhookSignatureCtx, signed, sig); err != nil {
		t.Fatalf("ML-DSA-65 verification failed: %v", err)
	}
	tampered := append([]byte(nil), signed...)
	tampered[len(tampered)-1] ^= 0xff
	if err := pqc.Verify(kp.Public, pqc.WebhookSignatureCtx, tampered, sig); err == nil {
		t.Fatal("expected tampered payload to fail ML-DSA-65 verification")
	}
}
