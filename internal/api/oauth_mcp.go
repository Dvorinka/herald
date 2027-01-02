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

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
)

const (
	oauthAccessTokenTTL  = time.Hour
	oauthRefreshTokenTTL = 30 * 24 * time.Hour
	oauthAuthCodeTTL     = 5 * time.Minute
)

func newOAuthToken(prefix string) (token string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	token = prefix + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(token))
	return token, sum[:], nil
}

func oauthScopeStrings() []string {
	all := apikey.AllScopes()
	out := make([]string, 0, len(all))
	for _, s := range all {
		out = append(out, string(s))
	}
	return out
}

func parseOAuthScopes(raw string) ([]string, bool) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return []string{string(apikey.Read)}, true
	}
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, s := range fields {
		if !apikey.ValidScope(s) {
			return nil, false
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, true
}

func validateOAuthRedirectURI(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" || u.Fragment != "" {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") {
		return true
	}
	if strings.EqualFold(u.Scheme, "http") {
		host := strings.ToLower(u.Hostname())
		return host == "127.0.0.1" || host == "localhost" || host == "::1"
	}
	return false
}

func oauthError(c *gin.Context, status int, code, desc string) {
	c.AbortWithStatusJSON(status, gin.H{"error": code, "error_description": desc})
}

func (h *handlers) registerOAuthMCPRoutes(r *gin.Engine, cb *gin.RouterGroup) {
	r.GET("/.well-known/oauth-protected-resource", h.oauthProtectedResource)
	r.GET("/.well-known/oauth-authorization-server", h.oauthAuthorizationServer)
	r.GET("/oauth/authorize", noStore(), h.oauthAuthorize)
	cb.POST("/oauth/register", noStore(), bodySizeLimit(64<<10, 64<<10), h.oauthRegister)
	cb.POST("/oauth/token", noStore(), bodySizeLimit(64<<10, 64<<10), h.oauthToken)
	cb.POST("/oauth/revoke", noStore(), bodySizeLimit(64<<10, 64<<10), h.oauthRevoke)

	session := authenticateSessionWithMetrics(h.log, h.store, false, h.sessionLimit, h.metrics)
	r.GET("/v1/oauth/clients/:clientId", noStore(), session, h.oauthGetClient)
	r.POST("/v1/oauth/approve", noStore(), bodySizeLimit(64<<10, 64<<10), session, h.oauthApprove)
	r.GET("/v1/oauth/grants", noStore(), session, h.oauthListGrants)
	r.DELETE("/v1/oauth/grants/:id", noStore(), session, h.oauthRevokeGrant)
}

func (h *handlers) oauthProtectedResource(c *gin.Context) {
	base := h.mcpUIBase(c)
	c.JSON(http.StatusOK, gin.H{
		"resource":                 base + "/mcp",
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         oauthScopeStrings(),
	})
}

func (h *handlers) oauthAuthorizationServer(c *gin.Context) {
	base := h.mcpUIBase(c)
	c.JSON(http.StatusOK, gin.H{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"revocation_endpoint":                   base + "/oauth/revoke",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                      oauthScopeStrings(),
	})
}

type oauthRegisterRequest struct {
	ClientName   string   `json:"client_name"`
	RedirectURIs []string `json:"redirect_uris"`
}

func (h *handlers) oauthRegister(c *gin.Context) {
	var req oauthRegisterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		oauthError(c, http.StatusBadRequest, "invalid_client_metadata", "Request body must be valid JSON.")
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" || len(name) > 120 {
		oauthError(c, http.StatusBadRequest, "invalid_client_metadata", "client_name must be 1 to 120 characters.")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		oauthError(c, http.StatusBadRequest, "invalid_redirect_uri", "Provide 1 to 10 redirect_uris.")
		return
	}
	cleanURIs := make([]string, 0, len(req.RedirectURIs))
	for _, raw := range req.RedirectURIs {
		u := strings.TrimSpace(raw)
		if !validateOAuthRedirectURI(u) {
			oauthError(c, http.StatusBadRequest, "invalid_redirect_uri", "Redirect URIs must use https:// or loopback http:// (localhost, 127.0.0.1, ::1) with no fragment.")
			return
		}
		cleanURIs = append(cleanURIs, u)
	}
	client, err := h.store.CreateOAuthClient(c.Request.Context(), name, cleanURIs)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "oauth register", "error", err, "request_id", c.GetString(ctxRequestID))
		oauthError(c, http.StatusServiceUnavailable, "server_error", "Could not register client.")
		return
	}
	c.JSON(http.StatusCreated, client)
}

