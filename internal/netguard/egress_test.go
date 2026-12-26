package netguard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/egress"
)

func TestGuardedDialRecordsScopedEgressHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := u.Port()
	g := guardWithLookup(t, "bridge.test", lookupIPs("127.0.0.1"))
	ctx := egress.WithScope(context.Background(), "prj_net_test")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://bridge.test:"+port+"/calls", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := g.HTTPClient(2 * time.Second).Do(req)
	if err != nil {
		t.Fatalf("guarded GET: %v", err)
	}
	resp.Body.Close()

	recs := egress.Snapshot("prj_net_test")
	if len(recs) != 1 || recs[0].Host != "bridge.test" || recs[0].Requests != 1 {
		t.Fatalf("project egress records = %+v", recs)
	}
	if recs := egress.Snapshot("prj_other"); len(recs) != 0 {
		t.Fatalf("other scope saw records: %+v", recs)
	}
	if strings.Contains(egress.Snapshot("prj_net_test")[0].Host, "127.0.0.1") {
		t.Fatal("IP literal recorded instead of hostname")
	}
}
