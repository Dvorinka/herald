package api

import (
	"context"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

// GET /v1/me projects are ordered by projects.created_at, but the column was
// never selected or exposed; the user's own created_at was scanned by
// scanUser and likewise dropped by meJSON. Both now ride the read.
func TestMeCreatedAt(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	r := New(d)
	ctx := context.Background()

	boot, _, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	u, err := d.Store.UserByEmail(ctx, "sam@example.com")
	if err != nil {
		t.Fatal(err)
	}
	acme, _, _, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(ctx, acme.ID, u.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	backdated := time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `UPDATE projects SET created_at = $2 WHERE id = $1`, acme.ID, backdated); err != nil {
		t.Fatal(err)
	}

	_, got, _ := doSession(t, r, "GET", "/v1/me", cookie, csrf, nil)
	user, ok := got["user"].(map[string]any)
	if !ok {
		t.Fatalf("user shape: %v", got["user"])
	}
	userCreated, ok := user["created_at"].(string)
	if !ok || userCreated == "" {
		t.Fatalf("user.created_at missing: %v", user)
	}
	if _, err := time.Parse(time.RFC3339, userCreated); err != nil {
		t.Fatalf("user.created_at not RFC3339: %q", userCreated)
	}
	projects, ok := got["projects"].([]any)
	if !ok || len(projects) != 1 {
		t.Fatalf("projects shape: %v", got["projects"])
	}
	proj, ok := projects[0].(map[string]any)
	if !ok {
		t.Fatalf("project shape: %v", projects[0])
	}
	projCreated, ok := proj["created_at"].(string)
	if !ok || projCreated == "" {
		t.Fatalf("project created_at missing: %v", proj)
	}
	parsed, err := time.Parse(time.RFC3339, projCreated)
	if err != nil {
		t.Fatalf("project created_at not RFC3339: %q", projCreated)
	}
	if !parsed.Equal(backdated) {
		t.Fatalf("project created_at = %v, want %v", parsed, backdated)
	}
}
