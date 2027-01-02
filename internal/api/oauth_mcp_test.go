package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func doOAuthSessionJSON(t *testing.T, r http.Handler, method, path, sessTok, csrfTok string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessTok})
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfTok})
	req.Header.Set("X-Herald-CSRF", csrfTok)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestOAuth21MCPFlow(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	d := deps(pool)
	d.PublicURL = "https://mail.example.test"
	r := New(d)

	ctx := context.Background()
	ownerProj, _, _, err := st.CreateProject(ctx, "owner-ws", "Owner WS", []apikey.Scope{apikey.Admin}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.BootstrapUser(ctx, "OAuth Tester", "oauth@example.test", "$argon2id$v=19$m=65536,t=3,p=4$c2FsdHNhbHRzYWx0c2E$EB2MssPBeCv/v3QN98R4DliWEMKpTYuiPKhL57SZXck", ownerProj.ID)
	if err != nil {
		t.Fatal(err)
	}
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin}, store.EventActor{UserID: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMembership(ctx, proj.ID, u.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	sessTok, sessHash, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	csrfTok, csrfHash, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSession(ctx, u.ID, sessHash, csrfHash, time.Now().UTC().Add(sessionTTL), "127.0.0.1", "test"); err != nil {
		t.Fatal(err)
	}

	// 1. Unauthenticated /mcp returns 401 with RFC 9728 resource_metadata.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /mcp status = %d, want 401", rec.Code)
	}
	if www := rec.Header().Get("WWW-Authenticate"); !strings.Contains(www, `resource_metadata="https://mail.example.test/.well-known/oauth-protected-resource"`) {
		t.Fatalf("WWW-Authenticate missing resource_metadata: %q", www)
	}

	// 2. Well-known metadata endpoints.
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", p, w.Code, w.Body)
		}
	}

	// 3. DCR rejects non-loopback plain HTTP redirect URIs.
	badReg := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"Bad","redirect_uris":["http://evil.example/cb"]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(badReg, req)
	if badReg.Code != http.StatusBadRequest {
		t.Fatalf("bad DCR status = %d, want 400", badReg.Code)
	}

	// 4. Valid DCR with loopback HTTP callback.
	redirectURI := "http://127.0.0.1:4321/callback"
	regRec := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"Claude Code","redirect_uris":["`+redirectURI+`"]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(regRec, req)
	if regRec.Code != http.StatusCreated {
		t.Fatalf("DCR status = %d body=%s", regRec.Code, regRec.Body)
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(regRec.Body.Bytes(), &reg); err != nil || reg.ClientID == "" {
		t.Fatalf("DCR response invalid: %s", regRec.Body)
	}

	// 5. Authorize redirects to SPA consent screen.
	verifier := "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGH"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	authURL := "/oauth/authorize?response_type=code&client_id=" + url.QueryEscape(reg.ClientID) +
		"&redirect_uri=" + url.QueryEscape(redirectURI) +
		"&scope=read&state=xyz&code_challenge=" + url.QueryEscape(challenge) +
		"&code_challenge_method=S256"
	authRec := httptest.NewRecorder()
	r.ServeHTTP(authRec, httptest.NewRequest(http.MethodGet, authURL, nil))
	if authRec.Code != http.StatusFound || !strings.HasPrefix(authRec.Header().Get("Location"), "/oauth/consent?") {
		t.Fatalf("authorize status=%d loc=%q", authRec.Code, authRec.Header().Get("Location"))
	}

	// 6. Scope ceiling: viewer cannot approve emails:send.
	denyScope := doOAuthSessionJSON(t, r, http.MethodPost, "/v1/oauth/approve", sessTok, csrfTok, map[string]any{
		"client_id":             reg.ClientID,
		"redirect_uri":          redirectURI,
		"project_slug":          "acme",
		"scopes":                []string{"emails:send"},
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 "xyz",
	})
	if denyScope.Code != http.StatusForbidden {
		t.Fatalf("viewer approving emails:send status=%d body=%s", denyScope.Code, denyScope.Body)
	}

	// 7. Approve read scope.
	appRec := doOAuthSessionJSON(t, r, http.MethodPost, "/v1/oauth/approve", sessTok, csrfTok, map[string]any{
		"client_id":             reg.ClientID,
		"redirect_uri":          redirectURI,
		"project_slug":          "acme",
		"scopes":                []string{"read"},
		"code_challenge":        challenge,
		"code_challenge_method": "S256",
		"state":                 "xyz",
	})
	if appRec.Code != http.StatusOK {
		t.Fatalf("approve status=%d body=%s", appRec.Code, appRec.Body)
	}
	var appRes struct {
		RedirectTo string `json:"redirect_to"`
	}
	_ = json.Unmarshal(appRec.Body.Bytes(), &appRes)
	parsedRedir, err := url.Parse(appRes.RedirectTo)
	if err != nil {
		t.Fatal(err)
	}
	code := parsedRedir.Query().Get("code")
	if !strings.HasPrefix(code, "hmoc_") || parsedRedir.Query().Get("state") != "xyz" {
		t.Fatalf("unexpected redirect_to: %s", appRes.RedirectTo)
	}

	// 8. Wrong PKCE verifier fails without consuming? Note: ConsumeOAuthAuthCode consumes first,
	// so test wrong verifier on a second approved code.
	appRec2 := doOAuthSessionJSON(t, r, http.MethodPost, "/v1/oauth/approve", sessTok, csrfTok, map[string]any{
		"client_id": reg.ClientID, "redirect_uri": redirectURI, "project_slug": "acme",
		"scopes": []string{"read"}, "code_challenge": challenge, "code_challenge_method": "S256",
	})
	var appRes2 struct {
		RedirectTo string `json:"redirect_to"`
	}
	_ = json.Unmarshal(appRec2.Body.Bytes(), &appRes2)
	u2, _ := url.Parse(appRes2.RedirectTo)
	badForm := url.Values{
		"grant_type": {"authorization_code"}, "code": {u2.Query().Get("code")},
		"client_id": {reg.ClientID}, "redirect_uri": {redirectURI},
		"code_verifier": {"WRONG_VERIFIER_01234567890123456789012345678901234"},
	}
	badTok := httptest.NewRecorder()
	treq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(badForm.Encode()))
	treq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(badTok, treq)
	if badTok.Code != http.StatusBadRequest {
		t.Fatalf("bad PKCE status=%d body=%s", badTok.Code, badTok.Body)
	}

	// 9. Exchange valid code for access + refresh tokens.
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"client_id": {reg.ClientID}, "redirect_uri": {redirectURI}, "code_verifier": {verifier},
	}
	tokRec := httptest.NewRecorder()
	treq = httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	treq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(tokRec, treq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("token status=%d body=%s", tokRec.Code, tokRec.Body)
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tok)
	if !strings.HasPrefix(tok.AccessToken, "hmoa_") || !strings.HasPrefix(tok.RefreshToken, "hmor_") {
		t.Fatalf("unexpected token prefixes: %s", tokRec.Body)
	}

	// 10. Use OAuth bearer token against /mcp JSON-RPC initialize & ping.
	mcpRec := httptest.NewRecorder()
	mreq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	mreq.Header.Set("Content-Type", "application/json")
	mreq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	r.ServeHTTP(mcpRec, mreq)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("/mcp with oauth token status=%d body=%s", mcpRec.Code, mcpRec.Body)
	}

	// 11. List grants shows the active grant.
	grantsRec := doOAuthSessionJSON(t, r, http.MethodGet, "/v1/oauth/grants", sessTok, csrfTok, nil)
	if grantsRec.Code != http.StatusOK {
		t.Fatalf("list grants status=%d body=%s", grantsRec.Code, grantsRec.Body)
	}
	var grants struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(grantsRec.Body.Bytes(), &grants)
	if len(grants.Data) != 1 {
		t.Fatalf("grants count=%d, want 1", len(grants.Data))
	}

	// 12. Refresh token rotation revokes previous access/refresh token.
	refForm := url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID},
	}
	refRec := httptest.NewRecorder()
	rreq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
	rreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(refRec, rreq)
	if refRec.Code != http.StatusOK {
		t.Fatalf("refresh status=%d body=%s", refRec.Code, refRec.Body)
	}
	var tok2 struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(refRec.Body.Bytes(), &tok2)
	oldUse := httptest.NewRecorder()
	oreq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	oreq.Header.Set("Content-Type", "application/json")
	oreq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	r.ServeHTTP(oldUse, oreq)
	if oldUse.Code != http.StatusUnauthorized {
		t.Fatalf("old rotated access token status=%d, want 401", oldUse.Code)
	}

	// 13. Replaying consumed authorization code revokes rotated child token too.
	replayRec := httptest.NewRecorder()
	rpreq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	rpreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(replayRec, rpreq)
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("replay status=%d, want 400", replayRec.Code)
	}
	afterReplay := httptest.NewRecorder()
	areq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
	areq.Header.Set("Content-Type", "application/json")
	areq.Header.Set("Authorization", "Bearer "+tok2.AccessToken)
	r.ServeHTTP(afterReplay, areq)
	if afterReplay.Code != http.StatusUnauthorized {
		t.Fatalf("token after code replay status=%d, want 401", afterReplay.Code)
	}

	// 14. Grant revocation returns 204 on a fresh active grant.
	appRec3 := doOAuthSessionJSON(t, r, http.MethodPost, "/v1/oauth/approve", sessTok, csrfTok, map[string]any{
		"client_id": reg.ClientID, "redirect_uri": redirectURI, "project_slug": "acme",
		"scopes": []string{"read"}, "code_challenge": challenge, "code_challenge_method": "S256",
	})
	var appRes3 struct {
		RedirectTo string `json:"redirect_to"`
	}
	_ = json.Unmarshal(appRec3.Body.Bytes(), &appRes3)
	u3, _ := url.Parse(appRes3.RedirectTo)
	form3 := url.Values{
		"grant_type": {"authorization_code"}, "code": {u3.Query().Get("code")},
		"client_id": {reg.ClientID}, "redirect_uri": {redirectURI}, "code_verifier": {verifier},
	}
	tokRec3 := httptest.NewRecorder()
	treq3 := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form3.Encode()))
	treq3.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(tokRec3, treq3)
	g3 := doOAuthSessionJSON(t, r, http.MethodGet, "/v1/oauth/grants", sessTok, csrfTok, nil)
	var gl3 struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(g3.Body.Bytes(), &gl3)
	if len(gl3.Data) != 1 {
		t.Fatalf("expected 1 active grant before revoke, got %d", len(gl3.Data))
	}
	delRec := doOAuthSessionJSON(t, r, http.MethodDelete, "/v1/oauth/grants/"+gl3.Data[0].ID, sessTok, csrfTok, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("revoke grant status=%d body=%s", delRec.Code, delRec.Body)
	}
}
