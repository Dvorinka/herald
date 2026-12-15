package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type inboundSourceResponse struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Type           string  `json:"type"`
	DomainID       *string `json:"domain_id"`
	Enabled        bool    `json:"enabled"`
	Host           *string `json:"host"`
	Token          *string `json:"token"`
	TokenPrefix    *string `json:"token_prefix"`
	CredentialsSet bool    `json:"credentials_set"`
	LastUsedAt     *string `json:"last_used_at"`
}

func decodeSource(t *testing.T, rec *httptest.ResponseRecorder) inboundSourceResponse {
	t.Helper()
	var out inboundSourceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == "" {
		t.Fatalf("bad inbound source response %q: %v", rec.Body, err)
	}
	return out
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("bad error body %q: %v", rec.Body, err)
	}
	return body.Error.Code
}

func pushRaw(t *testing.T, r http.Handler, path, token, subject string) *httptest.ResponseRecorder {
	t.Helper()
	raw := "From: sender@example.com\r\nTo: rcpt@example.com\r\nSubject: " + subject + "\r\nMessage-ID: <" + subject + "@example.com>\r\n\r\nbody\r\n"
	req := httptest.NewRequest("POST", path, bytes.NewReader([]byte(raw)))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "message/rfc822")
	req.Header.Set("X-Herald-Rcpt-To", "rcpt@example.com")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestInboundSources(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	project, _, adminKey, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	_, readKey, err := d.Store.CreateAPIKey(ctx, project.ID, "reader", []apikey.Scope{apikey.Read}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, sendKey, err := d.Store.CreateAPIKey(ctx, project.ID, "sender", []apikey.Scope{apikey.Send}, apikey.Live)
	if err != nil {
		t.Fatal(err)
	}
	_, _, otherKey, err := d.Store.CreateProject(ctx, "globex", "Globex", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	// A push source gets its own token, shown once at creation.
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", adminKey, map[string]any{"name": "worker", "type": "push"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create push source: %d %s", rec.Code, rec.Body)
	}
	push := decodeSource(t, rec)
	if push.Type != "push" || push.Token == nil || !strings.HasPrefix(*push.Token, "ins_") || push.CredentialsSet {
		t.Fatalf("push source response: %+v", push)
	}
	if push.TokenPrefix == nil || !strings.HasPrefix(*push.Token, *push.TokenPrefix) {
		t.Fatalf("token_prefix %v does not prefix the token", push.TokenPrefix)
	}
	if strings.Contains(rec.Body.String(), "token_hash") {
		t.Fatalf("create response leaked the token hash: %s", rec.Body)
	}

	// The token is never returned again.
	rec = jsonRequest(t, r, "GET", "/v1/inbound-sources/"+push.ID, adminKey, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), *push.Token) {
		t.Fatalf("get push source leaked token: %d %s", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-sources", readKey, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), *push.Token) {
		t.Fatalf("list with read key: %d %s", rec.Code, rec.Body)
	}
	var list struct {
		Data []inboundSourceResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Data) != 1 {
		t.Fatalf("list response: %d %s", rec.Code, rec.Body)
	}

	// Scopes: read may look, send may not, only admin may write.
	if rec := jsonRequest(t, r, "GET", "/v1/inbound-sources", sendKey, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("send key list: %d, want 403", rec.Code)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", readKey, map[string]any{"name": "x", "type": "smtp"}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("read key create: %d, want 403", rec.Code)
	}

	// Cross-project ids are 404, never another project's row.
	if rec := jsonRequest(t, r, "GET", "/v1/inbound-sources/"+push.ID, otherKey, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign get: %d, want 404", rec.Code)
	}
	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+push.ID, otherKey, map[string]any{"enabled": false}, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign patch: %d, want 404", rec.Code)
	}

	// The token pushes mail through the one accept path, attributed to the
	// source, and stamps last_used_at.
	pushPath := "/v1/inbound-sources/" + push.ID + "/push"
	rec = pushRaw(t, r, pushPath, *push.Token, "first-push")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("push with source token: %d %s", rec.Code, rec.Body)
	}
	var accepted struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
		t.Fatalf("push response %q: %v", rec.Body, err)
	}
	var eventSource string
	if err := d.DB.QueryRow(ctx, `SELECT data->>'source' FROM events WHERE subject_id = $1 AND type = 'inbound.stored'`, accepted.ID).Scan(&eventSource); err != nil {
		t.Fatal(err)
	}
	if eventSource != push.ID {
		t.Fatalf("stored event source = %q, want the push source id %q", eventSource, push.ID)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/inbound/"+accepted.ID+"/raw", adminKey, nil, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "first-push") {
		t.Fatalf("raw round trip: %d %q", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "GET", "/v1/inbound-sources/"+push.ID, adminKey, nil, nil)
	if got := decodeSource(t, rec); got.LastUsedAt == nil {
		t.Fatalf("last_used_at after a push: %+v", got)
	}

	// Wrong token, another source's token, an API key and no header all
	// refuse before anything is stored.
	if rec := pushRaw(t, r, pushPath, *push.Token+"x", "wrong-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d, want 401", rec.Code)
	}
	if rec := pushRaw(t, r, pushPath, adminKey, "api-key-on-push"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("api key on push route: %d, want 401", rec.Code)
	}
	if rec := pushRaw(t, r, pushPath, "", "no-header"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d, want 401", rec.Code)
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", adminKey, map[string]any{"name": "second", "type": "push"}, nil)
	second := decodeSource(t, rec)
	if rec := pushRaw(t, r, pushPath, *second.Token, "foreign-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("second source's token on first source: %d, want 401", rec.Code)
	}

	// Disabling a source revokes its token until re-enabled.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+push.ID, adminKey, map[string]any{"enabled": false}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable push source: %d %s", rec.Code, rec.Body)
	}
	if rec := pushRaw(t, r, pushPath, *push.Token, "while-disabled"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("push while disabled: %d, want 401", rec.Code)
	}
	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+push.ID, adminKey, map[string]any{"enabled": true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("re-enable push source: %d %s", rec.Code, rec.Body)
	}

	// Rotation replaces the token at once.
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources/"+push.ID+"/rotate-token", adminKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate token: %d %s", rec.Code, rec.Body)
	}
	var rotated struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil || !strings.HasPrefix(rotated.Token, "ins_") || rotated.Token == *push.Token {
		t.Fatalf("rotated token response: %s", rec.Body)
	}
	if rec := pushRaw(t, r, pushPath, *push.Token, "old-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old token after rotation: %d, want 401", rec.Code)
	}
	if rec := pushRaw(t, r, pushPath, rotated.Token, "new-token"); rec.Code != http.StatusAccepted {
		t.Fatalf("new token after rotation: %d %s", rec.Code, rec.Body)
	}
	push.Token = &rotated.Token

	// Pushing through the classic API-key route still works and names the
	// generic push source.
	if rec := pushRaw(t, r, "/v1/inbound", adminKey, "legacy-push"); rec.Code != http.StatusAccepted {
		t.Fatalf("api-key push still works: %d %s", rec.Code, rec.Body)
	}

	// Deleting the source revokes its token immediately.
	rec = jsonRequest(t, r, "DELETE", "/v1/inbound-sources/"+push.ID, adminKey, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete push source: %d %s", rec.Code, rec.Body)
	}
	if rec := pushRaw(t, r, pushPath, *push.Token, "after-delete"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("push after delete: %d, want 401", rec.Code)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/inbound-sources/"+push.ID, adminKey, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted source: %d, want 404", rec.Code)
	}
}

