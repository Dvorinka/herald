package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type errorBody struct {
	Error struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id"`
	} `json:"error"`
}

func deps(pool *pgxpool.Pool) Deps {
	return Deps{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DB: pool, Store: store.New(pool), OutboundProvider: "smtp"}
}

func do(t *testing.T, h http.Handler, method, path string, header map[string]string) (*httptest.ResponseRecorder, errorBody) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("%s %s: %d without X-Request-Id", method, path, rec.Code)
	}
	var body errorBody
	if rec.Code >= 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code == "" {
			t.Fatalf("%s %s: %d with a body that is not herald's error shape: %s", method, path, rec.Code, rec.Body)
		}
		if body.Error.RequestID == "" || body.Error.RequestID != rec.Header().Get("X-Request-Id") {
			t.Fatalf("%s %s: request_id %q does not match X-Request-Id %q", method, path, body.Error.RequestID, rec.Header().Get("X-Request-Id"))
		}
	}
	return rec, body
}

func TestHealthAndReady(t *testing.T) {
	r := New(deps(testdb.New(t)))
	if rec, _ := do(t, r, "GET", "/healthz", nil); rec.Code != http.StatusOK {
		t.Fatalf("healthz: %d", rec.Code)
	}
	if rec, _ := do(t, r, "GET", "/readyz", nil); rec.Code != http.StatusOK {
		t.Fatalf("readyz on a migrated database: %d %s", rec.Code, rec.Body)
	}
}

