package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/argon2"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	sessionCookieName = "herald_session"
	csrfCookieName    = "herald_csrf"
	sessionTTL        = 30 * 24 * time.Hour
)

// Argon2id parameters, RFC 9106's first recommendation. The cost is stored
// inside each password hash, so these only apply to new hashes.
const (
	argonMemory  = 64 * 1024 // KiB
	argonTime    = 3
	argonThreads = 4
	argonKeyLen  = 32
	argonSaltLen = 16
)

// Login throttling: well-formed attempts are counted per client IP and per
// account email in Postgres (store.AllowAttempt), so the limit is one
// budget for the whole deployment, not one counter per replica.
const (
	loginIPLimit    = 30
	loginEmailLimit = 10
	loginPeriod     = time.Minute
)

type bootstrapRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	// totp_code carries a current authenticator code or one unused recovery
	// code for accounts with TOTP enabled; see totp.go.
	TotpCode string `json:"totp_code"`
}

// normalizeEmail accepts one plain mailbox and returns its stored form. It
// rejects display names and anything mail.ParseAddress cannot read.
func normalizeEmail(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || utf8.RuneCountInString(s) > 320 || strings.ContainsAny(s, "<>") {
		return "", false
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || !strings.EqualFold(a.Address, s) {
		return "", false
	}
	local, domain, ok := strings.Cut(a.Address, "@")
	if !ok || local == "" || domain == "" {
		return "", false
	}
	return strings.ToLower(a.Address), true
}

// hashPassword stores an Argon2id PHC string; the password itself is never kept.
func hashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// dummyPasswordHash keeps the unknown-email login path costing the same
// Argon2id work as a real check, so response timing does not enumerate
// accounts. It is a valid PHC string for a password nobody knows.
const dummyPasswordHash = "$argon2id$v=19$m=65536,t=3,p=4$c2FsdHNhbHRzYWx0c2E$EB2MssPBeCv/v3QN98R4DliWEMKpTYuiPKhL57SZXck"

func checkPassword(password, hash string) bool {
	p, ok := parseArgon2Hash(hash)
	if !ok {
		return false
	}
	key := argon2.IDKey([]byte(password), p.salt, p.iterations, p.memory, p.threads, p.keyLen)
	return subtle.ConstantTimeCompare(key, p.key) == 1
}

type argon2Params struct {
	salt       []byte
	key        []byte
	memory     uint32
	iterations uint32
	threads    uint8
	keyLen     uint32
}

// parseArgon2Hash reads the PHC string hashPassword writes:
// $argon2id$v=19$m=65536,t=3,p=4$<salt>$<key>.
func parseArgon2Hash(hash string) (argon2Params, bool) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return argon2Params{}, false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return argon2Params{}, false
	}
	var memory, iterations, threads uint32
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil || threads == 0 || threads > 255 {
		return argon2Params{}, false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return argon2Params{}, false
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) == 0 {
		return argon2Params{}, false
	}
	return argon2Params{salt: salt, key: key, memory: memory, iterations: iterations, threads: uint8(threads), keyLen: uint32(len(key))}, true
}

// newToken returns a cookie value and the SHA-256 hash herald stores. Only
// the hash is persisted, like API keys.
func newToken() (token string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(token))
	return token, sum[:], nil
}

func (h *handlers) useSecureCookies(c *gin.Context) bool {
	return h.secureCookies || c.Request.TLS != nil
}

func setSessionCookie(c *gin.Context, token string, maxAge int, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// setCSRFCookie plants the double-submit token. It is deliberately not
// HttpOnly: the same-origin dashboard reads it and echoes it in
// X-Herald-CSRF, and SameSite=Strict keeps it off cross-site requests.
func setCSRFCookie(c *gin.Context, token string, maxAge int, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     csrfCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	})
}

