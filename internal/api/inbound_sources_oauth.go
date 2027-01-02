package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

const mailboxOAuthCookie = "herald_mailbox_oauth"

type mailboxOAuthState struct {
	State      string `json:"state"`
	Verifier   string `json:"verifier"`
	UserID     string `json:"user_id"`
	Provider   string `json:"provider"`
	SourceID   string `json:"source_id"`
	ProjectID  string `json:"project_id"`
	ProjectSl  string `json:"project_slug"`
	RedirectTo string `json:"redirect_to"`
	ExpiresAt  int64  `json:"expires_at"`
}

func (h *handlers) registerInboundSourceOAuthRoutes(r *gin.Engine) {
	session := authenticateSessionWithMetrics(h.log, h.store, false, h.sessionLimit, h.metrics)
	r.GET("/v1/inbound-sources/oauth/start", noStore(), session, h.startInboundSourceOAuth)
	r.GET("/v1/inbound-sources/oauth/callback", noStore(), session, h.callbackInboundSourceOAuth)
}

func (h *handlers) mailboxOAuthEndpoints(provider string) (authURL, tokenURL, scope, clientID, clientSecret string) {
	if provider == "gmail" {
		authURL = "https://accounts.google.com/o/oauth2/v2/auth"
		tokenURL = "https://oauth2.googleapis.com/token"
		scope = "https://www.googleapis.com/auth/gmail.readonly offline_access"
		clientID = strings.TrimSpace(os.Getenv("HERALD_GMAIL_OAUTH_CLIENT_ID"))
		clientSecret = strings.TrimSpace(os.Getenv("HERALD_GMAIL_OAUTH_CLIENT_SECRET"))
	} else {
		authURL = "https://login.microsoftonline.com/common/oauth2/v2.0/authorize"
		tokenURL = "https://login.microsoftonline.com/common/oauth2/v2.0/token"
		scope = "Mail.Read offline_access"
		clientID = strings.TrimSpace(os.Getenv("HERALD_GRAPH_OAUTH_CLIENT_ID"))
		clientSecret = strings.TrimSpace(os.Getenv("HERALD_GRAPH_OAUTH_CLIENT_SECRET"))
	}
	if h.mailboxOAuthTokenURL != "" {
		tokenURL = h.mailboxOAuthTokenURL
	}
	if h.mailboxOAuthAuthURL != "" {
		authURL = h.mailboxOAuthAuthURL
	}
	return authURL, tokenURL, scope, clientID, clientSecret
}

func (h *handlers) sealMailboxState(st mailboxOAuthState) (string, error) {
	raw, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	blob, err := secret.SealWith(h.secretKeyring, h.secretKey, raw)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(blob), nil
}

func (h *handlers) openMailboxState(encoded string) (mailboxOAuthState, error) {
	blob, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return mailboxOAuthState{}, err
	}
	raw, err := secret.OpenWith(h.secretKeyring, h.secretKey, blob)
	if err != nil {
		return mailboxOAuthState{}, err
	}
	var st mailboxOAuthState
	if err := json.Unmarshal(raw, &st); err != nil {
		return mailboxOAuthState{}, err
	}
	return st, nil
}

func randomB64(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// startInboundSourceOAuth begins PKCE S256 OAuth consent for a gmail or graph inbound source.
func (h *handlers) startInboundSourceOAuth(c *gin.Context) {
	provider := strings.ToLower(strings.TrimSpace(c.Query("provider")))
	sourceID := strings.TrimSpace(c.Query("source_id"))
	if (provider != "gmail" && provider != "graph") || sourceID == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "provider (gmail or graph) and source_id are required.")
		return
	}
	u := userOf(c)
	projects, err := h.store.EnsurePersonalProject(c.Request.Context(), u, store.EventActor{UserID: u.ID, IP: peerIP(c)})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load your workspaces.")
		return
	}
	slug := strings.TrimSpace(c.Query("project"))
	if slug == "" {
		slug = strings.TrimSpace(c.GetHeader("Herald-Project"))
	}
	var m store.Membership
	if slug != "" {
		for _, p := range projects {
			if p.ProjectSlug == slug {
				m = p
				break
			}
		}
		if m.ProjectID == "" {
			fail(c, http.StatusNotFound, "project_not_found", "There is no workspace called "+slug+" that you can open.")
			return
		}
	} else if len(projects) == 1 {
		m = projects[0]
	} else {
		fail(c, http.StatusBadRequest, "project_required", "Pass ?project=<slug> when your account belongs to multiple workspaces.")
		return
	}
	if m.RequireTOTP && !u.TOTPEnabled {
		fail(c, http.StatusForbidden, "totp_required", "This workspace requires authenticator two-factor authentication. Enable TOTP in Account settings first.")
		return
	}
	if !apikey.Allows(roleScopes(m.Role), apikey.InboundAdmin) {
		fail(c, http.StatusForbidden, "forbidden", "Your role cannot manage inbound sources in this workspace.")
		return
	}
	src, err := h.store.GetInboundSource(c.Request.Context(), m.ProjectID, sourceID)
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound source with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not load the inbound source.")
		return
	}
	if src.Type != provider {
		fail(c, http.StatusBadRequest, "invalid_request", "Inbound source type ("+src.Type+") does not match provider "+provider+".")
		return
	}
	authURL, _, scope, clientID, _ := h.mailboxOAuthEndpoints(provider)
	if clientID == "" {
		fail(c, http.StatusBadRequest, "oauth_not_configured", "Configure the OAuth client ID environment variable for "+provider+" before connecting via browser consent.")
		return
	}
	stateVal, err := randomB64(24)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not generate OAuth state.")
		return
	}
	verifier, err := randomB64(32)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not generate PKCE verifier.")
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	callbackURL := h.mcpUIBase(c) + "/v1/inbound-sources/oauth/callback"
	sealedState, err := h.sealMailboxState(mailboxOAuthState{
		State:      stateVal,
		Verifier:   verifier,
		UserID:     u.ID,
		Provider:   provider,
		SourceID:   src.ID,
		ProjectID:  m.ProjectID,
		ProjectSl:  m.ProjectSlug,
		RedirectTo: callbackURL,
		ExpiresAt:  time.Now().UTC().Add(10 * time.Minute).Unix(),
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not seal OAuth state.")
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     mailboxOAuthCookie,
		Value:    sealedState,
		Path:     "/v1/inbound-sources/oauth",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   h.useSecureCookies(c),
		SameSite: http.SameSiteLaxMode,
	})
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {callbackURL},
		"scope":                 {scope},
		"state":                 {stateVal},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	if provider == "gmail" {
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
	}
	c.Redirect(http.StatusFound, authURL+"?"+q.Encode())
}

