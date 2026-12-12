package blobstore_test

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/blobstore"
)

// fakeS3 is a path-style in-memory S3: /<bucket>/<key>.
type fakeS3 struct {
	mu       sync.Mutex
	objects  map[string][]byte
	modified map[string]time.Time
	auth     string
	path     string
	query    string
}

func (f *fakeS3) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auth = r.Header.Get("Authorization")
		f.path = r.URL.Path
		f.query = r.URL.RawQuery
		key := strings.TrimPrefix(r.URL.Path, "/herald-bucket/")
		switch r.Method {
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			f.objects[key] = data
			if f.modified == nil {
				f.modified = map[string]time.Time{}
			}
			f.modified[key] = time.Now().UTC()
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			if r.URL.Query().Get("list-type") == "2" {
				f.list(w, r)
				return
			}
			data, ok := f.objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(f.objects, key)
			w.WriteHeader(http.StatusNoContent)
		case http.MethodHead:
			data, ok := f.objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
		}
	})
}

// list answers ListObjectsV2 with a page size of 2 so clients must follow
// continuation tokens. continuation-token carries the next offset.
func (f *fakeS3) list(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	var keys []string
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	start, _ := strconv.Atoi(r.URL.Query().Get("continuation-token"))
	if start > len(keys) {
		start = len(keys)
	}
	end := min(start+2, len(keys))
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	fmt.Fprintf(&b, "<IsTruncated>%t</IsTruncated>", end < len(keys))
	if end < len(keys) {
		fmt.Fprintf(&b, "<NextContinuationToken>%d</NextContinuationToken>", end)
	}
	for _, key := range keys[start:end] {
		var esc strings.Builder
		_ = xml.EscapeText(&esc, []byte(key))
		modified := time.Unix(0, 0).UTC()
		if f.modified != nil {
			if t, ok := f.modified[key]; ok {
				modified = t
			}
		}
		fmt.Fprintf(&b, "<Contents><Key>%s</Key><LastModified>%s</LastModified><Size>%d</Size></Contents>",
			esc.String(), modified.Format(time.RFC3339), len(f.objects[key]))
	}
	b.WriteString("</ListBucketResult>")
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(b.String()))
}

func TestS3Roundtrip(t *testing.T) {
	fake := &fakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	bs, err := blobstore.NewS3(blobstore.Config{
		Endpoint: srv.URL, Region: "eu-west-1", Bucket: "herald-bucket",
		AccessKey: "AKIDEXAMPLE", SecretKey: "secret", Prefix: "prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := "inbound/prj_1/in_1"
	if err := bs.Put(ctx, key, []byte("raw mime")); err != nil {
		t.Fatal(err)
	}
	if fake.path != "/herald-bucket/prod/inbound/prj_1/in_1" {
		t.Fatalf("path = %q, want path-style with prefix", fake.path)
	}
	for _, want := range []string{"AWS4-HMAC-SHA256", "Credential=AKIDEXAMPLE/", "eu-west-1/s3/aws4_request", "SignedHeaders=host;x-amz-content-sha256;x-amz-date", "Signature="} {
		if !strings.Contains(fake.auth, want) {
			t.Fatalf("Authorization %q missing %q", fake.auth, want)
		}
	}
	got, err := bs.Get(ctx, key)
	if err != nil || string(got) != "raw mime" {
		t.Fatalf("get: %q, %v", got, err)
	}
	if _, err := bs.Get(ctx, "inbound/prj_1/nope"); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("missing get err = %v, want ErrNotFound", err)
	}
	if size, err := bs.(interface {
		Head(context.Context, string) (int64, error)
	}).Head(ctx, key); err != nil || size != int64(len("raw mime")) {
		t.Fatalf("head: size=%d err=%v, want %d", size, err, len("raw mime"))
	}
	if _, err := bs.(interface {
		Head(context.Context, string) (int64, error)
	}).Head(ctx, "inbound/prj_1/nope"); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("missing head err = %v, want ErrNotFound", err)
	}
	if err := bs.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.Get(ctx, key); !errors.Is(err, blobstore.ErrNotFound) {
		t.Fatalf("get after delete err = %v, want ErrNotFound", err)
	}
}

func TestNewS3Validation(t *testing.T) {
	if _, err := blobstore.NewS3(blobstore.Config{Bucket: "", AccessKey: "a", SecretKey: "b"}); err == nil {
		t.Fatal("empty bucket accepted")
	}
	if _, err := blobstore.NewS3(blobstore.Config{Bucket: "b", AccessKey: "", SecretKey: "s"}); err == nil {
		t.Fatal("missing access key accepted")
	}
}

func TestS3List(t *testing.T) {
	stamp := time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC)
	fake := &fakeS3{
		objects: map[string][]byte{
			"prod/inbound/prj_1/in_1": []byte("one"),
			"prod/inbound/prj_1/in_2": []byte("two!"),
			"prod/attach/em_1/0":      []byte("three"),
			"other/keep":              []byte("outside prefix"),
		},
		modified: map[string]time.Time{
			"prod/inbound/prj_1/in_1": stamp,
			"prod/inbound/prj_1/in_2": stamp.Add(time.Hour),
			"prod/attach/em_1/0":      stamp.Add(2 * time.Hour),
		},
	}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	bs, err := blobstore.NewS3(blobstore.Config{
		Endpoint: srv.URL, Region: "eu-west-1", Bucket: "herald-bucket",
		AccessKey: "AKIDEXAMPLE", SecretKey: "secret", Prefix: "prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := bs.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("listed %d objects, want 3 across pages: %+v", len(got), got)
	}
	byKey := map[string]blobstore.Object{}
	for _, o := range got {
		byKey[o.Key] = o
	}
	for key, size := range map[string]int64{"inbound/prj_1/in_1": 3, "inbound/prj_1/in_2": 4, "attach/em_1/0": 5} {
		o, ok := byKey[key]
		if !ok {
			t.Fatalf("missing listed key %q (prefix not stripped?): %+v", key, byKey)
		}
		if o.Size != size {
			t.Fatalf("%s size = %d, want %d", key, o.Size, size)
		}
	}
	if !byKey["inbound/prj_1/in_1"].LastModified.Equal(stamp) {
		t.Fatalf("last modified = %v, want %v", byKey["inbound/prj_1/in_1"].LastModified, stamp)
	}
	if !strings.Contains(fake.query, "list-type=2") || !strings.Contains(fake.query, "prefix=prod%2F") {
		t.Fatalf("list query = %q, want list-type=2 and prefix=prod%%2F", fake.query)
	}
}