func clearSessionCookie(c *gin.Context, secure bool) {
	for _, name := range []string{sessionCookieName, csrfCookieName} {
		http.SetCookie(c.Writer, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: name == sessionCookieName,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func meJSON(u store.User, projects []store.Membership, totpEnabled bool) gin.H {
	data := []gin.H{}
	for _, m := range projects {
		data = append(data, gin.H{
			"id": m.ProjectID, "slug": m.ProjectSlug, "name": m.ProjectName,
			"role": m.Role, "domains": m.Domains, "brand_color": m.BrandColor, "brand_name": m.BrandName,
			"created_at": m.ProjectCreatedAt, "joined_at": m.JoinedAt,
		})
	}
	return gin.H{
		"user":     gin.H{"id": u.ID, "name": u.Name, "email": u.Email, "created_at": u.CreatedAt, "totp_enabled": totpEnabled},
		"projects": data,
	}
}

// peerIP is the TCP peer this sign-in arrived from. RemoteAddr is the
// address herald accepted the connection from; forwarded headers are
// never trusted for this fact, so behind a proxy it names the proxy.
func peerIP(c *gin.Context) string {
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil || net.ParseIP(host) == nil {
		return ""
	}
	return host
}

// sessionUserAgent is the capped User-Agent recorded with a new session.
func sessionUserAgent(c *gin.Context) string {
	ua := strings.TrimSpace(c.GetHeader("User-Agent"))
	if r := []rune(ua); len(r) > 512 {
		ua = string(r[:512])
	}
	return ua
}

// openSession creates a session row and sets its cookies. The tokens are
// returned to the caller only so tests can assert on them; handlers never log them.
func (h *handlers) openSession(c *gin.Context, userID string) (store.Session, string, error) {
	token, tokenHash, err := newToken()
	if err != nil {
		return store.Session{}, "", err
	}
	csrf, csrfHash, err := newToken()
	if err != nil {
		return store.Session{}, "", err
	}
	sess, err := h.store.CreateSession(c.Request.Context(), userID, tokenHash, csrfHash, time.Now().Add(sessionTTL), peerIP(c), sessionUserAgent(c))
	if err != nil {
		return store.Session{}, "", err
	}
	maxAge := int(sessionTTL.Seconds())
	secure := h.useSecureCookies(c)
	setSessionCookie(c, token, maxAge, secure)
	setCSRFCookie(c, csrf, maxAge, secure)
	return sess, token, nil
}

func (h *handlers) meFor(c *gin.Context, u store.User) (gin.H, bool) {
	projects, err := h.store.EnsurePersonalProject(c.Request.Context(), u, store.EventActor{UserID: u.ID, IP: peerIP(c)})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your projects. Try again shortly.")
		return nil, false
	}
	st, err := h.store.TotpForUser(c.Request.Context(), u.ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your account. Try again shortly.")
		return nil, false
	}
	return meJSON(u, projects, st.Enabled), true
}

// bootstrapKey enforces the upgrade guard: once the instance has projects,
// bootstrap must carry one of their legacy admin API keys, and the first user
// becomes that project's owner. Without the key, a public upgrade deployment
// would hand an existing v0.1 project to whoever reaches the setup form first.
func (h *handlers) bootstrapKey(c *gin.Context) (string, bool) {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok || !apikey.Plausible(token) {
		fail(c, http.StatusUnauthorized, "unauthorized", "This instance already has projects; send a project's legacy admin API key as `Authorization: Bearer hk_...`.")
		return "", false
	}
	key, err := h.store.Authenticate(c.Request.Context(), apikey.Hash(token))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusUnauthorized, "unauthorized", "That API key is not valid, or it was revoked.")
		return "", false
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the API key. Try again shortly.")
		return "", false
	}
	if apikey.Mode(key.Mode) == apikey.Test {
		fail(c, http.StatusForbidden, "test_mode_forbidden", "A test-mode key cannot bootstrap an instance; use a live admin key.")
		return "", false
	}
	if len(key.AllowedCIDRs) > 0 {
		ip, err := netip.ParseAddr(c.ClientIP())
		if err != nil || !apikey.IPAllowed(key.AllowedCIDRs, ip) {
			h.metrics.RecordAuthFailure("cidr_blocked")
			fail(c, http.StatusForbidden, "ip_not_allowed", "This API key is not allowed from this IP address.")
			return "", false
		}
	}
	if !apikey.Allows(key.Scopes, apikey.Admin) {
		fail(c, http.StatusForbidden, "forbidden", "Bootstrap needs a legacy admin API key for an existing project.")
		return "", false
	}
	return key.ProjectID, true
}

// bootstrapTokenEnv supplies the optional HERALD_BOOTSTRAP_TOKEN. A var so
// tests (and only tests) can set it without touching process env.
var bootstrapTokenEnv = func() string { return os.Getenv("HERALD_BOOTSTRAP_TOKEN") }

func (h *handlers) appendAuthAudit(c *gin.Context, userID, userName, action string, details map[string]any) {
	if h.store == nil {
		return
	}
	if details == nil {
		details = map[string]any{}
	}
	raw, _ := json.Marshal(details)
	if _, err := h.store.AppendAuditRecord(c.Request.Context(), store.AuditRecordInput{
		ActorType: "user", ActorID: userID, ActorName: userName, ActorIP: peerIP(c),
		Action: action, ResourceType: "user", ResourceID: userID, Details: raw,
	}); err != nil {
		h.log.WarnContext(c.Request.Context(), "auth audit record", "action", action, "error", err, "request_id", c.GetString(ctxRequestID))
	}
}

