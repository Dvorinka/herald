package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestOrganizationMonthlyQuota(t *testing.T) {
	d := deps(testdb.New(t))
	r := New(d)
	ctx := context.Background()

	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != 201 {
		t.Fatalf("bootstrap %d %s", boot.Code, boot.Body)
	}
	cookie, csrf := sessionCookie(t, boot), csrfCookie(t, boot)
	uid := me["user"].(map[string]any)["id"].(string)

	org, err := d.Store.CreateOrganization(ctx, uid, "Quota Org")
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := d.Store.CreateProject(ctx, "qproj", "Quota Proj", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	projID := proj.ID
	if _, err := d.DB.Exec(ctx, `INSERT INTO project_memberships (project_id, user_id, role) VALUES ($1, $2, 'owner')`, projID, uid); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AssignProjectToOrganization(ctx, uid, org.ID, projID); err != nil {
		t.Fatal(err)
	}
	dom, err := d.Store.CreateDomain(ctx, projID, "example.com", nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	_, sendKey, err := d.Store.CreateAPIKey(ctx, projID, "sender", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}

	// Set the quota to 1 via the session API.
	rec, out := orgDo(t, r, "PATCH", "/v1/organizations/"+org.ID, `{"monthly_message_limit":1}`, cookie, csrf)
	if rec.Code != http.StatusOK || out["monthly_message_limit"] != float64(1) {
		t.Fatalf("set quota: %d %v", rec.Code, out)
	}

	send := func() int {
		return jsonRequest(t, r, "POST", "/v1/emails", sendKey, map[string]any{
			"from": "alice@example.com", "to": []string{"bob@example.net"},
			"subject": "quota probe", "text": "hello",
		}, nil).Code
	}
	if code := send(); code != http.StatusAccepted {
		t.Fatalf("first send = %d, want 202", code)
	}
	rec = jsonRequest(t, r, "POST", "/v1/emails", sendKey, map[string]any{
		"from": "alice@example.com", "to": []string{"bob@example.net"},
		"subject": "quota probe 2", "text": "hello",
	}, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second send = %d %s, want 429 org quota", rec.Code, rec.Body)
	}
	if body := rec.Body.String(); !strings.Contains(body, "org_quota_exceeded") {
		t.Fatalf("second send body %q missing org_quota_exceeded", body)
	}

	// Raising the limit lets the next send through.
	rec, out = orgDo(t, r, "PATCH", "/v1/organizations/"+org.ID, `{"monthly_message_limit":0}`, cookie, csrf)
	if rec.Code != http.StatusOK || out["monthly_message_limit"] != float64(0) {
		t.Fatalf("clear quota: %d %v", rec.Code, out)
	}
	if code := send(); code != http.StatusAccepted {
		t.Fatalf("send after clearing quota = %d, want 202", code)
	}
}
