package store_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type trackingBlobs struct {
	*memBlobs
	delay    time.Duration
	failOn   map[int]error
	mu       sync.Mutex
	active   int
	maxAct   int
	deleted  []string
	attempts int
}

func newTrackingBlobs(delay time.Duration, failOn map[int]error) *trackingBlobs {
	return &trackingBlobs{memBlobs: newMemBlobs(), delay: delay, failOn: failOn}
}

func attachmentIndex(key string) int {
	i := strings.LastIndex(key, "/")
	if i < 0 || i+1 >= len(key) {
		return -1
	}
	n := 0
	for _, c := range key[i+1:] {
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int(c-'0')
	}
	return n
}

func (b *trackingBlobs) Put(ctx context.Context, key string, data []byte) error {
	b.mu.Lock()
	b.active++
	b.attempts++
	if b.active > b.maxAct {
		b.maxAct = b.active
	}
	b.mu.Unlock()
	if b.delay > 0 {
		time.Sleep(b.delay)
	}
	err := b.failOn[attachmentIndex(key)]
	ferr := b.memBlobs.Put(ctx, key, data)
	b.mu.Lock()
	b.active--
	b.mu.Unlock()
	if err != nil {
		return err
	}
	return ferr
}

func (b *trackingBlobs) Delete(ctx context.Context, key string) error {
	b.mu.Lock()
	b.deleted = append(b.deleted, key)
	b.mu.Unlock()
	return b.memBlobs.Delete(ctx, key)
}

func blobAttachments(n int) []store.Attachment {
	out := make([]store.Attachment, n)
	for i := range out {
		out[i] = store.Attachment{
			Filename:    "a" + string(rune('0'+i)) + ".txt",
			ContentType: "text/plain",
			Content:     []byte("content-" + string(rune('0'+i))),
		}
	}
	return out
}

func TestAttachmentBlobPutsBoundedParallelAndOrdered(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	blobs := newTrackingBlobs(25*time.Millisecond, nil)
	st := store.New(pool, store.WithBlobStore(blobs))
	p, _, _, err := st.CreateProject(ctx, "blobpar", "Blob Parallel", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	atts := blobAttachments(8)
	e, dup, err := st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "a@example.com", Subject: "attachments", Text: &text,
		To: []string{"b@example.com"}, Attachments: atts,
	})
	if err != nil || dup {
		t.Fatalf("CreateEmail: dup=%v err=%v", dup, err)
	}
	blobs.mu.Lock()
	maxAct, attempts := blobs.maxAct, blobs.attempts
	blobs.mu.Unlock()
	if maxAct > 4 {
		t.Fatalf("max concurrent blob puts = %d, want <= 4", maxAct)
	}
	if maxAct < 2 {
		t.Fatalf("blob puts stayed sequential (max=%d); want bounded parallel", maxAct)
	}
	if attempts != len(atts) {
		t.Fatalf("put attempts = %d, want %d", attempts, len(atts))
	}
	for i, a := range atts {
		key := "emails/" + p.ID + "/" + e.ID + "/attachments/" + string(rune('0'+i))
		got, err := blobs.Get(ctx, key)
		if err != nil || string(got) != string(a.Content) {
			t.Fatalf("blob %d at %s = %q err=%v", i, key, got, err)
		}
	}
	gotAtts, err := st.GetEmailAttachment(ctx, p.ID, e.ID, 5)
	if err != nil || string(gotAtts.Content) != string(atts[5].Content) || gotAtts.Filename != atts[5].Filename {
		t.Fatalf("GetEmailAttachment(5) = %+v err=%v", gotAtts, err)
	}
}

func TestAttachmentBlobPutPartialFailureDeterministicErrorAndCleanup(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	blobs := newTrackingBlobs(10*time.Millisecond, map[int]error{
		3: context.Canceled,
		1: context.DeadlineExceeded,
	})
	st := store.New(pool, store.WithBlobStore(blobs))
	p, _, _, err := st.CreateProject(ctx, "blobfail", "Blob Fail", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	text := "body"
	_, _, err = st.CreateEmail(ctx, store.CreateEmailInput{
		ProjectID: p.ID, Sender: "a@example.com", Subject: "attachments", Text: &text,
		To: []string{"b@example.com"}, Attachments: blobAttachments(5),
	})
	if err == nil {
		t.Fatal("CreateEmail succeeded despite blob put failures")
	}
	// Lowest attachment index failure (1: deadline exceeded) wins deterministically.
	if !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("error = %v, want lowest-index failure (deadline exceeded)", err)
	}
	blobs.mu.Lock()
	deleted := append([]string(nil), blobs.deleted...)
	blobs.mu.Unlock()
	if len(deleted) != 5 {
		t.Fatalf("rollback deleted %d keys, want all 5 attempted keys: %v", len(deleted), deleted)
	}
	blobs.mu.Lock()
	remaining := len(blobs.objects)
	blobs.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("%d objects left after rollback cleanup", remaining)
	}
}
