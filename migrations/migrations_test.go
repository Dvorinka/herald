package migrations_test

import (
	"context"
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