func (h *handlers) bootstrap(c *gin.Context) {
	if !h.allowAttemptSurface(c, "bootstrap:"+c.ClientIP(), loginIPLimit, "bootstrap") {
		return
	}
	if want := bootstrapTokenEnv(); want != "" {
		gotHash := sha256.Sum256([]byte(c.GetHeader("X-Herald-Bootstrap-Token")))
		wantHash := sha256.Sum256([]byte(want))
		if subtle.ConstantTimeCompare(gotHash[:], wantHash[:]) != 1 {
			h.metrics.RecordAuthFailure("invalid_login")
			fail(c, http.StatusForbidden, "invalid_bootstrap_token", "Send the bootstrap token in the X-Herald-Bootstrap-Token header.")
			return
		}
	}
	var req bootstrapRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	name := strings.TrimSpace(req.Name)
	email, emailOK := normalizeEmail(req.Email)
	passwordRunes := utf8.RuneCountInString(req.Password)
	if name == "" || utf8.RuneCountInString(name) > 120 || !emailOK || passwordRunes < 12 || passwordRunes > 1024 {
		fail(c, http.StatusBadRequest, "invalid_request", "name, a valid email and a password of 12 to 1024 characters are required.")
		return
	}
	hasUsers, err := h.store.HasUsers(c.Request.Context())
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the instance. Try again shortly.")
		return
	}
	if hasUsers {
		fail(c, http.StatusConflict, "bootstrap_complete", "This instance already has users; sign in instead.")
		return
	}
	var ownerProject string
	hasProjects, err := h.store.HasProjects(c.Request.Context())
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the instance. Try again shortly.")
		return
	}
	if hasProjects {
		var ok bool
		if ownerProject, ok = h.bootstrapKey(c); !ok {
			return
		}
	}
	hash, err := hashPassword(req.Password)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not hash the password.")
		return
	}
	u, err := h.store.BootstrapUser(c.Request.Context(), name, email, hash, ownerProject)
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "bootstrap_complete", "This instance already has users; sign in instead.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the account. Try again shortly.")
		return
	}
	if _, _, err := h.openSession(c, u.ID); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start a session. Try again shortly.")
		return
	}
	h.appendAuthAudit(c, u.ID, u.Name, "auth.bootstrap", map[string]any{"owner_project": ownerProject})
	body, ok := h.meFor(c, u)
	if !ok {
		return
	}
	c.JSON(http.StatusCreated, body)
}

// allowAttempt records one throttled attempt against subject in the
// shared Postgres windows. It reports whether the caller may proceed;
// on refusal or store error it has already written the response (429,
// or 503 when the count itself cannot be read — sign-in checks fail
// closed rather than unthrottled).
func (h *handlers) allowAttempt(c *gin.Context, subject string, limit int) bool {
	return h.allowAttemptSurface(c, subject, limit, "login")
}

func (h *handlers) allowAttemptSurface(c *gin.Context, subject string, limit int, surface string) bool {
	ok, retry, err := h.store.AllowAttempt(c.Request.Context(), subject, limit, loginPeriod)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "login throttle", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check sign-in attempts. Try again shortly.")
		return false
	}
	if !ok {
		h.metrics.RecordRateLimitRejection(surface)
		h.throttleReject(c, retry)
		return false
	}
	return true
}