func storedSourceCreds(t *testing.T, d Deps, sourceID string) store.InboundSourceCredentials {
	t.Helper()
	var sealed []byte
	if err := d.DB.QueryRow(context.Background(), `SELECT credentials_encrypted FROM inbound_sources WHERE id = $1`, sourceID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, err := secret.Open(d.SecretKey, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		t.Fatal(err)
	}
	return creds
}

// topic_arn is part of the ses source credentials contract: settable at
// create, merged (not blanked) by a PATCH that omits it, and readable
// back from the sealed blob the SNS endpoint enforces. SendGrid's
// webhook_username/webhook_password Basic Auth pair is likewise
// creatable, merge-preserved, clearable only as a pair, and refused
// unpaired on both create and PATCH.
func TestInboundSourceSESTopicARNAndSendGridBasicAuth(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	const topicARN = "arn:aws:sns:eu-west-1:123456789012:herald-inbound"
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "ses-src", "type": "ses",
		"credentials": map[string]any{
			"access_key_id": "AKIAEXAMPLE", "secret_access_key": "secret-example",
			"region": "eu-west-1", "topic_arn": topicARN,
		},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ses source with topic_arn: %d %s, want 201", rec.Code, rec.Body)
	}
	ses := decodeSource(t, rec)
	if !ses.CredentialsSet {
		t.Fatalf("ses source response: %+v, want credentials_set", ses)
	}
	if strings.Contains(rec.Body.String(), topicARN) || strings.Contains(rec.Body.String(), "secret-example") {
		t.Fatalf("create response leaked ses credentials: %s", rec.Body)
	}
	if creds := storedSourceCreds(t, d, ses.ID); creds.TopicARN != topicARN || creds.AccessKeyID != "AKIAEXAMPLE" || creds.Region != "eu-west-1" {
		t.Fatalf("stored ses credentials = %+v, want the submitted topic_arn/access key/region", creds)
	}

	// Rotating only the secret key merges onto the stored blob: the
	// topic pin and access key survive.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+ses.ID, key, map[string]any{
		"credentials": map[string]any{"secret_access_key": "rotated-secret"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch ses secret only: %d %s, want 200", rec.Code, rec.Body)
	}
	if creds := storedSourceCreds(t, d, ses.ID); creds.TopicARN != topicARN || creds.AccessKeyID != "AKIAEXAMPLE" || creds.SecretAccessKey != "rotated-secret" {
		t.Fatalf("ses credentials after secret-only patch = %+v, want topic_arn and access key kept", creds)
	}

	// The pin itself can be replaced.
	const otherTopicARN = "arn:aws:sns:eu-west-1:123456789012:other-topic"
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+ses.ID, key, map[string]any{
		"credentials": map[string]any{"topic_arn": otherTopicARN},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch ses topic_arn: %d %s, want 200", rec.Code, rec.Body)
	}
	if creds := storedSourceCreds(t, d, ses.ID); creds.TopicARN != otherTopicARN {
		t.Fatalf("ses topic_arn after patch = %q, want %q", creds.TopicARN, otherTopicARN)
	}

	// SendGrid: an unpaired Basic Auth half is refused at create.
	for name, creds := range map[string]map[string]any{
		"username-only": {"webhook_username": "sg-user"},
		"password-only": {"webhook_password": "sg-pass"},
	} {
		if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
			"name": "sg-" + name, "type": "sendgrid", "credentials": creds,
		}, nil); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_request" {
			t.Fatalf("sendgrid create %s: %d %s, want 400 invalid_request", name, rec.Code, rec.Body)
		}
	}
	rec = jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "sg-src", "type": "sendgrid",
		"credentials": map[string]any{"webhook_username": "sg-user", "webhook_password": "sg-pass"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sendgrid source with pair: %d %s, want 201", rec.Code, rec.Body)
	}
	sg := decodeSource(t, rec)
	if !sg.CredentialsSet || strings.Contains(rec.Body.String(), "sg-pass") {
		t.Fatalf("sendgrid create response: %+v body=%s, want credentials_set and no password leak", sg, rec.Body)
	}
	if creds := storedSourceCreds(t, d, sg.ID); creds.WebhookUsername != "sg-user" || creds.WebhookPassword != "sg-pass" {
		t.Fatalf("stored sendgrid credentials = %+v, want the submitted pair", creds)
	}

	// An empty-credentials PATCH keeps the pair; clearing one half is
	// refused; clearing both removes Basic Auth.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+sg.ID, key, map[string]any{"credentials": map[string]any{}}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch sendgrid empty credentials: %d %s, want 200", rec.Code, rec.Body)
	}
	if creds := storedSourceCreds(t, d, sg.ID); creds.WebhookUsername != "sg-user" || creds.WebhookPassword != "sg-pass" {
		t.Fatalf("sendgrid pair after empty patch = %+v, want kept", creds)
	}
	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+sg.ID, key, map[string]any{
		"credentials": map[string]any{"webhook_username": ""},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch sendgrid clearing username only: %d %s, want 400", rec.Code, rec.Body)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+sg.ID, key, map[string]any{
		"credentials": map[string]any{"webhook_username": "", "webhook_password": ""},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch sendgrid clearing pair: %d %s, want 200", rec.Code, rec.Body)
	}
	if creds := storedSourceCreds(t, d, sg.ID); creds.WebhookUsername != "" || creds.WebhookPassword != "" {
		t.Fatalf("sendgrid pair after clear patch = %+v, want both empty", creds)
	}
}

