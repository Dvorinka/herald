package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestInstanceSettingsSovereigntyRoundTrip(t *testing.T) {
	pool := testdb.New(t)
	dir := t.TempDir()
	envPath := filepath.Join(dir, "herald.env")
	if err := os.WriteFile(envPath, []byte("# unmanaged comment\nFOO=bar\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	origMode := pqc.DefaultTLSMode()
	t.Cleanup(func() { pqc.SetDefaultTLSMode(origMode) })

	d := deps(pool)
	d.EnvFilePath = envPath
	d.InstanceEnvLookup = func(k string) string {
		if k == "HERALD_LOG_LEVEL" {
			return "warn"
		}
		return ""
	}
	r := New(d)

	proj, _, _, err := d.Store.CreateProject(context.Background(), "inst-set", "Instance Settings", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, adminKey, err := d.Store.CreateAPIKey(context.Background(), proj.ID, "admin", []apikey.Scope{apikey.Admin}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, readKey, err := d.Store.CreateAPIKey(context.Background(), proj.ID, "ro", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}

	// Read-only token forbidden.
	if rec := jsonRequest(t, r, "GET", "/v1/settings/instance", readKey, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only key got %d want 403", rec.Code)
	}

	// Schema returns registry without secrets.
	recSchema := jsonRequest(t, r, "GET", "/v1/settings/schema", adminKey, nil, nil)
	if recSchema.Code != http.StatusOK || !strings.Contains(recSchema.Body.String(), "tls_pq_mode") {
		t.Fatalf("schema failed: %d %s", recSchema.Code, recSchema.Body.String())
	}

	// Bootstrap-only key rejected.
	recBoot := jsonRequest(t, r, "PATCH", "/v1/settings/instance", adminKey, map[string]any{
		"values": map[string]string{"database_url": "postgres://bad"},
	}, nil)
	if recBoot.Code != http.StatusBadRequest || !strings.Contains(recBoot.Body.String(), "bootstrap_only") {
		t.Fatalf("expected bootstrap_only 400, got %d %s", recBoot.Code, recBoot.Body.String())
	}

	// Dry-run does not mutate DB or env file.
	recDry := jsonRequest(t, r, "PATCH", "/v1/settings/instance", adminKey, map[string]any{
		"dry_run": true,
		"values":  map[string]string{"tls_pq_mode": "strict"},
	}, nil)
	if recDry.Code != http.StatusOK || !strings.Contains(recDry.Body.String(), `"dry_run":true`) {
		t.Fatalf("dry_run failed: %d %s", recDry.Code, recDry.Body.String())
	}
	if pqc.DefaultTLSMode() == pqc.TLSModeStrict {
		t.Fatal("dry_run mutated live tls_pq_mode")
	}

	// Real PATCH sets hot-reloadable + secret settings, writes ENV file, redacts secret.
	recSet := jsonRequest(t, r, "PATCH", "/v1/settings/instance", adminKey, map[string]any{
		"values": map[string]string{
			"tls_pq_mode":            "strict",
			"encrypt_bodies_at_rest": "true",
			"smtp_password":          "super-secret-smtp-pass",
		},
	}, nil)
	if recSet.Code != http.StatusOK {
		t.Fatalf("patch failed: %d %s", recSet.Code, recSet.Body.String())
	}
	if strings.Contains(recSet.Body.String(), "super-secret-smtp-pass") {
		t.Fatal("secret leaked in PATCH response")
	}
	if pqc.DefaultTLSMode() != pqc.TLSModeStrict {
		t.Fatalf("hot reload did not update tls_pq_mode: got %s", pqc.DefaultTLSMode())
	}
	envBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	envText := string(envBytes)
	if !strings.Contains(envText, "# unmanaged comment") || !strings.Contains(envText, "FOO=bar") || !strings.Contains(envText, "HERALD_TLS_PQ_MODE=strict") {
		t.Fatalf("env file mismatch:\n%s", envText)
	}

	// Simulate manual ENV drift -> GET reports pending/drifted -> POST sync repairs it.
	if err := os.WriteFile(envPath, []byte("# unmanaged comment\nFOO=bar\nHERALD_TLS_PQ_MODE=classic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recDrift := jsonRequest(t, r, "GET", "/v1/settings/instance", adminKey, nil, nil)
	if recDrift.Code != http.StatusOK || !strings.Contains(recDrift.Body.String(), `"status":"pending"`) {
		t.Fatalf("expected drift pending status, got %d %s", recDrift.Code, recDrift.Body.String())
	}
	recSync := jsonRequest(t, r, "POST", "/v1/settings/instance/sync", adminKey, map[string]any{}, nil)
	if recSync.Code != http.StatusOK || !strings.Contains(recSync.Body.String(), `"status":"synced"`) {
		t.Fatalf("sync failed: %d %s", recSync.Code, recSync.Body.String())
	}

	// Unset drops DB override and removes ENV key; hot reload falls back to default (hybrid).
	recUnset := jsonRequest(t, r, "DELETE", "/v1/settings/instance/tls_pq_mode", adminKey, nil, nil)
	if recUnset.Code != http.StatusOK || !strings.Contains(recUnset.Body.String(), `"removed":true`) {
		t.Fatalf("unset failed: %d %s", recUnset.Code, recUnset.Body.String())
	}
	if pqc.DefaultTLSMode() != pqc.TLSModeHybrid {
		t.Fatalf("unset did not revert tls_pq_mode to hybrid, got %s", pqc.DefaultTLSMode())
	}

	// Durable audit record must never contain secret value.
	recs, _, err := d.Store.ListInstanceAuditRecords(context.Background(), store.AuditRecordFilter{Action: "settings.instance_updated"})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		if strings.Contains(string(rec.Details), "super-secret-smtp-pass") {
			t.Fatalf("secret leaked in audit_records: %s", string(rec.Details))
		}
	}
}
