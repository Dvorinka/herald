package pushworker

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type slowSender struct {
	delay    time.Duration
	inflight atomic.Int32
	maxSeen  atomic.Int32
}

func (s *slowSender) Send(ctx context.Context, sub pushprovider.Subscription, payload []byte) (string, error) {
	n := s.inflight.Add(1)
	for {
		m := s.maxSeen.Load()
		if n <= m || s.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(s.delay)
	s.inflight.Add(-1)
	return "pid", nil
}

func TestPushWorkerDeliversBatchConcurrently(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	subPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	b64 := func(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	plain, err := store.PushKeys{P256DH: b64(subPriv.PublicKey().Bytes()), Auth: b64(auth)}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secret.Seal(secret.Key{}, plain)
	if err != nil {
		t.Fatal(err)
	}
	sub, _, err := st.UpsertPushSubscription(ctx, store.PushSubscription{
		ProjectID: proj.ID, Endpoint: "https://push.example/abc", KeysEncrypted: sealed,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 4; i++ {
		m, _, err := st.CreatePushMessage(ctx, store.CreatePushInput{
			ProjectID: proj.ID, SubscriptionID: sub.ID, Title: "hi", Body: "there",
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	sender := &slowSender{delay: 150 * time.Millisecond}
	w := New(st, secret.Key{}, pushprovider.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithSender(sender))
	start := time.Now()
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 450*time.Millisecond {
		t.Fatalf("batch took %v; deliveries appear serialized (4x150ms)", elapsed)
	}
	if sender.maxSeen.Load() < 3 {
		t.Fatalf("max concurrent sends=%d want >=3 of 4", sender.maxSeen.Load())
	}
	for _, id := range ids {
		got, err := st.GetPushMessage(ctx, proj.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != "sent" {
			t.Fatalf("message %s status=%s want sent", id, got.Status)
		}
	}
}
