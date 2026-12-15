package outbox

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

func TestBuildProviderCloudAdapters(t *testing.T) {
	key := secret.Key{}
	w := NewWorker(nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), key, "", "")
	seal := func(creds store.ProviderCredentials) []byte {
		plain, err := creds.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := secret.Seal(key, plain)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	host := "https://res.communication.azure.com"
	cases := []struct {
		row  store.Provider
		want string
	}{
		{store.Provider{ID: "p1", Type: "gmail", UpdatedAt: now, CredentialsEncrypted: seal(store.ProviderCredentials{AccessToken: "tok", UserID: "me"})}, "gmail"},
		{store.Provider{ID: "p2", Type: "msgraph", UpdatedAt: now, CredentialsEncrypted: seal(store.ProviderCredentials{AccessToken: "tok"})}, "msgraph"},
		{store.Provider{ID: "p3", Type: "mailersend", UpdatedAt: now, CredentialsEncrypted: seal(store.ProviderCredentials{APIKey: "k"})}, "mailersend"},
		{store.Provider{ID: "p4", Type: "acs", Host: &host, UpdatedAt: now, CredentialsEncrypted: seal(store.ProviderCredentials{AccessKey: "YWNj"})}, "acs"},
	}
	for _, tc := range cases {
		p, err := w.buildProvider(tc.row)
		if err != nil {
			t.Fatalf("%s: %v", tc.row.Type, err)
		}
		if p.Name() != tc.want {
			t.Fatalf("%s: built %T name %q", tc.row.Type, p, p.Name())
		}
	}
	// ACS without its resource endpoint is unusable, not a silent default.
	p, err := w.buildProvider(store.Provider{ID: "p5", Type: "acs", UpdatedAt: now, CredentialsEncrypted: seal(store.ProviderCredentials{AccessKey: "YWNj"})})
	if err == nil || p != nil || !strings.Contains(err.Error(), "acs") {
		t.Fatalf("acs without host: p=%v err=%v, want unusable error", p, err)
	}
	// Gmail without a token is unusable at build time.
	if _, err := w.buildProvider(store.Provider{ID: "p6", Type: "gmail", UpdatedAt: now, CredentialsEncrypted: seal(store.ProviderCredentials{})}); err == nil {
		t.Fatal("gmail without access_token built successfully")
	}
	_ = provider.Permanent
}
