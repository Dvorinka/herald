package api

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/oidc"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

const testOIDCClientID = "herald-test"
const testOIDCSecret = "test-client-secret"

// fakeIssuer is a minimal OIDC provider for tests: discovery, JWKS, and a
// token endpoint that checks the PKCE verifier against the challenge the
// login redirect carried, then mints an RS256 id_token from claims the
// test overrides.
type fakeIssuer struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	kid    string
	nonce  string
	chal   string
	signOK bool // false: sign with an unrelated key (bad-signature case)

	overrides  map[string]any
	tokenCalls int
	lastForm   url.Values
}

func newFakeIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIssuer{key: key, kid: "test-key-1", signOK: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issuer":"` + f.srv.URL + `","authorization_endpoint":"` + f.srv.URL + `/authorize","token_endpoint":"` + f.srv.URL + `/token","jwks_uri":"` + f.srv.URL + `/jwks"}`))
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		pub := f.key.PublicKey
		eBytes := big.NewInt(int64(pub.E)).Bytes()
		doc, _ := json.Marshal(map[string]any{"keys": []map[string]any{{
			"kid": f.kid, "kty": "RSA", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(eBytes),
		}}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(doc)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		f.tokenCalls++
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		f.lastForm = r.Form
		if r.Form.Get("client_secret") != testOIDCSecret {
			http.Error(w, "bad secret", http.StatusBadRequest)
			return
		}
		if r.Form.Get("grant_type") != "authorization_code" {
			http.Error(w, "bad grant", http.StatusBadRequest)
			return
		}
		verifier := r.Form.Get("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		if verifier == "" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.chal {
			http.Error(w, "bad verifier", http.StatusBadRequest)
			return
		}
		claims := map[string]any{
			"iss":            f.srv.URL,
			"aud":            testOIDCClientID,
			"sub":            "subject-1",
			"exp":            time.Now().Add(5 * time.Minute).Unix(),
			"iat":            time.Now().Unix(),
			"nonce":          f.nonce,
			"email":          "new@example.com",
			"email_verified": true,
			"name":           "New Person",
		}
		for k, v := range f.overrides {
			if v == nil {
				delete(claims, k)
			} else {
				claims[k] = v
			}
		}
		tok := f.mint(t, claims)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id_token":"` + tok + `","token_type":"Bearer"}`))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIssuer) mint(t *testing.T, claims map[string]any) string {
	t.Helper()
	head, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": f.kid})
	payload, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(head) + "." + base64.RawURLEncoding.EncodeToString(payload)
	sum := sha256.Sum256([]byte(input))
	signKey := f.key
	if !f.signOK {
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		signKey = other
	}
	sig, err := rsa.SignPKCS1v15(rand.Reader, signKey, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func oidcDeps(t *testing.T, f *fakeIssuer) (Deps, http.Handler) {
	t.Helper()
	d := deps(testdb.New(t))
	d.OIDC = oidc.Config{
		Issuer:       f.srv.URL,
		ClientID:     testOIDCClientID,
		ClientSecret: testOIDCSecret,
		RedirectURI:  "http://herald.test/v1/auth/oidc/callback",
	}
	return d, New(d)
}

// startOIDCLogin drives GET login and returns the parsed authorize URL and
// the flow cookies herald planted, wired into the fake issuer.
func startOIDCLogin(t *testing.T, r http.Handler, f *fakeIssuer, path string) (*url.URL, []*http.Cookie) {
	t.Helper()
	return startOIDCLoginWithCookies(t, r, f, path, nil)
}

func startOIDCLoginWithCookies(t *testing.T, r http.Handler, f *fakeIssuer, path string, extra []*http.Cookie) (*url.URL, []*http.Cookie) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	for _, c := range extra {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("oidc login: %d %s", rec.Code, rec.Body)
	}
	loc := rec.Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("oidc login Location %q: %v", loc, err)
	}
	if u.Scheme+"://"+u.Host != f.srv.URL {
		t.Fatalf("oidc login redirect %q, want issuer %s", loc, f.srv.URL)
	}
	q := u.Query()
	f.nonce = q.Get("nonce")
	f.chal = q.Get("code_challenge")
	return u, rec.Result().Cookies()
}

func doOIDCCallback(t *testing.T, r http.Handler, cookies []*http.Cookie, state string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "/v1/auth/oidc/callback?code=test-code&state="+url.QueryEscape(state), nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func assertOIDCRefused(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login?error=oidc_failed" {
		t.Fatalf("callback refusal: %d Location %q, want 302 /login?error=oidc_failed (body %s)", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	if s := sessionCookie(t, rec); s != "" {
		t.Fatalf("refused callback still set a session cookie %q", s)
	}
}

func TestOIDCDisabledConfigAndLogin404(t *testing.T) {
	r := New(deps(testdb.New(t))) // zero OIDC config: disabled

	rec, out, _ := doJSON(t, r, "GET", "/v1/auth/oidc/config", "", nil)
	if rec.Code != http.StatusOK || out["enabled"] != false {
		t.Fatalf("oidc config (disabled): %d %v, want 200 enabled=false", rec.Code, out)
	}
	if rec, _, eb := doJSON(t, r, "GET", "/v1/auth/oidc/login", "", nil); rec.Code != http.StatusNotFound || eb.Error.Code != "not_found" {
		t.Fatalf("oidc login (disabled): %d %s, want 404 not_found", rec.Code, rec.Body)
	}
	req := httptest.NewRequest("GET", "/v1/auth/oidc/callback?code=x&state=y", nil)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusNotFound {
		t.Fatalf("oidc callback (disabled): %d %s, want 404", rec2.Code, rec2.Body)
	}
}

func TestOIDCLoginRedirectsWithPKCE(t *testing.T) {
	f := newFakeIssuer(t)
	_, r := oidcDeps(t, f)

	rec, out, _ := doJSON(t, r, "GET", "/v1/auth/oidc/config", "", nil)
	if rec.Code != http.StatusOK || out["enabled"] != true {
		t.Fatalf("oidc config (enabled): %d %v, want 200 enabled=true", rec.Code, out)
	}

	u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login?next=/p/acme/emails")
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != testOIDCClientID {
		t.Fatalf("authorize params: %v", q)
	}
	if q.Get("redirect_uri") != "http://herald.test/v1/auth/oidc/callback" {
		t.Fatalf("redirect_uri: %q", q.Get("redirect_uri"))
	}
	if q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" {
		t.Fatalf("authorize missing state/nonce/challenge: %v", q)
	}
	if q.Get("code_challenge_method") != "S256" {
		t.Fatalf("code_challenge_method: %q, want S256", q.Get("code_challenge_method"))
	}
	if !strings.Contains(q.Get("scope"), "openid") {
		t.Fatalf("scope: %q", q.Get("scope"))
	}
	for _, name := range []string{oidcStateCookie, oidcNonceCookie, oidcVerifierCookie} {
		found := false
		for _, ck := range cookies {
			if ck.Name == name {
				found = true
				if !ck.HttpOnly || ck.Value == "" {
					t.Fatalf("flow cookie %s: HttpOnly=%v value=%q", name, ck.HttpOnly, ck.Value)
				}
			}
		}
		if !found {
			t.Fatalf("login did not set flow cookie %s (cookies %v)", name, cookies)
		}
	}
}

func TestOIDCCallbackCreatesUserAndSession(t *testing.T) {
	f := newFakeIssuer(t)
	d, r := oidcDeps(t, f)

	u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login?next=/p/acme/emails")
	rec := doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/p/acme/emails" {
		t.Fatalf("callback: %d Location %q (body %s)", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	// The token exchange carried the PKCE verifier matching the challenge.
	verifier := f.lastForm.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	if verifier == "" || base64.RawURLEncoding.EncodeToString(sum[:]) != u.Query().Get("code_challenge") {
		t.Fatalf("PKCE verifier %q does not match challenge %q", verifier, u.Query().Get("code_challenge"))
	}
	if f.lastForm.Get("redirect_uri") != "http://herald.test/v1/auth/oidc/callback" {
		t.Fatalf("token redirect_uri: %q", f.lastForm.Get("redirect_uri"))
	}

	sess := sessionCookie(t, rec)
	csrf := csrfCookie(t, rec)
	if sess == "" || csrf == "" {
		t.Fatalf("callback cookies: session %q csrf %q", sess, csrf)
	}
	meRec, me, _ := doSession(t, r, "GET", "/v1/me", sess, csrf, nil)
	if meRec.Code != http.StatusOK {
		t.Fatalf("me after oidc sign-in: %d %s", meRec.Code, meRec.Body)
	}
	user, _ := me["user"].(map[string]any)
	if user["email"] != "new@example.com" || user["name"] != "New Person" {
		t.Fatalf("oidc user: %v", user)
	}
	// The created account has no usable local password.
	stored, err := d.Store.UserByEmail(context.Background(), "new@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if stored.PasswordHash == "" || checkPassword("password123456", stored.PasswordHash) {
		t.Fatal("oidc-created user has a usable password hash")
	}
	if user["id"] != stored.ID {
		t.Fatal("session user is not the created user")
	}
}

func TestOIDCCallbackLinksExistingUser(t *testing.T) {
	f := newFakeIssuer(t)
	f.overrides = map[string]any{"email": "sam@example.com", "name": "Sam Ortiz"}
	d, r := oidcDeps(t, f)

	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	bootID := me["user"].(map[string]any)["id"]
	bootIDStr, _ := bootID.(string)
	sessionCookies := []*http.Cookie{
		{Name: "herald_session", Value: sessionCookie(t, boot)},
		{Name: "herald_csrf", Value: csrfCookie(t, boot)},
	}

	// Unauthenticated OIDC with an existing email is REFUSED: email alone
	// never links (a reassigned email must not take over the account).
	u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
	rec := doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	assertOIDCRefused(t, rec)
	if _, err := d.Store.UserByOIDCIdentity(context.Background(), f.srv.URL, "subject-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unauthenticated callback bound subject: err=%v want ErrNotFound", err)
	}
	// ?link=1 without a session is 401 unauthorized.
	if rec, eb := do(t, r, "GET", "/v1/auth/oidc/login?link=1", nil); rec.Code != http.StatusUnauthorized || eb.Error.Code != "unauthorized" {
		t.Fatalf("unauthenticated link login: %d %q, want 401 unauthorized", rec.Code, eb.Error.Code)
	}

	// Authenticated ?link=1 binds the subject and signs in as that user.
	u, cookies = startOIDCLoginWithCookies(t, r, f, "/v1/auth/oidc/login?link=1", sessionCookies)
	foundLink := ""
	for _, c := range cookies {
		if c.Name == oidcLinkCookie {
			foundLink = c.Value
		}
	}
	if wantLink := u.Query().Get("state") + ":" + bootIDStr; foundLink != wantLink {
		t.Fatalf("link cookie %q, want state-bound %q", foundLink, wantLink)
	}
	allCookies := append(append([]*http.Cookie{}, cookies...), sessionCookies...)
	rec = doOIDCCallback(t, r, allCookies, u.Query().Get("state"))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("callback link: %d Location %q", rec.Code, rec.Header().Get("Location"))
	}
	sess, csrf := sessionCookie(t, rec), csrfCookie(t, rec)
	meRec, me2, _ := doSession(t, r, "GET", "/v1/me", sess, csrf, nil)
	if meRec.Code != http.StatusOK || me2["user"].(map[string]any)["id"] != bootID {
		t.Fatalf("linked me: %d %s (want bootstrap user %v)", meRec.Code, meRec.Body, bootID)
	}
	// Still exactly one account for that email: linking, not duplicating.
	u2, err := d.Store.UserByEmail(context.Background(), "sam@example.com")
	if err != nil || u2.ID != bootIDStr {
		t.Fatalf("linked store user: %+v err %v", u2, err)
	}

	// Once bound, a second subject presenting the same (reassigned)
	// email is REFUSED — unauthenticated, and also via an authenticated
	// link attempt (one subject per user+issuer).
	f.overrides = map[string]any{"sub": "subject-2", "email": "sam@example.com", "name": "Sam Ortiz"}
	u, cookies = startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
	rec = doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	assertOIDCRefused(t, rec)
	u, cookies = startOIDCLoginWithCookies(t, r, f, "/v1/auth/oidc/login?link=1", sessionCookies)
	allCookies = append(append([]*http.Cookie{}, cookies...), sessionCookies...)
	rec = doOIDCCallback(t, r, allCookies, u.Query().Get("state"))
	assertOIDCRefused(t, rec)

	// The originally bound subject still signs in as the bootstrap user.
	f.overrides = map[string]any{"sub": "subject-1", "email": "sam@example.com", "name": "Sam Ortiz"}
	u, cookies = startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
	rec = doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("bound subject relogin: %d Location %q", rec.Code, rec.Header().Get("Location"))
	}
	sess, csrf = sessionCookie(t, rec), csrfCookie(t, rec)
	meRec, me2, _ = doSession(t, r, "GET", "/v1/me", sess, csrf, nil)
	if meRec.Code != http.StatusOK || me2["user"].(map[string]any)["id"] != bootID {
		t.Fatalf("bound subject me: %d %s (want bootstrap user %v)", meRec.Code, meRec.Body, bootID)
	}
}

func TestOIDCCallbackRejectsUnverifiedEmail(t *testing.T) {
	f := newFakeIssuer(t)
	f.overrides = map[string]any{"email_verified": false}
	d, r := oidcDeps(t, f)

	u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
	rec := doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	assertOIDCRefused(t, rec)
	if _, err := d.Store.UserByEmail(context.Background(), "new@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unverified email created/found a user: err %v", err)
	}
}

