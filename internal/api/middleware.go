package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/id"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	ctxRequestID   = "herald.request_id"
	ctxKey         = "herald.key"
	ctxUser        = "herald.user"
	ctxSession     = "herald.session"
	ctxMemberships = "herald.memberships"
	ctxMCPTouched  = "herald.mcp_touched"
)

type internalMCPKey struct{}

// withInternalMCP marks an in-process MCP tool call created by the streamable
// HTTP handler after the outer /mcp request already authenticated and paid
// its rate-limit allowance. It is an unexported context value, never a client
// header, so external callers cannot skip auth, scopes or the limiter.
func withInternalMCP(ctx context.Context) context.Context {
	return context.WithValue(ctx, internalMCPKey{}, true)
}

func isInternalMCP(ctx context.Context) bool {
	v, _ := ctx.Value(internalMCPKey{}).(bool)
	return v
}

// fail writes the error shape from api/openapi.yaml (#/components/schemas/Error)
// and stops the chain. Messages say what happened and what to do; they never
// carry secrets or internal details.
func fail(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{
		"code":       code,
		"message":    message,
		"request_id": c.GetString(ctxRequestID),
	}})
}

var callerID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// requestID keeps a sane X-Request-Id from the caller or makes one, and
// echoes it so a report can be matched to a log line.
func requestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		rid := c.GetHeader("X-Request-Id")
		if !callerID.MatchString(rid) {
			rid = id.New("req")
		}
		c.Set(ctxRequestID, rid)
		c.Header("X-Request-Id", rid)
		c.Next()
	}
}

// accessLog writes one line per request. It never logs headers or bodies:
// those carry keys and mail.
func accessLog(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		level := slog.LevelInfo
		if route == "/healthz" || route == "/readyz" {
			level = slog.LevelDebug // probes would drown everything else
		}
		attrs := []slog.Attr{
			slog.String("method", c.Request.Method),
			slog.String("route", route),
			slog.Int("status", c.Writer.Status()),
			slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
			slog.String("request_id", c.GetString(ctxRequestID)),
		}
		if k, ok := c.Get(ctxKey); ok {
			if key, ok := k.(store.APIKey); ok {
				attrs = append(attrs, slog.String("project_id", key.ProjectID), slog.String("key_id", key.ID))
			}
		}
		log.LogAttrs(c.Request.Context(), level, "request", attrs...)
	}
}

// recovery turns a panic into a logged 500 in herald's error shape.
func recovery(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v) // the client went away; let net/http handle it
			}
			log.ErrorContext(c.Request.Context(), "panic",
				"error", fmt.Sprint(v), "stack", string(debug.Stack()), "request_id", c.GetString(ctxRequestID))
			sanitizeRecoveryHeaders(c)
			fail(c, http.StatusInternalServerError, "internal_error", "Something went wrong on our side. Quote the request id if you report it.")
		}()
		c.Next()
	}
}

// sanitizeRecoveryHeaders clears entity/cache headers a panicking handler may
// have set so the recovery 500 cannot inherit a public cache lifetime, an
// entity encoding, or an attachment disposition from the lost response.
func sanitizeRecoveryHeaders(c *gin.Context) {
	h := c.Writer.Header()
	for _, k := range []string{
		"Cache-Control", "Expires", "Pragma", "Age", "Surrogate-Control",
		"Content-Type", "Content-Encoding", "Content-Length", "Content-Disposition", "Content-Range",
		"Content-Language", "ETag", "Last-Modified",
	} {
		h.Del(k)
	}
	h.Set("Cache-Control", "no-store")
}

// failFunc writes an error response; /v1 uses fail, /resend/* uses
// resendFail so both surfaces keep their own error envelope.
type failFunc func(c *gin.Context, status int, code, message string)

