package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/oidc"
	"github.com/Dvorinka/herald/internal/store"
)

// Instance SSO (OIDC) browser flow. These three routes are the only
// unauthenticated browser redirects in herald: login plants short-lived
// state/nonce/verifier cookies and redirects to the issuer, callback
// verifies everything and only then mints the ordinary dashboard session
// through openSession. Config (issuer, client id/secret) is instance-level
// environment, never per-project and never returned by any route; the
// public config route answers only "enabled".
//
// Failure is one generic redirect to /login?error=oidc_failed with the
// reason in the server log only: the browser (and anyone who can guess a
// callback URL) learns nothing about which check failed, and no session
// exists until every check has passed.

const (
	oidcStateCookie    = "herald_oidc_state"
	oidcNonceCookie    = "herald_oidc_nonce"
	oidcVerifierCookie = "herald_oidc_verifier"
	oidcNextCookie     = "herald_oidc_next"
	oidcLinkCookie     = "herald_oidc_link_user"
	oidcCookieTTL      = 10 * time.Minute
	oidcFailedDest     = "/login?error=oidc_failed"
)

// oidcEnabled is the single gate every handler checks first; disabled is
// the default zero config.
func (h *handlers) oidcEnabled() bool {
	return h.oidcClient != nil && h.oidcCfg.Enabled()
}

func (h *handlers) oidcRedirectURI(c *gin.Context) string {
	if h.oidcCfg.RedirectURI != "" {
		return h.oidcCfg.RedirectURI
	}
	if h.publicURL != "" {
		return h.publicURL + "/v1/auth/oidc/callback"
	}
	scheme := "http"
	if c.Request.TLS != nil || h.secureCookies {
		scheme = "https"
	}
	host := c.Request.Host
	if host == "" {
		host = c.Request.URL.Host
	}
	return scheme + "://" + host + "/v1/auth/oidc/callback"
}

// safeNextPath mirrors web/src/lib/auth.ts safeNext: only same-origin
// paths, never back into the auth pages. The callback lands here after
// sign-in, so an attacker-chosen next must not become an open redirect.
func safeNextPath(raw string) string {
	if raw == "" || len(raw) > 2048 || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "/\\") {
		return "/"
	}
	path := raw
	if i := strings.Index(raw, "?"); i >= 0 {
		path = raw[:i]
	}
	if path == "/login" || path == "/bootstrap" {
		return "/"
	}
	return raw
}

func (h *handlers) setOIDCCookie(c *gin.Context, name, value string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/v1/auth/oidc",
		MaxAge:   int(oidcCookieTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.useSecureCookies(c),
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *handlers) clearOIDCCookie(c *gin.Context, name string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/v1/auth/oidc",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.useSecureCookies(c),
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *handlers) clearOIDCCookies(c *gin.Context) {
	for _, name := range []string{oidcStateCookie, oidcNonceCookie, oidcVerifierCookie, oidcNextCookie, oidcLinkCookie} {
		h.clearOIDCCookie(c, name)
	}
}

func randomOIDCValue() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (h *handlers) oidcConfig(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"enabled": h.oidcEnabled()})
}

