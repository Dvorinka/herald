package mailguninbox

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func fakeMailgunServer(t *testing.T, calls *int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			*calls = *calls + 1
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "api" || pass != "key-test" {
			http.Error(w, `{"message":"forbidden"}`, http.StatusForbidden)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v4/inbox/tests":
			body, _ := io.ReadAll(r.Body)
			var req RunTestRequest
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("test request body: %v", err)
			}
			if req.From != "Herald <seed@example.com>" || req.Subject != "Placement check" || req.SeedList != "seed-list-1" {
				t.Errorf("unexpected test request: %+v", req)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"result_id":"res-1","links":{"results":"https://api.mailgun.net/v4/inbox/results/res-1"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v4/inbox/results/res-1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"result":{
				"result_id":"res-1","status":"completed","sender":"seed@example.com","subject":"Placement check",
				"created_at":"2026-12-30T10:00:00Z","updated_at":"2026-12-30T10:05:00Z",
				"seed_results":[{"email":"a@gmail.com","provider":"gmail.com","state":"delivered","destination":"Inbox","spf":"pass","dkim":"pass","dmarc":"pass"}],
				"delivery_stats":{
					"gmail.com":{"provider":"gmail.com","inbox":8,"spam":1,"missing":1,"pending":0,"delivered":9,"total":10},
					"outlook.com":{"provider":"outlook.com","inbox":9,"spam":0,"missing":0,"pending":0,"delivered":9,"total":9}
				}
			}}`)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestClientRunTestAndResult(t *testing.T) {
	var calls int
	srv := fakeMailgunServer(t, &calls)
	defer srv.Close()
	c := NewClient("key-test", srv.URL, WithHTTPClient(srv.Client()))
	id, err := c.RunTest(context.Background(), RunTestRequest{
		From: "Herald <seed@example.com>", Subject: "Placement check", HTML: "<p>hi</p>", SeedList: "seed-list-1",
	})
	if err != nil || id != "res-1" {
		t.Fatalf("RunTest id=%q err=%v", id, err)
	}
	res, err := c.Result(context.Background(), "res-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.ResultID != "res-1" || !res.Complete() || res.Failed() {
		t.Fatalf("result = %+v", res)
	}
	if len(res.SeedResults) != 1 || res.SeedResults[0].Destination != "Inbox" {
		t.Fatalf("seed results = %+v", res.SeedResults)
	}
	if res.DeliveryStats["gmail.com"].Spam != 1 || res.DeliveryStats["outlook.com"].Total != 9 {
		t.Fatalf("delivery stats = %+v", res.DeliveryStats)
	}
	sum := buildSummary(res)
	if sum.Total != 19 || sum.Inbox != 17 || sum.Spam != 1 || sum.Missing != 1 || sum.Seeds != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	if sum.InboxRate != 0.8947 || sum.SpamRate != 0.0526 {
		t.Fatalf("rates = %v %v", sum.InboxRate, sum.SpamRate)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestClientErrorIncludesMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"Access Denied"}`)
	}))
	defer srv.Close()
	c := NewClient("wrong", srv.URL, WithHTTPClient(srv.Client()))
	if _, err := c.RunTest(context.Background(), RunTestRequest{From: "a@example.com", Subject: "x"}); err == nil || !strings.Contains(err.Error(), "Access Denied") {
		t.Fatalf("err = %v", err)
	}
}

func TestWorkerStoresSeedReport(t *testing.T) {
	var calls int
	srv := fakeMailgunServer(t, &calls)
	defer srv.Close()
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, []byte("sealed"), nil); err != nil {
		t.Fatal(err)
	}
	c := NewClient("key-test", srv.URL, WithHTTPClient(srv.Client()))
	w := NewWorker(st, c, slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithFrom("Herald <seed@example.com>"),
		WithSubject("Placement check"),
		WithSeedList("seed-list-1"),
		WithPollInterval(time.Millisecond),
		WithMaxWait(time.Second),
		WithClock(func() time.Time { return time.Date(2026, 12, 30, 10, 10, 0, 0, time.UTC) }),
	)
	if err := w.PollOnce(ctx); err != nil {
		t.Fatal(err)
	}
	reports, err := st.ListDeliverabilityReports(ctx, proj.ID, "example.com", "seed", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	r := reports[0]
	if r.Source != "mailgun-inbox-placement" || r.Kind != "seed" {
		t.Fatalf("report = %+v", r)
	}
	if r.PeriodStart.UTC().Format(time.RFC3339) != "2026-12-30T10:00:00Z" || r.PeriodEnd.UTC().Format(time.RFC3339) != "2026-12-30T10:10:00Z" {
		t.Fatalf("period = %s .. %s", r.PeriodStart, r.PeriodEnd)
	}
	var summary seedSummary
	if err := json.Unmarshal(r.Summary, &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total != 19 || summary.Inbox != 17 || summary.Spam != 1 {
		t.Fatalf("summary = %+v", summary)
	}
	if !strings.Contains(string(r.Payload), `"res-1"`) {
		t.Fatalf("payload = %s", r.Payload)
	}
}

func TestWorkerSkipsUnregisteredDomain(t *testing.T) {
	var calls int
	srv := fakeMailgunServer(t, &calls)
	defer srv.Close()
	st := store.New(testdb.New(t))
	c := NewClient("key-test", srv.URL, WithHTTPClient(srv.Client()))
	w := NewWorker(st, c, slog.New(slog.NewTextHandler(io.Discard, nil)), WithFrom("seed@unregistered.example"))
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("calls = %d, want 0", calls)
	}
}