func TestInboundSourceValidationAndCredentials(t *testing.T) {
	d := deps(testdb.New(t))
	key := projectAndKey(t, d)
	r := New(d)

	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{"name": "x", "type": "pigeon"}, nil); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_request" {
		t.Fatalf("unknown type: %d %s, want 400 invalid_request", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "creds-push", "type": "push", "credentials": map[string]any{"password": "nope"},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("push source with credentials: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{"name": "mailbox", "type": "imap"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("imap without host: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox", "type": "imap", "host": "imap.example.com",
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("imap without username: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox", "type": "imap", "host": "imap.example.com", "username": "inbound@example.com",
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("imap without password: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox", "type": "imap", "host": "imap.example.com", "username": "inbound@example.com",
		"credentials": map[string]any{"password": ""},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("imap with empty password: %d %s, want 400", rec.Code, rec.Body)
	}
	// OAuth2 XOAUTH2 sign-in: the refresh-token trio replaces the password,
	// but a partial trio (or an unknown provider) is refused.
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox-oauth-partial", "type": "imap", "host": "imap.gmail.com", "username": "inbound@example.com",
		"credentials": map[string]any{"oauth_client_id": "cid", "oauth_refresh_token": "rt"},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("imap oauth without client secret: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox-oauth-badprovider", "type": "imap", "host": "imap.gmail.com", "username": "inbound@example.com",
		"credentials": map[string]any{"oauth_client_id": "cid", "oauth_client_secret": "sec", "oauth_refresh_token": "rt", "oauth_provider": "yahoo"},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("imap oauth with unknown provider: %d %s, want 400", rec.Code, rec.Body)
	}
	recOAuth := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox-oauth", "type": "imap", "host": "imap.gmail.com", "username": "inbound@example.com",
		"credentials": map[string]any{"oauth_client_id": "cid", "oauth_client_secret": "sec", "oauth_refresh_token": "rt-secret", "oauth_provider": "google"},
	}, nil)
	if recOAuth.Code != http.StatusCreated {
		t.Fatalf("create imap oauth source: %d %s, want 201", recOAuth.Code, recOAuth.Body)
	}
	if oauthSrc := decodeSource(t, recOAuth); !oauthSrc.CredentialsSet {
		t.Fatalf("imap oauth source response: %+v", oauthSrc)
	}
	if strings.Contains(recOAuth.Body.String(), "rt-secret") || strings.Contains(recOAuth.Body.String(), `"sec"`) {
		t.Fatalf("create response leaked OAuth2 secrets: %s", recOAuth.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{"name": "bad-domain", "type": "smtp", "domain_id": "dom_missing"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown domain_id: %d %s, want 400", rec.Code, rec.Body)
	}

	dom := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "example.com"}, nil)
	if dom.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", dom.Code, dom.Body)
	}
	var domain struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(dom.Body.Bytes(), &domain); err != nil || domain.ID == "" {
		t.Fatalf("domain response %q: %v", dom.Body, err)
	}

	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox", "type": "imap", "host": "imap.example.com", "port": 993,
		"username": "inbound@example.com", "domain_id": domain.ID,
		"credentials": map[string]any{"password": "s3cret-password"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create imap source: %d %s", rec.Code, rec.Body)
	}
	imap := decodeSource(t, rec)
	if !imap.CredentialsSet || imap.Token != nil || imap.DomainID == nil || *imap.DomainID != domain.ID {
		t.Fatalf("imap source response: %+v", imap)
	}
	if strings.Contains(rec.Body.String(), "s3cret-password") {
		t.Fatalf("create response leaked the mailbox password: %s", rec.Body)
	}
	// The password is sealed at rest, never stored in plaintext.
	var sealed []byte
	if err := d.DB.QueryRow(context.Background(), `SELECT credentials_encrypted FROM inbound_sources WHERE id = $1`, imap.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if len(sealed) == 0 || strings.Contains(string(sealed), "s3cret-password") {
		t.Fatalf("credentials not sealed at rest: %q", sealed)
	}

	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox", "type": "imap", "host": "imap.example.com", "username": "inbound@example.com",
		"credentials": map[string]any{"password": "another-password"},
	}, nil); rec.Code != http.StatusConflict || errorCode(t, rec) != "inbound_source_exists" {
		t.Fatalf("duplicate name: %d %s, want 409 inbound_source_exists", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+imap.ID, key, map[string]any{"type": "smtp"}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("changing type: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "POST", "/v1/inbound-sources/"+imap.ID+"/rotate-token", key, nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("rotate token on imap source: %d %s, want 400", rec.Code, rec.Body)
	}

	// Rotating credentials keeps them write-only; clearing domain_id with
	// an empty string unbinds the source.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+imap.ID, key, map[string]any{
		"domain_id": "", "credentials": map[string]any{"password": "new-password"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch imap source: %d %s", rec.Code, rec.Body)
	}
	patched := decodeSource(t, rec)
	if patched.DomainID != nil || !patched.CredentialsSet {
		t.Fatalf("patched source: %+v", patched)
	}
	if strings.Contains(rec.Body.String(), "new-password") {
		t.Fatalf("patch response leaked the new password: %s", rec.Body)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/inbound-sources/"+imap.ID, key, nil, nil); strings.Contains(rec.Body.String(), "new-password") || strings.Contains(rec.Body.String(), "s3cret-password") {
		t.Fatalf("get response leaked a password: %s", rec.Body)
	}

	// A PATCH that sends credentials without a password merges onto the
	// stored blob: the current password survives instead of being blanked.
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+imap.ID, key, map[string]any{
		"host": "imap2.example.com", "credentials": map[string]any{},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch imap source with empty credentials: %d %s", rec.Code, rec.Body)
	}
	if err := d.DB.QueryRow(context.Background(), `SELECT credentials_encrypted FROM inbound_sources WHERE id = $1`, imap.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	plain, err := secret.Open(d.SecretKey, sealed)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		t.Fatal(err)
	}
	if creds.Password != "new-password" {
		t.Fatalf("password after merge patch = %q, want the stored one kept", creds.Password)
	}
	// Blanking the username or password on an imap source is refused.
	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+imap.ID, key, map[string]any{"username": ""}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch imap username blank: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+imap.ID, key, map[string]any{
		"credentials": map[string]any{"password": ""},
	}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch imap password blank: %d %s, want 400", rec.Code, rec.Body)
	}
}