func (h *handlers) oidcLogin(c *gin.Context) {
	if !h.oidcEnabled() {
		fail(c, http.StatusNotFound, "not_found", "SSO is not configured on this instance.")
		return
	}
	link := c.Query("link") == "1" || c.Query("link") == "true"
	var linkUserID string
	if link {
		_, linkUser, err := sessionFromCookie(c, h.store)
		if err != nil {
			fail(c, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
			return
		}
		linkUserID = linkUser.ID
	}
	d, err := h.oidcClient.Discovery(c.Request.Context())
	if err != nil {
		h.log.WarnContext(c.Request.Context(), "oidc discovery", "error", err, "request_id", c.GetString(ctxRequestID))
		fail(c, http.StatusServiceUnavailable, "unavailable", "SSO is not reachable. Try again shortly, or sign in with your password.")
		return
	}
	state, err := randomOIDCValue()
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not start SSO sign-in.")
		return
	}
	nonce, err := randomOIDCValue()
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not start SSO sign-in.")
		return
	}
	verifierBytes := make([]byte, 64)
	if _, err := rand.Read(verifierBytes); err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not start SSO sign-in.")
		return
	}
	verifier := base64.RawURLEncoding.EncodeToString(verifierBytes)

	h.setOIDCCookie(c, oidcStateCookie, state)
	h.setOIDCCookie(c, oidcNonceCookie, nonce)
	h.setOIDCCookie(c, oidcVerifierCookie, verifier)
	h.setOIDCCookie(c, oidcNextCookie, safeNextPath(c.Query("next")))
	if link {
		// Bind link intent to this exact OAuth state: the callback
		// only treats the flow as a link when the cookie's state
		// prefix constant-time-matches the callback state, so a
		// stale cookie from an abandoned flow cannot turn a later
		// plain login into an account link.
		h.setOIDCCookie(c, oidcLinkCookie, state+":"+linkUserID)
	} else {
		// A normal login must never inherit a leftover link cookie
		// from an unfinished ?link=1 flow.
		h.clearOIDCCookie(c, oidcLinkCookie)
	}

	scope := "openid profile email"
	if len(h.oidcCfg.GroupRoleMap) > 0 {
		scope += " groups"
	}
	q := url.Values{
		"client_id":             {h.oidcCfg.ClientID},
		"redirect_uri":          {h.oidcRedirectURI(c)},
		"response_type":         {"code"},
		"scope":                 {scope},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(d.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	c.Redirect(http.StatusFound, d.AuthorizationEndpoint+sep+q.Encode())
}

// oidcFail refuses the callback: log the reason (never the code, tokens,
// or client secret), clear the flow cookies, and send the browser to the
// login page with the one generic error. No session is minted here, on
// any path.
func (h *handlers) oidcFail(c *gin.Context, reason string) {
	h.log.WarnContext(c.Request.Context(), "oidc sign-in refused", "reason", reason, "request_id", c.GetString(ctxRequestID), "peer_ip", peerIP(c))
	h.clearOIDCCookies(c)
	c.Redirect(http.StatusFound, oidcFailedDest)
}

func (h *handlers) oidcCallback(c *gin.Context) {
	if !h.oidcEnabled() {
		fail(c, http.StatusNotFound, "not_found", "SSO is not configured on this instance.")
		return
	}
	ctx := c.Request.Context()
	if c.Query("error") != "" {
		h.oidcFail(c, "issuer_error")
		return
	}
	code := c.Query("code")
	state := c.Query("state")
	stateCookie, errState := c.Cookie(oidcStateCookie)
	nonceCookie, errNonce := c.Cookie(oidcNonceCookie)
	verifier, errVerifier := c.Cookie(oidcVerifierCookie)
	nextCookie, _ := c.Cookie(oidcNextCookie)
	linkUserCookie, _ := c.Cookie(oidcLinkCookie)
	if code == "" || state == "" || errState != nil || errNonce != nil || errVerifier != nil ||
		stateCookie == "" || nonceCookie == "" || verifier == "" {
		h.oidcFail(c, "missing_code_or_flow_cookies")
		return
	}
	if subtle.ConstantTimeCompare([]byte(state), []byte(stateCookie)) != 1 {
		h.oidcFail(c, "state_mismatch")
		return
	}
	// A link cookie is only honored when it was minted for this exact
	// state (see oidcLogin): "state:userID". Anything malformed or
	// bound to another flow's state fails closed before any exchange.
	isLink := linkUserCookie != ""
	var linkUserID string
	if isLink {
		cookieState, cookieUserID, ok := strings.Cut(linkUserCookie, ":")
		if !ok || cookieUserID == "" || subtle.ConstantTimeCompare([]byte(cookieState), []byte(state)) != 1 {
			h.oidcFail(c, "link_state_mismatch")
			return
		}
		linkUserID = cookieUserID
	}
	idToken, err := h.oidcClient.ExchangeCode(ctx, code, h.oidcRedirectURI(c), verifier)
	if err != nil {
		h.oidcFail(c, "token_exchange")
		return
	}
	claims, err := h.oidcClient.VerifyIDToken(ctx, idToken, nonceCookie)
	if err != nil {
		h.oidcFail(c, "token_verification")
		return
	}
	if !claims.EmailVerified {
		h.oidcFail(c, "email_unverified")
		return
	}
	email, emailOK := normalizeEmail(claims.Email)
	if !emailOK {
		h.oidcFail(c, "email_invalid")
		return
	}
	name := oidcDisplayName(claims, email)
	issuer := h.oidcCfg.IssuerURL()

	// (issuer, subject) is the identity. A bound subject resolves to its
	// account FIRST and is never re-routed by email: if the IdP reassigns
	// this person's old address to someone else, the old owner's sign-in
	// still lands on the old owner's account. An unbound subject is NEVER
	// linked by email alone (a reassigned email would take over the
	// account): it binds only through the explicit authenticated link
	// flow (?link=1), or creates a fresh account — failing closed when
	// the email already belongs to an unlinked account.
	u, err := h.store.UserByOIDCIdentity(ctx, issuer, claims.Subject)
	switch {
	case err == nil:
		// Bound: u is the account this subject was first bound to.
		// On an explicit link flow the browser must still be signed
		// in as the account the cookie names, and that account must
		// be u itself: otherwise completing the flow would silently
		// switch the browser to a different local account than the
		// one the user asked to link.
		if isLink {
			_, sessUser, serr := sessionFromCookie(c, h.store)
			if serr != nil || sessUser.ID != linkUserID {
				h.oidcFail(c, "link_session_mismatch")
				return
			}
			if u.ID != linkUserID {
				h.oidcFail(c, "identity_already_linked")
				return
			}
		}
	case errors.Is(err, store.ErrNotFound):
		if isLink {
			_, sessUser, serr := sessionFromCookie(c, h.store)
			if serr != nil || sessUser.ID != linkUserID {
				h.oidcFail(c, "link_session_mismatch")
				return
			}
			u = sessUser
		} else {
			u, err = h.createOIDCUser(c, name, email)
			if errors.Is(err, store.ErrExists) {
				h.oidcFail(c, "email_exists_unlinked")
				return
			}
			if err != nil {
				h.log.ErrorContext(ctx, "oidc user create", "error", err, "request_id", c.GetString(ctxRequestID))
				h.oidcFail(c, "user_create")
				return
			}
		}
	default:
		h.log.ErrorContext(ctx, "oidc identity lookup", "error", err, "request_id", c.GetString(ctxRequestID))
		h.oidcFail(c, "user_lookup")
		return
	}

	// Persist (or refresh) the binding on every sign-in, so a
	// verified-email link made today stays a subject binding tomorrow.
	if _, err := h.store.BindOIDCIdentity(ctx, u.ID, issuer, claims.Subject, email); err != nil {
		if errors.Is(err, store.ErrExists) {
			h.oidcFail(c, "identity_bound_elsewhere")
			return
		}
		h.log.ErrorContext(ctx, "oidc identity bind", "error", err, "request_id", c.GetString(ctxRequestID))
		h.oidcFail(c, "user_lookup")
		return
	}

	// Opt-in group-to-role sync: only when the operator configured a
	// mapping, and only across projects the user already belongs to.
	// The highest matched role wins; no mapping (or no matching group)
	// leaves memberships untouched.
	matchedRole := ""
	if role, ok := h.oidcCfg.RoleForGroups(claims.Groups); ok {
		matchedRole = role
		if memberships, err := h.store.ProjectsForUser(ctx, u.ID); err != nil {
			h.log.WarnContext(ctx, "oidc group role sync", "error", err, "request_id", c.GetString(ctxRequestID))
		} else {
			for _, m := range memberships {
				if err := h.store.SyncMembershipRole(ctx, m.ProjectID, u.ID, role); err != nil {
					if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrLastOwner) {
						h.log.InfoContext(ctx, "oidc group role sync skipped", "error", err, "project_id", m.ProjectID, "request_id", c.GetString(ctxRequestID))
					} else {
						h.log.WarnContext(ctx, "oidc group role sync", "error", err, "project_id", m.ProjectID, "request_id", c.GetString(ctxRequestID))
					}
				}
			}
		}
	}

	if _, _, err := h.openSession(c, u.ID); err != nil {
		h.log.ErrorContext(ctx, "oidc session", "error", err, "request_id", c.GetString(ctxRequestID))
		h.oidcFail(c, "session_create")
		return
	}
	// Durable chain audit for the sign-in (instance-scoped: no project
	// yet). Details carry the issuer and the mapped role only — never
	// the email, subject, or tokens. A failure here is logged, not
	// allowed to break a sign-in already completed.
	details := map[string]any{"issuer": issuer}
	if matchedRole != "" {
		details["role"] = matchedRole
	}
	detailsJSON, _ := json.Marshal(details)
	if _, err := h.store.AppendAuditRecord(ctx, store.AuditRecordInput{
		ActorType: "user", ActorID: u.ID, ActorName: u.Name, ActorIP: peerIP(c),
		Action: "oidc.login", ResourceType: "user", ResourceID: u.ID, Details: detailsJSON,
	}); err != nil {
		h.log.WarnContext(ctx, "oidc audit record", "error", err, "request_id", c.GetString(ctxRequestID))
	}
	h.log.InfoContext(ctx, "oidc sign-in", "user_id", u.ID, "peer_ip", peerIP(c), "request_id", c.GetString(ctxRequestID))
	h.clearOIDCCookies(c)
	c.Redirect(http.StatusFound, safeNextPath(nextCookie))
}

