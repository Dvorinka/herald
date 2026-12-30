package postmaster

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func fakePostmasterServer(t *testing.T, tokenCalls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			if tokenCalls != nil {
				tokenCalls.Add(1)
			}
			if err := r.ParseForm(); err != nil || r.Form.Get("refresh_token") != "refresh" {
				t.Errorf("bad token request: %v %v", err, r.Form)
				http.Error(w, "bad token request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"test-token","expires_in":3600}`)
		case r.URL.Path == "/v2/domains":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Errorf("domains auth = %q", r.Header.Get("Authorization"))
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"domains":[{"name":"domains/Example.COM"}]}`)
		case r.URL.Path == "/v2/domains/example.com/domainStats:query":
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-token" {
				t.Errorf("stats request: %s auth=%q", r.Method, r.Header.Get("Authorization"))
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("stats body: %v", err)
			}
			if req["aggregationGranularity"] != "DAILY" {
				t.Errorf("granularity = %v", req["aggregationGranularity"])
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{
				"domainStats":[
					{"metric":"spam_rate","date":{"year":2026,"month":12,"day":30},"value":{"doubleValue":0.0125}},
					{"metric":"auth_spf","date":{"year":2026,"month":12,"day":30},"value":{"doubleValue":0.999}},
					{"metric":"auth_dmarc","date":{"year":2026,"month":12,"day":30},"value":{"stringValue":"pass"}}
				]
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestClientDomainsAndDailyStats(t *testing.T) {
	var tokens atomic.Int32
	srv := fakePostmasterServer(t, &tokens)
	defer srv.Close()
	c := NewClient("id", "secret", "refresh",
		WithBaseURL(srv.URL), WithTokenURL(srv.URL+"/token"), WithHTTPClient(srv.Client()))

	domains, err := c.Domains(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(domains) != 1 || domains[0] != "example.com" {
		t.Fatalf("domains = %v, want [example.com]", domains)
	}
	stats, err := c.QueryDailyStats(context.Background(), "Example.COM",
		time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(stats) != 1 || stats[0].Date.Format("2006-01-02") != "2026-12-30" {
		t.Fatalf("stats = %+v", stats)
	}
	if got := stats[0].Values["spam_rate"]; got != 0.0125 {
		t.Fatalf("spam_rate = %v, want 0.0125", got)
	}
	if got := stats[0].Values["auth_spf"]; got != 0.999 {
		t.Fatalf("auth_spf = %v, want 0.999", got)
	}
	if got := stats[0].Values["auth_dmarc"]; got != "pass" {
		t.Fatalf("auth_dmarc = %v, want pass", got)
	}
	// The access token is cached for subsequent requests.
	if _, err := c.QueryDailyStats(context.Background(), "example.com",
		time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if tokens.Load() != 1 {
		t.Fatalf("token requests = %d, want 1", tokens.Load())
	}
}

func TestWorkerPollOnceIsIdempotent(t *testing.T) {
	var tokens atomic.Int32
	srv := fakePostmasterServer(t, &tokens)
	defer srv.Close()
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	c := NewClient("id", "secret", "refresh",
		WithBaseURL(srv.URL), WithTokenURL(srv.URL+"/token"), WithHTTPClient(srv.Client()))
	w := NewWorker(st, c, slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithClock(func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }))
	if err := w.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	reports, err := st.ListDeliverabilityReports(ctx, proj.ID, "", "postmaster", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	if reports[0].Source != "google_postmaster" || reports[0].Domain != "example.com" {
		t.Fatalf("report = %+v", reports[0])
	}
	var summary map[string]any
	if err := json.Unmarshal(reports[0].Summary, &summary); err != nil {
		t.Fatalf("summary json: %v (%s)", err, reports[0].Summary)
	}
	if summary["spam_rate"] != 0.0125 || summary["auth_dmarc"] != "pass" {
		t.Fatalf("summary = %v", summary)
	}
	if err := w.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	reports, err = st.ListDeliverabilityReports(ctx, proj.ID, "", "postmaster", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 {
		t.Fatalf("reports after repeat = %d, want 1", len(reports))
	}
}
