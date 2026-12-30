package store

import (
	"context"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestMarkStaleSMSDeliveryUnknown(t *testing.T) {
	ctx := context.Background()
	s := New(testdb.New(t))
	proj, _, _, err := s.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	insert := func(id string, status string, age time.Duration) {
		t.Helper()
		if _, err := s.db.Exec(ctx, `
			INSERT INTO sms_messages (id, project_id, to_number, body, status, sent_at)
			VALUES ($1, $2, '+14155550132', 'hi', $3, now() - ($4 * interval '1 second'))`,
			id, proj.ID, status, int64(age.Seconds())); err != nil {
			t.Fatal(err)
		}
	}
	insert("sms_old", "sent", 13*time.Hour)
	insert("sms_new", "sent", time.Hour)
	insert("sms_delivered", "delivered", 13*time.Hour)
	n, err := s.MarkStaleSMSDeliveryUnknown(ctx, 12*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("mark stale = %d, %v; want 1", n, err)
	}
	var evs int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM events WHERE project_id = $1 AND type = 'sms.delivery_unknown' AND subject_id = 'sms_old'`, proj.ID).Scan(&evs); err != nil {
		t.Fatal(err)
	}
	if evs != 1 {
		t.Fatalf("sms.delivery_unknown events = %d, want 1", evs)
	}
	n, err = s.MarkStaleSMSDeliveryUnknown(ctx, 12*time.Hour)
	if err != nil || n != 0 {
		t.Fatalf("idempotent mark stale = %d, %v; want 0", n, err)
	}
}
