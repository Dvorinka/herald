package testdb_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/Dvorinka/herald/internal/testdb"
)

func TestNewParallelIsolation(t *testing.T) {
	for i := range 4 {
		i := i
		t.Run(fmt.Sprintf("worker-%d", i), func(t *testing.T) {
			t.Parallel()
			pool := testdb.New(t)
			ctx := context.Background()
			id := fmt.Sprintf("prj_iso_%d", i)
			if _, err := pool.Exec(ctx, `INSERT INTO projects (id, slug, name) VALUES ($1, $2, $3)`, id, fmt.Sprintf("iso-%d", i), "Iso"); err != nil {
				t.Fatalf("insert project: %v", err)
			}
			var count int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM projects`).Scan(&count); err != nil {
				t.Fatalf("count projects: %v", err)
			}
			if count != 1 {
				t.Fatalf("isolated db project count = %d, want 1", count)
			}
		})
	}
}

// Sequential tests in one package reuse a scratch database after the reset
// deletes every row, so data written by one test is never visible to the next.
func TestNewSequentialReuseResetsRows(t *testing.T) {
	t.Run("writer", func(t *testing.T) {
		pool := testdb.New(t)
		if _, err := pool.Exec(context.Background(), `INSERT INTO projects (id, slug, name) VALUES ('prj_reuse_a', 'reuse-a', 'Reuse A')`); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("reader", func(t *testing.T) {
		pool := testdb.New(t)
		var count int
		if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM projects`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("reused database still had %d project rows, want 0", count)
		}
	})
}
