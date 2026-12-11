package store_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type memBlobs struct {
	objects  map[string][]byte
	modified map[string]time.Time
}

func newMemBlobs() *memBlobs {
	return &memBlobs{objects: map[string][]byte{}, modified: map[string]time.Time{}}
}

func (m *memBlobs) Put(_ context.Context, key string, data []byte) error {
	m.objects[key] = append([]byte(nil), data...)
	if _, ok := m.modified[key]; !ok {
		m.modified[key] = time.Now().UTC()
	}
	return nil
}

func (m *memBlobs) Get(_ context.Context, key string) ([]byte, error) {
	data, ok := m.objects[key]
	if !ok {
		return nil, blobstore.ErrNotFound
	}
	return append([]byte(nil), data...), nil
}

func (m *memBlobs) Delete(_ context.Context, key string) error {
	delete(m.objects, key)
	delete(m.modified, key)
	return nil
}

func (m *memBlobs) List(_ context.Context, prefix string) ([]blobstore.Object, error) {
	var out []blobstore.Object
	for key, data := range m.objects {
		if strings.HasPrefix(key, prefix) {
			out = append(out, blobstore.Object{Key: key, LastModified: m.modified[key], Size: int64(len(data))})
		}
	}
	return out, nil
}

func blobProject(t *testing.T, s *store.Store) string {
	t.Helper()
	p, _, _, err := s.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestInboundRawInObjectStorage(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	blobs := newMemBlobs()
	s := store.New(pool, store.WithBlobStore(blobs))
	projectID := blobProject(t, s)

	raw := []byte("From: a@example.com\r\nSubject: hi\r\n\r\nbody")
	sha := sha256.Sum256(raw)
	mid := "msg-1@example.com"
	m, duplicate, err := s.StoreInboundRaw(ctx, projectID, "push", []string{"in@example.com"}, raw, sha[:], nil, &mid)
	if err != nil || duplicate {
		t.Fatalf("store: duplicate=%v err=%v", duplicate, err)
	}
	var rawCol []byte
	var blobKey string
	if err := pool.QueryRow(ctx, `SELECT raw, blob_key FROM inbound_messages WHERE id = $1`, m.ID).Scan(&rawCol, &blobKey); err != nil {
		t.Fatal(err)
	}
	if rawCol != nil || blobKey == "" {
		t.Fatalf("row: raw=%q blob_key=%q, want pointer only", rawCol, blobKey)
	}
	got, err := s.GetInboundRaw(ctx, projectID, m.ID)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("get raw: %q, %v", got, err)
	}
	// Exact retry dedupes without writing a second object.
	if _, duplicate, err := s.StoreInboundRaw(ctx, projectID, "push", []string{"in@example.com"}, raw, sha[:], nil, &mid); err != nil || !duplicate {
		t.Fatalf("retry: duplicate=%v err=%v", duplicate, err)
	}
	if len(blobs.objects) != 1 {
		t.Fatalf("objects = %d, want 1", len(blobs.objects))
	}
	// A postgres-mode process cannot read object-backed rows.
	if _, err := store.New(pool).GetInboundRaw(ctx, projectID, m.ID); !errors.Is(err, store.ErrBlobUnavailable) {
		t.Fatalf("pg-mode get err = %v, want ErrBlobUnavailable", err)
	}
	// Corrupted object bytes fail the sha256 check.
	blobs.objects[blobKey] = []byte("tampered")
	if _, err := s.GetInboundRaw(ctx, projectID, m.ID); err == nil {
		t.Fatal("tampered object read back without error")
	}
}

