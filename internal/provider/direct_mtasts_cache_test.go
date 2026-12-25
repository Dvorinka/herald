package provider

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type policyTestResolver struct {
	fakeMXResolver
	txt  map[string][]string
	txtE map[string]error
	hits *int32
}

func (r policyTestResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	if r.hits != nil {
		atomic.AddInt32(r.hits, 1)
	}
	if err, ok := r.txtE[name]; ok {
		return nil, err
	}
	if v, ok := r.txt[name]; ok {
		return v, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func mtaPolicyTestDirect(t *testing.T, baseURL string, client *http.Client, res policyTestResolver) *Direct {
	t.Helper()
	d, err := NewDirect(DirectConfig{
		Resolver:       res,
		MTASTSResolver: res,
		MTASTSBaseURL:  baseURL,
		MTASTSClient:   client,
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestMTASSPolicyFetchResultTTLClassifiesAnswers(t *testing.T) {
	validTXT := map[string][]string{"_mta-sts.example.com": {"v=STSv1; id=20260101"}}
	tests := []struct {
		name      string
		res       policyTestResolver
		handler   http.HandlerFunc
		wantNil   bool
		wantTTL   time.Duration
		wantExact bool
	}{
		{
			name:      "positive policy caches for max_age",
			res:       policyTestResolver{txt: validTXT},
			handler:   func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(enforceAllExample)) },
			wantTTL:   24 * time.Hour,
			wantExact: true,
		},
		{
			name: "positive policy capped at seven days",
			res:  policyTestResolver{txt: validTXT},
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("version: STSv1\r\nmode: testing\r\nmx: mx1.example.com\r\nmax_age: 2592000\r\n"))
			},
			wantTTL:   7 * 24 * time.Hour,
			wantExact: true,
		},
		{
			name: "max_age zero never cached",
			res:  policyTestResolver{txt: validTXT},
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("version: STSv1\r\nmode: testing\r\nmx: mx1.example.com\r\nmax_age: 0\r\n"))
			},
			wantNil:   false,
			wantTTL:   0,
			wantExact: true,
		},
		{
			name:      "TXT NXDOMAIN is definitive no-policy",
			res:       policyTestResolver{},
			handler:   func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) },
			wantNil:   true,
			wantTTL:   time.Hour,
			wantExact: true,
		},
		{
			name:      "TXT without STSv1 is definitive no-policy",
			res:       policyTestResolver{txt: map[string][]string{"_mta-sts.example.com": {"other=1"}}},
			handler:   func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) },
			wantNil:   true,
			wantTTL:   time.Hour,
			wantExact: true,
		},
		{
			name:      "TXT transient error short cached",
			res:       policyTestResolver{txt: validTXT, txtE: map[string]error{"_mta-sts.example.com": errors.New("SERVFAIL")}},
			handler:   func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(enforceAllExample)) },
			wantNil:   true,
			wantTTL:   30 * time.Second,
			wantExact: true,
		},
		{
			name:      "404 is definitive no-policy",
			res:       policyTestResolver{txt: validTXT},
			handler:   func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) },
			wantNil:   true,
			wantTTL:   time.Hour,
			wantExact: true,
		},
		{
			name:      "malformed policy is definitive no-policy",
			res:       policyTestResolver{txt: validTXT},
			handler:   func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("not a policy")) },
			wantNil:   true,
			wantTTL:   time.Hour,
			wantExact: true,
		},
		{
			name:      "5xx is transient short cached",
			res:       policyTestResolver{txt: validTXT},
			handler:   func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) },
			wantNil:   true,
			wantTTL:   30 * time.Second,
			wantExact: true,
		},
		{
			name: "redirect is not followed and is no-policy",
			res:  policyTestResolver{txt: validTXT},
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "https://elsewhere.test/p", http.StatusFound)
			},
			wantNil:   true,
			wantTTL:   time.Hour,
			wantExact: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			d := mtaPolicyTestDirect(t, srv.URL, srv.Client(), tc.res)
			res := d.fetchMTASSPolicyResult(context.Background(), "example.com")
			if (res.policy == nil) != tc.wantNil {
				t.Fatalf("policy = %+v, want nil=%v", res.policy, tc.wantNil)
			}
			if tc.wantExact && res.ttl != tc.wantTTL {
				t.Fatalf("ttl = %v, want %v", res.ttl, tc.wantTTL)
			}
		})
	}
}

func TestMTASSNetworkFailureTransientCacheAndRetry(t *testing.T) {
	validTXT := map[string][]string{"_mta-sts.example.com": {"v=STSv1; id=20260101"}}
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closed.URL
	closed.Close()
	d := mtaPolicyTestDirect(t, closedURL, &http.Client{Timeout: 500 * time.Millisecond}, policyTestResolver{txt: validTXT})
	res := d.fetchMTASSPolicyResult(context.Background(), "example.com")
	if res.policy != nil || res.ttl != 30*time.Second {
		t.Fatalf("network failure result = %+v, want nil/30s", res)
	}
}