// authenticate resolves a caller to a project. `Authorization: Bearer
// hk_...` is an API key; the `herald_session` cookie is a dashboard session
// that picks its project with Herald-Project (or its only membership). The
// Herald-Project header, if sent with a key, must name the key's own
// project. A key that passes auth then spends one token from each enabled
// rate-limit bucket; an empty bucket is a 429 with Retry-After, and
// consumes nothing. Session-authenticated calls spend from the user's own
// bucket (keyID "user:<id>", plus the resolved project's bucket) when the
// limiter is enabled, with the same 429 shape; disabled means no change.
func authenticate(log *slog.Logger, st *store.Store, lim store.RateLimit) gin.HandlerFunc {
	return authenticateWith(log, st, lim, fail, true)
}

// authenticateWith is authenticate with a caller-chosen error envelope.
// allowSession=false (/resend/*) accepts API keys only: dashboard sessions
// are never accepted there and the hint in the unauthorized message is
// dropped with them.
func securityHeaders(secureCookies bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Header("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if secureCookies || c.Request.TLS != nil {
			c.Header("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		c.Next()
	}
}

func noStore() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}

func isLargeBodyPath(p string) bool {
	for _, prefix := range []string{
		"/v1/emails",
		"/v1/inbound",
		"/v1/templates",
		"/v1/broadcasts",
		"/v1/contacts",
		"/v1/suppressions",
		"/v1/dmarc",
		"/v1/tlsrpt",
		"/v1/sms",
		"/v1/voice",
		"/resend/emails",
		"/resend/batch",
	} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func bodySizeLimit(defaultMax, largeMax int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			limit := defaultMax
			if isLargeBodyPath(c.Request.URL.Path) {
				limit = largeMax
			}
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		c.Next()
	}
}

func authenticateWith(log *slog.Logger, st *store.Store, lim store.RateLimit, failFn failFunc, allowSession bool) gin.HandlerFunc {
	return authenticateWithMetrics(log, st, lim, failFn, allowSession, nil)
}

func mcpResourceMetadataHeader(c *gin.Context, publicURL string, secureCookies bool, errCode string) string {
	base := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if base == "" {
		scheme := "http"
		if c.Request.TLS != nil || secureCookies {
			scheme = "https"
		}
		host := c.Request.Host
		if host == "" {
			host = "localhost:8080"
		}
		base = scheme + "://" + host
	}
	h := `Bearer realm="herald"`
	if errCode != "" {
		h += `, error="` + errCode + `"`
	}
	if c.Request.URL.Path == "/mcp" {
		h += `, resource_metadata="` + base + `/.well-known/oauth-protected-resource"`
	}
	return h
}

