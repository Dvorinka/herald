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
	// Roll past newer migrations (test-mode keys, object storage) so Down()
	// lands on the provider-aware DKIM migration this test guards.
	if _, err := p.DownTo(ctx, 20261209234915); err != nil {
		t.Fatalf("down to provider-aware: %v", err)
	}
	if _, err := p.Down(ctx); err == nil || !strings.Contains(err.Error(), "cannot roll back provider-aware DKIM") || !strings.Contains(err.Error(), "ses-only.test") {
		t.Fatalf("down error = %v; want provider-managed row named in a clear rollback refusal", err)
	}

	if _, err := pool.Exec(ctx, `DELETE FROM domains WHERE id = 'dom_ses_only'`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Down(ctx); err != nil {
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
	// Roll past the newer object-storage migration so Down() lands on the
	// test-mode migration this test guards.
	if _, err := p.DownTo(ctx, 20261210230054); err != nil {
		t.Fatalf("down to test-mode: %v", err)
	}
	if _, err := p.Down(ctx); err == nil || !strings.Contains(err.Error(), "cannot roll back test-mode") || !strings.Contains(err.Error(), "1 test-mode API keys") {
		t.Fatalf("down error = %v; want test-mode rows named in a clear rollback refusal", err)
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
