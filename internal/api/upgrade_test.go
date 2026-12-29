package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
	"github.com/Dvorinka/herald/migrations"
)

// Upgrade path: a database populated at the last release schema (v1.6.0,
// last migration 20261224170000) must migrate forward without losing rows,
// and the existing API key must still send after the upgrade.
func TestUpgradeFromLastReleaseKeepsSendPath(t *testing.T) {
	ctx := context.Background()
	pool := testdb.Empty(t)
	p, err := migrations.Provider(pool)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	const lastReleaseMigration = 20261224170000
	if _, err := p.UpTo(ctx, lastReleaseMigration); err != nil {
		t.Fatalf("up to last release: %v", err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO projects (id, slug, name) VALUES ('prj_upgrade', 'upgrade', 'Upgrade')`); err != nil {
		t.Fatal(err)
	}
	key, prefix, hash := apikey.New(apikey.Live)
	if _, err := pool.Exec(ctx, `
		INSERT INTO api_keys (id, project_id, name, prefix, hash, scopes)
		VALUES ('key_upgrade', 'prj_upgrade', 'Upgrade key', $1, $2, ARRAY['admin', 'send', 'read'])`,
		prefix, hash); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO emails (id, project_id, status, sender, subject, text, mode)
		VALUES ('em_preupgrade', 'prj_upgrade', 'queued', 'old@example.com', 'Before upgrade', 'body', 'live')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO email_recipients (email_id, kind, address, status)
		VALUES ('em_preupgrade', 'to', 'old-recipient@example.com', 'queued')`); err != nil {
		t.Fatal(err)
	}

	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("upgrade to latest: %v", err)
	}

	// New surfaces exist after the upgrade.
	for _, table := range []string{"verifications", "voice_senders", "voice_calls", "voice_inbound_calls", "sms_templates", "sms_broadcasts"} {
		var reg *string
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, table).Scan(&reg); err != nil || reg == nil {
			t.Fatalf("table %s missing after upgrade: reg=%v err=%v", table, reg, err)
		}
	}

	dd := deps(pool)
	ensureTestDomain(t, dd, "prj_upgrade", "example.com")
	r := New(dd)

	// Existing pop-up email is still readable with its recipient.
	rec := jsonRequest(t, r, "GET", "/v1/emails/em_preupgrade", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pre-upgrade email read = %d %s", rec.Code, rec.Body)
	}
	var old struct {
		ID         string `json:"id"`
		Subject    string `json:"subject"`
		Recipients []struct {
			Address string `json:"address"`
		} `json:"recipients"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &old); err != nil {
		t.Fatal(err)
	}
	if old.ID != "em_preupgrade" || old.Subject != "Before upgrade" || len(old.Recipients) != 1 {
		t.Fatalf("pre-upgrade email changed: %+v", old)
	}

	// The existing key still authenticates and the send path still accepts.
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Sender <sender@example.com>", "to": []string{"after@example.com"},
		"subject": "After upgrade", "text": "still works",
	}, map[string]string{"Idempotency-Key": "upgrade-send-1"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send after upgrade = %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil || sent.ID == "" {
		t.Fatalf("send response: %v %s", err, rec.Body)
	}
	// Replay still dedupes and new verification list works.
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "Sender <sender@example.com>", "to": []string{"after@example.com"},
		"subject": "After upgrade", "text": "still works",
	}, map[string]string{"Idempotency-Key": "upgrade-send-1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("idempotent replay after upgrade = %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), sent.ID) {
		t.Fatalf("replay did not return original id %s: %s", sent.ID, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/verifications", key, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("verifications list after upgrade = %d %s", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/voice/calls", key, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("voice calls list after upgrade = %d %s", rec.Code, rec.Body)
	}
}
