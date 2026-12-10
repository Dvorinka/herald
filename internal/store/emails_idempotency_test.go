package store

import (
	"context"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestCreateEmailConcurrentSameIdempotencyKey(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := New(pool)
	project, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	input := CreateEmailInput{
		ProjectID: project.ID, Sender: "sender@example.com", Subject: "Hello", Text: &text,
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
