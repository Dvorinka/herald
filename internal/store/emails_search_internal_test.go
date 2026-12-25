package store

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

// seedSearchEmails bulk-inserts enough rows that ANALYZE reports an
// estimated table size above emailSearchSampleMinRows, so emailQPlan takes
// the sampled trigram-prefilter path. Each row has a unique subject/id and
// recipient; a few rows carry the field-specific markers the test searches.
func seedSearchEmails(t *testing.T, s *Store) string {
	t.Helper()
	ctx := context.Background()
	p, _, _, err := s.CreateProject(ctx, "search", "Search", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	const n = 6000
	if _, err := s.db.Exec(ctx, `
		INSERT INTO emails (id, project_id, status, mode, sender, subject, text, headers, tags, attempts, created_at, updated_at, sent_at)
		SELECT 'em_ls_' || lpad(g::text, 5, '0'), $1,
		       CASE WHEN g % 20 = 0 THEN 'bounced' WHEN g % 20 = 1 THEN 'delivered' ELSE 'sent' END,
		       'live', 'Sender <sender@example.test>', 'seed-' || g || ' loadtest subject',
		       'body', '{}'::jsonb, jsonb_build_object('campaign', 'seed-' || (g % 10)),
		       1, now() - (g || ' seconds')::interval, now(), now()
		FROM generate_series(1, $2::int) AS g`, p.ID, n); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(ctx, `
		INSERT INTO email_recipients (email_id, kind, address, status)
		SELECT 'em_ls_' || lpad(g::text, 5, '0'), 'to', 'user' || g || '@example.test', 'sent'
		FROM generate_series(1, $1::int) AS g`, n); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`UPDATE emails SET subject = 'Quartz window alpha' WHERE id = 'em_ls_05500'`,
		`UPDATE emails SET tags = '{"campaign":"seed-1","note":"zephyr-marker"}' WHERE id = 'em_ls_05501'`,
		`UPDATE emails SET provider_message_id = 'PM-ORCHID-TOKEN' WHERE id = 'em_ls_05502'`,
		`UPDATE email_recipients SET address = 'cobalt-needle@example.test' WHERE email_id = 'em_ls_05503' AND kind = 'to'`,
	} {
		if _, err := s.db.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(ctx, `ANALYZE emails`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(ctx, `ANALYZE email_recipients`); err != nil {
		t.Fatal(err)
	}
	return p.ID
}

func TestListEmailsSearchWindowPath(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	s := New(pool)
	projectID := seedSearchEmails(t, s)

	if plan := s.emailQPlan(ctx, projectID, "live", "zephyr-marker"); plan.window == "" {
		t.Fatal("sparse q did not select a trigram prefilter window")
	}
	if plan := s.emailQPlan(ctx, projectID, "live", "ab"); plan.window != "" {
		t.Fatalf("two-character q selected a prefilter window %q, want exact scan", plan.window)
	}

	cases := []struct {
		q      string
		want   []string
		status string
	}{
		{"Quartz window", []string{"em_ls_05500"}, "bounced"},
		{"zephyr-marker", []string{"em_ls_05501"}, "delivered"},
		{"orchid-token", []string{"em_ls_05502"}, "sent"},
		{"cobalt-needle", []string{"em_ls_05503"}, "sent"},
		{"em_ls_05504", []string{"em_ls_05504"}, "sent"},
		{"seed-5995", []string{"em_ls_05995"}, "sent"},
	}
	for _, tc := range cases {
		emails, _, err := s.ListEmails(ctx, projectID, EmailFilter{Q: tc.q, Limit: 50})
		if err != nil {
			t.Fatalf("q=%q: %v", tc.q, err)
		}
		got := make([]string, 0, len(emails))
		for _, e := range emails {
			got = append(got, e.ID)
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("q=%q ids %v, want %v", tc.q, got, tc.want)
		}
		counts, err := s.CountEmailsByStatus(ctx, projectID, EmailFilter{Q: tc.q})
		if err != nil {
			t.Fatalf("q=%q counts: %v", tc.q, err)
		}
		if counts[tc.status] != 1 || len(counts) != 1 {
			t.Fatalf("q=%q counts %v, want only %s=1", tc.q, counts, tc.status)
		}
	}

	// q matches tag values, never keys (the prefilter over tags::text is a
	// superset and the exact predicate must still reject key-only matches).
	emails, _, err := s.ListEmails(ctx, projectID, EmailFilter{Q: "note", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(emails) != 0 {
		t.Fatalf("q=note ids %d, want none: tag keys must not match", len(emails))
	}
	counts, err := s.CountEmailsByStatus(ctx, projectID, EmailFilter{Q: "note"})
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 0 {
		t.Fatalf("q=note counts %v, want none: tag keys must not match", counts)
	}
}
