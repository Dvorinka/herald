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
