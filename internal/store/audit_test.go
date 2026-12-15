package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func strptr(s string) *string { return &s }

func TestAuditChainAppendAndVerify(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		rec, err := s.AppendAuditRecord(ctx, store.AuditRecordInput{
			ProjectID: &p.ID, ActorType: "user", ActorID: "usr_1", Action: "thing.done",
			ResourceType: "thing", ResourceID: fmt.Sprint(i),
			Details: json.RawMessage(fmt.Sprintf(`{"i":%d}`, i)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(rec.PrevHash) != 32 || len(rec.RecordHash) != 32 {
			t.Fatalf("hash lengths: prev %d hash %d", len(rec.PrevHash), len(rec.RecordHash))
		}
	}
	n, err := s.VerifyAuditChain(ctx)
	if err != nil || n != 3 {
		t.Fatalf("verify: n=%d err=%v", n, err)
	}
}

func TestAuditChainConcurrentAppends(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.AppendAuditRecord(ctx, store.AuditRecordInput{
				ProjectID: &p.ID, Action: "concurrent.append", ResourceID: fmt.Sprint(i),
				Details: json.RawMessage(`{"x":1}`),
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.VerifyAuditChain(ctx)
	if err != nil || n != 40 {
		t.Fatalf("verify after concurrent appends: n=%d err=%v", n, err)
	}
}

func TestAuditChainTamperAndDeletionDetected(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := store.New(pool)
	p, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 3; i++ {
		rec, err := s.AppendAuditRecord(ctx, store.AuditRecordInput{
			ProjectID: &p.ID, Action: "thing.done", ResourceID: fmt.Sprint(i),
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, rec.ID)
	}
	// Alter a field: recomputed hash no longer matches.
	if _, err := pool.Exec(ctx, `UPDATE audit_records SET action = 'forged' WHERE id = $1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyAuditChain(ctx); err == nil {
		t.Fatal("tampered record verified clean")
	}
	// Restore, then delete the middle record: the link breaks.
	if _, err := pool.Exec(ctx, `UPDATE audit_records SET action = 'thing.done' WHERE id = $1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM audit_records WHERE id = $1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyAuditChain(ctx); err == nil {
		t.Fatal("chain with deleted middle record verified clean")
	}
}

func TestAuditRecordsSurviveProjectDeletionAndIsolateProjects(t *testing.T) {
	ctx := context.Background()
	s := store.New(testdb.New(t))
	p1, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	p2, _, _, err := s.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendAuditRecord(ctx, store.AuditRecordInput{ProjectID: &p1.ID, Action: "before.delete"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendAuditRecord(ctx, store.AuditRecordInput{ProjectID: &p2.ID, Action: "other.project"}); err != nil {
		t.Fatal(err)
	}

	// Cross-project isolation.
	recs, _, err := s.ListAuditRecords(ctx, store.AuditRecordFilter{ProjectID: p2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Action != "other.project" {
		t.Fatalf("p2 records: %+v", recs)
	}

	if err := s.DeleteProject(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	recs, next, err := s.ListAuditRecords(ctx, store.AuditRecordFilter{ProjectID: p1.ID})
	if err != nil {
		t.Fatal(err)
	}
	if next != "" || len(recs) != 2 {
		t.Fatalf("records after project deletion: next=%q len=%d (%+v)", next, len(recs), recs)
	}
	if recs[1].Action != "project.deleted" || recs[1].ResourceID != p1.ID {
		t.Fatalf("deletion record: %+v", recs[1])
	}
	if n, err := s.VerifyAuditChain(ctx); err != nil || n != 3 {
		t.Fatalf("verify surviving chain: n=%d err=%v", n, err)
	}
	// Cursor pagination walks oldest first.
	page, next, err := s.ListAuditRecords(ctx, store.AuditRecordFilter{ProjectID: p1.ID, Limit: 1})
	if err != nil || len(page) != 1 || next == "" {
		t.Fatalf("page1: len=%d next=%q err=%v", len(page), next, err)
	}
	page, _, err = s.ListAuditRecords(ctx, store.AuditRecordFilter{ProjectID: p1.ID, Limit: 1, Cursor: next})
	if err != nil || len(page) != 1 || page[0].Action != "project.deleted" {
		t.Fatalf("page2: %+v err=%v", page, err)
	}
	if _, _, err := s.ListAuditRecords(ctx, store.AuditRecordFilter{ProjectID: p1.ID, Cursor: "bogus"}); err == nil {
		t.Fatal("bogus cursor accepted")
	}
}