func authenticateWithMetrics(log *slog.Logger, st *store.Store, lim store.RateLimit, failFn failFunc, allowSession bool, m *Metrics, opts ...string) gin.HandlerFunc {
	publicURL := ""
	if len(opts) > 0 {
		publicURL = opts[0]
	}
	secureCookies := len(opts) > 1 && opts[1] == "secure"
	return func(c *gin.Context) {
		if auth := c.GetHeader("Authorization"); auth != "" {
			token, ok := strings.CutPrefix(auth, "Bearer ")
			isOAuth := ok && strings.HasPrefix(token, "hmoa_") && len(token) <= 128
			if !ok || (!apikey.Plausible(token) && !isOAuth) {
				m.RecordAuthFailure("invalid_key")
				c.Header("WWW-Authenticate", mcpResourceMetadataHeader(c, publicURL, secureCookies, ""))
				msg := "Send an API key as `Authorization: Bearer hk_...`."
				if allowSession {
					msg = "Send an API key as `Authorization: Bearer hk_...`, an OAuth token as `Bearer hmoa_...`, or sign in to the dashboard."
				}
				failFn(c, http.StatusUnauthorized, "unauthorized", msg)
				return
			}
			var (
				key store.APIKey
				err error
			)
			if isOAuth {
				sum := sha256.Sum256([]byte(token))
				key, err = st.AuthenticateOAuthAccessToken(c.Request.Context(), sum[:])
			} else {
				key, err = st.Authenticate(c.Request.Context(), apikey.Hash(token))
			}
			if errors.Is(err, store.ErrNotFound) {
				m.RecordAuthFailure("invalid_key")
				c.Header("WWW-Authenticate", mcpResourceMetadataHeader(c, publicURL, secureCookies, "invalid_token"))
				if isOAuth {
					failFn(c, http.StatusUnauthorized, "unauthorized", "That OAuth access token is not valid, expired, or revoked.")
				} else {
					failFn(c, http.StatusUnauthorized, "unauthorized", "That API key is not valid, or it was revoked.")
				}
				return
			}
			if err != nil {
				log.ErrorContext(c.Request.Context(), "authenticate", "error", err, "request_id", c.GetString(ctxRequestID))
				failFn(c, http.StatusServiceUnavailable, "unavailable", "Could not check the credentials. Try again shortly.")
				return
			}
			if len(key.AllowedCIDRs) > 0 {
				ip, err := netip.ParseAddr(c.ClientIP())
				if err != nil || !apikey.IPAllowed(key.AllowedCIDRs, ip) {
					m.RecordAuthFailure("cidr_denied")
					failFn(c, http.StatusForbidden, "ip_not_allowed", "This API key is restricted to specific client IP ranges.")
					return
				}
			}
			if p := c.GetHeader("Herald-Project"); p != "" && p != key.ProjectSlug {
				failFn(c, http.StatusForbidden, "project_mismatch", "This credential belongs to project "+key.ProjectSlug+", not the one in Herald-Project.")
				return
			}
			c.Set(ctxKey, key)
			c.Request = c.Request.WithContext(egress.WithScope(c.Request.Context(), key.ProjectID))
			internal := isInternalMCP(c.Request.Context())
			if !internal {
				if tokID, oauth := strings.CutPrefix(key.ID, "oauth:"); oauth {
					if err := st.TouchOAuthToken(c.Request.Context(), tokID); err != nil {
						log.WarnContext(c.Request.Context(), "touch oauth token", "error", err, "request_id", c.GetString(ctxRequestID))
					} else {
						c.Set(ctxMCPTouched, true)
					}
				} else if client := strings.TrimSpace(c.GetHeader("X-Herald-Client")); strings.HasPrefix(client, "herald-mcp/") || strings.HasPrefix(client, "herald-cli/") {
					if err := st.TouchAPIKeyMCP(c.Request.Context(), key.ID); err != nil {
						log.WarnContext(c.Request.Context(), "touch agent key", "error", err, "request_id", c.GetString(ctxRequestID))
					} else {
						c.Set(ctxMCPTouched, true)
					}
				}
			}
			// The project's stored overrides ride along on Authenticate's
			// projects join, so resolving the effective limit costs no
			// extra query per key request (a stored override wins per
			// bucket, 0 disables it; no override keeps the env value).
			eff := lim
			if key.RateLimitKeyPerMinute != nil {
				eff.KeyPerMinute = *key.RateLimitKeyPerMinute
			}
			if key.RateLimitProjectPerMinute != nil {
				eff.ProjectPerMinute = *key.RateLimitProjectPerMinute
			}
			if eff.Enabled() && !internal {
				allowed, wait, err := st.AllowRate(c.Request.Context(), key.ProjectID, key.ID, eff)
				if err != nil {
					log.ErrorContext(c.Request.Context(), "rate limit", "error", err, "request_id", c.GetString(ctxRequestID))
					failFn(c, http.StatusServiceUnavailable, "unavailable", "Could not check the rate limit. Try again shortly.")
					return
				}
				if !allowed {
					m.RecordRateLimitRejection("api_key")
					secs := int64(math.Ceil(wait.Seconds()))
					if secs < 1 {
						secs = 1
					}
					c.Header("Retry-After", strconv.FormatInt(secs, 10))
					failFn(c, http.StatusTooManyRequests, "rate_limited", "Rate limit exceeded. Wait for the interval in the Retry-After header, then retry.")
					return
				}
			}
			c.Next()
			return
		}
		if !allowSession {
			m.RecordAuthFailure("missing_credentials")
			c.Header("WWW-Authenticate", `Bearer realm="herald"`)
			failFn(c, http.StatusUnauthorized, "unauthorized", "Send an API key as `Authorization: Bearer hk_...`.")
			return
		}
		if _, err := c.Cookie(sessionCookieName); err != nil {
			m.RecordAuthFailure("missing_credentials")
			c.Header("WWW-Authenticate", mcpResourceMetadataHeader(c, publicURL, secureCookies, ""))
			fail(c, http.StatusUnauthorized, "unauthorized", "Send an API key as `Authorization: Bearer hk_...`, an OAuth token as `Bearer hmoa_...`, or sign in to the dashboard.")
			return
		}
		sess, u, err := sessionFromCookie(c, st)
		if errors.Is(err, store.ErrNotFound) {
			m.RecordAuthFailure("invalid_session")
			if c.Request.URL.Path == "/mcp" {
				c.Header("WWW-Authenticate", mcpResourceMetadataHeader(c, publicURL, secureCookies, "invalid_token"))
			}
			fail(c, http.StatusUnauthorized, "unauthorized", "That session is not valid or has expired.")
			return
		}
		if err != nil {
			log.ErrorContext(c.Request.Context(), "authenticate session", "error", err, "request_id", c.GetString(ctxRequestID))
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the session. Try again shortly.")
			return
		}
		if !checkCSRFWithMetrics(c, sess, m) {
			return
		}
		if !resolveSessionProject(c, st, sess, u) {
			return
		}
		// Session requests honour the resolved project's stored overrides,
		// same rules as API keys: a non-nil override wins per bucket (0
		// disables it), nil keeps the env default. resolveSessionProject
		// copied the overrides onto the ctxKey principal.
		eff := lim
		k := keyOf(c)
		if k.RateLimitKeyPerMinute != nil {
			eff.KeyPerMinute = *k.RateLimitKeyPerMinute
		}
		if k.RateLimitProjectPerMinute != nil {
			eff.ProjectPerMinute = *k.RateLimitProjectPerMinute
		}
		bucketKey := "user:" + u.ID
		if k.ProjectID != "" {
			bucketKey = "session:" + k.ProjectID + ":" + u.ID
		}
		if eff.Enabled() && !isInternalMCP(c.Request.Context()) && !enforceSessionRateLimitWithMetrics(c, log, st, eff, failFn, k.ProjectID, bucketKey, m) {
			return
		}
		c.Next()
	}
}

