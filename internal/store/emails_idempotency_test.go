package store

import (
	"context"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestCreateEmailConcurrentSameIdempotencyKey(t *testing.T) {
	for _, mid := range []string{"", "<parallel@example.com>"} {
		t.Run("message-id-"+mid, func(t *testing.T) { checkConcurrentSend(t, mid) })
	}
}

func checkConcurrentSend(t *testing.T, mid string) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := New(pool)
	project, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	input := CreateEmailInput{
		ProjectID: project.ID, MessageID: mid, Sender: "sender@example.com", Subject: "Hello", Text: &text,
		To: []string{"customer@example.com"}, IdempotencyKey: "race-1", BodyHash: []byte("canonical-body"),
	}
	const workers = 12
	type result struct {
		id        string
		duplicate bool
		err       error
	}
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, duplicate, err := s.CreateEmail(ctx, input)
			results <- result{id: e.ID, duplicate: duplicate, err: err}
		}()
	}
	wg.Wait()
	close(results)

	firstID := ""
	created := 0
	for got := range results {
		if got.err != nil {
			t.Fatalf("CreateEmail race: %v", got.err)
		}
		if firstID == "" {
			firstID = got.id
		}
		if got.id != firstID {
			t.Fatalf("racing requests returned ids %q and %q", firstID, got.id)
		}
		if !got.duplicate {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("non-duplicate CreateEmail results=%d, want 1", created)
	}
	var emails, keys int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM emails`).Scan(&emails); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM idempotency_keys`).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	if emails != 1 || keys != 1 {
		t.Fatalf("stored emails=%d keys=%d, want 1/1", emails, keys)
	}
}

func TestIdempotencyIsolatedAcrossTransportAndMode(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := New(pool)
	project, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	namespaces := []struct {
		transport string
		mode      string
		hash      []byte
	}{
		{"http", "live", []byte("h-http-live")},
		{"http", "test", []byte("h-http-test")},
		{"smtp", "live", []byte("h-smtp-live")},
		{"smtp", "test", []byte("h-smtp-test")},
	}
	seenIDs := map[string]bool{}
	for _, ns := range namespaces {
		e, dup, err := s.CreateEmail(ctx, CreateEmailInput{
			ProjectID: project.ID, Mode: ns.mode, Sender: "sender@example.com", Subject: ns.transport + "-" + ns.mode,
			Text: &text, To: []string{"to@example.net"},
			IdempotencyKey: "shared-key", IdempotencyTransport: ns.transport, BodyHash: ns.hash,
		})
		if err != nil {
			t.Fatalf("namespace %s/%s create: %v", ns.transport, ns.mode, err)
		}
		if dup {
			t.Fatalf("namespace %s/%s unexpectedly treated as duplicate", ns.transport, ns.mode)
		}
		if seenIDs[e.ID] {
			t.Fatalf("namespace %s/%s reused email id %s", ns.transport, ns.mode, e.ID)
		}
		seenIDs[e.ID] = true

		// Conflict inside the same namespace must still error.
		if _, _, cerr := s.FindIdempotentEmailScoped(ctx, project.ID, ns.transport, ns.mode, "shared-key", []byte("different")); cerr != ErrIdempotencyConflict {
			t.Fatalf("namespace %s/%s conflict check err=%v, want ErrIdempotencyConflict", ns.transport, ns.mode, cerr)
		}
	}
	if len(seenIDs) != 4 {
		t.Fatalf("created %d distinct emails, want 4", len(seenIDs))
	}
}