func (h *handlers) throttleReject(c *gin.Context, retry time.Duration) {
	c.Header("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
	fail(c, http.StatusTooManyRequests, "rate_limited", "Too many sign-in attempts. Wait a minute and try again.")
}

func (h *handlers) login(c *gin.Context) {
	// Pre-bind IP throttle: a throttled IP is refused before any JSON
	// parsing, so abusive clients cannot burn parse CPU. The IP attempt is
	// spent exactly once here (not again after binding); malformed bodies
	// from an unthrottled IP still cost one IP attempt, as they did via
	// the old post-bind check failing closed on the next well-formed try.
	if !h.allowAttempt(c, "ip:"+c.ClientIP(), loginIPLimit) {
		return
	}
	var req loginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	email, emailOK := normalizeEmail(req.Email)
	if !emailOK || utf8.RuneCountInString(req.Password) < 1 || utf8.RuneCountInString(req.Password) > 1024 {
		fail(c, http.StatusBadRequest, "invalid_request", "A valid email and password are required.")
		return
	}
	if !h.allowAttempt(c, "email:"+email, loginEmailLimit) {
		return
	}
	u, err := h.store.UserByEmail(c.Request.Context(), email)
	switch {
	case errors.Is(err, store.ErrNotFound):
		checkPassword(req.Password, dummyPasswordHash) // same Argon2id cost as a real check
		h.metrics.RecordAuthFailure("invalid_login")
		h.appendAuthAudit(c, "", "", "auth.login.failed", map[string]any{"reason": "unknown_user"})
		fail(c, http.StatusUnauthorized, "invalid_credentials", "That email or password is not right.")
		return
	case err != nil:
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not sign you in. Try again shortly.")
		return
	case !checkPassword(req.Password, u.PasswordHash):
		h.metrics.RecordAuthFailure("invalid_login")
		h.appendAuthAudit(c, u.ID, u.Name, "auth.login.failed", map[string]any{"reason": "bad_password"})
		fail(c, http.StatusUnauthorized, "invalid_credentials", "That email or password is not right.")
		return
	}
	// Accounts with TOTP enabled must also present a current authenticator
	// code or one unused recovery code. The failure is the same
	// invalid_credentials as a wrong password, so the response is not an
	// oracle for which factor failed.
	st, err := h.store.TotpForUser(c.Request.Context(), u.ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not sign you in. Try again shortly.")
		return
	}
	if st.Enabled {
		verified, verr := h.verifyEnabledTotp(c.Request.Context(), u.ID, st, req.TotpCode)
		if verr != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not sign you in. Try again shortly.")
			return
		}
		if !verified {
			h.metrics.RecordAuthFailure("invalid_login")
			h.appendAuthAudit(c, u.ID, u.Name, "auth.login.failed", map[string]any{"reason": "bad_totp"})
			fail(c, http.StatusUnauthorized, "invalid_credentials", "That email or password is not right.")
			return
		}
	}
	if _, _, err := h.openSession(c, u.ID); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not start a session. Try again shortly.")
		return
	}
	h.appendAuthAudit(c, u.ID, u.Name, "auth.login.succeeded", map[string]any{"totp": st.Enabled})
	body, ok := h.meFor(c, u)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, body)
}

func (h *handlers) logout(c *gin.Context) {
	if sess := sessionOf(c); sess.ID != "" {
		if err := h.store.RevokeSession(c.Request.Context(), sess.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not sign you out. Try again shortly.")
			return
		}
		u := userOf(c)
		h.appendAuthAudit(c, u.ID, u.Name, "auth.logout", map[string]any{"session_id": sess.ID})
	}
	clearSessionCookie(c, h.useSecureCookies(c))
	c.Status(http.StatusNoContent)
}

func (h *handlers) me(c *gin.Context) {
	body, ok := h.meFor(c, userOf(c))
	if !ok {
		return
	}
	c.JSON(http.StatusOK, body)
}

func (h *handlers) registerAuthRoutes(r *gin.Engine) {
	lim := h.sessionLimit
	if sessionRateLimit.Enabled() && !lim.Enabled() {
		lim = sessionRateLimit
	}
	session := authenticateSessionWithMetrics(h.log, h.store, false, lim, h.metrics)
	sessionMe := authenticateSessionWithMetrics(h.log, h.store, true, lim, h.metrics)
	r.POST("/v1/auth/bootstrap", noStore(), bodySizeLimit(2<<20, 2<<20), h.bootstrap)
	r.POST("/v1/auth/login", noStore(), bodySizeLimit(2<<20, 2<<20), h.login)
	r.POST("/v1/auth/logout", noStore(), session, h.logout)
	r.GET("/v1/me", noStore(), sessionMe, h.me)
	r.GET("/v1/me/preferences", noStore(), session, h.getPreferences)
	r.PUT("/v1/me/preferences", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.updatePreferences)
	r.POST("/v1/me/totp", noStore(), session, h.enrollTotp)
	r.POST("/v1/me/totp/confirm", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.confirmTotp)
	r.DELETE("/v1/me/totp", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.disableTotp)
	r.POST("/v1/me/totp/recovery-codes", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.regenerateTotpRecoveryCodes)
	r.GET("/v1/me/sessions", noStore(), session, h.listMySessions)
	r.DELETE("/v1/me/sessions/:sessionId", noStore(), session, h.revokeMySession)
	r.POST("/v1/me/sessions/revoke-others", noStore(), session, h.revokeOtherSessions)
	r.PUT("/v1/me/password", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.changePassword)
	r.POST("/v1/organizations", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.createOrganization)
	r.GET("/v1/organizations", noStore(), session, h.listOrganizations)
	r.GET("/v1/organizations/:orgId", noStore(), session, h.getOrganization)
	r.PATCH("/v1/organizations/:orgId", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.updateOrganizationQuota)
	r.POST("/v1/organizations/:orgId/members", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.addOrganizationMember)
	r.DELETE("/v1/organizations/:orgId/members/:userId", noStore(), session, h.removeOrganizationMember)
	r.POST("/v1/organizations/:orgId/projects", noStore(), bodySizeLimit(2<<20, 2<<20), session, h.assignOrganizationProject)
	r.DELETE("/v1/organizations/:orgId/projects/:projectId", noStore(), session, h.unassignOrganizationProject)
}
