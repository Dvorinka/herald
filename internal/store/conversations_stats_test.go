package store

import (
	"context"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestMaterializedConversationsTriggersDigitsAndRead(t *testing.T) {
	pool := testdb.New(t)
	st := New(pool)
	ctx := context.Background()

	proj, _, _, err := st.CreateProject(ctx, "conv-mat", "Conv Materialized", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	// Seed a contact matching the normalized Czech phone number.
	if _, err := pool.Exec(ctx, `
		INSERT INTO contacts (id, project_id, email_address, properties)
		VALUES ('ct_phone_1', $1, 'jana@example.com', '{"first_name":"Jana","last_name":"Novak","phone":"+420 777 000 123"}'::jsonb)`, proj.ID); err != nil {
		t.Fatal(err)
	}
	// Insert outbound + inbound rows directly -> triggers maintain conversations.
	if _, err := pool.Exec(ctx, `
		INSERT INTO sms_messages (id, project_id, to_number, body, status, created_at)
		VALUES ('sms_c1', $1, '+420777000123', 'Hello Jana', 'sent', now() - interval '2 minutes')`, proj.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO sms_inbound_messages (id, project_id, from_number, body, action, received_at, created_at)
		VALUES ('smsin_c1', $1, '+420777000123', 'Thanks!', 'ignored', now() - interval '1 minute', now() - interval '1 minute')`, proj.ID); err != nil {
		t.Fatal(err)
	}

	// Formatted phone query "777 000" matches "+420777000123".
	items, next, err := st.ListSMSConversationsPaged(ctx, proj.ID, "", "777 000", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || next != "" {
		t.Fatalf("expected 1 conversation, got len=%d next=%q", len(items), next)
	}
	it := items[0]
	if it.PeerNumber != "+420777000123" || it.MessageCount != 2 || it.OutboundCount != 1 || it.InboundCount != 1 || it.UnreadCount != 1 {
		t.Fatalf("unexpected conversation summary: %+v", it)
	}
	if it.ContactName == nil || *it.ContactName != "Jana Novak" {
		t.Fatalf("expected contact name Jana Novak, got %v", it.ContactName)
	}

	// Mark read clears unread_count.
	updated, err := st.MarkSMSConversationRead(ctx, proj.ID, "+420777000123")
	if err != nil || !updated {
		t.Fatalf("MarkSMSConversationRead updated=%v err=%v", updated, err)
	}
	itemsAfter, _, err := st.ListSMSConversationsPaged(ctx, proj.ID, "", "", "", 10)
	if err != nil || itemsAfter[0].UnreadCount != 0 {
		t.Fatalf("unread_count not cleared: %+v err=%v", itemsAfter, err)
	}

	// Thread paging with `before` returns older message only.
	conv, beforeCur, err := st.GetSMSConversationPaged(ctx, proj.ID, "+420777000123", "", 1)
	if err != nil || len(conv.Messages) != 1 || beforeCur == "" {
		t.Fatalf("expected 1 newest message + cursor, got len=%d cur=%q err=%v", len(conv.Messages), beforeCur, err)
	}
	older, olderCur, err := st.GetSMSConversationPaged(ctx, proj.ID, "+420777000123", beforeCur, 5)
	if err != nil || len(older.Messages) != 1 || older.Messages[0].ID != "sms_c1" || olderCur != "" {
		t.Fatalf("expected older outbound message, got %+v cur=%q err=%v", older.Messages, olderCur, err)
	}
}

func TestRollupStats90dLatencyMailboxAndBootstrap(t *testing.T) {
	pool := testdb.New(t)
	st := New(pool)
	ctx := context.Background()

	proj, _, _, err := st.CreateProject(ctx, "stats-90d", "Stats 90d", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	yday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
	if _, err := pool.Exec(ctx, `
		INSERT INTO event_daily_rollups (project_id, day, type, subject_count)
		VALUES ($1, $2::date, 'email.sent', 42)`, proj.ID, yday.Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	stats90, err := st.EmailStats(ctx, proj.ID, "90d", StatsFilter{Mode: "live"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats90.Buckets) != 90 || stats90.Totals.Sent != 42 {
		t.Fatalf("expected 90 buckets and rollup sent=42, got buckets=%d sent=%d", len(stats90.Buckets), stats90.Totals.Sent)
	}

	// Seed one live and one test email.
	if _, err := pool.Exec(ctx, `
		INSERT INTO emails (id, project_id, status, mode, sender, subject, created_at, sent_at)
		VALUES ('em_live_1', $1, 'delivered', 'live', 'a@example.com', 'L', $2, $3),
		       ('em_test_1', $1, 'test', 'test', 'a@example.com', 'T', $2, NULL)`,
		proj.ID, now.Add(-10*time.Second), now.Add(-9*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO email_recipients (email_id, kind, address)
		VALUES ('em_live_1', 'to', 'alice@gmail.com')`); err != nil {
		t.Fatal(err)
	}

	lat, err := st.DeliveryLatency(ctx, proj.ID, "24h", "live", now)
	if err != nil || lat.SampleSize != 1 || lat.P50MS < 900 {
		t.Fatalf("unexpected latency: %+v err=%v", lat, err)
	}
	mb, err := st.MailboxProviderBreakdown(ctx, proj.ID, "24h", "live", now)
	if err != nil || len(mb) != 1 || mb[0].Provider != "gmail" || mb[0].Delivered != 1 {
		t.Fatalf("unexpected mailbox breakdown: %+v err=%v", mb, err)
	}
	counts, setup, _, _, err := st.DashboardBootstrap(ctx, proj.ID, "live", now)
	if err != nil || counts.Emails24h != 1 || !setup.HasSentEmail {
		t.Fatalf("unexpected live bootstrap: counts=%+v setup=%+v err=%v", counts, setup, err)
	}
	countsTest, _, _, _, err := st.DashboardBootstrap(ctx, proj.ID, "test", now)
	if err != nil || countsTest.Emails24h != 1 || countsTest.Inbound24h != 0 {
		t.Fatalf("unexpected test bootstrap: counts=%+v err=%v", countsTest, err)
	}
}