// enforceSessionRateLimit spends one token from the user's bucket (and the
// project's, when projectID names one and that bucket is enabled). It
// writes the 429/503 response itself and reports false when the caller
// must stop. A disabled limiter always allows and touches no store.
func enforceSessionRateLimit(c *gin.Context, log *slog.Logger, st *store.Store, lim store.RateLimit, failFn failFunc, projectID, keyID string) bool {
	return enforceSessionRateLimitWithMetrics(c, log, st, lim, failFn, projectID, keyID, nil)
}

func enforceSessionRateLimitWithMetrics(c *gin.Context, log *slog.Logger, st *store.Store, lim store.RateLimit, failFn failFunc, projectID, keyID string, m *Metrics) bool {
	if !lim.Enabled() {
		return true
	}
	allowed, wait, err := st.AllowRate(c.Request.Context(), projectID, keyID, lim)
	if err != nil {
		log.ErrorContext(c.Request.Context(), "rate limit", "error", err, "request_id", c.GetString(ctxRequestID))
		failFn(c, http.StatusServiceUnavailable, "unavailable", "Could not check the rate limit. Try again shortly.")
		return false
	}
	if !allowed {
		m.RecordRateLimitRejection("session")
		secs := int64(math.Ceil(wait.Seconds()))
		if secs < 1 {
			secs = 1
		}
		c.Header("Retry-After", strconv.FormatInt(secs, 10))
		failFn(c, http.StatusTooManyRequests, "rate_limited", "Rate limit exceeded. Wait for the interval in the Retry-After header, then retry.")
		return false
	}
	return true
}