func TestAttachmentsInObjectStorage(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	blobs := newMemBlobs()
	s := store.New(pool, store.WithBlobStore(blobs))
	projectID := blobProject(t, s)

	text := "see attached"
	e, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", Subject: "invoice",
		Text: &text, To: []string{"customer@example.com"},
		Attachments: []store.Attachment{{Filename: "invoice.pdf", ContentType: "application/pdf", Content: []byte("pdf-bytes")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var contentCol []byte
	if err := pool.QueryRow(ctx, `SELECT content FROM email_attachments WHERE email_id = $1`, e.ID).Scan(&contentCol); err != nil {
		t.Fatal(err)
	}
	if contentCol != nil {
		t.Fatalf("attachment content column = %q, want NULL in s3 mode", contentCol)
	}
	got, err := s.GetEmail(ctx, projectID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Attachments) != 1 || string(got.Attachments[0].Content) != "pdf-bytes" {
		t.Fatalf("attachments via get: %+v", got.Attachments)
	}
	if _, err := store.New(pool).GetEmail(ctx, projectID, e.ID); !errors.Is(err, store.ErrBlobUnavailable) {
		t.Fatalf("pg-mode get attachment err = %v, want ErrBlobUnavailable", err)
	}
}

func TestMigrateBlobsFromBytea(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	pg := store.New(pool)
	projectID := blobProject(t, pg)

	raw := []byte("From: a@example.com\r\n\r\nhello")
	sha := sha256.Sum256(raw)
	mid := "msg-2@example.com"
	m, _, err := pg.StoreInboundRaw(ctx, projectID, "push", []string{"in@example.com"}, raw, sha[:], nil, &mid)
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	e, _, err := pg.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", Subject: "s", Text: &text,
		To:          []string{"customer@example.com"},
		Attachments: []store.Attachment{{Filename: "a.txt", ContentType: "text/plain", Content: []byte("file")}},
	})
	if err != nil {
		t.Fatal(err)
	}

	blobs := newMemBlobs()
	res, err := pg.MigrateBlobs(ctx, blobs, true)
	if err != nil || res.Inbound != 1 || res.Attachments != 1 || res.Skipped != 0 {
		t.Fatalf("dry-run: %+v, %v", res, err)
	}
	if len(blobs.objects) != 0 {
		t.Fatalf("dry-run wrote %d objects", len(blobs.objects))
	}
	res, err = pg.MigrateBlobs(ctx, blobs, false)
	if err != nil || res.Inbound != 1 || res.Attachments != 1 {
		t.Fatalf("migrate: %+v, %v", res, err)
	}
	// Rerun is a no-op.
	res, err = pg.MigrateBlobs(ctx, blobs, false)
	if err != nil || res.Inbound != 0 || res.Attachments != 0 {
		t.Fatalf("rerun: %+v, %v", res, err)
	}

	s3 := store.New(pool, store.WithBlobStore(blobs))
	gotRaw, err := s3.GetInboundRaw(ctx, projectID, m.ID)
	if err != nil || !bytes.Equal(gotRaw, raw) {
		t.Fatalf("migrated raw: %q, %v", gotRaw, err)
	}
	got, err := s3.GetEmail(ctx, projectID, e.ID)
	if err != nil || len(got.Attachments) != 1 || string(got.Attachments[0].Content) != "file" {
		t.Fatalf("migrated attachment: %+v, %v", got.Attachments, err)
	}
	var rawCol []byte
	if err := pool.QueryRow(ctx, `SELECT raw FROM inbound_messages WHERE id = $1`, m.ID).Scan(&rawCol); err != nil {
		t.Fatal(err)
	}
	if rawCol != nil {
		t.Fatal("raw column not nulled after migration")
	}
}

func TestSweepOrphanObjects(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	blobs := newMemBlobs()
	s := store.New(pool, store.WithBlobStore(blobs))
	projectID := blobProject(t, s)

	raw := []byte("From: a@example.com\r\n\r\nkeep me")
	sha := sha256.Sum256(raw)
	mid := "msg-gc@example.com"
	if _, _, err := s.StoreInboundRaw(ctx, projectID, "push", []string{"in@example.com"}, raw, sha[:], nil, &mid); err != nil {
		t.Fatal(err)
	}
	text := "body"
	e, _, err := s.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: projectID, Sender: "billing@example.com", Subject: "s", Text: &text,
		To:          []string{"customer@example.com"},
		Attachments: []store.Attachment{{Filename: "a.txt", ContentType: "text/plain", Content: []byte("file")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(blobs.objects) != 2 {
		t.Fatalf("seeded objects = %d, want referenced inbound + attachment", len(blobs.objects))
	}
	_ = e
	old := time.Now().UTC().Add(-48 * time.Hour)
	for key := range blobs.objects {
		blobs.modified[key] = old
	}
	blobs.objects["orphan/old"] = []byte("stale")
	blobs.modified["orphan/old"] = old
	blobs.objects["orphan/young"] = []byte("fresh")
	blobs.modified["orphan/young"] = time.Now().UTC()

	if _, err := store.New(pool).SweepOrphanObjects(ctx, time.Hour, false); !errors.Is(err, store.ErrBlobUnavailable) {
		t.Fatalf("pg-mode sweep err = %v, want ErrBlobUnavailable", err)
	}
	if _, err := s.SweepOrphanObjects(ctx, -time.Second, false); err == nil {
		t.Fatal("negative grace accepted")
	}
	res, err := s.SweepOrphanObjects(ctx, time.Hour, true)
	if err != nil || res.Listed != 4 || res.Candidates != 1 || res.Deleted != 0 {
		t.Fatalf("dry-run: %+v, %v; want listed 4 candidates 1 deleted 0", res, err)
	}
	if _, ok := blobs.objects["orphan/old"]; !ok {
		t.Fatal("dry-run deleted the orphan")
	}
	res, err = s.SweepOrphanObjects(ctx, time.Hour, false)
	if err != nil || res.Listed != 4 || res.Candidates != 1 || res.Deleted != 1 || res.Failed != 0 {
		t.Fatalf("sweep: %+v, %v; want listed 4 candidates 1 deleted 1", res, err)
	}
	if _, ok := blobs.objects["orphan/old"]; ok {
		t.Fatal("old orphan survived the sweep")
	}
	if _, ok := blobs.objects["orphan/young"]; !ok {
		t.Fatal("young orphan inside grace was deleted")
	}
	if len(blobs.objects) != 3 {
		t.Fatalf("objects after sweep = %d, want 3 (2 referenced + young)", len(blobs.objects))
	}
	res, err = s.SweepOrphanObjects(ctx, time.Hour, false)
	if err != nil || res.Candidates != 0 || res.Deleted != 0 {
		t.Fatalf("rerun: %+v, %v; want no candidates", res, err)
	}
}
