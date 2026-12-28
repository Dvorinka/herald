package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

type fakeCreator struct {
	existing map[string]bool
	created  []string
	pub      *string
	sealed   []byte
}

func (f *fakeCreator) CreateDomain(_ context.Context, _, name string, _, _, _ *string, sealed []byte, pub *string, _ ...store.EventActor) (store.Domain, error) {
	if f.existing[name] {
		return store.Domain{}, store.ErrExists
	}
	f.created = append(f.created, name)
	f.pub, f.sealed = pub, sealed
	return store.Domain{Name: name}, nil
}

func TestFetchResendDomains(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer re_test" {
			http.Error(w, "no", 401)
			return
		}
		fmt.Fprint(w, `{"object":"list","data":[{"name":"Example.COM","status":"verified"},{"name":"bad name","status":"pending"}]}`)
	}))
	defer srv.Close()
	ds, err := fetchResendDomains(context.Background(), srv.URL, "re_test", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 || ds[0].Name != "Example.COM" {
		t.Fatalf("domains = %+v", ds)
	}
	if _, err := fetchResendDomains(context.Background(), srv.URL, "wrong", srv.Client()); err == nil {
		t.Fatal("expected auth error")
	}
}

func TestImportResendDomains(t *testing.T) {
	keyBytes := make([]byte, 32)
	key, err := secret.ParseKeyring("", "current="+base64.StdEncoding.EncodeToString(keyBytes))
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCreator{existing: map[string]bool{"taken.org": true}}
	var out strings.Builder
	created, skipped, invalid, err := importResendDomains(context.Background(), fc, "prj_1", "smtp", key, []resendDomain{
		{Name: "New.ORG", Status: "verified"},
		{Name: "taken.org", Status: "verified"},
		{Name: "not a domain", Status: "pending"},
	}, false, &out)
	if err != nil {
		t.Fatal(err)
	}
	if created != 1 || skipped != 1 || invalid != 1 {
		t.Fatalf("created=%d skipped=%d invalid=%d out=%s", created, skipped, invalid, out.String())
	}
	if len(fc.created) != 1 || fc.created[0] != "new.org" {
		t.Fatalf("created %v", fc.created)
	}
	if fc.pub == nil || len(fc.sealed) == 0 {
		t.Fatal("smtp domains must get a DKIM keypair")
	}
	if _, err := key.Open(fc.sealed); err != nil {
		t.Fatalf("sealed key does not open: %v", err)
	}
}

func TestImportResendDomainsDryRunSkipsCreate(t *testing.T) {
	fc := &fakeCreator{}
	var out strings.Builder
	created, _, _, err := importResendDomains(context.Background(), fc, "prj_1", "smtp", nil, []resendDomain{{Name: "a.com"}}, true, &out)
	if err != nil || created != 1 || len(fc.created) != 0 {
		t.Fatalf("created=%d calls=%v err=%v", created, fc.created, err)
	}
}
