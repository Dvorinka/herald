package oauth2token

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeTokenServer struct {
	hits      atomic.Int32
	expiresIn int64
	lastForm  url.Values
	lastPath  string
	fail      bool
	mu        sync.Mutex
}

func (f *fakeTokenServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		f.mu.Lock()
		f.lastForm = form
		f.lastPath = r.URL.Path
		f.mu.Unlock()
		if f.fail {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		exp := f.expiresIn
		if exp == 0 {
			exp = 3600
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":%d,"token_type":"Bearer"}`, f.hits.Load(), exp)
	})
}

func (f *fakeTokenServer) seen() (url.Values, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastForm, f.lastPath
}

func TestEndpointURLs(t *testing.T) {
	if got := Endpoint("google", ""); got != "https://oauth2.googleapis.com/token" {
		t.Fatalf("google endpoint=%q", got)
	}
	want := "https://login.microsoftonline.com/mytenant/oauth2/v2.0/token"
	if got := Endpoint("microsoft", "mytenant"); got != want {
		t.Fatalf("microsoft endpoint=%q, want %q", got, want)
	}
	if got := Endpoint("microsoft", ""); !strings.Contains(got, "/common/oauth2/v2.0/token") {
		t.Fatalf("microsoft default tenant endpoint=%q", got)
	}
}

func TestTokenCachedUntilSkewWindow(t *testing.T) {
	fake := &fakeTokenServer{expiresIn: 3600}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()

	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	src := New(Config{
		Provider: "google", ClientID: "cid", ClientSecret: "csecret", RefreshToken: "rtok",
		TokenURL: srv.URL + "/token",
		Now:      func() time.Time { return now },
	})
	ctx := context.Background()
	tok1, err := src.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tok2, err := src.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tok1 != "tok-1" || tok2 != tok1 {
		t.Fatalf("tokens %q/%q, want cached tok-1", tok1, tok2)
	}
	if fake.hits.Load() != 1 {
		t.Fatalf("token endpoint hits=%d, want 1 (cached)", fake.hits.Load())
	}
	form, _ := fake.seen()
	if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "rtok" ||
		form.Get("client_id") != "cid" || form.Get("client_secret") != "csecret" {
		t.Fatalf("refresh form=%v", form)
	}

	// One second before the 60s skew window opens: still cached.
	now = now.Add(time.Hour - skewBuffer - time.Second)
	if tok, err := src.Token(ctx); err != nil || tok != "tok-1" {
		t.Fatalf("near-expiry token=%q err=%v, want cached tok-1", tok, err)
	}
	if fake.hits.Load() != 1 {
		t.Fatalf("hits=%d inside skew boundary, want 1", fake.hits.Load())
	}
	// Inside the skew window: refresh.
	now = now.Add(2 * time.Second)
	tok3, err := src.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tok3 != "tok-2" {
		t.Fatalf("refreshed token=%q, want tok-2", tok3)
	}
	if fake.hits.Load() != 2 {
		t.Fatalf("hits=%d after refresh, want 2", fake.hits.Load())
	}
}

func TestTokenExchangeErrorNotCached(t *testing.T) {
	fake := &fakeTokenServer{fail: true}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()
	src := NewMicrosoft("tenant", "cid", "csecret", "rtok")
	src.cfg.TokenURL = srv.URL + "/t/oauth2/v2.0/token"
	if _, err := src.Token(context.Background()); err == nil {
		t.Fatal("400 token exchange accepted")
	}
	fake.fail = false
	tok, err := src.Token(context.Background())
	if err != nil || tok != "tok-2" {
		t.Fatalf("retry token=%q err=%v, want tok-2 (failure not cached)", tok, err)
	}
	_, path := fake.seen()
	if path != "/t/oauth2/v2.0/token" {
		t.Fatalf("microsoft token path=%q", path)
	}
}

func TestTokenConcurrentUse(t *testing.T) {
	fake := &fakeTokenServer{}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()
	src := NewGoogle("cid", "csecret", "rtok")
	src.cfg.TokenURL = srv.URL
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := src.Token(context.Background())
			if err != nil || tok == "" {
				t.Errorf("concurrent token=%q err=%v", tok, err)
			}
		}()
	}
	wg.Wait()
	if fake.hits.Load() != 1 {
		t.Fatalf("concurrent refresh hits=%d, want 1 collapsed exchange", fake.hits.Load())
	}
}