// agentAuditWrites records one agent.write audit event for every mutating
// CLI or MCP request that reaches an API handler. The event carries the
// token identity, peer IP and the client that made the call; it runs after
// the handler so the recorded status is the real response status. Fan-out is
// suppressed so audit events do not become webhook payloads.
func agentAuditWrites(log *slog.Logger, st *store.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		client := strings.TrimSpace(c.GetHeader("X-Herald-Client"))
		agent := strings.HasPrefix(client, "herald-mcp/") || strings.HasPrefix(client, "herald-cli/")
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			agent = false
		}
		if !agent {
			c.Next()
			return
		}
		c.Next()
		k := keyOf(c)
		if k.ProjectID == "" {
			return
		}
		if err := st.RecordAgentWrite(context.WithoutCancel(c.Request.Context()), k.ProjectID, actorOf(c), client, c.Request.Method, c.Request.URL.Path, c.Writer.Status()); err != nil {
			log.WarnContext(c.Request.Context(), "record agent write", "error", err, "request_id", c.GetString(ctxRequestID))
		}
	}
}

// callbackRateLimit caps unauthenticated machine-to-machine callback
// POSTs (provider feedback webhooks, provider inbound, SMS
// inbound/status callbacks, inbound-source token push) per client IP,
// reusing the token-bucket store with a synthetic key bucket. It is
// deliberately NOT applied to browser-facing public pages (tracking
// pixels, preference center, login/OIDC), which have their own
// throttles and abuse profile. perMinute 0 disables. The limiter
// fails closed (503) on store errors, like the key path: providers
// retry 5xx, and an unbounded unauthenticated write surface is worse
// than a retryable outage.
func callbackRateLimit(log *slog.Logger, st *store.Store, perMinute int) gin.HandlerFunc {
	return callbackRateLimitWithMetrics(log, st, perMinute, nil)
}

func callbackRateLimitWithMetrics(log *slog.Logger, st *store.Store, perMinute int, m *Metrics) gin.HandlerFunc {
	return func(c *gin.Context) {
		if perMinute <= 0 {
			c.Next()
			return
		}
		lim := store.RateLimit{KeyPerMinute: perMinute}
		allowed, wait, err := st.AllowRate(c.Request.Context(), "", "cbip:"+c.ClientIP(), lim)
		if err != nil {
			log.ErrorContext(c.Request.Context(), "callback rate limit", "error", err, "request_id", c.GetString(ctxRequestID))
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the callback rate limit. Try again shortly.")
			return
		}
		if !allowed {
			m.RecordRateLimitRejection("callback")
			secs := int64(math.Ceil(wait.Seconds()))
			if secs < 1 {
				secs = 1
			}
			c.Header("Retry-After", strconv.FormatInt(secs, 10))
			fail(c, http.StatusTooManyRequests, "rate_limited", "Callback rate limit exceeded. Wait for the interval in the Retry-After header, then retry.")
			return
		}
		c.Next()
	}
}

// SecurityPostureInput supplies non-secret runtime toggles for extended
// enterprise security posture warnings (startup log, config check, API).
type SecurityPostureInput struct {
	PublicURL             string
	SecureCookies         bool
	TrustedProxies        []string
	StrictCallbackAuth    bool
	RateLimitKeyPerMinute int
	CallbackRateLimitPM   int
	OIDCEnabled           bool
	KeyRotationConfigured bool
}