func (h *handlers) oauthAuthorize(c *gin.Context) {
	q := c.Request.URL.Query()
	if q.Get("response_type") != "code" {
		oauthError(c, http.StatusBadRequest, "unsupported_response_type", "Only response_type=code is supported.")
		return
	}
	clientID := strings.TrimSpace(q.Get("client_id"))
	redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
	challenge := strings.TrimSpace(q.Get("code_challenge"))
	method := strings.TrimSpace(q.Get("code_challenge_method"))
	if clientID == "" || redirectURI == "" {
		oauthError(c, http.StatusBadRequest, "invalid_request", "client_id and redirect_uri are required.")
		return
	}
	if challenge == "" || method != "S256" {
		oauthError(c, http.StatusBadRequest, "invalid_request", "PKCE with code_challenge_method=S256 is required.")
		return
	}
	client, err := h.store.GetOAuthClient(c.Request.Context(), clientID)
	if errors.Is(err, store.ErrNotFound) {
		oauthError(c, http.StatusBadRequest, "invalid_client", "Unknown client_id.")
		return
	}
	if err != nil {
		oauthError(c, http.StatusServiceUnavailable, "server_error", "Could not load OAuth client.")
		return
	}
	matched := false
	for _, allowed := range client.RedirectURIs {
		if allowed == redirectURI {
			matched = true
			break
		}
	}
	if !matched {
		oauthError(c, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri is not registered for this client.")
		return
	}
	scopes, ok := parseOAuthScopes(q.Get("scope"))
	if !ok {
		oauthError(c, http.StatusBadRequest, "invalid_scope", "One or more requested scopes are not valid Herald scopes.")
		return
	}
	consentQuery := url.Values{}
	consentQuery.Set("client_id", client.ID)
	consentQuery.Set("redirect_uri", redirectURI)
	consentQuery.Set("scope", strings.Join(scopes, " "))
	consentQuery.Set("code_challenge", challenge)
	consentQuery.Set("code_challenge_method", "S256")
	if st := q.Get("state"); st != "" {
		consentQuery.Set("state", st)
	}
	c.Redirect(http.StatusFound, "/oauth/consent?"+consentQuery.Encode())
}

func readOAuthParams(c *gin.Context) (map[string]string, bool) {
	out := map[string]string{}
	ct := strings.ToLower(c.GetHeader("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var raw map[string]any
		if err := json.NewDecoder(c.Request.Body).Decode(&raw); err != nil {
			return nil, false
		}
		for k, v := range raw {
			if s, ok := v.(string); ok {
				out[k] = s
			}
		}
		return out, true
	}
	if err := c.Request.ParseForm(); err != nil {
		return nil, false
	}
	for k, vals := range c.Request.PostForm {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out, true
}

func verifyPKCES256(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || challenge == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

func (h *handlers) oauthToken(c *gin.Context) {
	params, ok := readOAuthParams(c)
	if !ok {
		oauthError(c, http.StatusBadRequest, "invalid_request", "Could not parse token request.")
		return
	}
	grantType := strings.TrimSpace(params["grant_type"])
	clientID := strings.TrimSpace(params["client_id"])
	if clientID == "" {
		oauthError(c, http.StatusBadRequest, "invalid_request", "client_id is required.")
		return
	}
	switch grantType {
	case "authorization_code":
		code := strings.TrimSpace(params["code"])
		redirectURI := strings.TrimSpace(params["redirect_uri"])
		verifier := params["code_verifier"]
		if !strings.HasPrefix(code, "hmoc_") || redirectURI == "" || verifier == "" {
			oauthError(c, http.StatusBadRequest, "invalid_request", "code, redirect_uri, and code_verifier are required.")
			return
		}
		codeHash := sha256.Sum256([]byte(code))
		ac, replayed, err := h.store.ConsumeOAuthAuthCode(c.Request.Context(), codeHash[:])
		if errors.Is(err, store.ErrNotFound) {
			oauthError(c, http.StatusBadRequest, "invalid_grant", "Authorization code is invalid or expired.")
			return
		}
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "oauth consume code", "error", err, "request_id", c.GetString(ctxRequestID))
			oauthError(c, http.StatusServiceUnavailable, "server_error", "Could not verify authorization code.")
			return
		}
		if replayed {
			oauthError(c, http.StatusBadRequest, "invalid_grant", "Authorization code was already used; associated tokens have been revoked.")
			return
		}
		if ac.ClientID != clientID || ac.RedirectURI != redirectURI || ac.CodeChallengeMethod != "S256" || !verifyPKCES256(verifier, ac.CodeChallenge) {
			oauthError(c, http.StatusBadRequest, "invalid_grant", "Authorization code verification failed.")
			return
		}
		accessTok, accessHash, err := newOAuthToken("hmoa_")
		if err != nil {
			oauthError(c, http.StatusInternalServerError, "server_error", "Could not issue access token.")
			return
		}
		refreshTok, refreshHash, err := newOAuthToken("hmor_")
		if err != nil {
			oauthError(c, http.StatusInternalServerError, "server_error", "Could not issue refresh token.")
			return
		}
		authCodeID := ac.ID
		if _, err := h.store.CreateOAuthToken(c.Request.Context(), &authCodeID, ac.ClientID, ac.UserID, ac.ProjectID, ac.Scopes, accessHash, refreshHash, oauthAccessTokenTTL, oauthRefreshTokenTTL); err != nil {
			h.log.ErrorContext(c.Request.Context(), "oauth create token", "error", err, "request_id", c.GetString(ctxRequestID))
			oauthError(c, http.StatusServiceUnavailable, "server_error", "Could not persist token.")
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"access_token":  accessTok,
			"token_type":    "Bearer",
			"expires_in":    int(oauthAccessTokenTTL.Seconds()),
			"refresh_token": refreshTok,
			"scope":         strings.Join(ac.Scopes, " "),
		})
	case "refresh_token":
		refresh := strings.TrimSpace(params["refresh_token"])
		if !strings.HasPrefix(refresh, "hmor_") {
			oauthError(c, http.StatusBadRequest, "invalid_grant", "Invalid refresh_token.")
			return
		}
		oldHash := sha256.Sum256([]byte(refresh))
		accessTok, accessHash, err := newOAuthToken("hmoa_")
		if err != nil {
			oauthError(c, http.StatusInternalServerError, "server_error", "Could not issue access token.")
			return
		}
		newRefresh, newRefreshHash, err := newOAuthToken("hmor_")
		if err != nil {
			oauthError(c, http.StatusInternalServerError, "server_error", "Could not issue refresh token.")
			return
		}
		tok, err := h.store.RotateOAuthRefreshToken(c.Request.Context(), clientID, oldHash[:], accessHash, newRefreshHash, oauthAccessTokenTTL, oauthRefreshTokenTTL)
		if errors.Is(err, store.ErrNotFound) {
			oauthError(c, http.StatusBadRequest, "invalid_grant", "Refresh token is invalid, expired, or revoked.")
			return
		}
		if err != nil {
			h.log.ErrorContext(c.Request.Context(), "oauth rotate token", "error", err, "request_id", c.GetString(ctxRequestID))
			oauthError(c, http.StatusServiceUnavailable, "server_error", "Could not refresh token.")
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"access_token":  accessTok,
			"token_type":    "Bearer",
			"expires_in":    int(oauthAccessTokenTTL.Seconds()),
			"refresh_token": newRefresh,
			"scope":         strings.Join(tok.Scopes, " "),
		})
	default:
		oauthError(c, http.StatusBadRequest, "unsupported_grant_type", "Supported grant types are authorization_code and refresh_token.")
	}
}

