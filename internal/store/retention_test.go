package store_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestRetentionSweepNullsExpiredBodiesKeepsMetadata(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	// 0-day windows: everything already stored is older than the window.
	if _, err := s.SetRetention(ctx, p.ID, store.Retention{InboundDays: 0, OutboundDays: 0}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetRetention(ctx, p.ID, store.Retention{InboundDays: -1}, store.EventActor{}); !errors.Is(err, store.ErrInvalidRetention) {
		t.Fatalf("negative retention err = %v", err)
	}

	raw := []byte("Subject: hi\r\n\r\nbody")
	sha := sha256.Sum256(raw)
	in, _, err := s.StoreInboundRaw(ctx, p.ID, "push", []string{"in@x.test"}, raw, sha[:], sha[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Age the inbound row so the 90d default would also catch it; 0d already does.

	html := "<p>hi</p>"
	email, _, err := s.CreateEmail(ctx, store.CreateEmailInput{ProjectID: p.ID, Sender: "a@x.test", Subject: "hi", HTML: &html, To: []string{"b@x.test"}})
	if err != nil {
		t.Fatal(err)
	}
	// Queued emails are in-flight: sweep must skip them, then mark sent-terminal aged.
	if _, err := pool.Exec(ctx, `UPDATE emails SET status='sent', created_at = now() - interval '31 days' WHERE id=$1`, email.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE inbound_messages SET received_at = now() - interval '91 days' WHERE id=$1`, in.ID); err != nil {
		t.Fatal(err)
	}

	res, err := s.SweepRetentionOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.InboundNulled != 1 || res.OutboundNulled != 1 {
		t.Fatalf("sweep = %+v, want 1/1", res)
	}

	if _, err := s.GetInboundRaw(ctx, p.ID, in.ID); !errors.Is(err, store.ErrRawExpired) {
		t.Fatalf("raw after sweep err = %v, want ErrRawExpired", err)
	}
	m, err := s.GetInbound(ctx, p.ID, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != in.ID {
		t.Fatalf("metadata lost: %+v", m)
	}

	got, err := s.GetEmail(ctx, p.ID, email.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.HTML != nil || got.Text != nil {
		t.Fatalf("bodies kept: %+v", got)
	}
	if got.Subject != "hi" || got.Sender != "a@x.test" {
		t.Fatalf("metadata lost: %+v", got)
	}

	// Second sweep counts nothing new.
	res, err = s.SweepRetentionOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.InboundNulled != 0 || res.OutboundNulled != 0 {
		t.Fatalf("second sweep = %+v, want 0/0", res)
	}
}

func TestRetentionSweepDeletesInboundObjects(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	blobs := newMemBlobs()
	s := store.New(pool, store.WithBlobStore(blobs))
	projectID := blobProject(t, s)
	if _, err := s.SetRetention(ctx, projectID, store.Retention{InboundDays: 0, OutboundDays: 0}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	raw := []byte("Subject: stored\r\n\r\nbody")
	sha := sha256.Sum256(raw)
	obj, _, err := s.StoreInboundRaw(ctx, projectID, "push", []string{"in@x.test"}, raw, sha[:], sha[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if obj.BlobKey == nil || len(blobs.objects) != 1 {
		t.Fatalf("inbound not object-backed: key=%v objects=%d", obj.BlobKey, len(blobs.objects))
	}
	key := *obj.BlobKey

	// A bytea-backed row in the same project expires in the same sweep.
	raw2 := []byte("Subject: bytea\r\n\r\nbody")
	sha2 := sha256.Sum256(raw2)
	pg, _, err := store.New(pool).StoreInboundRaw(ctx, projectID, "push", []string{"in@x.test"}, raw2, sha2[:], sha2[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.SweepRetentionOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.InboundNulled != 2 {
		t.Fatalf("inbound nulled = %d, want 2 (object + bytea)", res.InboundNulled)
	}
	if _, ok := blobs.objects[key]; ok {
		t.Fatalf("object %q survived the sweep", key)
	}
	for _, id := range []string{obj.ID, pg.ID} {
		if _, err := s.GetInboundRaw(ctx, projectID, id); !errors.Is(err, store.ErrRawExpired) {
			t.Fatalf("raw after sweep err = %v, want ErrRawExpired", err)
		}
	}
	var rawCol []byte
	var blobCol *string
	if err := pool.QueryRow(ctx, `SELECT raw, blob_key FROM inbound_messages WHERE id=$1`, obj.ID).Scan(&rawCol, &blobCol); err != nil {
		t.Fatal(err)
	}
	if rawCol != nil || blobCol != nil {
		t.Fatalf("row after sweep: raw=%q blob_key=%v, want both NULL", rawCol, blobCol)
	}

	res, err = s.SweepRetentionOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.InboundNulled != 0 {
		t.Fatalf("second sweep nulled = %d, want 0", res.InboundNulled)
	}
}

func TestRetentionSweepSkipsInFlight(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetRetention(ctx, p.ID, store.Retention{InboundDays: 90, OutboundDays: 0}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	html := "<p>hi</p>"
	email, _, err := s.CreateEmail(ctx, store.CreateEmailInput{ProjectID: p.ID, Sender: "a@x.test", Subject: "hi", HTML: &html, To: []string{"b@x.test"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepRetentionOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetEmail(ctx, p.ID, email.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.HTML == nil {
		t.Fatal("queued email body was nulled")
	}
}

func TestRetentionFactsOnDetailReads(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("Subject: hi\r\n\r\nbody")
	sha := sha256.Sum256(raw)
	in, _, err := s.StoreInboundRaw(ctx, p.ID, "push", []string{"in@x.test"}, raw, sha[:], sha[:], nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	text := "hi"
	email, _, err := s.CreateEmail(ctx, store.CreateEmailInput{ProjectID: p.ID, Sender: "a@x.test", Subject: "hi", Text: &text, To: []string{"b@x.test"}})
	if err != nil {
		t.Fatal(err)
	}

	m, err := s.GetInbound(ctx, p.ID, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.RawRetentionDays != 90 || !m.RawPresent {
		t.Errorf("inbound facts: days=%d present=%v, want 90/true", m.RawRetentionDays, m.RawPresent)
	}
	got, err := s.GetEmail(ctx, p.ID, email.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BodyRetentionDays != 30 || !got.BodyPresent {
		t.Errorf("email facts: days=%d present=%v, want 30/true", got.BodyRetentionDays, got.BodyPresent)
	}

	if _, err := s.SetRetention(ctx, p.ID, store.Retention{InboundDays: 0, OutboundDays: 0}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE emails SET status='sent' WHERE id=$1`, email.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepRetentionOnce(ctx); err != nil {
		t.Fatal(err)
	}
	m, err = s.GetInbound(ctx, p.ID, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.RawRetentionDays != 0 || m.RawPresent {
		t.Errorf("inbound facts after sweep: days=%d present=%v, want 0/false", m.RawRetentionDays, m.RawPresent)
	}
	got, err = s.GetEmail(ctx, p.ID, email.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BodyRetentionDays != 0 || got.BodyPresent {
		t.Errorf("email facts after sweep: days=%d present=%v, want 0/false", got.BodyRetentionDays, got.BodyPresent)
	}
}

// delayedDeleteBlobs makes each Delete take delay and records the peak
// number of deletes in flight, so the sweep's concurrency is observable.
type delayedDeleteBlobs struct {
	*memBlobs
	delay    time.Duration
	inflight atomic.Int32
	max      atomic.Int32
}

func (d *delayedDeleteBlobs) Delete(ctx context.Context, key string) error {
	n := d.inflight.Add(1)
	for {
		if m := d.max.Load(); n <= m || d.max.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(d.delay)
	defer d.inflight.Add(-1)
	return d.memBlobs.Delete(ctx, key)
}

func TestRetentionSweepDeletesObjectsConcurrently(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	blobs := &delayedDeleteBlobs{memBlobs: newMemBlobs(), delay: 150 * time.Millisecond}
	s := store.New(pool, store.WithBlobStore(blobs))
	projectID := blobProject(t, s)
	if _, err := s.SetRetention(ctx, projectID, store.Retention{InboundDays: 0, OutboundDays: 36500}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	const n = 8
	for i := range n {
		raw := []byte(fmt.Sprintf("Subject: m%d\r\n\r\nbody %d", i, i))
		sha := sha256.Sum256(raw)
		if _, _, err := s.StoreInboundRaw(ctx, projectID, "push", []string{"in@x.test"}, raw, sha[:], sha[:], nil, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(blobs.objects); got != n {
		t.Fatalf("objects before sweep = %d, want %d", got, n)
	}
	start := time.Now()
	res, err := s.SweepRetentionOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if res.InboundNulled != n {
		t.Fatalf("inbound nulled = %d, want %d", res.InboundNulled, n)
	}
	if got := len(blobs.objects); got != 0 {
		t.Fatalf("objects after sweep = %d, want 0", got)
	}
	if m := blobs.max.Load(); m < 3 {
		t.Errorf("max concurrent deletes = %d, want >=3 (sequential sweep gives 1)", m)
	}
	// Sequential deletes would take n*150ms = 1.2s for the deletes alone.
	if elapsed >= 700*time.Millisecond {
		t.Errorf("sweep took %v, want <700ms (bounded-concurrent deletes)", elapsed)
	}
}
