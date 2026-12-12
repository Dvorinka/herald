package blobstore_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/blobstore"
)

// fakeS3 is a path-style in-memory S3: /<bucket>/<key>.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	auth    string
	path    string
}

func (f *fakeS3) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auth = r.Header.Get("Authorization")
		f.path = r.URL.Path
		key := strings.TrimPrefix(r.URL.Path, "/herald-bucket/")
		switch r.Method {
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			f.objects[key] = data
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := f.objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(f.objects, key)
			w.WriteHeader(http.StatusNoContent)
		}
	})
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
