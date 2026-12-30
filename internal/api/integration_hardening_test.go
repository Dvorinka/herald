package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/optintoken"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestAttachmentDispositionHardening(t *testing.T) {
	if got := attachmentDisposition(`report\`); got != `attachment; filename="report"` {
		t.Fatalf("trailing backslash = %q", got)
	}
	if got := attachmentDisposition("bad\"\r\nname.pdf"); got != `attachment; filename="badname.pdf"` {
		t.Fatalf("crlf/quote = %q", got)
	}
	gotUTF8 := attachmentDisposition("faktura-červen.pdf")
	if !strings.Contains(gotUTF8, `filename="faktura-_erven.pdf"`) || !strings.Contains(gotUTF8, `filename*=utf-8''`) {
		t.Fatalf("utf8 disposition = %q, want ASCII fallback and filename*", gotUTF8)
	}
}

func TestMessageIDCollisionBatchParityAndSearch(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	mid := "<inv-hardening-1@example.org>"
	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from":       "billing@example.com",
		"to":         []string{"alice@example.com"},
		"subject":    "Invoice 1",
		"text":       "hello",
		"message_id": mid,
		"tags":       map[string]string{"delivery_id": "del-1"},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("first send: %d %s", rec.Code, rec.Body)
	}
	var first struct {
		ID        string `json:"id"`
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil || first.MessageID != mid {
		t.Fatalf("first body = %s err=%v", rec.Body, err)
	}

	// Duplicate custom message_id without matching Idempotency-Key -> 409 message_id_exists.
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from":       "billing@example.com",
		"to":         []string{"alice@example.com"},
		"subject":    "Invoice duplicate",
		"text":       "hello",
		"message_id": mid,
	}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "message_id_exists") {
		t.Fatalf("duplicate message_id: %d %s", rec.Code, rec.Body)
	}

	// Batch: one colliding slot returns message_id_exists without aborting its neighbor.
	neighborMID := "<inv-hardening-2@example.org>"
	rec = jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{
		"emails": []map[string]any{
			{"from": "billing@example.com", "to": []string{"a@example.com"}, "subject": "dup", "text": "x", "message_id": mid},
			{"from": "billing@example.com", "to": []string{"b@example.com"}, "subject": "ok", "text": "y", "message_id": neighborMID},
		},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body)
	}
	var batch struct {
		Data []struct {
			ID        string `json:"id"`
			MessageID string `json:"message_id"`
			Error     *struct {
				Code string `json:"code"`
			} `json:"error"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batch); err != nil || len(batch.Data) != 2 {
		t.Fatalf("batch body = %s err=%v", rec.Body, err)
	}
	if batch.Data[0].Error == nil || batch.Data[0].Error.Code != "message_id_exists" {
		t.Fatalf("slot 0 = %+v, want message_id_exists", batch.Data[0])
	}
	if batch.Data[1].ID == "" || batch.Data[1].MessageID != neighborMID {
		t.Fatalf("slot 1 = %+v, want created with message_id %q", batch.Data[1], neighborMID)
	}

	// Initial email.queued event carries tags.
	var queuedTags string
	if err := d.DB.QueryRow(context.Background(), `SELECT COALESCE(data->'tags'->>'delivery_id', '') FROM events WHERE subject_id = $1 AND type = 'email.queued'`, first.ID).Scan(&queuedTags); err != nil {
		t.Fatal(err)
	}
	if queuedTags != "del-1" {
		t.Fatalf("email.queued tag delivery_id = %q, want del-1", queuedTags)
	}

	// Searching by custom message_id finds the row.
	rec = jsonRequest(t, r, "GET", "/v1/emails?q="+url.QueryEscape(mid), key, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), first.ID) {
		t.Fatalf("search by message_id: %d %s", rec.Code, rec.Body)
	}
}

