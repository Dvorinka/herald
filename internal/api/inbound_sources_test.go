package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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

	dom := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "inbound.example.com"}, nil)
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

func sealSourceCreds(t *testing.T, key secret.Key, creds store.InboundSourceCredentials) []byte {
	t.Helper()
	plain, err := creds.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secret.Seal(key, plain)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func openSourceCreds(t *testing.T, key secret.Key, src store.InboundSource) store.InboundSourceCredentials {
	t.Helper()
	plain, err := secret.Open(key, src.CredentialsEncrypted)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := store.UnmarshalInboundSourceCredentials(plain)
	if err != nil {
		t.Fatal(err)
	}
	return creds
}

// A name-only PATCH must not write the credential blob or bump
// cred_version: a poller rotation that landed just before the PATCH
// (here simulated by the store-side rotation write) survives it
// byte-for-byte.
func TestInboundSourceNameOnlyPatchLeavesRotatedCredentials(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	project, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox", "type": "imap", "host": "imap.gmail.com", "username": "inbound@example.com",
		"credentials": map[string]any{"oauth_client_id": "cid", "oauth_client_secret": "sec", "oauth_refresh_token": "rt-old", "oauth_provider": "google"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create imap oauth source: %d %s", rec.Code, rec.Body)
	}
	src := decodeSource(t, rec)

	// The poller rotates the refresh token between our creates.
	rotated := sealSourceCreds(t, d.SecretKey, store.InboundSourceCredentials{
		OAuthClientID: "cid", OAuthClientSecret: "sec", OAuthRefreshToken: "rt-rotated", OAuthProvider: "google",
	})
	if err := d.Store.UpdateInboundSourceCredentials(ctx, src.ID, rotated); err != nil {
		t.Fatal(err)
	}
	before, err := d.Store.GetInboundSource(ctx, project.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}

	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{"name": "renamed"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("name-only patch: %d %s", rec.Code, rec.Body)
	}
	after, err := d.Store.GetInboundSource(ctx, project.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Name != "renamed" {
		t.Fatalf("name after patch = %q, want renamed", after.Name)
	}
	if after.CredVersion != before.CredVersion {
		t.Fatalf("cred_version moved on a name-only patch: %d -> %d", before.CredVersion, after.CredVersion)
	}
	if string(after.CredentialsEncrypted) != string(before.CredentialsEncrypted) {
		t.Fatal("name-only patch rewrote the credential blob")
	}
	if creds := openSourceCreds(t, d.SecretKey, after); creds.OAuthRefreshToken != "rt-rotated" {
		t.Fatalf("refresh token after name-only patch = %q, want the rotated one", creds.OAuthRefreshToken)
	}
}

// A credential PATCH whose read goes stale mid-request (a poller
// rotation lands while the handler is resolving domain_id — here the
// domains table is locked so the handler provably read the pre-
// rotation row first) must fence out, re-read, and merge onto the
// rotated blob instead of clobbering it.
func TestInboundSourceCredentialPatchRetriesAfterConcurrentRotation(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	project, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	dom := jsonRequest(t, r, "POST", "/v1/domains", key, map[string]any{"name": "inbound.example.com"}, nil)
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
		"name": "mailbox", "type": "imap", "host": "imap.gmail.com", "username": "inbound@example.com", "domain_id": domain.ID,
		"credentials": map[string]any{"oauth_client_id": "cid", "oauth_client_secret": "sec", "oauth_refresh_token": "rt-old", "oauth_provider": "google"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create imap oauth source: %d %s", rec.Code, rec.Body)
	}
	src := decodeSource(t, rec)

	// Hold an exclusive lock on domains (the handler's domain_id
	// resolution blocks on it after reading the source row) and, in
	// the same transaction, rotate the refresh token + bump
	// cred_version. The rotation stays invisible until commit.
	tx, err := d.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `LOCK TABLE domains IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	rotated := sealSourceCreds(t, d.SecretKey, store.InboundSourceCredentials{
		OAuthClientID: "cid", OAuthClientSecret: "sec", OAuthRefreshToken: "rt-rotated", OAuthProvider: "google",
	})
	if _, err := tx.Exec(ctx, `UPDATE inbound_sources SET credentials_encrypted = $1, cred_version = cred_version + 1, updated_at = now() WHERE id = $2`, rotated, src.ID); err != nil {
		t.Fatal(err)
	}

	body, err := json.Marshal(map[string]any{
		"name": "patched", "domain_id": domain.ID,
		"credentials": map[string]any{"password": "patched-password"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resultCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest("PATCH", "/v1/inbound-sources/"+src.ID, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		resultCh <- rec
	}()
	// Let the handler read the pre-rotation row and block on the
	// domains lock before the rotation becomes visible.
	time.Sleep(500 * time.Millisecond)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var patchRec *httptest.ResponseRecorder
	select {
	case patchRec = <-resultCh:
	case <-time.After(10 * time.Second):
		t.Fatal("credential patch did not finish after the rotation committed")
	}
	if patchRec.Code != http.StatusOK {
		t.Fatalf("credential patch after concurrent rotation: %d %s, want 200 (merged on retry)", patchRec.Code, patchRec.Body)
	}
	after, err := d.Store.GetInboundSource(ctx, project.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	creds := openSourceCreds(t, d.SecretKey, after)
	if creds.OAuthRefreshToken != "rt-rotated" {
		t.Fatalf("refresh token = %q, want the concurrently rotated one preserved", creds.OAuthRefreshToken)
	}
	if creds.Password != "patched-password" {
		t.Fatalf("password = %q, want the patched one applied on retry", creds.Password)
	}
	if after.Name != "patched" {
		t.Fatalf("name = %q, want patched", after.Name)
	}
}

// Concurrent host-only and credential-only PATCHes must serialise
// under the inbound_sources row lock: neither may revert the other's
// change with a stale read, and the credential patch merges onto the
// current blob instead of clobbering it. A trailing name-only PATCH
// still leaves the blob and cred_version byte-identical.
func TestInboundSourceConcurrentHostAndCredentialPatchesSerialize(t *testing.T) {
	d := deps(testdb.New(t))
	ctx := context.Background()
	project, _, key, err := d.Store.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	rec := jsonRequest(t, r, "POST", "/v1/inbound-sources", key, map[string]any{
		"name": "mailbox", "type": "imap", "host": "imap.example.com", "username": "inbound@example.com",
		"credentials": map[string]any{"oauth_client_id": "cid", "oauth_client_secret": "sec", "oauth_refresh_token": "rt-old", "oauth_provider": "google"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create imap oauth source: %d %s", rec.Code, rec.Body)
	}
	src := decodeSource(t, rec)
	initial, err := d.Store.GetInboundSource(ctx, project.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}

	patch := func(body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest("PATCH", "/v1/inbound-sources/"+src.ID, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	const iterations = 5
	for i := range iterations {
		host := fmt.Sprintf("imap%d.example.com", i+2)
		password := fmt.Sprintf("patched-password-%d", i)
		hostBody, err := json.Marshal(map[string]any{"host": host})
		if err != nil {
			t.Fatal(err)
		}
		credBody, err := json.Marshal(map[string]any{"credentials": map[string]any{"password": password}})
		if err != nil {
			t.Fatal(err)
		}
		results := make([]*httptest.ResponseRecorder, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			results[0] = patch(hostBody)
		}()
		go func() {
			defer wg.Done()
			results[1] = patch(credBody)
		}()
		wg.Wait()
		for j, rec := range results {
			if rec.Code != http.StatusOK {
				t.Fatalf("iteration %d patch %d: %d %s, want 200", i, j, rec.Code, rec.Body)
			}
		}
		after, err := d.Store.GetInboundSource(ctx, project.ID, src.ID)
		if err != nil {
			t.Fatal(err)
		}
		if after.Host == nil || *after.Host != host {
			t.Fatalf("iteration %d: host = %v, want %q (a concurrent patch reverted it)", i, after.Host, host)
		}
		creds := openSourceCreds(t, d.SecretKey, after)
		if creds.Password != password {
			t.Fatalf("iteration %d: password = %q, want %q", i, creds.Password, password)
		}
		if creds.OAuthRefreshToken != "rt-old" {
			t.Fatalf("iteration %d: refresh token = %q, want the stored one preserved", i, creds.OAuthRefreshToken)
		}
		if want := initial.CredVersion + int64(i+1); after.CredVersion != want {
			t.Fatalf("iteration %d: cred_version = %d, want %d (only credential patches bump it)", i, after.CredVersion, want)
		}
	}

	// Name-only PATCH after the concurrent rounds: blob and version
	// byte-identical.
	before, err := d.Store.GetInboundSource(ctx, project.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec = jsonRequest(t, r, "PATCH", "/v1/inbound-sources/"+src.ID, key, map[string]any{"name": "renamed"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("name-only patch: %d %s", rec.Code, rec.Body)
	}
	after, err := d.Store.GetInboundSource(ctx, project.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Name != "renamed" {
		t.Fatalf("name after patch = %q, want renamed", after.Name)
	}
	if after.CredVersion != before.CredVersion {
		t.Fatalf("cred_version moved on a name-only patch: %d -> %d", before.CredVersion, after.CredVersion)
	}
	if string(after.CredentialsEncrypted) != string(before.CredentialsEncrypted) {
		t.Fatal("name-only patch rewrote the credential blob")
	}
}
