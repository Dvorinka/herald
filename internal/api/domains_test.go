package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func missingTXT(context.Context, string) ([]string, error) {
	return nil, &net.DNSError{IsNotFound: true}
}

type domainResponse struct {
	Domain struct {
		Provider        *string `json:"provider"`
		RecordsRequired int     `json:"records_required"`
	} `json:"domain"`
	Records []struct {
		Purpose  string `json:"purpose"`
		Type     string `json:"type"`
		Host     string `json:"host"`
		Value    string `json:"value"`
		Required bool   `json:"required"`
	} `json:"records"`
	Instructions []string `json:"instructions"`
}

func TestSESDomainUsesProviderManagedDKIMInstructions(t *testing.T) {
	d := deps(testdb.New(t))
	d.OutboundProvider = "ses"
	d.LookupTXT = func(_ context.Context, host string) ([]string, error) {
		if host == "ses.example.com" {
			return []string{"v=spf1 include:amazonses.com ~all"}, nil
		}
		return nil, errors.New("no such host")
	}
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "ses.example.com", "provider": "ses", "region": "eu-west-1"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ses domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID              string  `json:"id"`
		Provider        *string `json:"provider"`
		RecordsRequired int     `json:"records_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Provider == nil || *created.Provider != "ses" || created.RecordsRequired != 1 {
		t.Fatalf("ses domain response: %+v", created)
	}
	var privateKey []byte
	var publicKey *string
	if err := d.DB.QueryRow(context.Background(), `SELECT dkim_private_encrypted, dkim_public_key FROM domains WHERE id = $1`, created.ID).Scan(&privateKey, &publicKey); err != nil {
		t.Fatal(err)
	}
	if privateKey != nil || publicKey != nil {
		t.Fatalf("ses domain stored herald key material: private=%v public=%v", privateKey != nil, publicKey != nil)
	}

	rec = jsonRequest(t, r, "GET", "/v1/domains/"+created.ID+"/records", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("ses records: %d %s", rec.Code, rec.Body)
	}
	var out domainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Domain.RecordsRequired != 1 || len(out.Instructions) == 0 {
		t.Fatalf("ses records response: %+v", out)
	}
	instructions := strings.Join(out.Instructions, " ")
	if !strings.Contains(instructions, "three CNAME records") || !strings.Contains(instructions, "does not call the AWS control plane") {
		t.Fatalf("ses instructions do not describe control-plane-owned Easy DKIM: %s", instructions)
	}
	for _, record := range out.Records {
		if strings.Contains(strings.ToLower(record.Purpose), "dkim") {
			t.Fatalf("ses records invent a herald DKIM key: %+v", record)
		}
		if record.Purpose == "SPF sender policy" && (!record.Required || !strings.Contains(record.Value, "include:amazonses.com")) {
			t.Fatalf("ses SPF record: %+v", record)
		}
		if record.Purpose == "DMARC policy" && record.Required {
			t.Fatalf("dmarc is a suggestion, not a required record: %+v", record)
		}
	}

	rec = jsonRequest(t, r, "POST", "/v1/domains/"+created.ID+"/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify ses domain: %d %s", rec.Code, rec.Body)
	}
	var verified domainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &verified); err != nil {
		t.Fatal(err)
	}
	if verified.Domain.RecordsRequired != 1 {
		t.Fatalf("verified ses domain response: %+v", verified.Domain)
	}
	var status string
	if err := d.DB.QueryRow(context.Background(), `SELECT status FROM domains WHERE id = $1`, created.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "verified" {
		t.Fatalf("spf found but optional dmarc missing left status %q", status)
	}
}

func TestSESDomainAcceptsCombinedSPFWithMailboxProvider(t *testing.T) {
	d := deps(testdb.New(t))
	d.OutboundProvider = "ses"
	d.LookupTXT = func(_ context.Context, host string) ([]string, error) {
		if host == "combined.example.com" {
			return []string{"v=spf1 include:_spf.purelymail.com include:amazonses.com ~all"}, nil
		}
		return missingTXT(context.Background(), host)
	}
	key := projectAndKey(t, d)
	r := New(d)

	created := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "combined.example.com", "provider": "ses", "region": "eu-north-1"}, nil)
	if created.Code != http.StatusCreated {
		t.Fatalf("create ses domain: %d %s", created.Code, created.Body)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, r, "POST", "/v1/domains/"+out.ID+"/verify", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify combined SPF domain: %d %s", rec.Code, rec.Body)
	}
	var status string
	if err := d.DB.QueryRow(context.Background(), `SELECT status FROM domains WHERE id = $1`, out.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "verified" {
		t.Fatalf("combined SPF domain status = %q, want verified", status)
	}
}

func TestSMTPDomainGetsHeraldGeneratedDKIM(t *testing.T) {
	d := deps(testdb.New(t))
	d.LookupTXT = missingTXT
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "smtp.example.com"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create smtp domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID              string  `json:"id"`
		Provider        *string `json:"provider"`
		RecordsRequired int     `json:"records_required"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Provider == nil || *created.Provider != "smtp" || created.RecordsRequired != 2 {
		t.Fatalf("smtp domain response: %+v", created)
	}
	var privateKey []byte
	var publicKey *string
	if err := d.DB.QueryRow(context.Background(), `SELECT dkim_private_encrypted, dkim_public_key FROM domains WHERE id = $1`, created.ID).Scan(&privateKey, &publicKey); err != nil {
		t.Fatal(err)
	}
	if len(privateKey) == 0 || publicKey == nil || *publicKey == "" {
		t.Fatal("smtp domain did not store generated key material")
	}

	rec = jsonRequest(t, r, "GET", "/v1/domains/"+created.ID+"/records", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("smtp records: %d %s", rec.Code, rec.Body)
	}
	var out domainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Instructions) != 0 {
		t.Fatalf("smtp records have provider instructions: %+v", out.Instructions)
	}
	var dkimFound bool
	for _, record := range out.Records {
		if strings.Contains(strings.ToLower(record.Purpose), "dkim") {
			dkimFound = true
			if record.Type != "TXT" || record.Host != "herald._domainkey.smtp.example.com" || !strings.HasPrefix(record.Value, "v=DKIM1; k=rsa; p=") || !record.Required {
				t.Fatalf("herald DKIM record: %+v", record)
			}
		}
	}
	if !dkimFound {
		t.Fatal("smtp records omit herald's generated DKIM key")
	}
}

