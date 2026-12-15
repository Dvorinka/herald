package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

type createProviderRequest struct {
	Name              string  `json:"name"`
	Type              string  `json:"type"`
	Region            *string `json:"region"`
	AccessKeyID       *string `json:"access_key_id"`
	SecretAccessKey   *string `json:"secret_access_key"`
	ServerToken       *string `json:"server_token"`
	MessageStream     *string `json:"message_stream"`
	WebhookUsername   *string `json:"webhook_username"`
	WebhookPassword   *string `json:"webhook_password"`
	APIKey            *string `json:"api_key"`
	SigningKey        *string `json:"signing_key"`
	Domain            *string `json:"domain"`
	PublicKey         *string `json:"public_key"`
	APIToken          *string `json:"api_token"`
	AccountID         *string `json:"account_id"`
	ProjectID         *string `json:"project_id"`
	Host              *string `json:"host"`
	Port              *int    `json:"port"`
	Username          *string `json:"username"`
	Password          *string `json:"password"`
	Security          *string `json:"security"`
	HELO              *string `json:"helo"`
	AuthMethod        *string `json:"auth_method"`
	OAuthProvider     *string `json:"oauth_provider"`
	OAuthTenantID     *string `json:"oauth_tenant_id"`
	OAuthClientID     *string `json:"oauth_client_id"`
	OAuthClientSecret *string `json:"oauth_client_secret"`
	OAuthRefreshToken *string `json:"oauth_refresh_token"`
	OAuthScope        *string `json:"oauth_scope"`
	OAuthTokenURL     *string `json:"oauth_token_url"`
}

type updateProviderRequest struct {
	Name              *string `json:"name"`
	Type              *string `json:"type"`
	Region            *string `json:"region"`
	AccessKeyID       *string `json:"access_key_id"`
	SecretAccessKey   *string `json:"secret_access_key"`
	ServerToken       *string `json:"server_token"`
	MessageStream     *string `json:"message_stream"`
	WebhookUsername   *string `json:"webhook_username"`
	WebhookPassword   *string `json:"webhook_password"`
	APIKey            *string `json:"api_key"`
	SigningKey        *string `json:"signing_key"`
	Domain            *string `json:"domain"`
	PublicKey         *string `json:"public_key"`
	APIToken          *string `json:"api_token"`
	AccountID         *string `json:"account_id"`
	ProjectID         *string `json:"project_id"`
	Host              *string `json:"host"`
	Port              *int    `json:"port"`
	Username          *string `json:"username"`
	Password          *string `json:"password"`
	Security          *string `json:"security"`
	HELO              *string `json:"helo"`
	AuthMethod        *string `json:"auth_method"`
	OAuthProvider     *string `json:"oauth_provider"`
	OAuthTenantID     *string `json:"oauth_tenant_id"`
	OAuthClientID     *string `json:"oauth_client_id"`
	OAuthClientSecret *string `json:"oauth_client_secret"`
	OAuthRefreshToken *string `json:"oauth_refresh_token"`
	OAuthScope        *string `json:"oauth_scope"`
	OAuthTokenURL     *string `json:"oauth_token_url"`
}

func trimmedPtr(s *string, maxRunes int) (*string, bool) {
	if s == nil {
		return nil, true
	}
	v := strings.TrimSpace(*s)
	if utf8.RuneCountInString(v) > maxRunes {
		return nil, false
	}
	return &v, true
}

// rawPtr copies a credential value without trimming: secrets are stored
// byte-for-byte as sent.
func rawPtr(s *string, maxRunes int) (*string, bool) {
	if s == nil {
		return nil, true
	}
	if utf8.RuneCountInString(*s) > maxRunes {
		return nil, false
	}
	v := *s
	return &v, true
}

func strPtrValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func validProviderSecurity(s string) bool {
	return s == "starttls" || s == "tls" || s == "none"
}

// validOAuthProvider reports whether s names a token endpoint the SMTP
// XOAUTH2 exchange knows: empty (Google's default), "google" or
// "microsoft" (tenant via oauth_tenant_id).
func validOAuthProvider(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "google", "microsoft":
		return true
	}
	return false
}

// smtpOAuthConfigured reports whether creds carry the complete OAuth2
// refresh-token trio an XOAUTH2 sign-in exchanges.
func smtpOAuthConfigured(creds store.ProviderCredentials) bool {
	return strings.TrimSpace(creds.OAuthClientID) != "" && strings.TrimSpace(creds.OAuthClientSecret) != "" && strings.TrimSpace(creds.OAuthRefreshToken) != ""
}

// providerJSON never includes credentials: they are write-only. credentials_set
// reports whether any secret is stored, computed by decrypting the blob
// (a blob this instance cannot read reports false rather than failing reads).
func (h *handlers) providerJSON(p store.Provider) gin.H {
	set := false
	if plain, err := secret.Open(h.secretKey, p.CredentialsEncrypted); err == nil {
		if creds, err := store.UnmarshalProviderCredentials(plain); err == nil {
			set = creds.AccessKeyID != "" || creds.SecretAccessKey != "" || creds.Username != "" || creds.Password != "" || creds.ServerToken != "" || creds.WebhookPassword != "" || creds.APIKey != "" || creds.SigningKey != "" || creds.APIToken != "" || creds.WebhookPublicKey != "" || creds.OAuthClientID != "" || creds.OAuthClientSecret != "" || creds.OAuthRefreshToken != ""
		}
	}
	return gin.H{"id": p.ID, "name": p.Name, "type": p.Type, "region": p.Region, "host": p.Host,
		"port": p.Port, "security": p.Security, "helo": p.HELO, "credentials_set": set,
		"created_at": p.CreatedAt, "updated_at": p.UpdatedAt}
}