// CheckExtendedSecurityPosture builds on CheckSecurityPosture with checks
// for callback authentication enforcement, rate limiting, OIDC HTTPS, and
// versioned secret-key rotation.
func CheckExtendedSecurityPosture(in SecurityPostureInput) []string {
	warnings := CheckSecurityPosture(in.PublicURL, in.SecureCookies, in.TrustedProxies)
	if !in.StrictCallbackAuth {
		warnings = append(warnings, "HERALD_STRICT_CALLBACK_AUTH is disabled; provider webhooks without configured signing keys or Basic Auth will accept unsigned requests")
	}
	if in.RateLimitKeyPerMinute <= 0 {
		warnings = append(warnings, "HERALD_RATE_LIMIT_KEY_PER_MINUTE is disabled (0); API key and dashboard session routes are unthrottled")
	}
	if in.CallbackRateLimitPM <= 0 {
		warnings = append(warnings, "HERALD_CALLBACK_RATE_LIMIT_PER_MINUTE is disabled (0); unauthenticated provider callback routes are unthrottled")
	}
	if in.OIDCEnabled {
		u, err := url.Parse(strings.TrimSpace(in.PublicURL))
		if err != nil || !strings.EqualFold(u.Scheme, "https") {
			warnings = append(warnings, "OIDC is enabled without an HTTPS HERALD_PUBLIC_URL; OAuth callbacks and cookies should run over HTTPS")
		}
	}
	if !in.KeyRotationConfigured {
		warnings = append(warnings, "HERALD_SECRET_KEYS keyring is not configured; using legacy single HERALD_SECRET_KEY without versioned key rotation")
	}
	return warnings
}

// CheckSecurityPosture flags operator-facing misconfigurations that weaken
// the HTTP edge. It returns human-readable warnings (empty when healthy):
// HTTPS public URL without Secure cookies, trust-all proxy CIDRs, and an
// HTTPS public URL with no trusted proxies (ClientIP then names the proxy,
// not the client, whenever herald sits behind a reverse proxy).
func CheckSecurityPosture(publicURL string, secureCookies bool, trustedProxies []string) []string {
	var warnings []string
	isHTTPS := false
	if u, err := url.Parse(strings.TrimSpace(publicURL)); err == nil && strings.EqualFold(u.Scheme, "https") {
		isHTTPS = true
	}
	if isHTTPS && !secureCookies {
		warnings = append(warnings, "public URL uses HTTPS but secure cookies are disabled; enable Secure cookies so session cookies are not sent over plain HTTP")
	}
	for _, p := range trustedProxies {
		switch strings.TrimSpace(p) {
		case "0.0.0.0/0", "::/0":
			warnings = append(warnings, "trusted proxies include trust-all CIDR "+strings.TrimSpace(p)+"; any client can then spoof forwarded headers")
			break
		}
	}
	if isHTTPS && len(trustedProxies) == 0 {
		warnings = append(warnings, "public URL uses HTTPS but no trusted proxies are configured; behind a reverse proxy the client IP will be the proxy's, not the client's")
	}
	return warnings
}

// sessionFromCookie resolves the herald_session cookie to its user. Only the
// token's SHA-256 is stored, so a database read never sees the token itself.
func sessionFromCookie(c *gin.Context, st *store.Store) (store.Session, store.User, error) {
	token, err := c.Cookie(sessionCookieName)
	if err != nil || token == "" {
		return store.Session{}, store.User{}, store.ErrNotFound
	}
	sum := sha256.Sum256([]byte(token))
	return st.SessionByTokenHash(c.Request.Context(), sum[:])
}

// checkCSRF enforces the contract's double-submit rule on mutating calls
// authenticated by session cookie: X-Herald-CSRF must carry the herald_csrf
// cookie's value, and that value must be the token bound to this session.
// Bearer API keys are not ambient credentials and never reach this check.
func checkCSRF(c *gin.Context, sess store.Session) bool {
	return checkCSRFWithMetrics(c, sess, nil)
}

