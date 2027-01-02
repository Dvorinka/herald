package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSlice4StatsExportBootstrapConversationsAndModeIsolation(t *testing.T) {
	pool := testdb.New(t)
	d := deps(pool)
	d.WorkersRunning = 14
	d.WorkersTotal = 14
	r := New(d)
	ctx := context.Background()

	proj, _, adminKey, err := d.Store.CreateProject(ctx, "slice4", "Slice 4", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, testKey, err := d.Store.CreateAPIKey(ctx, proj.ID, "test-k", []apikey.Scope{apikey.Admin}, apikey.Test)
	if err != nil {
		t.Fatal(err)
	}

	// Send one live email and one test email.
	jsonRequest(t, r, "POST", "/v1/emails", adminKey, map[string]any{
		"from": "a@example.com", "to": []string{"live@gmail.com"}, "subject": "Live", "text": "hi",
	}, nil)
	jsonRequest(t, r, "POST", "/v1/emails", testKey, map[string]any{
		"from": "a@example.com", "to": []string{"test@example.com"}, "subject": "Test", "text": "hi",
	}, nil)

	// Stats 90d + latency + mailbox_providers + CSV export.
	recStats := jsonRequest(t, r, "GET", "/v1/stats?range=90d&mode=live", adminKey, nil, nil)
	if recStats.Code != http.StatusOK || !strings.Contains(recStats.Body.String(), `"latency"`) || !strings.Contains(recStats.Body.String(), `"mailbox_providers"`) {
		t.Fatalf("stats 90d failed: %d %s", recStats.Code, recStats.Body.String())
	}
	recExport := jsonRequest(t, r, "GET", "/v1/stats/export?range=7d&format=csv", adminKey, nil, nil)
	if recExport.Code != http.StatusOK || !strings.HasPrefix(recExport.Body.String(), "bucket_start,sent,") {
		t.Fatalf("stats export failed: %d %s", recExport.Code, recExport.Body.String())
	}

	// Dashboard bootstrap.
	recBoot := jsonRequest(t, r, "GET", "/v1/dashboard/bootstrap?mode=live", adminKey, nil, nil)
	if recBoot.Code != http.StatusOK || !strings.Contains(recBoot.Body.String(), `"workers_total":14`) {
		t.Fatalf("bootstrap failed: %d %s", recBoot.Code, recBoot.Body.String())
	}

	// Events mode=test only returns test events (no live email.queued).
	recEvTest := jsonRequest(t, r, "GET", "/v1/events?mode=test", adminKey, nil, nil)
	if recEvTest.Code != http.StatusOK || strings.Contains(recEvTest.Body.String(), "email.queued") || !strings.Contains(recEvTest.Body.String(), "email.test") {
		t.Fatalf("events mode=test leaked or missed: %d %s", recEvTest.Code, recEvTest.Body.String())
	}

	// Voice test key cannot ask for mode=live.
	recVoice := jsonRequest(t, r, "GET", "/v1/voice/calls?mode=live", testKey, nil, nil)
	if recVoice.Code != http.StatusForbidden {
		t.Fatalf("test key voice mode=live got %d want 403", recVoice.Code)
	}

	// SMS conversation mark-read endpoint.
	_, _ = pool.Exec(ctx, `INSERT INTO sms_inbound_messages (id, project_id, from_number, body, action) VALUES ('smsin_s4', $1, '+420777111222', 'Hello', 'ignored')`, proj.ID)
	recRead := jsonRequest(t, r, "POST", "/v1/sms/conversations/"+url.PathEscape("+420777111222")+"/read", adminKey, nil, nil)
	if recRead.Code != http.StatusOK || !strings.Contains(recRead.Body.String(), `"unread_count":0`) {
		t.Fatalf("mark read failed: %d %s", recRead.Code, recRead.Body.String())
	}
}