func (h *handlers) sealCredentials(creds store.ProviderCredentials) ([]byte, error) {
	plain, err := creds.Marshal()
	if err != nil {
		return nil, err
	}
	return secret.Seal(h.secretKey, plain)
}

func (h *handlers) openCredentials(p store.Provider) (store.ProviderCredentials, error) {
	plain, err := secret.Open(h.secretKey, p.CredentialsEncrypted)
	if err != nil {
		return store.ProviderCredentials{}, err
	}
	return store.UnmarshalProviderCredentials(plain)
}

func (h *handlers) createProvider(c *gin.Context) {
	var req createProviderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid provider JSON.")
		return
	}
	name, ok := trimmedPtr(&req.Name, 120)
	typ := strings.ToLower(strings.TrimSpace(req.Type))
	if !ok || name == nil || *name == "" || (typ != "ses" && typ != "smtp" && typ != "postmark" && typ != "mailgun" && typ != "sendgrid" && typ != "brevo" && typ != "direct" && typ != "scaleway" && typ != "sesv2" && typ != "cloudflare" && typ != "resend" && typ != "mailjet" && typ != "sparkpost") {
		fail(c, http.StatusBadRequest, "invalid_request", "name and a type of ses, smtp, postmark, mailgun, sendgrid, brevo, direct, scaleway, sesv2, cloudflare, resend, mailjet or sparkpost are required.")

		return
	}
	p := store.Provider{ProjectID: keyOf(c).ProjectID, Name: *name, Type: typ}
	var creds store.ProviderCredentials
	if typ == "ses" || typ == "sesv2" {
		region, okRegion := trimmedPtr(req.Region, 64)
		access, okAccess := rawPtr(req.AccessKeyID, 512)
		secretKey, okSecret := rawPtr(req.SecretAccessKey, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		if !okRegion || !okAccess || !okSecret || !okHost || region == nil || *region == "" || access == nil || strings.TrimSpace(*access) == "" || secretKey == nil || strings.TrimSpace(*secretKey) == "" || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "An ses or sesv2 provider needs region, access_key_id and secret_access_key; host is an optional sesv2 API base URL override.")
			return
		}
		p.Region = region
		if typ == "sesv2" && host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{AccessKeyID: *access, SecretAccessKey: *secretKey}
	} else if typ == "postmark" {
		token, okToken := rawPtr(req.ServerToken, 512)
		stream, okStream := trimmedPtr(req.MessageStream, 128)
		whUser, okUser := rawPtr(req.WebhookUsername, 512)
		whPass, okPass := rawPtr(req.WebhookPassword, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		whUserVal, whPassVal := strPtrValue(whUser), strPtrValue(whPass)
		if !okToken || !okStream || !okUser || !okPass || !okHost || token == nil || strings.TrimSpace(*token) == "" || (whUserVal == "") != (whPassVal == "") || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A postmark provider needs server_token; webhook_username and webhook_password must be sent together.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{
			ServerToken: *token, MessageStream: strPtrValue(stream),
			WebhookUsername: whUserVal, WebhookPassword: whPassVal,
		}
	} else if typ == "mailgun" {
		key, okKey := rawPtr(req.APIKey, 512)
		signing, okSigning := rawPtr(req.SigningKey, 512)
		domain, okDomain := trimmedPtr(req.Domain, 253)
		host, okHost := trimmedPtr(req.Host, 253)
		if !okKey || !okSigning || !okDomain || !okHost || key == nil || strings.TrimSpace(*key) == "" || (domain != nil && strings.ContainsAny(*domain, " \t\r\n/")) || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A mailgun provider needs api_key; signing_key is optional and domain must be a domain name.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{
			APIKey: *key, SigningKey: strPtrValue(signing), Domain: strPtrValue(domain),
		}
	} else if typ == "brevo" {
		key, okKey := rawPtr(req.APIKey, 512)
		whUser, okUser := rawPtr(req.WebhookUsername, 512)
		whPass, okPass := rawPtr(req.WebhookPassword, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		whUserVal, whPassVal := strPtrValue(whUser), strPtrValue(whPass)
		if !okKey || !okUser || !okPass || !okHost || key == nil || strings.TrimSpace(*key) == "" || (whUserVal == "") != (whPassVal == "") || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A brevo provider needs api_key; webhook_username and webhook_password must be sent together.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{
			APIKey:          *key,
			WebhookUsername: whUserVal, WebhookPassword: whPassVal,
		}
	} else if typ == "scaleway" {
		key, okKey := rawPtr(req.APIKey, 512)
		proj, okProj := trimmedPtr(req.ProjectID, 128)
		region, okRegion := trimmedPtr(req.Region, 64)
		whUser, okUser := rawPtr(req.WebhookUsername, 512)
		whPass, okPass := rawPtr(req.WebhookPassword, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		whUserVal, whPassVal := strPtrValue(whUser), strPtrValue(whPass)
		if !okKey || !okProj || !okRegion || !okUser || !okPass || !okHost || key == nil || strings.TrimSpace(*key) == "" || proj == nil || *proj == "" || strings.ContainsAny(*proj, " \t\r\n/") || (region != nil && strings.ContainsAny(*region, " \t\r\n/")) || (whUserVal == "") != (whPassVal == "") || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A scaleway provider needs api_key (the IAM secret key) and project_id; webhook_username and webhook_password must be sent together.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		if region != nil && *region != "" {
			p.Region = region
		}
		creds = store.ProviderCredentials{
			APIKey: *key, ProjectID: *proj,
			WebhookUsername: whUserVal, WebhookPassword: whPassVal,
		}
	} else if typ == "sparkpost" {
		key, okKey := rawPtr(req.APIKey, 512)
		whUser, okUser := rawPtr(req.WebhookUsername, 512)
		whPass, okPass := rawPtr(req.WebhookPassword, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		whUserVal, whPassVal := strPtrValue(whUser), strPtrValue(whPass)
		if !okKey || !okUser || !okPass || !okHost || key == nil || strings.TrimSpace(*key) == "" || (whUserVal == "") != (whPassVal == "") || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A sparkpost provider needs api_key; webhook_username and webhook_password must be sent together.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{
			APIKey:          *key,
			WebhookUsername: whUserVal, WebhookPassword: whPassVal,
		}
	} else if typ == "scaleway" {
		key, okKey := rawPtr(req.APIKey, 512)
		proj, okProj := trimmedPtr(req.ProjectID, 128)
		region, okRegion := trimmedPtr(req.Region, 64)
		whUser, okUser := rawPtr(req.WebhookUsername, 512)
		whPass, okPass := rawPtr(req.WebhookPassword, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		whUserVal, whPassVal := strPtrValue(whUser), strPtrValue(whPass)
		if !okKey || !okProj || !okRegion || !okUser || !okPass || !okHost || key == nil || strings.TrimSpace(*key) == "" || proj == nil || *proj == "" || strings.ContainsAny(*proj, " \t\r\n/") || (region != nil && strings.ContainsAny(*region, " \t\r\n/")) || (whUserVal == "") != (whPassVal == "") || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A scaleway provider needs api_key (the IAM secret key) and project_id; webhook_username and webhook_password must be sent together.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		if region != nil && *region != "" {
			p.Region = region
		}
		creds = store.ProviderCredentials{
			APIKey: *key, ProjectID: *proj,
			WebhookUsername: whUserVal, WebhookPassword: whPassVal,
		}
	} else if typ == "mailjet" {
		key, okKey := rawPtr(req.APIKey, 512)
		secret, okSecret := rawPtr(req.SigningKey, 512)
		whUser, okUser := rawPtr(req.WebhookUsername, 512)
		whPass, okPass := rawPtr(req.WebhookPassword, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		whUserVal, whPassVal := strPtrValue(whUser), strPtrValue(whPass)
		if !okKey || !okSecret || !okUser || !okPass || !okHost || key == nil || strings.TrimSpace(*key) == "" || secret == nil || strings.TrimSpace(*secret) == "" || (whUserVal == "") != (whPassVal == "") || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A mailjet provider needs api_key (public key) and signing_key (secret key); webhook_username and webhook_password must be sent together.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{
			APIKey: *key, SigningKey: *secret,
			WebhookUsername: whUserVal, WebhookPassword: whPassVal,
		}
	} else if typ == "direct" {
		// Direct delivery needs no credentials or host: herald
		// resolves each recipient domain's MX itself. The optional
		// helo row field is its EHLO name (the instance fallback is
		// HERALD_DIRECT_HELO).
		helo, okHelo := trimmedPtr(req.HELO, 255)
		if !okHelo || (helo != nil && strings.ContainsAny(*helo, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A direct provider takes no credentials; helo is an optional EHLO hostname without spaces.")
			return
		}
		if helo != nil && *helo != "" {
			p.HELO = helo
		}
		creds = store.ProviderCredentials{}
	} else if typ == "cloudflare" {
		token, okToken := rawPtr(req.APIToken, 512)
		account, okAccount := trimmedPtr(req.AccountID, 128)
		whUser, okUser := rawPtr(req.WebhookUsername, 512)
		whPass, okPass := rawPtr(req.WebhookPassword, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		whUserVal, whPassVal := strPtrValue(whUser), strPtrValue(whPass)
		if !okToken || !okAccount || !okUser || !okPass || !okHost || token == nil || strings.TrimSpace(*token) == "" || account == nil || *account == "" || strings.ContainsAny(*account, " \t\r\n/") || (whUserVal == "") != (whPassVal == "") || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A cloudflare provider needs api_token and account_id; webhook_username and webhook_password must be sent together.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{
			APIToken: *token, AccountID: *account,
			WebhookUsername: whUserVal, WebhookPassword: whPassVal,
		}
	} else if typ == "direct" {
		// Direct delivery needs no credentials or host: herald
		// resolves each recipient domain's MX itself. The optional
		// helo row field is its EHLO name (the instance fallback is
		// HERALD_DIRECT_HELO).
		helo, okHelo := trimmedPtr(req.HELO, 255)
		if !okHelo || (helo != nil && strings.ContainsAny(*helo, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A direct provider takes no credentials; helo is an optional EHLO hostname without spaces.")
			return
		}
		if helo != nil && *helo != "" {
			p.HELO = helo
		}
		creds = store.ProviderCredentials{}
	} else if typ == "resend" {
		key, okKey := rawPtr(req.APIKey, 512)
		signing, okSigning := rawPtr(req.SigningKey, 512)
		host, okHost := trimmedPtr(req.Host, 253)
		if !okKey || !okSigning || !okHost || key == nil || strings.TrimSpace(*key) == "" || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A resend provider needs api_key; signing_key is optional.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{
			APIKey: *key, SigningKey: strPtrValue(signing),
		}
	} else if typ == "sendgrid" {
		key, okKey := rawPtr(req.APIKey, 512)
		pub, okPub := rawPtr(req.PublicKey, 1024)
		host, okHost := trimmedPtr(req.Host, 253)
		if !okKey || !okPub || !okHost || key == nil || strings.TrimSpace(*key) == "" || (host != nil && strings.ContainsAny(*host, " \t\r\n")) {
			fail(c, http.StatusBadRequest, "invalid_request", "A sendgrid provider needs api_key; public_key is optional and host must be an API base URL without spaces.")
			return
		}
		if host != nil && *host != "" {
			p.Host = host
		}
		creds = store.ProviderCredentials{
			APIKey: *key, WebhookPublicKey: strPtrValue(pub),
		}
	} else {
		host, okHost := trimmedPtr(req.Host, 253)
		username, okUser := rawPtr(req.Username, 512)
		password, okPass := rawPtr(req.Password, 512)
		helo, okHelo := trimmedPtr(req.HELO, 255)
		authMethod := ""
		if req.AuthMethod != nil {
			authMethod = strings.ToLower(strings.TrimSpace(*req.AuthMethod))
		}
		oauthProvider, okOAuthProvider := trimmedPtr(req.OAuthProvider, 32)
		oauthTenant, okOAuthTenant := trimmedPtr(req.OAuthTenantID, 128)
		oauthClientID, okOAuthClientID := rawPtr(req.OAuthClientID, 512)
		oauthClientSecret, okOAuthClientSecret := rawPtr(req.OAuthClientSecret, 512)
		oauthRefresh, okOAuthRefresh := rawPtr(req.OAuthRefreshToken, 4096)
		oauthScope, okOAuthScope := trimmedPtr(req.OAuthScope, 512)
		oauthTokenURL, okOAuthTokenURL := trimmedPtr(req.OAuthTokenURL, 1024)
		security := "starttls"
		okSecurity := true
		if req.Security != nil {
			security = strings.ToLower(strings.TrimSpace(*req.Security))
			okSecurity = validProviderSecurity(security)
		}
		port := 587
		okPort := true
		if req.Port != nil {
			port = *req.Port
			okPort = port >= 1 && port <= 65535
		}
		if !okHost || !okUser || !okPass || !okHelo || !okOAuthProvider || !okOAuthTenant || !okOAuthClientID || !okOAuthClientSecret || !okOAuthRefresh || !okOAuthScope || !okOAuthTokenURL || !okSecurity || !okPort || host == nil || *host == "" || strings.ContainsAny(*host, " \t\r\n") || !provider.ValidAuthMethod(authMethod) || !validOAuthProvider(strPtrValue(oauthProvider)) || (authMethod == "xoauth2" && (strings.TrimSpace(strPtrValue(oauthClientID)) == "" || strings.TrimSpace(strPtrValue(oauthClientSecret)) == "" || strings.TrimSpace(strPtrValue(oauthRefresh)) == "")) {
			fail(c, http.StatusBadRequest, "invalid_request", "An smtp provider needs a host; port must be 1-65535, security one of starttls, tls or none, auth_method one of auto, plain, login, cram-md5 or xoauth2, and xoauth2 needs oauth_client_id, oauth_client_secret and oauth_refresh_token.")
			return
		}
		p.Host, p.Port, p.Security, p.HELO = host, &port, &security, helo
		creds = store.ProviderCredentials{
			Username: strPtrValue(username), Password: strPtrValue(password),
			AuthMethod: authMethod, OAuthProvider: strings.ToLower(strPtrValue(oauthProvider)), OAuthTenantID: strPtrValue(oauthTenant),
			OAuthClientID: strPtrValue(oauthClientID), OAuthClientSecret: strPtrValue(oauthClientSecret), OAuthRefreshToken: strPtrValue(oauthRefresh),
			OAuthScope: strPtrValue(oauthScope), OAuthTokenURL: strPtrValue(oauthTokenURL),
		}
	}
	sealed, err := h.sealCredentials(creds)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Provider credentials cannot be encrypted with this configuration.")
		return
	}
	p.CredentialsEncrypted = sealed
	created, err := h.store.CreateProvider(c.Request.Context(), p, actorOf(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "provider_exists", "A provider with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the provider. Try again shortly.")
		return
	}
	c.JSON(http.StatusCreated, h.providerJSON(created))
}

func (h *handlers) listProviders(c *gin.Context) {
	providers, err := h.store.ListProviders(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list providers. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, p := range providers {
		data = append(data, h.providerJSON(p))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getProvider(c *gin.Context) {
	p, err := h.store.GetProvider(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no provider with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.providerJSON(p))
}

func (h *handlers) updateProvider(c *gin.Context) {
	var req updateProviderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid provider JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	p, err := h.store.GetProvider(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no provider with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
		return
	}
	if req.Type != nil && strings.ToLower(strings.TrimSpace(*req.Type)) != p.Type {
		fail(c, http.StatusBadRequest, "invalid_request", "A provider's type cannot be changed; create a new provider instead.")
		return
	}
	invalid := func(msg string) {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
	}
	if req.Name != nil {
		name, ok := trimmedPtr(req.Name, 120)
		if !ok || *name == "" {
			invalid("name must be non-blank and at most 120 characters.")
			return
		}
		p.Name = *name
	}
	creds, err := h.openCredentials(p)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Provider credentials cannot be read with this instance key.")
		return
	}
	if p.Type == "ses" || p.Type == "sesv2" {
		if req.Region != nil {
			region, ok := trimmedPtr(req.Region, 64)
			if !ok {
				invalid("region must be at most 64 characters.")
				return
			}
			p.Region = region
		}
		if p.Region == nil || *p.Region == "" {
			invalid("An ses or sesv2 provider needs a region.")
			return
		}
		if req.AccessKeyID != nil {
			v, ok := rawPtr(req.AccessKeyID, 512)
			if !ok {
				invalid("access_key_id must be at most 512 characters.")
				return
			}
			creds.AccessKeyID = *v
		}
		if req.SecretAccessKey != nil {
			v, ok := rawPtr(req.SecretAccessKey, 512)
			if !ok {
				invalid("secret_access_key must be at most 512 characters.")
				return
			}
			creds.SecretAccessKey = *v
		}
		if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
			invalid("An ses or sesv2 provider needs access_key_id and secret_access_key.")
			return
		}
		if p.Type == "sesv2" && req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a SESv2 API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "postmark" {
		if req.ServerToken != nil {
			v, ok := rawPtr(req.ServerToken, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A postmark provider needs a non-empty server_token.")
				return
			}
			creds.ServerToken = *v
		}
		if req.MessageStream != nil {
			v, ok := trimmedPtr(req.MessageStream, 128)
			if !ok {
				invalid("message_stream must be at most 128 characters.")
				return
			}
			creds.MessageStream = *v
		}
		if req.WebhookUsername != nil {
			v, ok := rawPtr(req.WebhookUsername, 512)
			if !ok {
				invalid("webhook_username must be at most 512 characters.")
				return
			}
			creds.WebhookUsername = *v
		}
		if req.WebhookPassword != nil {
			v, ok := rawPtr(req.WebhookPassword, 512)
			if !ok {
				invalid("webhook_password must be at most 512 characters.")
				return
			}
			creds.WebhookPassword = *v
		}
		if (creds.WebhookUsername == "") != (creds.WebhookPassword == "") {
			invalid("webhook_username and webhook_password must be set together or both cleared.")
			return
		}
		if creds.ServerToken == "" {
			invalid("A postmark provider needs server_token.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a Postmark API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "mailgun" {
		if req.APIKey != nil {
			v, ok := rawPtr(req.APIKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A mailgun provider needs a non-empty api_key.")
				return
			}
			creds.APIKey = *v
		}
		if req.SigningKey != nil {
			v, ok := rawPtr(req.SigningKey, 512)
			if !ok {
				invalid("signing_key must be at most 512 characters.")
				return
			}
			creds.SigningKey = *v
		}
		if req.Domain != nil {
			v, ok := trimmedPtr(req.Domain, 253)
			if !ok || strings.ContainsAny(*v, " \t\r\n/") {
				invalid("domain must be a domain name without spaces or slashes.")
				return
			}
			creds.Domain = *v
		}
		if creds.APIKey == "" {
			invalid("A mailgun provider needs api_key.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a Mailgun API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "brevo" {
		if req.APIKey != nil {
			v, ok := rawPtr(req.APIKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A brevo provider needs a non-empty api_key.")
				return
			}
			creds.APIKey = *v
		}
		if req.WebhookUsername != nil {
			v, ok := rawPtr(req.WebhookUsername, 512)
			if !ok {
				invalid("webhook_username must be at most 512 characters.")
				return
			}
			creds.WebhookUsername = *v
		}
		if req.WebhookPassword != nil {
			v, ok := rawPtr(req.WebhookPassword, 512)
			if !ok {
				invalid("webhook_password must be at most 512 characters.")
				return
			}
			creds.WebhookPassword = *v
		}
		if (creds.WebhookUsername == "") != (creds.WebhookPassword == "") {
			invalid("webhook_username and webhook_password must be set together or both cleared.")
			return
		}
		if creds.APIKey == "" {
			invalid("A brevo provider needs api_key.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a Brevo API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "scaleway" {
		if req.APIKey != nil {
			v, ok := rawPtr(req.APIKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A scaleway provider needs a non-empty api_key.")
				return
			}
			creds.APIKey = *v
		}
		if req.ProjectID != nil {
			v, ok := trimmedPtr(req.ProjectID, 128)
			if !ok || *v == "" || strings.ContainsAny(*v, " \t\r\n/") {
				invalid("A scaleway provider needs a non-empty project_id.")
				return
			}
			creds.ProjectID = *v
		}
		if req.Region != nil {
			v, ok := trimmedPtr(req.Region, 64)
			if !ok || strings.ContainsAny(*v, " \t\r\n/") {
				invalid("region must be a Scaleway region such as fr-par.")
				return
			}
			if *v == "" {
				p.Region = nil
			} else {
				p.Region = v
			}
		}
		if req.WebhookUsername != nil {
			v, ok := rawPtr(req.WebhookUsername, 512)
			if !ok {
				invalid("webhook_username must be at most 512 characters.")
				return
			}
			creds.WebhookUsername = *v
		}
		if req.WebhookPassword != nil {
			v, ok := rawPtr(req.WebhookPassword, 512)
			if !ok {
				invalid("webhook_password must be at most 512 characters.")
				return
			}
			creds.WebhookPassword = *v
		}
		if (creds.WebhookUsername == "") != (creds.WebhookPassword == "") {
			invalid("webhook_username and webhook_password must be set together or both cleared.")
			return
		}
		if creds.APIKey == "" || creds.ProjectID == "" {
			invalid("A scaleway provider needs api_key and project_id.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a Scaleway TEM API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "sparkpost" {
		if req.APIKey != nil {
			v, ok := rawPtr(req.APIKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A sparkpost provider needs a non-empty api_key.")
				return
			}
			creds.APIKey = *v
		}
		if req.WebhookUsername != nil {
			v, ok := rawPtr(req.WebhookUsername, 512)
			if !ok {
				invalid("webhook_username must be at most 512 characters.")
				return
			}
			creds.WebhookUsername = *v
		}
		if req.WebhookPassword != nil {
			v, ok := rawPtr(req.WebhookPassword, 512)
			if !ok {
				invalid("webhook_password must be at most 512 characters.")
				return
			}
			creds.WebhookPassword = *v
		}
		if (creds.WebhookUsername == "") != (creds.WebhookPassword == "") {
			invalid("webhook_username and webhook_password must be set together or both cleared.")
			return
		}
		if creds.APIKey == "" {
			invalid("A sparkpost provider needs api_key.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a SparkPost API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "scaleway" {
		if req.APIKey != nil {
			v, ok := rawPtr(req.APIKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A scaleway provider needs a non-empty api_key.")
				return
			}
			creds.APIKey = *v
		}
		if req.ProjectID != nil {
			v, ok := trimmedPtr(req.ProjectID, 128)
			if !ok || *v == "" || strings.ContainsAny(*v, " \t\r\n/") {
				invalid("A scaleway provider needs a non-empty project_id.")
				return
			}
			creds.ProjectID = *v
		}
		if req.Region != nil {
			v, ok := trimmedPtr(req.Region, 64)
			if !ok || strings.ContainsAny(*v, " \t\r\n/") {
				invalid("region must be a Scaleway region such as fr-par.")
				return
			}
			if *v == "" {
				p.Region = nil
			} else {
				p.Region = v
			}
		}
		if req.WebhookUsername != nil {
			v, ok := rawPtr(req.WebhookUsername, 512)
			if !ok {
				invalid("webhook_username must be at most 512 characters.")
				return
			}
			creds.WebhookUsername = *v
		}
		if req.WebhookPassword != nil {
			v, ok := rawPtr(req.WebhookPassword, 512)
			if !ok {
				invalid("webhook_password must be at most 512 characters.")
				return
			}
			creds.WebhookPassword = *v
		}
		if (creds.WebhookUsername == "") != (creds.WebhookPassword == "") {
			invalid("webhook_username and webhook_password must be set together or both cleared.")
			return
		}
		if creds.APIKey == "" || creds.ProjectID == "" {
			invalid("A scaleway provider needs api_key and project_id.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a Scaleway TEM API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "mailjet" {
		if req.APIKey != nil {
			v, ok := rawPtr(req.APIKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A mailjet provider needs a non-empty api_key.")
				return
			}
			creds.APIKey = *v
		}
		if req.SigningKey != nil {
			v, ok := rawPtr(req.SigningKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A mailjet provider needs a non-empty signing_key (secret key).")
				return
			}
			creds.SigningKey = *v
		}
		if req.WebhookUsername != nil {
			v, ok := rawPtr(req.WebhookUsername, 512)
			if !ok {
				invalid("webhook_username must be at most 512 characters.")
				return
			}
			creds.WebhookUsername = *v
		}
		if req.WebhookPassword != nil {
			v, ok := rawPtr(req.WebhookPassword, 512)
			if !ok {
				invalid("webhook_password must be at most 512 characters.")
				return
			}
			creds.WebhookPassword = *v
		}
		if (creds.WebhookUsername == "") != (creds.WebhookPassword == "") {
			invalid("webhook_username and webhook_password must be set together or both cleared.")
			return
		}
		if creds.APIKey == "" || creds.SigningKey == "" {
			invalid("A mailjet provider needs api_key and signing_key (secret key).")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a Mailjet API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "direct" {
		if req.HELO != nil {
			helo, ok := trimmedPtr(req.HELO, 255)
			if !ok || strings.ContainsAny(*helo, " \t\r\n") {
				invalid("helo must be a hostname without spaces and at most 255 characters.")
				return
			}
			if *helo == "" {
				p.HELO = nil
			} else {
				p.HELO = helo
			}
		}
	} else if p.Type == "cloudflare" {
		if req.APIToken != nil {
			v, ok := rawPtr(req.APIToken, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A cloudflare provider needs a non-empty api_token.")
				return
			}
			creds.APIToken = *v
		}
		if req.AccountID != nil {
			v, ok := trimmedPtr(req.AccountID, 128)
			if !ok || *v == "" || strings.ContainsAny(*v, " \t\r\n/") {
				invalid("A cloudflare provider needs a non-empty account_id without spaces or slashes.")
				return
			}
			creds.AccountID = *v
		}
		if req.WebhookUsername != nil {
			v, ok := rawPtr(req.WebhookUsername, 512)
			if !ok {
				invalid("webhook_username must be at most 512 characters.")
				return
			}
			creds.WebhookUsername = *v
		}
		if req.WebhookPassword != nil {
			v, ok := rawPtr(req.WebhookPassword, 512)
			if !ok {
				invalid("webhook_password must be at most 512 characters.")
				return
			}
			creds.WebhookPassword = *v
		}
		if (creds.WebhookUsername == "") != (creds.WebhookPassword == "") {
			invalid("webhook_username and webhook_password must be set together or both cleared.")
			return
		}
		if creds.APIToken == "" || creds.AccountID == "" {
			invalid("A cloudflare provider needs api_token and account_id.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a Cloudflare API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "direct" {
		if req.HELO != nil {
			helo, ok := trimmedPtr(req.HELO, 255)
			if !ok || strings.ContainsAny(*helo, " \t\r\n") {
				invalid("helo must be a hostname without spaces and at most 255 characters.")
				return
			}
			if *helo == "" {
				p.HELO = nil
			} else {
				p.HELO = helo
			}
		}
	} else if p.Type == "resend" {
		if req.APIKey != nil {
			v, ok := rawPtr(req.APIKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A resend provider needs a non-empty api_key.")
				return
			}
			creds.APIKey = *v
		}
		if req.SigningKey != nil {
			v, ok := rawPtr(req.SigningKey, 512)
			if !ok {
				invalid("signing_key must be at most 512 characters.")
				return
			}
			creds.SigningKey = *v
		}
		if creds.APIKey == "" {
			invalid("A resend provider needs api_key.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a Resend API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else if p.Type == "sendgrid" {
		if req.APIKey != nil {
			v, ok := rawPtr(req.APIKey, 512)
			if !ok || strings.TrimSpace(*v) == "" {
				invalid("A sendgrid provider needs a non-empty api_key.")
				return
			}
			creds.APIKey = *v
		}
		if req.PublicKey != nil {
			v, ok := rawPtr(req.PublicKey, 1024)
			if !ok {
				invalid("public_key must be at most 1024 characters.")
				return
			}
			creds.WebhookPublicKey = *v
		}
		if creds.APIKey == "" {
			invalid("A sendgrid provider needs api_key.")
			return
		}
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a SendGrid API base URL without spaces.")
				return
			}
			if *host == "" {
				p.Host = nil
			} else {
				p.Host = host
			}
		}
	} else {
		if req.Host != nil {
			host, ok := trimmedPtr(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				invalid("host must be a hostname or IP without spaces.")
				return
			}
			p.Host = host
		}
		if p.Host == nil || *p.Host == "" {
			invalid("An smtp provider needs a host.")
			return
		}
		if req.Port != nil {
			if *req.Port < 1 || *req.Port > 65535 {
				invalid("port must be between 1 and 65535.")
				return
			}
			p.Port = req.Port
		}
		if req.Security != nil {
			security := strings.ToLower(strings.TrimSpace(*req.Security))
			if !validProviderSecurity(security) {
				invalid("security must be starttls, tls or none.")
				return
			}
			p.Security = &security
		}
		if req.HELO != nil {
			helo, ok := trimmedPtr(req.HELO, 255)
			if !ok {
				invalid("helo must be at most 255 characters.")
				return
			}
			p.HELO = helo
		}
		if req.Username != nil {
			v, ok := rawPtr(req.Username, 512)
			if !ok {
				invalid("username must be at most 512 characters.")
				return
			}
			creds.Username = *v
		}
		if req.Password != nil {
			v, ok := rawPtr(req.Password, 512)
			if !ok {
				invalid("password must be at most 512 characters.")
				return
			}
			creds.Password = *v
		}
		if req.AuthMethod != nil {
			v := strings.ToLower(strings.TrimSpace(*req.AuthMethod))
			if utf8.RuneCountInString(v) > 32 {
				invalid("auth_method must be at most 32 characters.")
				return
			}
			creds.AuthMethod = v
		}
		if req.OAuthProvider != nil {
			v, ok := trimmedPtr(req.OAuthProvider, 32)
			if !ok {
				invalid("oauth_provider must be at most 32 characters.")
				return
			}
			creds.OAuthProvider = strings.ToLower(*v)
		}
		if req.OAuthTenantID != nil {
			v, ok := trimmedPtr(req.OAuthTenantID, 128)
			if !ok {
				invalid("oauth_tenant_id must be at most 128 characters.")
				return
			}
			creds.OAuthTenantID = *v
		}
		if req.OAuthClientID != nil {
			v, ok := rawPtr(req.OAuthClientID, 512)
			if !ok {
				invalid("oauth_client_id must be at most 512 characters.")
				return
			}
			creds.OAuthClientID = *v
		}
		if req.OAuthClientSecret != nil {
			v, ok := rawPtr(req.OAuthClientSecret, 512)
			if !ok {
				invalid("oauth_client_secret must be at most 512 characters.")
				return
			}
			creds.OAuthClientSecret = *v
		}
		if req.OAuthRefreshToken != nil {
			v, ok := rawPtr(req.OAuthRefreshToken, 4096)
			if !ok {
				invalid("oauth_refresh_token must be at most 4096 characters.")
				return
			}
			creds.OAuthRefreshToken = *v
		}
		if req.OAuthScope != nil {
			v, ok := trimmedPtr(req.OAuthScope, 512)
			if !ok {
				invalid("oauth_scope must be at most 512 characters.")
				return
			}
			creds.OAuthScope = *v
		}
		if req.OAuthTokenURL != nil {
			v, ok := trimmedPtr(req.OAuthTokenURL, 1024)
			if !ok {
				invalid("oauth_token_url must be at most 1024 characters.")
				return
			}
			creds.OAuthTokenURL = *v
		}
		if !provider.ValidAuthMethod(creds.AuthMethod) || !validOAuthProvider(creds.OAuthProvider) {
			invalid("auth_method must be auto, plain, login, cram-md5 or xoauth2, and oauth_provider google or microsoft.")
			return
		}
		if creds.AuthMethod == "xoauth2" && !smtpOAuthConfigured(creds) {
			invalid("An smtp provider with auth_method xoauth2 needs oauth_client_id, oauth_client_secret and oauth_refresh_token.")
			return
		}
	}
	sealed, err := h.sealCredentials(creds)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Provider credentials cannot be encrypted with this configuration.")
		return
	}
	p.CredentialsEncrypted = sealed
	updated, err := h.store.UpdateProvider(ctx, projectID, p, actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no provider with that id in this project.")
		return
	}
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "provider_exists", "A provider with that name already exists in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the provider. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.providerJSON(updated))
}

func (h *handlers) deleteProvider(c *gin.Context) {
	err := h.store.DeleteProvider(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrProviderInUse) {
		fail(c, http.StatusConflict, "provider_in_use", "A domain still selects this provider or it is a project default; change that selection first.")
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no provider with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the provider. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

// postmarkBaseURL is the row's optional API base-URL override (host),
// empty for the provider's default endpoint (Postmark, Mailgun, Brevo, Resend).
func postmarkBaseURL(p store.Provider) string {
	if p.Host != nil {
		return strings.TrimSpace(*p.Host)
	}
	return ""
}

// smtpOAuthClient is the netguard-guarded client SMTP XOAUTH2 token
// exchanges ride for test-connection probes; nil (no guard configured)
// leaves oauth2token's default client in place.
func (h *handlers) smtpOAuthClient() *http.Client {
	if h.webhookGuard == nil {
		return nil
	}
	return h.webhookGuard.HTTPClient(15 * time.Second)
}

// providerTransport builds the outbound transport for a stored row the
// same way the outbox worker does (internal/outbox buildProvider).
// oauthClient carries SMTP XOAUTH2 token exchanges (nil = default).
func providerTransport(p store.Provider, creds store.ProviderCredentials, oauthClient *http.Client) (provider.Tester, error) {
	switch p.Type {
	case "ses":
		region := ""
		if p.Region != nil {
			region = *p.Region
		}
		return provider.NewSES(region, creds.AccessKeyID, creds.SecretAccessKey)
	case "sesv2":
		region := ""
		if p.Region != nil {
			region = *p.Region
		}
		return provider.NewSESv2(provider.SESv2Config{
			Region: region, AccessKeyID: creds.AccessKeyID, SecretAccessKey: creds.SecretAccessKey, BaseURL: postmarkBaseURL(p),
		})
	case "smtp":
		host := ""
		if p.Host != nil {
			host = *p.Host
		}
		port := 587
		if p.Port != nil {
			port = *p.Port
		}
		security := "starttls"
		if p.Security != nil && *p.Security != "" {
			security = *p.Security
		}
		helo := "localhost"
		if p.HELO != nil && *p.HELO != "" {
			helo = *p.HELO
		}
		oauth := provider.OAuthConfig{
			Provider: creds.OAuthProvider, TenantID: creds.OAuthTenantID,
			ClientID: creds.OAuthClientID, ClientSecret: creds.OAuthClientSecret, RefreshToken: creds.OAuthRefreshToken,
			Scope: creds.OAuthScope, TokenURL: creds.OAuthTokenURL, HTTPClient: oauthClient,
		}
		if strings.EqualFold(strings.TrimSpace(creds.AuthMethod), "xoauth2") && !oauth.Configured() {
			return nil, fmt.Errorf("smtp xoauth2 auth needs oauth_client_id, oauth_client_secret and oauth_refresh_token")
		}
		return provider.NewSMTP("smtp", provider.SMTPConfig{
			Host: host, Port: port, Username: creds.Username, Password: creds.Password, Security: security, HELO: helo,
			AuthMethod: creds.AuthMethod, OAuthTokenSource: oauth.TokenSource(),
		})
	case "postmark":
		return provider.NewPostmark(provider.PostmarkConfig{
			ServerToken: creds.ServerToken, MessageStream: creds.MessageStream, BaseURL: postmarkBaseURL(p),
		})
	case "mailgun":
		return provider.NewMailgun(provider.MailgunConfig{
			APIKey: creds.APIKey, Domain: creds.Domain, BaseURL: postmarkBaseURL(p),
		})
	case "brevo":
		return provider.NewBrevo(provider.BrevoConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p),
		})
	case "mailjet":
		return provider.NewMailjet(provider.MailjetConfig{
			APIKey: creds.APIKey, SecretKey: creds.SigningKey, BaseURL: postmarkBaseURL(p),
		})
	case "scaleway":
		return provider.NewScaleway(provider.ScalewayConfig{
			APIKey: creds.APIKey, ProjectID: creds.ProjectID, Region: strPtrValue(p.Region), BaseURL: postmarkBaseURL(p),
		})
	case "direct":
		helo := "localhost"
		if p.HELO != nil && *p.HELO != "" {
			helo = *p.HELO
		}
		return provider.NewDirect(provider.DirectConfig{HELO: helo})
	case "cloudflare":
		return provider.NewCloudflare(provider.CloudflareConfig{
			APIToken: creds.APIToken, AccountID: creds.AccountID, BaseURL: postmarkBaseURL(p),
		})
	case "resend":
		return provider.NewResend(provider.ResendConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p),
		})
	case "sendgrid":
		return provider.NewSendGrid(provider.SendGridConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p),
		})
	case "sparkpost":
		return provider.NewSparkPost(provider.SparkPostConfig{
			APIKey: creds.APIKey, BaseURL: postmarkBaseURL(p),
		})
	default:
		return nil, fmt.Errorf("unknown provider type %q", p.Type)
	}
}

func (h *handlers) testProviderConnection(c *gin.Context) {
	start := time.Now()
	p, err := h.store.GetProvider(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no provider with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the provider. Try again shortly.")
		return
	}
	// A failed probe is a normal 200 result (ok:false), like domain
	// verification; only routing errors above use the error envelope.
	result := func(ok bool, detail string) {
		body := gin.H{"provider_id": p.ID, "ok": ok, "latency_ms": time.Since(start).Milliseconds()}
		if detail != "" {
			runes := []rune(detail)
			if len(runes) > 512 {
				detail = string(runes[:512])
			}
			body["detail"] = detail
		}
		c.JSON(http.StatusOK, body)
	}
	creds, err := h.openCredentials(p)
	if err != nil {
		result(false, "Provider credentials cannot be read with this instance key.")
		return
	}
	transport, err := providerTransport(p, creds, h.smtpOAuthClient())
	if err != nil {
		result(false, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
	defer cancel()
	if err := transport.TestConnection(ctx); err != nil {
		result(false, err.Error())
		return
	}
	result(true, "")
}

func (h *handlers) registerProviderRoutes(v1 *gin.RouterGroup) {
	v1.POST("/providers", need(apikey.ProvidersAdmin), h.createProvider)
	v1.GET("/providers", need(apikey.ProvidersRead), h.listProviders)
	v1.GET("/providers/health", need(apikey.ProvidersRead), h.listProviderHealth)
	v1.GET("/providers/:id", need(apikey.ProvidersRead), h.getProvider)
	v1.PATCH("/providers/:id", need(apikey.ProvidersAdmin), h.updateProvider)
	v1.DELETE("/providers/:id", need(apikey.ProvidersAdmin), h.deleteProvider)
	v1.POST("/providers/:id/test-connection", need(apikey.ProvidersAdmin), h.testProviderConnection)
}