func checkCSRFWithMetrics(c *gin.Context, sess store.Session, m *Metrics) bool {
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	cookie, err := c.Cookie(csrfCookieName)
	header := c.GetHeader("X-Herald-CSRF")
	if err != nil || header == "" || header != cookie {
		m.RecordAuthFailure("invalid_csrf")
		fail(c, http.StatusForbidden, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.")
		return false
	}
	sum := sha256.Sum256([]byte(header))
	if subtle.ConstantTimeCompare(sum[:], sess.CSRFHash) != 1 {
		m.RecordAuthFailure("invalid_csrf")
		fail(c, http.StatusForbidden, "invalid_csrf", "The CSRF token does not belong to this session.")
		return false
	}
	return true
}

// authenticateSessionWithMetrics guards routes that need a signed-in user but no
// project: /v1/me and /v1/auth/logout. bootstrapHint is set only for
// /v1/me: on an instance with no users it answers bootstrap_required so
// first-run setup offers account creation instead of the login form.
func authenticateSessionWithMetrics(log *slog.Logger, st *store.Store, bootstrapHint bool, lim store.RateLimit, m *Metrics) gin.HandlerFunc {
	return func(c *gin.Context) {
		sess, u, err := sessionFromCookie(c, st)
		if errors.Is(err, store.ErrNotFound) {
			if bootstrapHint {
				has, herr := st.HasUsers(c.Request.Context())
				if herr != nil {
					log.ErrorContext(c.Request.Context(), "check users", "error", herr, "request_id", c.GetString(ctxRequestID))
					fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the instance. Try again shortly.")
					return
				}
				if !has {
					fail(c, http.StatusUnauthorized, "bootstrap_required", "This instance has no users yet; create the first account.")
					return
				}
			}
			m.RecordAuthFailure("invalid_session")
			fail(c, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
			return
		}
		if err != nil {
			log.ErrorContext(c.Request.Context(), "authenticate session", "error", err, "request_id", c.GetString(ctxRequestID))
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the session. Try again shortly.")
			return
		}
		if !checkCSRFWithMetrics(c, sess, m) {
			return
		}
		if lim.KeyPerMinute > 0 && !enforceSessionRateLimitWithMetrics(c, log, st, store.RateLimit{KeyPerMinute: lim.KeyPerMinute}, fail, "", "user:"+u.ID, m) {
			return
		}
		c.Set(ctxSession, sess)
		c.Set(ctxUser, u)
		c.Next()
	}
}

// resolveSessionProject turns a dashboard session into the same principal an
// API key would produce, scoped to the project Herald-Project names (or the
// user's only membership). Role becomes the API scopes need() checks. A
// membershipless session first receives its personal project, so removal from
// one project cannot strand the account outside every workspace.
func resolveSessionProject(c *gin.Context, st *store.Store, sess store.Session, u store.User) bool {
	projects, err := st.EnsurePersonalProject(c.Request.Context(), u, store.EventActor{UserID: u.ID, IP: peerIP(c)})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your projects. Try again shortly.")
		return false
	}
	c.Set(ctxMemberships, projects)
	var m store.Membership
	slug := c.GetHeader("Herald-Project")
	if slug == "" && c.Request.Method == http.MethodGet && c.Request.URL.Path == "/v1/events/stream" {
		slug = c.Query("project")
	}
	if slug != "" {
		for _, p := range projects {
			if p.ProjectSlug == slug {
				m = p
				break
			}
		}
		if m.ProjectID == "" {
			fail(c, http.StatusNotFound, "project_not_found", "There is no project called "+slug+" that you can open.")
			return false
		}
	} else {
		if len(projects) == 0 {
			// EnsurePersonalProject either returns a membership or an error;
			// reaching this branch means that invariant broke.
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not provision your project. Try again shortly.")
			return false
		}
		if len(projects) > 1 {
			fail(c, http.StatusBadRequest, "project_required", "Send Herald-Project with the project slug.")
			return false
		}
		m = projects[0]
	}
	if m.RequireTOTP && !u.TOTPEnabled {
		fail(c, http.StatusForbidden, "totp_required", "This workspace requires authenticator two-factor authentication. Enable TOTP in Account settings to continue.")
		return false
	}
	c.Set(ctxKey, store.APIKey{
		ID: "session:" + sess.ID, ProjectID: m.ProjectID, ProjectSlug: m.ProjectSlug,
		Name: "dashboard session", Scopes: roleScopes(m.Role),
		RateLimitKeyPerMinute: m.RateLimitKeyPerMinute, RateLimitProjectPerMinute: m.RateLimitProjectPerMinute,
	})
	c.Request = c.Request.WithContext(egress.WithScope(c.Request.Context(), m.ProjectID))
	c.Set(ctxSession, sess)
	c.Set(ctxUser, u)
	return true
}

// roleScopes maps a project membership to the API scopes need() understands.
// It is deliberately conservative: viewer reads, developer also sends and
// accepts inbound, admin and owner pass every project-local scope check.
func roleScopes(role string) []string {
	switch role {
	case "developer":
		return []string{
			string(apikey.Send), string(apikey.Read), string(apikey.Inbound),
			string(apikey.SMSRead), string(apikey.SMSSend),
			string(apikey.PushRead), string(apikey.PushSend), string(apikey.PushWrite),
			string(apikey.VerificationsRead), string(apikey.VerificationsWrite),
			string(apikey.VoiceRead), string(apikey.VoiceSend),
		}
	case "admin", "owner":
		return []string{
			string(apikey.Send), string(apikey.Read), string(apikey.Inbound), string(apikey.Admin),
			string(apikey.SMSRead), string(apikey.SMSSend), string(apikey.SMSAdmin),
			string(apikey.PushRead), string(apikey.PushSend), string(apikey.PushWrite),
			string(apikey.VerificationsRead), string(apikey.VerificationsWrite),
			string(apikey.VoiceRead), string(apikey.VoiceSend), string(apikey.VoiceAdmin),
		}
	default: // viewer, and anything a future role forgets
		return []string{
			string(apikey.Read), string(apikey.SMSRead), string(apikey.PushRead),
			string(apikey.VerificationsRead), string(apikey.VoiceRead),
		}
	}
}

func userOf(c *gin.Context) store.User {
	u, _ := c.Get(ctxUser)
	user, _ := u.(store.User)
	return user
}

func sessionOf(c *gin.Context) store.Session {
	s, _ := c.Get(ctxSession)
	sess, _ := s.(store.Session)
	return sess
}

// need stops requests whose key lacks scope s. Use it on every /v1 route.
func need(s apikey.Scope) gin.HandlerFunc {
	return needWith(s, fail)
}

func needWith(s apikey.Scope, failFn failFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !apikey.Allows(keyOf(c).Scopes, s) {
			failFn(c, http.StatusForbidden, "forbidden", "This API key does not have the "+string(s)+" scope.")
			return
		}
		c.Next()
	}
}

// needLiveKey stops test-mode keys from actions that must move real mail or
// mint real credentials: managing API keys and pushing inbound mail. A
// sandbox credential must never be able to escalate itself into a live one.
func needLiveKey() gin.HandlerFunc {
	return needLiveKeyWith(fail)
}

func needLiveKeyWith(failFn func(*gin.Context, int, string, string)) gin.HandlerFunc {
	return func(c *gin.Context) {
		if apikey.Mode(keyOf(c).Mode) == apikey.Test {
			failFn(c, http.StatusForbidden, "test_mode_forbidden", "A test-mode key cannot do this; use a live key.")
			return
		}
		c.Next()
	}
}

// keyOf is the authenticated key: its ProjectID scopes every query.
func keyOf(c *gin.Context) store.APIKey {
	k, _ := c.Get(ctxKey)
	key, _ := k.(store.APIKey)
	return key
}
