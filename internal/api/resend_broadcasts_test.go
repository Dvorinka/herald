package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func broadcastSetup(t *testing.T) (Deps, store.Project, string, store.Segment, store.Topic) {
	t.Helper()
	ctx := context.Background()
	d := deps(testdb.New(t))
	proj, _, key, err := d.Store.CreateProject(ctx, "resend-bc", "Resend BC", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	pub := "public-key"
	dom, err := d.Store.CreateDomain(ctx, proj.ID, "example.com", nil, nil, nil, []byte("sealed"), &pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.MarkDomainChecked(ctx, dom.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	seg, err := d.Store.CreateSegment(ctx, proj.ID, "all", store.SegmentDefinition{})
	if err != nil {
		t.Fatal(err)
	}
	topic, err := d.Store.CreateTopic(ctx, proj.ID, "News")
	if err != nil {
		t.Fatal(err)
	}
	return d, proj, key, seg, topic
}

func TestResendBroadcastsCRUDAndSend(t *testing.T) {
	d, proj, key, seg, topic := broadcastSetup(t)
	ctx := context.Background()
	r := New(d)
	if _, err := d.Store.CreateContact(ctx, proj.ID, "ada@example.com", json.RawMessage(`{"name":"Ada"}`), store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	rec := jsonRequest(t, r, "POST", "/resend/broadcasts", key, map[string]any{
		"segment_id": seg.ID, "from": "News <news@example.com>",
		"subject": "Hi {{name}}", "html": "<p>Hello {{name}}</p>", "name": "Launch",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create broadcast: %d %s", rec.Code, rec.Body)
	}
	bcID := resendRefID(t, rec.Body.Bytes(), "broadcast")
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+bcID, key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get broadcast: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Object      string  `json:"object"`
		ID          string  `json:"id"`
		Name        string  `json:"name"`
		AudienceID  *string `json:"audience_id"`
		SegmentID   *string `json:"segment_id"`
		From        string  `json:"from"`
		Subject     string  `json:"subject"`
		HTML        *string `json:"html"`
		Text        *string `json:"text"`
		Status      string  `json:"status"`
		ScheduledAt *string `json:"scheduled_at"`
		SentAt      *string `json:"sent_at"`
		TopicID     *string `json:"topic_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Object != "broadcast" || got.ID != bcID || got.Name != "Launch" ||
		got.SegmentID == nil || *got.SegmentID != seg.ID || got.AudienceID == nil || *got.AudienceID != seg.ID ||
		got.From != "news@example.com" || got.Subject != "Hi {{name}}" || got.HTML == nil || *got.HTML != "<p>Hello {{name}}</p>" ||
		got.Text != nil || got.Status != "draft" || got.ScheduledAt != nil || got.SentAt != nil || got.TopicID != nil {
		t.Fatalf("created broadcast %+v (%v) raw %s", got, err, rec.Body)
	}

	// A topic id passed as segment_id/audience_id targets the topic and is
	// reported back in all audience fields.
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts", key, map[string]any{
		"segment_id": topic.ID, "from": "news@example.com",
		"subject": "Topic only", "text": "Hi {{name}}",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("topic broadcast: %d %s", rec.Code, rec.Body)
	}
	topicBcID := resendRefID(t, rec.Body.Bytes(), "broadcast")
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+topicBcID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.SegmentID == nil || *got.SegmentID != topic.ID ||
		got.AudienceID == nil || *got.AudienceID != topic.ID || got.TopicID == nil || *got.TopicID != topic.ID || got.Text == nil {
		t.Fatalf("topic broadcast %+v raw %s", got, rec.Body)
	}
	// Explicit segment + topic targets both.
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts", key, map[string]any{
		"segment_id": seg.ID, "topic_id": topic.ID, "from": "news@example.com",
		"subject": "Both", "html": "<p>x</p>",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("dual audience broadcast: %d %s", rec.Code, rec.Body)
	}
	bothID := resendRefID(t, rec.Body.Bytes(), "broadcast")

	rec = jsonRequest(t, r, "GET", "/resend/broadcasts?limit=2", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list broadcasts: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Object  string `json:"object"`
		HasMore bool   `json:"has_more"`
		Data    []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || list.Object != "list" || len(list.Data) != 2 || !list.HasMore || list.Data[0].ID != bothID || list.Data[1].ID != topicBcID {
		t.Fatalf("broadcast list %+v raw %s", list, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts?limit=2&after="+topicBcID, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), bcID) || contains(rec.Body.String(), `"has_more":true`) {
		t.Fatalf("broadcast page 2: %d %s", rec.Code, rec.Body)
	}

	// PATCH draft content/name/target works, only touching supplied fields.
	rec = jsonRequest(t, r, "PATCH", "/resend/broadcasts/"+bcID, key, map[string]any{
		"name": "Launch v2", "subject": "Hello {{name}}", "html": "<p>Updated {{name}}</p>", "text": "",
	}, nil)
	if rec.Code != http.StatusOK || resendRefID(t, rec.Body.Bytes(), "broadcast") != bcID {
		t.Fatalf("patch broadcast: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+bcID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Name != "Launch v2" || got.Subject != "Hello {{name}}" ||
		got.HTML == nil || *got.HTML != "<p>Updated {{name}}</p>" || got.Text != nil || got.Status != "draft" {
		t.Fatalf("patched broadcast %+v raw %s", got, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/broadcasts/"+bcID, key, map[string]any{"topic_id": topic.ID}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch topic: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+bcID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.TopicID == nil || *got.TopicID != topic.ID || got.SegmentID == nil || *got.SegmentID != seg.ID {
		t.Fatalf("patched dual broadcast %+v raw %s", got, rec.Body)
	}

	// Send starts the broadcast; fan-out completes it and Resend reports sent.
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts/"+bcID+"/send", key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"id":"`+bcID+`"`) {
		t.Fatalf("send broadcast: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 5; i++ {
		progress, err := d.Store.FanOutBroadcastOnce(ctx, store.FanOutOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if !progress {
			break
		}
	}
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+bcID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Status != "sent" || got.SentAt == nil {
		t.Fatalf("sent broadcast %+v raw %s", got, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts/"+bcID+"/send", key, nil, nil)
	if rec.Code != http.StatusConflict || resendErr(t, rec.Body.Bytes()).Name != "broadcast_state_conflict" {
		t.Fatalf("resend sent broadcast: %d %s", rec.Code, rec.Body)
	}
	// Finished broadcasts only allow renaming; delete is refused.
	rec = jsonRequest(t, r, "PATCH", "/resend/broadcasts/"+bcID, key, map[string]any{"name": "Renamed"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename sent broadcast: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/broadcasts/"+bcID, key, map[string]any{"html": "<p>late</p>"}, nil)
	if rec.Code != http.StatusConflict || resendErr(t, rec.Body.Bytes()).Name != "broadcast_not_editable" {
		t.Fatalf("edit sent broadcast: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/resend/broadcasts/"+bcID, key, nil, nil)
	if rec.Code != http.StatusConflict || resendErr(t, rec.Body.Bytes()).Name != "broadcast_not_deletable" {
		t.Fatalf("delete sent broadcast: %d %s", rec.Code, rec.Body)
	}

	// Schedule and reschedule through send; deleting a scheduled broadcast works.
	future := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts/"+topicBcID+"/send", key, map[string]any{"scheduled_at": future}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("schedule broadcast: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+topicBcID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Status != "scheduled" || got.ScheduledAt == nil {
		t.Fatalf("scheduled broadcast %+v raw %s", got, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/resend/broadcasts/"+topicBcID, key, nil, nil)
	if rec.Code != http.StatusOK || !contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("delete scheduled broadcast: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+topicBcID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted broadcast: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "DELETE", "/resend/broadcasts/"+topicBcID, key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("delete gone broadcast: %d %s", rec.Code, rec.Body)
	}

	// Create with send: true starts now; send: true + scheduled_at schedules.
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts", key, map[string]any{
		"segment_id": seg.ID, "from": "news@example.com", "subject": "Now",
		"html": "<p>x</p>", "send": true,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create and send: %d %s", rec.Code, rec.Body)
	}
	nowID := resendRefID(t, rec.Body.Bytes(), "broadcast")
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+nowID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Status != "queued" {
		t.Fatalf("create+send status %+v raw %s", got, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts", key, map[string]any{
		"segment_id": seg.ID, "from": "news@example.com", "subject": "Later",
		"html": "<p>x</p>", "send": true, "scheduled_at": future,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create and schedule: %d %s", rec.Code, rec.Body)
	}
	schedID := resendRefID(t, rec.Body.Bytes(), "broadcast")
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/"+schedID, key, nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Status != "scheduled" || got.ScheduledAt == nil {
		t.Fatalf("create+scheduled status %+v raw %s", got, rec.Body)
	}
	// A draft can be sent immediately even with a scheduled time set.
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts/"+schedID+"/send", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("send scheduled now: %d %s", rec.Code, rec.Body)
	}
}

func TestResendBroadcastsValidationIsolationAndScopes(t *testing.T) {
	d, _, key, seg, topic := broadcastSetup(t)
	r := New(d)
	base := func(over map[string]any) map[string]any {
		body := map[string]any{"segment_id": seg.ID, "from": "news@example.com", "subject": "Hi", "html": "<p>x</p>"}
		for k, v := range over {
			if v == nil {
				delete(body, k)
			} else {
				body[k] = v
			}
		}
		return body
	}
	for _, body := range []map[string]any{
		base(map[string]any{"segment_id": nil}),
		base(map[string]any{"from": "not-an-email"}),
		base(map[string]any{"from": "news@other.example.net"}),
		base(map[string]any{"segment_id": "sg_missing"}),
		base(map[string]any{"topic_id": "top_missing"}),
		base(map[string]any{"subject": ""}),
		base(map[string]any{"subject": "two\nlines"}),
		base(map[string]any{"html": nil}),
		base(map[string]any{"html": "<p>{{oops</p>"}),
		base(map[string]any{"scheduled_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}),
		base(map[string]any{"send": true, "scheduled_at": "in 1 hour"}),
		base(map[string]any{"send": true, "scheduled_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}),
		base(map[string]any{"segment_id": seg.ID, "audience_id": topic.ID}),
	} {
		rec := jsonRequest(t, r, "POST", "/resend/broadcasts", key, body, nil)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid create %v: %d %s", body, rec.Code, rec.Body)
		}
	}
	for _, field := range []map[string]any{
		{"reply_to": "r@example.com"},
		{"preview_text": "peek"},
		{"react": map[string]any{"type": "div"}},
	} {
		rec := jsonRequest(t, r, "POST", "/resend/broadcasts", key, base(field), nil)
		if rec.Code != http.StatusUnprocessableEntity || resendErr(t, rec.Body.Bytes()).Name != "unsupported_option" {
			t.Fatalf("create %v: %d %s", field, rec.Code, rec.Body)
		}
	}
	rec := jsonRequest(t, r, "POST", "/resend/broadcasts", key, base(nil), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("seed broadcast: %d %s", rec.Code, rec.Body)
	}
	bcID := resendRefID(t, rec.Body.Bytes(), "broadcast")
	for _, field := range []map[string]any{
		{"reply_to": "r@example.com"},
		{"preview_text": "peek"},
		{"react": map[string]any{"type": "div"}},
		{"subject": ""},
		{"html": "<p>{{oops</p>"},
		{"segment_id": "sg_missing"},
		{"topic_id": "top_missing"},
		{"from": "news@other.example.net"},
	} {
		rec = jsonRequest(t, r, "PATCH", "/resend/broadcasts/"+bcID, key, field, nil)
		if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid patch %v: %d %s", field, rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/broadcasts/"+bcID, key, map[string]any{}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty patch: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/resend/broadcasts/bc_missing", key, map[string]any{"name": "x"}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("patch missing: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts/"+bcID+"/send", key, map[string]any{"scheduled_at": "tomorrow"}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("natural language schedule: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/resend/broadcasts/bc_missing/send", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("send missing: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts/bc_missing", key, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get missing: %d %s", rec.Code, rec.Body)
	}

	// Cross-project ids are 404.
	_, _, otherKey, err := d.Store.CreateProject(context.Background(), "other-broadcast", "Other", []apikey.Scope{apikey.BroadcastsRead, apikey.BroadcastsWrite})
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/resend/broadcasts/" + bcID, nil},
		{"PATCH", "/resend/broadcasts/" + bcID, map[string]any{"name": "hacked"}},
		{"DELETE", "/resend/broadcasts/" + bcID, nil},
		{"POST", "/resend/broadcasts/" + bcID + "/send", nil},
	} {
		rec = jsonRequest(t, r, req.method, req.path, otherKey, req.body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-project %s %s: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts", otherKey, nil, nil)
	if rec.Code != http.StatusOK || contains(rec.Body.String(), bcID) {
		t.Fatalf("cross-project list: %d %s", rec.Code, rec.Body)
	}

	// Read-only broadcasts key may read, not mutate.
	readProject, _, readKey, err := d.Store.CreateProject(context.Background(), "read-broadcast", "Read", []apikey.Scope{apikey.BroadcastsRead})
	if err != nil {
		t.Fatal(err)
	}
	_ = readProject
	rec = jsonRequest(t, r, "GET", "/resend/broadcasts", readKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only list: %d %s", rec.Code, rec.Body)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/resend/broadcasts", base(nil)},
		{"PATCH", "/resend/broadcasts/" + bcID, map[string]any{"name": "x"}},
		{"DELETE", "/resend/broadcasts/" + bcID, nil},
		{"POST", "/resend/broadcasts/" + bcID + "/send", nil},
	} {
		rec = jsonRequest(t, r, req.method, req.path, readKey, req.body, nil)
		if rec.Code != http.StatusForbidden || resendErr(t, rec.Body.Bytes()).Name != "forbidden" {
			t.Fatalf("read-only %s %s: %d %s", req.method, req.path, rec.Code, rec.Body)
		}
	}
}
