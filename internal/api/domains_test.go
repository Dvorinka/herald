package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func missingTXT(context.Context, string) ([]string, error) {
	return nil, errors.New("no such host")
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