func TestOIDCCallbackRejectsBadSignature(t *testing.T) {
	f := newFakeIssuer(t)
	f.signOK = false
	d, r := oidcDeps(t, f)

	u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
	rec := doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	assertOIDCRefused(t, rec)
	if _, err := d.Store.UserByEmail(context.Background(), "new@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bad-signature token created a user: err %v", err)
	}
}

func TestOIDCCallbackRejectsWrongAudience(t *testing.T) {
	f := newFakeIssuer(t)
	f.overrides = map[string]any{"aud": "someone-else"}
	d, r := oidcDeps(t, f)

	u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
	rec := doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	assertOIDCRefused(t, rec)
	if _, err := d.Store.UserByEmail(context.Background(), "new@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("wrong-audience token created a user: err %v", err)
	}
}

func TestOIDCCallbackRejectsWrongIssuer(t *testing.T) {
	f := newFakeIssuer(t)
	f.overrides = map[string]any{"iss": "https://evil.example"}
	d, r := oidcDeps(t, f)

	u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
	rec := doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	assertOIDCRefused(t, rec)
	if _, err := d.Store.UserByEmail(context.Background(), "new@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("wrong-issuer token created a user: err %v", err)
	}
}

func TestOIDCCallbackRejectsStateMismatch(t *testing.T) {
	f := newFakeIssuer(t)
	_, r := oidcDeps(t, f)

	_, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
	rec := doOIDCCallback(t, r, cookies, "forged-state")
	assertOIDCRefused(t, rec)
	if f.tokenCalls != 0 {
		t.Fatalf("state mismatch still reached the token endpoint (%d calls)", f.tokenCalls)
	}
}