func TestForwardedClientIPRequiresATrustedProxy(t *testing.T) {
	probe := func(trusted []string, remoteAddr, forwarded string) string {
		d := deps(nil)
		d.TrustedProxies = trusted
		r := New(d)
		r.GET("/probe-ip", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
		req := httptest.NewRequest("GET", "/probe-ip", nil)
		req.RemoteAddr = remoteAddr
		req.Header.Set("X-Forwarded-For", forwarded)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("probe-ip: %d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}

	if got := probe(nil, "198.51.100.10:1234", "203.0.113.20"); got != "198.51.100.10" {
		t.Fatalf("untrusted X-Forwarded-For changed client ip to %q", got)
	}
	if got := probe([]string{"10.0.0.1"}, "198.51.100.10:1234", "203.0.113.20"); got != "198.51.100.10" {
		t.Fatalf("unlisted proxy was trusted, client ip %q", got)
	}
	if got := probe([]string{"198.51.100.10"}, "198.51.100.10:1234", "203.0.113.20"); got != "203.0.113.20" {
		t.Fatalf("trusted proxy ip not honored, client ip %q", got)
	}
	if got := probe([]string{"198.51.100.0/24"}, "198.51.100.10:1234", "203.0.113.20"); got != "203.0.113.20" {
		t.Fatalf("trusted proxy CIDR not honored, client ip %q", got)
	}
}

func TestOpenAPIJSON(t *testing.T) {
	r := New(deps(nil)) // public operational surface; never reaches the database
	rec, _ := do(t, r, "GET", "/openapi.json", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("openapi.json without credentials: %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("openapi.json content type %q", got)
	}
	var spec struct {
		OpenAPI string                    `json:"openapi"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}
	if spec.OpenAPI != "3.1.0" {
		t.Fatalf("openapi version %q, want 3.1.0", spec.OpenAPI)
	}
	if _, ok := spec.Paths["/v1/emails"]["post"]; !ok {
		t.Fatal("served spec lacks POST /v1/emails")
	}
}

func TestNotReadyUntilMigrated(t *testing.T) {
	r := New(deps(testdb.Empty(t)))
	rec, body := do(t, r, "GET", "/readyz", nil)
	if rec.Code != http.StatusServiceUnavailable || body.Error.Code != "not_ready" {
		t.Fatalf("readyz on an empty database: %d %s, want 503 not_ready", rec.Code, rec.Body)
	}
}

func TestErrorShapes(t *testing.T) {
	r := New(deps(nil)) // these paths never reach the database
	// A non-GET to an unknown path is still the JSON 404; an extensionless
	// GET now falls back to the dashboard shell (dashboard_test.go).
	if rec, body := do(t, r, "POST", "/nope", nil); rec.Code != http.StatusNotFound || body.Error.Code != "not_found" {
		t.Fatalf("unknown route: %d %s", rec.Code, rec.Body)
	}
	if rec, body := do(t, r, "POST", "/healthz", nil); rec.Code != http.StatusMethodNotAllowed || body.Error.Code != "method_not_allowed" {
		t.Fatalf("wrong method: %d %s", rec.Code, rec.Body)
	}
	rec, _ := do(t, r, "GET", "/healthz", map[string]string{"X-Request-Id": "abc-123"})
	if got := rec.Header().Get("X-Request-Id"); got != "abc-123" {
		t.Fatalf("caller's request id not echoed: %q", got)
	}
	rec, _ = do(t, r, "GET", "/healthz", map[string]string{"X-Request-Id": "has spaces\nand newlines"})
	if got := rec.Header().Get("X-Request-Id"); got == "" || got[:4] != "req_" {
		t.Fatalf("unsafe request id kept: %q", got)
	}
}

func TestPanicIsA500(t *testing.T) {
	r := New(deps(nil))
	r.GET("/boom", func(*gin.Context) { panic("boom") })
	if rec, body := do(t, r, "GET", "/boom", nil); rec.Code != http.StatusInternalServerError || body.Error.Code != "internal_error" {
		t.Fatalf("panic: %d %s", rec.Code, rec.Body)
	}
}

func TestAuth(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	ctx := context.Background()
	_, _, sendKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	_, _, adminKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}

	// A test-only route on the real middleware chain.
	r := New(d)
	v1 := r.Group("/v1", authenticate(d.Log, d.Store, store.RateLimit{}))
	v1.GET("/probe/send", need(apikey.Send), func(c *gin.Context) { c.String(http.StatusOK, keyOf(c).ProjectSlug) })
	v1.GET("/probe/read", need(apikey.Read), func(c *gin.Context) { c.String(http.StatusOK, keyOf(c).ProjectSlug) })

	bearer := func(k string) map[string]string { return map[string]string{"Authorization": "Bearer " + k} }
	cases := []struct {
		name   string
		path   string
		header map[string]string
		status int
		code   string
	}{
		{"no key", "/v1/probe/send", nil, 401, "unauthorized"},
		{"not a herald key", "/v1/probe/send", bearer("sk_live_x"), 401, "unauthorized"},
		{"unknown key", "/v1/probe/send", bearer(sendKey + "x"), 401, "unauthorized"},
		{"basic auth", "/v1/probe/send", map[string]string{"Authorization": "Basic " + sendKey}, 401, "unauthorized"},
		{"right scope", "/v1/probe/send", bearer(sendKey), 200, ""},
		{"missing scope", "/v1/probe/read", bearer(sendKey), 403, "forbidden"},
		{"admin has every scope", "/v1/probe/read", bearer(adminKey), 200, ""},
		{"matching project header", "/v1/probe/send", map[string]string{"Authorization": "Bearer " + sendKey, "Herald-Project": "acme"}, 200, ""},
		{"other project header", "/v1/probe/send", map[string]string{"Authorization": "Bearer " + sendKey, "Herald-Project": "globex"}, 403, "project_mismatch"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec, body := do(t, r, "GET", c.path, c.header)
			if rec.Code != c.status || body.Error.Code != c.code {
				t.Fatalf("%d %q, want %d %q: %s", rec.Code, body.Error.Code, c.status, c.code, rec.Body)
			}
			if c.status == 401 && rec.Header().Get("WWW-Authenticate") == "" {
				t.Fatal("401 without WWW-Authenticate")
			}
		})
	}

	if _, err := pool.Exec(ctx, `UPDATE api_keys SET revoked_at = now()`); err != nil {
		t.Fatal(err)
	}
	if rec, _ := do(t, r, "GET", "/v1/probe/send", bearer(sendKey)); rec.Code != 401 {
		t.Fatalf("revoked key: %d", rec.Code)
	}
}