func (h *handlers) oauthRevoke(c *gin.Context) {
	params, ok := readOAuthParams(c)
	if !ok {
		oauthError(c, http.StatusBadRequest, "invalid_request", "Could not parse revocation request.")
		return
	}
	tok := strings.TrimSpace(params["token"])
	if tok != "" {
		sum := sha256.Sum256([]byte(tok))
		if err := h.store.RevokeOAuthTokenByHash(c.Request.Context(), sum[:]); err != nil {
			h.log.WarnContext(c.Request.Context(), "oauth revoke", "error", err, "request_id", c.GetString(ctxRequestID))
		}
	}
	c.JSON(http.StatusOK, gin.H{})
}

func (h *handlers) oauthGetClient(c *gin.Context) {
	client, err := h.store.GetOAuthClient(c.Request.Context(), c.Param("clientId"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no OAuth client with that id.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the OAuth client.")
		return
	}
	c.JSON(http.StatusOK, client)
}

type oauthApproveRequest struct {
	ClientID            string   `json:"client_id"`
	RedirectURI         string   `json:"redirect_uri"`
	ProjectSlug         string   `json:"project_slug"`
	Scopes              []string `json:"scopes"`
	CodeChallenge       string   `json:"code_challenge"`
	CodeChallengeMethod string   `json:"code_challenge_method"`
	State               string   `json:"state"`
}

func (h *handlers) oauthApprove(c *gin.Context) {
	var req oauthApproveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid JSON.")
		return
	}
	if req.ClientID == "" || req.RedirectURI == "" || req.ProjectSlug == "" || req.CodeChallenge == "" || req.CodeChallengeMethod != "S256" {
		fail(c, http.StatusBadRequest, "invalid_request", "client_id, redirect_uri, project_slug, code_challenge, and code_challenge_method=S256 are required.")
		return
	}
	client, err := h.store.GetOAuthClient(c.Request.Context(), req.ClientID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no OAuth client with that id.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the OAuth client.")
		return
	}
	matched := false
	for _, allowed := range client.RedirectURIs {
		if allowed == req.RedirectURI {
			matched = true
			break
		}
	}
	if !matched {
		fail(c, http.StatusBadRequest, "invalid_redirect_uri", "The redirect_uri is not registered for this client.")
		return
	}
	u := userOf(c)
	projects, err := h.store.EnsurePersonalProject(c.Request.Context(), u, store.EventActor{UserID: u.ID, IP: peerIP(c)})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your workspaces.")
		return
	}
	var m store.Membership
	for _, p := range projects {
		if p.ProjectSlug == req.ProjectSlug {
			m = p
			break
		}
	}
	if m.ProjectID == "" {
		fail(c, http.StatusNotFound, "project_not_found", "There is no workspace called "+req.ProjectSlug+" that you can authorize.")
		return
	}
	if m.RequireTOTP && !u.TOTPEnabled {
		fail(c, http.StatusForbidden, "totp_required", "This workspace requires authenticator two-factor authentication. Enable TOTP in Account settings first.")
		return
	}
	scopes := req.Scopes
	if len(scopes) == 0 {
		scopes = []string{string(apikey.Read)}
	}
	allowedScopes := roleScopes(m.Role)
	dedup := make([]string, 0, len(scopes))
	seen := make(map[string]bool, len(scopes))
	for _, s := range scopes {
		if !apikey.ValidScope(s) {
			fail(c, http.StatusBadRequest, "invalid_scope", "Unknown scope: "+s)
			return
		}
		if !apikey.Allows(allowedScopes, apikey.Scope(s)) {
			fail(c, http.StatusForbidden, "scope_exceeds_role", "Your role ("+m.Role+") cannot grant the "+s+" scope.")
			return
		}
		if !seen[s] {
			seen[s] = true
			dedup = append(dedup, s)
		}
	}
	code, codeHash, err := newOAuthToken("hmoc_")
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not create authorization code.")
		return
	}
	if _, err := h.store.CreateOAuthAuthCode(c.Request.Context(), codeHash, client.ID, u.ID, m.ProjectID, req.RedirectURI, dedup, req.CodeChallenge, "S256", oauthAuthCodeTTL); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save authorization code.")
		return
	}
	target, err := url.Parse(req.RedirectURI)
	if err != nil {
		fail(c, http.StatusBadRequest, "invalid_redirect_uri", "Invalid redirect_uri.")
		return
	}
	q := target.Query()
	q.Set("code", code)
	if req.State != "" {
		q.Set("state", req.State)
	}
	target.RawQuery = q.Encode()
	h.appendAuthAudit(c, u.ID, u.Name, "oauth.grant.approved", map[string]any{"client_id": client.ID, "project_id": m.ProjectID, "scopes": dedup})
	c.JSON(http.StatusOK, gin.H{"redirect_to": target.String()})
}

func (h *handlers) oauthListGrants(c *gin.Context) {
	grants, err := h.store.ListUserOAuthGrants(c.Request.Context(), userOf(c).ID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load OAuth grants.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": grants})
}

func (h *handlers) oauthRevokeGrant(c *gin.Context) {
	grantID := c.Param("id")
	if err := h.store.RevokeUserOAuthGrant(c.Request.Context(), userOf(c).ID, grantID); errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no active OAuth grant with that id.")
		return
	} else if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not revoke that OAuth grant.")
		return
	}
	u := userOf(c)
	h.appendAuthAudit(c, u.ID, u.Name, "oauth.grant.revoked", map[string]any{"grant_id": grantID})
	c.Status(http.StatusNoContent)
}