func TestOIDCCallbackRejectsBadNext(t *testing.T) {
	f := newFakeIssuer(t)
	_, r := oidcDeps(t, f)

	u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login?next=https://evil.example/phish")
	rec := doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("off-origin next: %d Location %q, want /", rec.Code, rec.Header().Get("Location"))
	}
}

func TestOIDCSubjectBindingSurvivesEmailReassignment(t *testing.T) {
	f := newFakeIssuer(t)
	f.overrides = map[string]any{"email": "first@example.com", "name": "First"}
	pool := testdb.New(t)
	d := deps(pool)
	d.OIDC = oidc.Config{Issuer: f.srv.URL, ClientID: testOIDCClientID, ClientSecret: testOIDCSecret, RedirectURI: "http://herald.test/v1/auth/oidc/callback"}
	r := New(d)

	login := func() *httptest.ResponseRecorder {
		u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
		return doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	}
	rec := login()
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("first login: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	first, err := d.Store.UserByEmail(context.Background(), "first@example.com")
	if err != nil {
		t.Fatal(err)
	}
	// The IdP reassigns first@example.com to a brand-new person —
	// represented here by an existing local account with that email
	// changing hands is impossible, so instead: subject-1 now presents
	// an email belonging to an existing second account. The bound
	// subject must still land on the FIRST account.
	second, err := d.Store.CreateOIDCUser(context.Background(), "Second", "second@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	f.overrides = map[string]any{"email": "second@example.com", "name": "Second"}
	rec = login()
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("second login: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	sess, csrf := sessionCookie(t, rec), csrfCookie(t, rec)
	meRec, me, _ := doSession(t, r, "GET", "/v1/me", sess, csrf, nil)
	if meRec.Code != http.StatusOK {
		t.Fatalf("me: %d %s", meRec.Code, meRec.Body)
	}
	user, _ := me["user"].(map[string]any)
	if user["id"] != first.ID {
		t.Fatalf("bound subject landed on %v, want first account %s (second %s)", user["id"], first.ID, second.ID)
	}
	// Durable audit record for the sign-ins.
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_records WHERE action = 'oidc.login' AND actor_id = $1`, first.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("oidc.login audit records for first user: %d want 2", n)
	}
}

func TestOIDCGroupRoleSyncAndAuditDetails(t *testing.T) {
	f := newFakeIssuer(t)
	f.overrides = map[string]any{
		"email": "sam@example.com", "name": "Sam Ortiz",
		"groups": []any{"eng", 42, "ops"},
	}
	pool := testdb.New(t)
	d := deps(pool)
	d.OIDC = oidc.Config{
		Issuer: f.srv.URL, ClientID: testOIDCClientID, ClientSecret: testOIDCSecret,
		RedirectURI:  "http://herald.test/v1/auth/oidc/callback",
		GroupRoleMap: map[string]string{"eng": "developer", "ops": "viewer"},
	}
	proj, _, _, err := d.Store.CreateProject(context.Background(), "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)
	ctx := context.Background()
	bootUser, err := d.Store.CreateOIDCUser(ctx, "Sam Ortiz", "sam@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	bootID := bootUser.ID
	if err := d.Store.AddMembership(ctx, proj.ID, bootID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.BindOIDCIdentity(ctx, bootID, f.srv.URL, "subject-1", "sam@example.com"); err != nil {
		t.Fatal(err)
	}
	if role, err := d.Store.MembershipRole(ctx, proj.ID, bootID); err != nil || role != "owner" {
		t.Fatalf("pre-login role: %q err=%v", role, err)
	}

	login := func() *httptest.ResponseRecorder {
		u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
		return doOIDCCallback(t, r, cookies, u.Query().Get("state"))
	}
	rec := login()
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("callback: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	// Sole owner is NOT demoted by group sync (ErrLastOwner is a skipped
	// sync, not a failed login); the highest matched group would have
	// been developer.
	if role, err := d.Store.MembershipRole(ctx, proj.ID, bootID); err != nil || role != "owner" {
		t.Fatalf("sole owner role after sync: %q err=%v want owner preserved", role, err)
	}
	var details []byte
	if err := pool.QueryRow(ctx, `SELECT details FROM audit_records WHERE action = 'oidc.login' AND actor_id = $1 ORDER BY seq ASC LIMIT 1`, bootID).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(details), `"developer"`) {
		t.Fatalf("audit details %s want mapped role", details)
	}

	// With a second owner the same sync lands: developer (highest of
	// developer > viewer).
	second, err := d.Store.CreateOIDCUser(ctx, "Second", "second@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddMembership(ctx, proj.ID, second.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	rec = login()
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("second callback: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if role, err := d.Store.MembershipRole(ctx, proj.ID, bootID); err != nil || role != "developer" {
		t.Fatalf("synced role with second owner: %q err=%v want developer", role, err)
	}

	// A membership removed after the sync listing is NOT resurrected:
	// SyncMembershipRole is update-only (ErrNotFound), and a further
	// login (which lists no memberships for the user) also recreates
	// nothing.
	if err := d.Store.RemoveMember(ctx, proj.ID, bootID, "sam@example.com", store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.SyncMembershipRole(ctx, proj.ID, bootID, "developer"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sync removed membership: err=%v want ErrNotFound", err)
	}
	if _, err := d.Store.MembershipRole(ctx, proj.ID, bootID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("removed membership resurrected: err=%v want ErrNotFound", err)
	}
	rec = login()
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("post-removal callback: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, err := d.Store.MembershipRole(ctx, proj.ID, bootID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("membership resurrected by login sync: err=%v want ErrNotFound", err)
	}
}

// oidcDepsLogged is oidcDeps with the handler log captured, so tests can
// assert the exact oidcFail reason (the browser only sees the generic
// redirect).
func oidcDepsLogged(t *testing.T, f *fakeIssuer, logBuf *bytes.Buffer) (Deps, http.Handler) {
	t.Helper()
	d := deps(testdb.New(t))
	d.Log = slog.New(slog.NewTextHandler(logBuf, nil))
	d.OIDC = oidc.Config{
		Issuer:       f.srv.URL,
		ClientID:     testOIDCClientID,
		ClientSecret: testOIDCSecret,
		RedirectURI:  "http://herald.test/v1/auth/oidc/callback",
	}
	return d, New(d)
}

func bootstrapSessionCookies(t *testing.T, r http.Handler) (string, []*http.Cookie) {
	t.Helper()
	boot, me, _ := doJSON(t, r, "POST", "/v1/auth/bootstrap", testBootstrapBody, nil)
	if boot.Code != http.StatusCreated {
		t.Fatalf("bootstrap: %d %s", boot.Code, boot.Body)
	}
	idStr, _ := me["user"].(map[string]any)["id"].(string)
	return idStr, []*http.Cookie{
		{Name: "herald_session", Value: sessionCookie(t, boot)},
		{Name: "herald_csrf", Value: csrfCookie(t, boot)},
	}
}

// withoutCookie drops every cookie with the given name (a browser jar
// applying a clearing Set-Cookie, plus test-injected replacements).
func withoutCookie(cookies []*http.Cookie, name string) []*http.Cookie {
	var out []*http.Cookie
	for _, c := range cookies {
		if c.Name != name {
			out = append(out, c)
		}
	}
	return out
}

func TestOIDCNormalLoginClearsLeftoverLinkCookie(t *testing.T) {
	f := newFakeIssuer(t)
	_, r := oidcDeps(t, f)
	bootID, sessionCookies := bootstrapSessionCookies(t, r)

	// Abandoned ?link=1 flow: the browser holds a state-bound link cookie.
	_, linkCookies := startOIDCLoginWithCookies(t, r, f, "/v1/auth/oidc/login?link=1", sessionCookies)
	var leftover *http.Cookie
	for _, c := range linkCookies {
		if c.Name == oidcLinkCookie {
			leftover = c
		}
	}
	if leftover == nil || !strings.Contains(leftover.Value, ":"+bootID) {
		t.Fatalf("setup: abandoned link cookie %+v, want state-bound cookie for %s", leftover, bootID)
	}

	// The next plain login (browser still carrying that cookie) must
	// explicitly clear it, so it can never be inherited.
	req := httptest.NewRequest("GET", "/v1/auth/oidc/login", nil)
	req.AddCookie(leftover)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("normal login after abandoned link: %d %s", rec.Code, rec.Body)
	}
	cleared := false
	for _, raw := range rec.Header().Values("Set-Cookie") {
		if strings.HasPrefix(raw, oidcLinkCookie+"=;") && strings.Contains(raw, "Max-Age=0") {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("normal login did not clear %s; Set-Cookie: %v", oidcLinkCookie, rec.Header().Values("Set-Cookie"))
	}
	var clearedCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == oidcLinkCookie {
			clearedCookie = c
		}
	}
	if clearedCookie == nil || clearedCookie.Value != "" {
		t.Fatalf("parsed clearing cookie %+v, want present and empty", clearedCookie)
	}
}

func TestOIDCCallbackRejectsStaleLinkCookie(t *testing.T) {
	f := newFakeIssuer(t)
	f.overrides = map[string]any{"email": "sam@example.com", "name": "Sam Ortiz"}
	var logBuf bytes.Buffer
	d, r := oidcDepsLogged(t, f, &logBuf)
	bootID, sessionCookies := bootstrapSessionCookies(t, r)

	attempt := func(makeLink func(state string) string) {
		t.Helper()
		u, cookies := startOIDCLogin(t, r, f, "/v1/auth/oidc/login")
		staleLink := makeLink(u.Query().Get("state"))
		cookies = withoutCookie(cookies, oidcLinkCookie)
		cookies = append(cookies, &http.Cookie{Name: oidcLinkCookie, Value: staleLink})
		cookies = append(cookies, sessionCookies...)
		rec := doOIDCCallback(t, r, cookies, u.Query().Get("state"))
		assertOIDCRefused(t, rec)
		if !strings.Contains(logBuf.String(), "link_state_mismatch") {
			t.Fatalf("stale link cookie %q refused without link_state_mismatch; log:\n%s", staleLink, logBuf.String())
		}
	}

	// Bound to a different flow's state.
	attempt(func(string) string { return "stale-state:" + bootID })
	// Malformed: no state prefix at all.
	attempt(func(string) string { return bootID })
	// Malformed: empty user id after a correct state prefix.
	attempt(func(state string) string { return state + ":" })

	// Failing closed happens before any token exchange, and the
	// subject is never bound.
	if f.tokenCalls != 0 {
		t.Fatalf("stale link cookie reached the token endpoint (%d calls)", f.tokenCalls)
	}
	if _, err := d.Store.UserByOIDCIdentity(context.Background(), f.srv.URL, "subject-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale link callback bound subject: err=%v want ErrNotFound", err)
	}
}

func TestOIDCCallbackLinkRejectsAlreadyBoundDifferentUser(t *testing.T) {
	f := newFakeIssuer(t)
	f.overrides = map[string]any{"sub": "subject-1", "email": "bound@example.com", "name": "Bound User"}
	var logBuf bytes.Buffer
	d, r := oidcDepsLogged(t, f, &logBuf)
	ctx := context.Background()

	// Browser signed in as the bootstrap user (A).
	bootID, sessionCookies := bootstrapSessionCookies(t, r)
	// subject-1 already belongs to a different local account (B).
	bound, err := d.Store.CreateOIDCUser(ctx, "Bound User", "bound@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.BindOIDCIdentity(ctx, bound.ID, f.srv.URL, "subject-1", "bound@example.com"); err != nil {
		t.Fatal(err)
	}

	// Explicit ?link=1 as A, but the IdP subject is B's: fail closed,
	// never silently switch the browser to B.
	u, cookies := startOIDCLoginWithCookies(t, r, f, "/v1/auth/oidc/login?link=1", sessionCookies)
	allCookies := append(append([]*http.Cookie{}, cookies...), sessionCookies...)
	rec := doOIDCCallback(t, r, allCookies, u.Query().Get("state"))
	assertOIDCRefused(t, rec)
	if !strings.Contains(logBuf.String(), "identity_already_linked") {
		t.Fatalf("already-bound link callback refused without identity_already_linked; log:\n%s", logBuf.String())
	}
	// No session was minted for B (assertOIDCRefused already checks the
	// response carries no herald_session), and B's binding is intact
	// while A gained none.
	got, err := d.Store.UserByOIDCIdentity(ctx, f.srv.URL, "subject-1")
	if err != nil || got.ID != bound.ID {
		t.Fatalf("bound identity after refused link: %+v err=%v, want user %s (boot %s)", got, err, bound.ID, bootID)
	}
}