func TestMTASSCacheExpiryAndNegativeCache(t *testing.T) {
	validTXT := map[string][]string{"_mta-sts.example.com": {"v=STSv1; id=20260101"}}
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(enforceAllExample))
	}))
	defer srv.Close()
	d := mtaPolicyTestDirect(t, srv.URL, srv.Client(), policyTestResolver{txt: validTXT})

	if p := d.mtastsPolicyFor(context.Background(), "example.com"); p == nil {
		t.Fatal("first policy fetch nil")
	}
	if p := d.mtastsPolicyFor(context.Background(), "example.com"); p == nil {
		t.Fatal("cached policy nil")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("policy fetches = %d, want 1 (cached)", got)
	}
	// Expire the positive cache entry; next call must re-fetch.
	d.mtastsMu.Lock()
	e := d.mtastsCache["example.com"]
	e.expiresAt = time.Now().Add(-time.Second)
	d.mtastsCache["example.com"] = e
	d.mtastsMu.Unlock()
	if p := d.mtastsPolicyFor(context.Background(), "example.com"); p == nil {
		t.Fatal("post-expiry policy fetch nil")
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("policy fetches after expiry = %d, want 2", got)
	}

	// Definitive negative (NXDOMAIN) caches and expires the same way.
	var txtHits int32
	neg := mtaPolicyTestDirect(t, srv.URL, srv.Client(), policyTestResolver{hits: &txtHits})
	if p := neg.mtastsPolicyFor(context.Background(), "none.example"); p != nil {
		t.Fatalf("nonexistent domain policy = %+v", p)
	}
	if p := neg.mtastsPolicyFor(context.Background(), "none.example"); p != nil {
		t.Fatalf("negative cached policy = %+v", p)
	}
	if got := atomic.LoadInt32(&txtHits); got != 1 {
		t.Fatalf("negative TXT lookups = %d, want 1 (cached)", got)
	}
	neg.mtastsMu.Lock()
	ne := neg.mtastsCache["none.example"]
	if ne.expiresAt.Before(time.Now().Add(30 * time.Minute)) {
		neg.mtastsMu.Unlock()
		t.Fatalf("negative cache expiry = %v, want about 1h", ne.expiresAt)
	}
	ne.expiresAt = time.Now().Add(-time.Second)
	neg.mtastsCache["none.example"] = ne
	neg.mtastsMu.Unlock()
	_ = neg.mtastsPolicyFor(context.Background(), "none.example")
	if got := atomic.LoadInt32(&txtHits); got != 2 {
		t.Fatalf("negative TXT lookups after expiry = %d, want 2", got)
	}
}

func TestMTASTSTransientCacheThenRecovery(t *testing.T) {
	validTXT := map[string][]string{"_mta-sts.example.com": {"v=STSv1; id=20260101"}}
	var hits int32
	var fail atomic.Bool
	fail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(enforceAllExample))
	}))
	defer srv.Close()
	d := mtaPolicyTestDirect(t, srv.URL, srv.Client(), policyTestResolver{txt: validTXT})
	if p := d.mtastsPolicyFor(context.Background(), "example.com"); p != nil {
		t.Fatalf("5xx policy = %+v, want nil", p)
	}
	d.mtastsMu.Lock()
	te := d.mtastsCache["example.com"]
	if te.expiresAt.After(time.Now().Add(time.Minute)) {
		d.mtastsMu.Unlock()
		t.Fatalf("transient cache expiry = %v, want short (~30s)", te.expiresAt)
	}
	d.mtastsMu.Unlock()
	// Within the short transient window, no refetch.
	if p := d.mtastsPolicyFor(context.Background(), "example.com"); p != nil {
		t.Fatalf("transient cached policy = %+v", p)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("fetches during transient = %d, want 1", got)
	}
	// Expire transient negative and recover.
	fail.Store(false)
	d.mtastsMu.Lock()
	te = d.mtastsCache["example.com"]
	te.expiresAt = time.Now().Add(-time.Second)
	d.mtastsCache["example.com"] = te
	d.mtastsMu.Unlock()
	if p := d.mtastsPolicyFor(context.Background(), "example.com"); p == nil {
		t.Fatal("policy did not recover after transient cache expiry")
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("fetches after recovery = %d, want 2", got)
	}
}

func TestMTASSCancellationNotCached(t *testing.T) {
	validTXT := map[string][]string{"_mta-sts.example.com": {"v=STSv1; id=20260101"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	d := mtaPolicyTestDirect(t, srv.URL, srv.Client(), policyTestResolver{txt: validTXT})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if p := d.mtastsPolicyFor(ctx, "example.com"); p != nil {
		t.Fatalf("canceled fetch policy = %+v", p)
	}
	d.mtastsMu.Lock()
	_, cached := d.mtastsCache["example.com"]
	d.mtastsMu.Unlock()
	if cached {
		t.Fatal("canceled fetch was cached")
	}
}

func TestMTASSCacheBound(t *testing.T) {
	d, err := NewDirect(DirectConfig{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxMTACache+50; i++ {
		d.cacheMTASSPolicy(fmt.Sprintf("d%d.example", i), &mtastsPolicy{mode: "testing", maxAge: time.Hour}, time.Now().Add(time.Hour))
	}
	d.mtastsMu.Lock()
	n := len(d.mtastsCache)
	d.mtastsMu.Unlock()
	if n > maxMTACache || n < maxMTACache-1 {
		t.Fatalf("cache size = %d, want bounded at %d", n, maxMTACache)
	}
}

func TestMTASTSSingleFlightConcurrentFetch(t *testing.T) {
	validTXT := map[string][]string{"_mta-sts.example.com": {"v=STSv1; id=20260101"}}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var hits, txtHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		_, _ = w.Write([]byte(enforceAllExample))
	}))
	defer srv.Close()
	d := mtaPolicyTestDirect(t, srv.URL, srv.Client(), policyTestResolver{txt: validTXT, hits: &txtHits})

	const n = 8
	results := make([]*mtastsPolicy, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = d.mtastsPolicyFor(context.Background(), "example.com")
		}(i)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("policy fetch never started")
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	for i, p := range results {
		if p == nil {
			t.Fatalf("waiter %d got nil policy", i)
		}
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("concurrent policy fetches = %d, want 1 (single-flight)", got)
	}
	if got := atomic.LoadInt32(&txtHits); got != 1 {
		t.Fatalf("concurrent TXT lookups = %d, want 1 (single-flight)", got)
	}
}