// callbackInboundSourceOAuth exchanges the OAuth code using PKCE and seals the refresh/access token onto the inbound source.
func (h *handlers) callbackInboundSourceOAuth(c *gin.Context) {
	cookieVal, err := c.Cookie(mailboxOAuthCookie)
	if err != nil || cookieVal == "" {
		fail(c, http.StatusBadRequest, "invalid_oauth_state", "Missing OAuth session state cookie.")
		return
	}
	st, err := h.openMailboxState(cookieVal)
	if err != nil || time.Now().UTC().Unix() > st.ExpiresAt {
		fail(c, http.StatusBadRequest, "invalid_oauth_state", "OAuth session state is invalid or expired.")
		return
	}
	u := userOf(c)
	if st.UserID == "" || u.ID != st.UserID {
		fail(c, http.StatusForbidden, "invalid_oauth_state", "OAuth state belongs to a different signed-in user.")
		return
	}
	if st.State == "" || c.Query("state") != st.State {
		fail(c, http.StatusBadRequest, "invalid_oauth_state", "OAuth state mismatch.")
		return
	}
	projects, err := h.store.EnsurePersonalProject(c.Request.Context(), u, store.EventActor{UserID: u.ID, IP: peerIP(c)})
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not verify workspace membership.")
		return
	}
	var allowed bool
	for _, p := range projects {
		if p.ProjectID == st.ProjectID {
			if p.RequireTOTP && !u.TOTPEnabled {
				fail(c, http.StatusForbidden, "totp_required", "This workspace requires authenticator two-factor authentication.")
				return
			}
			allowed = apikey.Allows(roleScopes(p.Role), apikey.InboundAdmin)
			break
		}
	}
	if !allowed {
		fail(c, http.StatusForbidden, "forbidden", "Your role can no longer manage inbound sources in this workspace.")
		return
	}
	code := strings.TrimSpace(c.Query("code"))
	if code == "" {
		fail(c, http.StatusBadRequest, "invalid_request", "Missing authorization code from OAuth provider.")
		return
	}
	_, tokenURL, _, clientID, clientSecret := h.mailboxOAuthEndpoints(st.Provider)
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {st.RedirectTo},
		"client_id":     {clientID},
		"code_verifier": {st.Verifier},
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	hc := h.cfClient()
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not build token exchange request.")
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		fail(c, http.StatusBadGateway, "oauth_exchange_failed", "Could not contact the OAuth token endpoint.")
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail(c, http.StatusBadGateway, "oauth_exchange_failed", "OAuth token endpoint rejected the authorization code.")
		return
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil || (tok.AccessToken == "" && tok.RefreshToken == "") {
		fail(c, http.StatusBadGateway, "oauth_exchange_failed", "OAuth token response contained no usable tokens.")
		return
	}
	src, err := h.store.GetInboundSource(c.Request.Context(), st.ProjectID, st.SourceID)
	if err != nil {
		fail(c, http.StatusNotFound, "not_found", "Inbound source no longer exists.")
		return
	}
	creds := store.InboundSourceCredentials{}
	if len(src.CredentialsEncrypted) > 0 {
		if plain, openErr := secret.OpenWith(h.secretKeyring, h.secretKey, src.CredentialsEncrypted); openErr == nil {
			_ = json.Unmarshal(plain, &creds)
		}
	}
	if tok.AccessToken != "" {
		creds.AccessToken = tok.AccessToken
	}
	if tok.RefreshToken != "" {
		creds.OAuthRefreshToken = tok.RefreshToken
		creds.OAuthProvider = st.Provider
	}
	credRaw, err := json.Marshal(creds)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not encode OAuth mailbox credentials.")
		return
	}
	sealed, err := secret.SealWith(h.secretKeyring, h.secretKey, credRaw)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal_error", "Could not seal OAuth mailbox credentials.")
		return
	}
	if err := h.store.UpdateInboundSourceCredentials(c.Request.Context(), src.ID, sealed); err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not save OAuth mailbox credentials.")
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     mailboxOAuthCookie,
		Value:    "",
		Path:     "/v1/inbound-sources/oauth",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.useSecureCookies(c),
	})
	dest := "/providers"
	if st.ProjectSl != "" {
		dest = "/p/" + url.PathEscape(st.ProjectSl) + "/providers?oauth=connected"
	}
	c.Redirect(http.StatusFound, dest)
}
