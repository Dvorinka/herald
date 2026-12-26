package store_test

import (
	"context"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestQueueDueIncludesSMSRSPushAndLiveVoiceOnly(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	st := store.New(pool)
	p, _, _, err := st.CreateProject(ctx, "dueq", "Due Queue", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	seed := []string{
		`INSERT INTO sms_messages (id, project_id, to_number, body, status, created_at, next_attempt_at)
		 VALUES ('sms_due', $1, '+15550000001', 'hi', 'queued', now() - interval '20 seconds', now() - interval '5 seconds')`,
		`INSERT INTO push_messages (id, project_id, title, body, status, created_at, next_attempt_at)
		 VALUES ('push_due', $1, 't', 'b', 'queued', now() - interval '15 seconds', now() - interval '5 seconds')`,
		`INSERT INTO voice_calls (id, project_id, mode, to_number, from_number, status, created_at, next_attempt_at)
		 VALUES ('vc_due', $1, 'live', '+15550000002', '+15550000003', 'queued', now() - interval '30 seconds', now() - interval '5 seconds'),
		        ('vc_test_due', $1, 'test', '+15550000004', '', 'test', now() - interval '30 seconds', now() - interval '5 seconds')`,
		`INSERT INTO sms_messages (id, project_id, to_number, body, status, created_at, next_attempt_at)
		 VALUES ('sms_future', $1, '+15550000005', 'hi', 'queued', now() - interval '10 seconds', now() + interval '1 hour')`,
	}
	for _, q := range seed {
		if _, err := pool.Exec(ctx, q, p.ID); err != nil {
			t.Fatalf("seed %s: %v", q, err)
		}
	}
	depth, oldest, err := st.QueueDue(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if depth != 3 {
		t.Fatalf("QueueDue depth = %d, want 3 (sms_due, push_due, live vc_due; test voice + future retry excluded)", depth)
	}
	if oldest < 25 || oldest > 45 {
		t.Fatalf("QueueDue oldest = %d, want about 30", oldest)
	}
}