// createOIDCUser mints an account whose password no one knows: a random
// secret hashed with the ordinary Argon2id path, so password sign-in can
// never match it and the row satisfies password_hash NOT NULL. ErrExists
// (the email already has an account) is returned to the caller, which
// fails closed: unauthenticated OIDC never links by email.
func (h *handlers) createOIDCUser(c *gin.Context, name, email string) (store.User, error) {
	secret, err := randomOIDCValue()
	if err != nil {
		return store.User{}, err
	}
	secret += base64.RawURLEncoding.EncodeToString([]byte(email))
	hash, err := hashPassword(secret)
	if err != nil {
		return store.User{}, err
	}
	return h.store.CreateOIDCUser(c.Request.Context(), name, email, hash)
}

func oidcDisplayName(claims oidc.Claims, email string) string {
	name := strings.TrimSpace(claims.Name)
	if name == "" {
		if local, _, ok := strings.Cut(email, "@"); ok {
			name = local
		} else {
			name = email
		}
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[:120])
	}
	if name == "" {
		name = email
	}
	return name
}

func (h *handlers) registerOIDCRoutes(r *gin.Engine) {
	r.GET("/v1/auth/oidc/config", h.oidcConfig)
	r.GET("/v1/auth/oidc/login", h.oidcLogin)
	r.GET("/v1/auth/oidc/callback", h.oidcCallback)
}