func TestBatchEnforcesOrgMonthlyQuota(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	proj, _, key, err := d.Store.CreateProject(ctx, "quota-proj", "Quota Proj", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	ensureTestDomain(t, d, proj.ID, "example.com")
	u, err := d.Store.BootstrapUser(ctx, "Quota User", "quota@example.com", "pw", proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	org, err := d.Store.CreateOrganization(ctx, u.ID, "Quota Org")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.SetOrganizationMonthlyLimit(ctx, org.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AssignProjectToOrganization(ctx, u.ID, org.ID, proj.ID); err != nil {
		t.Fatal(err)
	}
	r := New(d)
	item := map[string]any{"from": "s@example.com", "to": []string{"a@example.com"}, "subject": "batch", "text": "x"}
	rec := jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{"emails": []any{item, item}}, nil)
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "org_quota_exceeded" {
		t.Fatalf("batch crossing quota: %d %s", rec.Code, rec.Body)
	}
	// The rejected batch must not consume the last slot.
	rec = jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "s@example.com", "to": []string{"a@example.com"}, "subject": "1", "text": "x",
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("first email: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "POST", "/v1/emails/batch", key, map[string]any{
		"emails": []map[string]any{
			{"from": "s@example.com", "to": []string{"b@example.com"}, "subject": "2", "text": "y"},
		},
	}, nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "org_quota_exceeded") {
		t.Fatalf("batch over quota: %d %s", rec.Code, rec.Body)
	}
}

func TestStatsIncludesSMSVoiceAndLimits(t *testing.T) {
	d := deps(testdb.New(t))
	d.SMSDailyCap = 250
	d.VoiceDailyCap = 40
	d.AllowedDestinationPrefixes = []string{"+420", "+1"}
	ctx := context.Background()
	project, _, key, err := d.Store.CreateProject(ctx, "stats-usage", "Usage", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	for i, body := range []string{strings.Repeat("é", 160), strings.Repeat("^", 81), strings.Repeat("ž", 71), strings.Repeat("𐀀", 36)} {
		if _, err := d.DB.Exec(ctx, `INSERT INTO sms_messages (id, project_id, to_number, body, status, sent_at) VALUES ($1,$2,'+420123456789',$3,'sent',now())`, fmt.Sprintf("sms_%d", i), project.ID, body); err != nil {
			t.Fatal(err)
		}
	}
	r := New(d)
	limited := createKeyThroughAPI(t, r, key, map[string]any{"name": "stats-only", "scopes": []string{"stats:read"}})
	restricted := jsonRequest(t, r, "GET", "/v1/stats", limited.Key, nil, nil)
	var data map[string]json.RawMessage
	if restricted.Code != 200 || json.Unmarshal(restricted.Body.Bytes(), &data) != nil || data["sms"] != nil || data["voice"] != nil || data["limits"] != nil {
		t.Fatalf("unexpected stats-only response: %s", restricted.Body)
	}
	rec := jsonRequest(t, r, "GET", "/v1/stats?range=24h", key, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		SMS struct {
			DailyCap int `json:"daily_cap"`
			Segments int `json:"segments"`
		} `json:"sms"`
		Voice struct {
			DailyCap int `json:"daily_cap"`
		} `json:"voice"`
		Limits struct {
			Prefixes []string `json:"allowed_destination_prefixes"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.SMS.Segments != 7 || out.SMS.DailyCap != 250 || out.Voice.DailyCap != 40 || len(out.Limits.Prefixes) != 2 {
		t.Fatalf("stats multi-channel = %+v body=%s", out, rec.Body)
	}
}

func TestSESInboundTopicARNBucketAllowlistAndSizeCap(t *testing.T) {
	s := newSESInboundSetup(t)
	s.d.InboundMaxBytes = 64
	s.s3.objects["inbound/small"] = []byte(sesRawMail) // > 64 bytes
	key := projectAndKey(t, s.d)
	r := New(s.d)

	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "invalid bucket", "type": "ses", "credentials": map[string]string{"access_key_id": "test", "secret_access_key": "test", "bucket_name": "bad..bucket"},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid bucket: %d", rec.Code)
	}
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "ses pinned",
		"type": "ses",
		"credentials": map[string]any{
			"access_key_id":     "AKIDEXAMPLE",
			"secret_access_key": "secret",
			"region":            "eu-west-1",
			"topic_arn":         testTopicARN,
			"bucket_name":       "mail-bucket",
		},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ses source: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Token == "" {
		t.Fatalf("created ses body = %s", rec.Body)
	}

	// Wrong bucket must be rejected with 403.
	wrongBucket := sesReceiptMessage("inbound@example.com", "evil-bucket", "inbound/small")
	rec = s.post(t, r, created.Token, s.notification(t, wrongBucket))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong bucket: %d %s", rec.Code, rec.Body)
	}

	// Allowed bucket with object > InboundMaxBytes must return 413 without buffering unbounded body.
	bigMsg := sesReceiptMessage("inbound@example.com", "mail-bucket", "inbound/small")
	rec = s.post(t, r, created.Token, s.notification(t, bigMsg))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized s3 object: %d %s", rec.Code, rec.Body)
	}
}

func TestRetentionPurgedAttachmentReturns410(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	key := projectAndKey(t, d)
	r := New(d)

	rec := jsonRequest(t, r, "POST", "/v1/emails", key, map[string]any{
		"from": "s@example.com", "to": []string{"a@example.com"}, "subject": "att", "text": "body",
		"attachments": []map[string]any{
			{"filename": "inv.txt", "content_type": "text/plain", "content": base64.StdEncoding.EncodeToString([]byte("secret pdf"))},
		},
	}, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("send with attachment: %d %s", rec.Code, rec.Body)
	}
	var sent struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sent)
	if _, err := d.DB.Exec(ctx, `UPDATE emails SET status = 'sent', created_at = now() - interval '400 days' WHERE id = $1`, sent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.Exec(ctx, `UPDATE projects SET retention_outbound_days = 30`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.SweepRetentionOnce(ctx); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID+"/attachments/0", key, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "secret pdf" {
		t.Fatalf("default retention removed file: %d", rec.Code)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/retention", key, map[string]any{"expire_attachments": true}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"expire_attachments":true`) {
		t.Fatalf("opt in: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/settings/retention", key, map[string]any{"inbound_days": 7}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"expire_attachments":true`) {
		t.Fatal("partial PATCH reset attachment retention")
	}
	if _, err := d.Store.SweepRetentionOnce(ctx); err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "GET", "/v1/emails/"+sent.ID+"/attachments/0", key, nil, nil)
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "attachment_purged") {
		t.Fatalf("purged attachment: %d %s", rec.Code, rec.Body)
	}
}

func TestRoleScopesAndProjectCanGrantAndKeyringRuntime(t *testing.T) {
	viewer := roleScopes("viewer")
	if !apikey.Allows(viewer, apikey.SMSRead) || !apikey.Allows(viewer, apikey.VerificationsRead) || !apikey.Allows(viewer, apikey.VoiceRead) {
		t.Fatalf("viewer missing expected read scopes: %v", viewer)
	}
	dev := roleScopes("developer")
	if !apikey.Allows(dev, apikey.VerificationsWrite) || !apikey.Allows(dev, apikey.VoiceSend) {
		t.Fatalf("developer missing expected write/send scopes: %v", dev)
	}

	d := deps(testdb.New(t))
	ctx := context.Background()
	_, _, limitedKey, err := d.Store.CreateProject(ctx, "limited", "Limited", []apikey.Scope{apikey.ProjectsAdmin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/projects", limitedKey, map[string]any{
		"slug": "escalated", "name": "Escalated", "scopes": []string{"admin"},
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("projects:admin escalated to admin: %d %s", rec.Code, rec.Body)
	}

	// Runtime keyring opens rotated v1: provider credentials.
	oldKey := secret.Key{1, 2, 3}
	newKey := secret.Key{4, 5, 6}
	kr, err := secret.ParseKeyring(
		base64.StdEncoding.EncodeToString(oldKey[:]),
		"k2="+base64.StdEncoding.EncodeToString(newKey[:])+",k1="+base64.StdEncoding.EncodeToString(oldKey[:]),
	)
	if err != nil {
		t.Fatal(err)
	}
	d.SecretKey = kr.PrimaryKey()
	d.SecretKeyring = kr
	h := handlers{secretKeyring: kr, secretKey: d.SecretKey}
	legacy := optintoken.Mint(oldKey[:], time.Hour, optintoken.Claims{Purpose: optintoken.PurposeContact, ProjectID: "p1"})
	if got, err := h.parseToken(legacy); err != nil || got.ProjectID != "p1" {
		t.Fatalf("legacy token after rotation: %v", err)
	}
	h.secretKeyring = nil
	if _, err := h.parseToken(legacy); err == nil {
		t.Fatal("retired key still accepted")
	}
	r = New(d)
	_, _, adminKey, err := d.Store.CreateProject(ctx, "kr-proj", "KR Proj", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "POST", "/v1/providers", adminKey, map[string]any{
		"name": "kr-smtp", "type": "smtp", "host": "smtp.example.com", "port": 587, "username": "u", "password": "p",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create provider with keyring: %d %s", rec.Code, rec.Body)
	}
	var pv struct {
		ID             string `json:"id"`
		CredentialsSet bool   `json:"credentials_set"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pv)
	if !pv.CredentialsSet {
		t.Fatalf("keyring provider reported credentials_set=false")
	}
	var sealed []byte
	_ = d.DB.QueryRow(ctx, `SELECT credentials_encrypted FROM providers WHERE id = $1`, pv.ID).Scan(&sealed)
	if !bytes.HasPrefix(sealed, []byte("v1:k2:")) {
		t.Fatalf("expected v1:k2: sealed blob, got prefix %q", sealed[:min(len(sealed), 8)])
	}
	var listed struct {
		Data []struct {
			ID             string `json:"id"`
			CredentialsSet bool   `json:"credentials_set"`
		} `json:"data"`
	}
	rec = jsonRequest(t, r, "GET", "/v1/providers", adminKey, nil, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &listed)
	if len(listed.Data) != 1 || !listed.Data[0].CredentialsSet {
		t.Fatalf("GET /v1/providers with keyring = %s", rec.Body)
	}
}

func TestBroadcastPausesAtOrganizationLimit(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	proj, _, _, err := d.Store.CreateProject(ctx, "quota-proj", "Quota Proj", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	u, err := d.Store.BootstrapUser(ctx, "Quota User", "quota@example.com", "pw", proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	org, err := d.Store.CreateOrganization(ctx, u.ID, "Quota Org")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.SetOrganizationMonthlyLimit(ctx, org.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AssignProjectToOrganization(ctx, u.ID, org.ID, proj.ID); err != nil {
		t.Fatal(err)
	}
	tpl, err := d.Store.CreateTemplate(ctx, proj.ID, "hello", "Hello", nil, strPtr("Hello"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{"a@example.org", "b@example.org"} {
		if _, err := d.Store.CreateContact(ctx, proj.ID, address, []byte(`{}`), store.EventActor{}); err != nil {
			t.Fatal(err)
		}
	}
	b, err := d.Store.CreateBroadcast(ctx, proj.ID, "Monthly", tpl.ID, "news@example.org", nil, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for i, action := range []string{"start", "resume"} {
		if i == 1 {
			if err := d.Store.SetOrganizationMonthlyLimit(ctx, org.ID, 2); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := d.Store.TransitionBroadcast(ctx, proj.ID, b.ID, action, store.EventActor{}); err != nil {
			t.Fatal(err)
		}
		if ok, err := d.Store.FanOutBroadcastOnce(ctx, store.FanOutOptions{}); err != nil || !ok {
			t.Fatalf("progress=%t err=%v", ok, err)
		}
		got, _, err := d.Store.GetBroadcast(ctx, proj.ID, b.ID)
		if err != nil || got.Status != []string{"paused", "completed"}[i] {
			t.Fatalf("status=%s err=%v", got.Status, err)
		}
		var count int
		if err := d.DB.QueryRow(ctx, `SELECT count(*) FROM emails WHERE project_id=$1`, proj.ID).Scan(&count); err != nil || count != i+1 {
			t.Fatalf("emails=%d err=%v", count, err)
		}
	}
}