func TestDomainProviderMustMatchTheInstanceProvider(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "ses.example.com", "provider": "ses"}, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "provider_mismatch") {
		t.Fatalf("mismatched provider: %d %s", rec.Code, rec.Body)
	}
}

func TestDeleteDomain(t *testing.T) {
	d := deps(testdb.New(t))
	d.OutboundProvider = "ses"
	ctx := context.Background()
	p, _, admin, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, reader, err := d.Store.CreateAPIKey(ctx, p.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, _, otherAdmin, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", admin, map[string]any{"name": "mail.example.com", "provider": "ses"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	if rec := jsonRequest(t, r, "DELETE", "/v1/domains/"+created.ID, reader, nil, nil); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "forbidden") {
		t.Fatalf("read-scope delete: %d %s, want 403 forbidden", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "DELETE", "/v1/domains/"+created.ID, otherAdmin, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("other-project delete: %d %s, want 404", rec.Code, rec.Body)
	}

	// In-flight mail from this domain (display-name sender) blocks the delete.
	if _, err := d.DB.Exec(ctx, `
		INSERT INTO emails (id, project_id, status, sender, subject)
		VALUES ('em_delete_inflight', $1, 'queued', 'Herald <hi@mail.example.com>', 'in flight')`, p.ID); err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "DELETE", "/v1/domains/"+created.ID, admin, nil, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "domain_in_use") {
		t.Fatalf("in-use delete: %d %s, want 409 domain_in_use", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/domains/"+created.ID+"/records", admin, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("domain after refused delete: %d %s", rec.Code, rec.Body)
	}

	// Once the mail is terminal, deletion succeeds and is not repeatable.
	if _, err := d.DB.Exec(ctx, `UPDATE emails SET status = 'sent' WHERE id = 'em_delete_inflight'`); err != nil {
		t.Fatal(err)
	}
	if rec := jsonRequest(t, r, "DELETE", "/v1/domains/"+created.ID, admin, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s, want 204", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/domains/"+created.ID+"/records", admin, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("records after delete: %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "DELETE", "/v1/domains/"+created.ID, admin, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: %d %s, want 404", rec.Code, rec.Body)
	}

	// The name is free again, with a fresh domain id.
	rec = jsonRequest(t, r, "POST", "/v1/domains", admin, map[string]any{"name": "mail.example.com", "provider": "ses"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("re-create after delete: %d %s", rec.Code, rec.Body)
	}
	var recreated struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &recreated); err != nil {
		t.Fatal(err)
	}
	if recreated.ID == created.ID {
		t.Fatal("re-created domain reused the deleted id")
	}
}

func TestDomainReadExposesDNSHealth(t *testing.T) {
	d := deps(testdb.New(t))
	d.OutboundProvider = "ses"
	d.LookupTXT = missingTXT
	ctx := context.Background()
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "health.example.com", "provider": "ses"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID           string     `json:"id"`
		DNSDrift     *bool      `json:"dns_drift"`
		DNSCheckedAt *time.Time `json:"dns_checked_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.DNSDrift == nil || *created.DNSDrift {
		t.Fatalf("new domain dns_drift %v, want present false", created.DNSDrift)
	}
	if created.DNSCheckedAt != nil {
		t.Fatalf("new domain dns_checked_at %v, want null before first health pass", created.DNSCheckedAt)
	}

	checkedAt := time.Date(2026, 12, 12, 8, 30, 0, 0, time.UTC)
	if err := d.Store.SetDomainHealth(ctx, created.ID, true, checkedAt); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/v1/domains", "/v1/domains/" + created.ID + "/records"} {
		rec := jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		var probe struct {
			Data []struct {
				ID           string     `json:"id"`
				DNSDrift     bool       `json:"dns_drift"`
				DNSCheckedAt *time.Time `json:"dns_checked_at"`
			} `json:"data"`
			Domain *struct {
				DNSDrift     bool       `json:"dns_drift"`
				DNSCheckedAt *time.Time `json:"dns_checked_at"`
			} `json:"domain"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &probe); err != nil {
			t.Fatal(err)
		}
		drift, at := false, (*time.Time)(nil)
		if probe.Domain != nil {
			drift, at = probe.Domain.DNSDrift, probe.Domain.DNSCheckedAt
		} else {
			found := false
			for _, d := range probe.Data {
				if d.ID == created.ID {
					drift, at, found = d.DNSDrift, d.DNSCheckedAt, true
					break
				}
			}
			if !found {
				t.Fatalf("GET %s: domain %s not in body %s", path, created.ID, rec.Body)
			}
		}
		if !drift || at == nil || !at.Equal(checkedAt) {
			t.Fatalf("GET %s: dns_drift=%v dns_checked_at=%v, want true/%v", path, drift, at, checkedAt)
		}
	}
}

