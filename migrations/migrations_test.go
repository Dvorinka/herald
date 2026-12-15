package migrations_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
	"github.com/Dvorinka/herald/migrations"
)

// Every migration must apply, roll back and apply again cleanly.
func TestUpDownUp(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Empty(t)
	p, err := migrations.Provider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	if pending, err := migrations.Pending(ctx, pool); err != nil || !pending {
		t.Fatalf("empty database: Pending = %v, %v; want true", pending, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}
	if pending, err := migrations.Pending(ctx, pool); err != nil || pending {
		t.Fatalf("after up: Pending = %v, %v; want false", pending, err)
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatalf("down to 0: %v", err)
	}
	var tables int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatalf("after down: %d tables left behind", tables)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

func TestDownRejectsProviderManagedRows(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	if _, err := pool.Exec(ctx, `INSERT INTO projects (id, slug, name) VALUES ('prj_migration', 'migration', 'Migration')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO domains (id, project_id, name, provider) VALUES ('dom_ses_only', 'prj_migration', 'ses-only.test', 'ses')`); err != nil {
		t.Fatal(err)
	}

	p, err := migrations.Provider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// Roll back any migrations newer than provider-aware DKIM first, one
	// version at a time, until the guarded rollback refuses.
	const beforeProviderAware = 20261209233905
	for {
		if _, err := p.Down(ctx); err != nil {
			if !strings.Contains(err.Error(), "cannot roll back provider-aware DKIM") || !strings.Contains(err.Error(), "ses-only.test") {
				t.Fatalf("down error = %v; want provider-managed row named in a clear rollback refusal", err)
			}
			break
		}
	}
	if _, err := pool.Exec(ctx, `DELETE FROM domains WHERE id = 'dom_ses_only'`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, beforeProviderAware); err != nil {
		t.Fatalf("down after removing provider-managed row: %v", err)
	}
}

func TestDownRejectsTestModeRows(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	if _, err := pool.Exec(ctx, `INSERT INTO projects (id, slug, name) VALUES ('prj_testmode', 'testmode', 'Testmode')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO api_keys (id, project_id, name, prefix, hash, scopes, mode) VALUES ('key_testmode', 'prj_testmode', 'sandbox', 'hk_test_ab12', decode('01', 'hex'), ARRAY['send'], 'test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO emails (id, project_id, status, sender, subject, mode) VALUES ('em_testmode', 'prj_testmode', 'test', 'a@b.example', 'Hi', 'test')`); err != nil {
		t.Fatal(err)
	}

	p, err := migrations.Provider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// Roll back any migrations newer than test-mode first, one version at
	// a time, until the guarded rollback refuses.
	for {
		if _, err := p.Down(ctx); err != nil {
			if !strings.Contains(err.Error(), "cannot roll back test-mode") || !strings.Contains(err.Error(), "1 test-mode API keys") {
				t.Fatalf("down error = %v; want test-mode rows named in a clear rollback refusal", err)
			}
			break
		}
	}

	if _, err := pool.Exec(ctx, `DELETE FROM emails WHERE id = 'em_testmode'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM api_keys WHERE id = 'key_testmode'`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Down(ctx); err != nil {
		t.Fatalf("down after removing test-mode rows: %v", err)
	}
}

func TestSMSE164BackfillAndIdempotencyNamespaceMigration(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Empty(t)
	p, err := migrations.Provider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	const beforeNamespace = 20261214005023
	if _, err := p.UpTo(ctx, beforeNamespace); err != nil {
		t.Fatalf("up to %d: %v", beforeNamespace, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO projects (id, slug, name) VALUES ('prj_sms_bf', 'sms-bf', 'SMS Backfill')`); err != nil {
		t.Fatal(err)
	}
	// Seed pre-migration formatted SMS suppressions (duplicates + 00-prefix + invalid/ambiguous).
	for _, row := range []struct{ id, addr string }{
		{"sup_fmt1", "+1 (415) 555-1234"},
		{"sup_fmt2", "+1-415-555-1234"},
		{"sup_intl", "00420 777 123 456"},
		{"sup_ambig", "555-0199"},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO suppressions (id, project_id, type, address, reason)
			VALUES ($1, 'prj_sms_bf', 'sms', $2, 'opt_out')`, row.id, row.addr); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("apply namespace + sms backfill migration: %v", err)
	}

	rows, err := pool.Query(ctx, `SELECT id, address FROM suppressions WHERE project_id = 'prj_sms_bf' AND type = 'sms' ORDER BY address`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int{}
	for rows.Next() {
		var sid, addr string
		if err := rows.Scan(&sid, &addr); err != nil {
			t.Fatal(err)
		}
		got[addr]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got["+14155551234"] != 1 || got["+420777123456"] != 1 || got["555-0199"] != 1 {
		t.Fatalf("backfilled sms suppressions = %v, want +14155551234, +420777123456, 555-0199", got)
	}

	// Verify DownTo beforeNamespace + Up again cleans cleanly even when idempotency_keys spans transports.
	if _, err := pool.Exec(ctx, `INSERT INTO emails (id, project_id, status, sender, subject, mode) VALUES ('em_down1', 'prj_sms_bf', 'queued', 'a@b.co', 's', 'live'), ('em_down2', 'prj_sms_bf', 'test', 'a@b.co', 's', 'test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO idempotency_keys (project_id, transport, mode, key, body_hash, email_id, expires_at) VALUES ('prj_sms_bf', 'http', 'live', 'k1', E'\\x01', 'em_down1', now() + interval '1 hour'), ('prj_sms_bf', 'smtp', 'test', 'k1', E'\\x02', 'em_down2', now() + interval '1 hour')`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, beforeNamespace); err != nil {
		t.Fatalf("down to %d: %v", beforeNamespace, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("re-up after down: %v", err)
	}
}