func TestDomainReadExposesBlocklist(t *testing.T) {
	d := deps(testdb.New(t))
	d.OutboundProvider = "ses"
	d.LookupTXT = missingTXT
	ctx := context.Background()
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "listed.example.com", "provider": "ses"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID                 string     `json:"id"`
		Blocklisted        *[]string  `json:"blocklisted"`
		BlocklistCheckedAt *time.Time `json:"blocklist_checked_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Blocklisted == nil || len(*created.Blocklisted) != 0 {
		t.Fatalf("new domain blocklisted %v, want present empty", created.Blocklisted)
	}
	if created.BlocklistCheckedAt != nil {
		t.Fatalf("new domain blocklist_checked_at %v, want null before first check", created.BlocklistCheckedAt)
	}

	checkedAt := time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC)
	if err := d.Store.SetDomainBlocklist(ctx, created.ID, []string{"zen.spamhaus.org"}, checkedAt); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/v1/domains", "/v1/domains/" + created.ID + "/records"} {
		rec := jsonRequest(t, r, "GET", path, key, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
		}
		var probe struct {
			Data []struct {
				ID                 string     `json:"id"`
				Blocklisted        []string   `json:"blocklisted"`
				BlocklistCheckedAt *time.Time `json:"blocklist_checked_at"`
			} `json:"data"`
			Domain *struct {
				Blocklisted        []string   `json:"blocklisted"`
				BlocklistCheckedAt *time.Time `json:"blocklist_checked_at"`
			} `json:"domain"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &probe); err != nil {
			t.Fatal(err)
		}
		var listed []string
		var at *time.Time
		if probe.Domain != nil {
			listed, at = probe.Domain.Blocklisted, probe.Domain.BlocklistCheckedAt
		} else {
			found := false
			for _, d := range probe.Data {
				if d.ID == created.ID {
					listed, at, found = d.Blocklisted, d.BlocklistCheckedAt, true
					break
				}
			}
			if !found {
				t.Fatalf("GET %s: domain %s not in body %s", path, created.ID, rec.Body)
			}
		}
		if len(listed) != 1 || listed[0] != "zen.spamhaus.org" || at == nil || !at.Equal(checkedAt) {
			t.Fatalf("GET %s: blocklisted=%v blocklist_checked_at=%v, want [zen.spamhaus.org]/%v", path, listed, at, checkedAt)
		}
	}
}

func TestLegacyDomainWithoutProviderUsesTheInstanceProvider(t *testing.T) {
	publicKey := "legacy-public-key"
	d := store.Domain{Name: "legacy.example.com", DKIMSelector: "herald", DKIMPublicKey: &publicKey}
	for _, record := range dnsRecords(d, "ses") {
		if strings.Contains(strings.ToLower(record["purpose"].(string)), "dkim") {
			t.Fatalf("ses fallback exposes a herald DKIM record: %+v", record)
		}
	}
	var smtpDKIM bool
	for _, record := range dnsRecords(d, "smtp") {
		if strings.Contains(strings.ToLower(record["purpose"].(string)), "dkim") {
			smtpDKIM = true
		}
	}
	if !smtpDKIM {
		t.Fatal("smtp fallback hides the legacy herald DKIM record")
	}
}
