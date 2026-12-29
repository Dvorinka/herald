package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/feedback"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

const ctxInboundSource = "herald.inbound_source"

type inboundSourceCredentialsRequest struct {
	Password          *string `json:"password"`
	OAuthClientID     *string `json:"oauth_client_id"`
	OAuthClientSecret *string `json:"oauth_client_secret"`
	OAuthRefreshToken *string `json:"oauth_refresh_token"`
	OAuthProvider     *string `json:"oauth_provider"`
	Folder            *string `json:"folder"`
	MoveToFolder      *string `json:"move_to_folder"`
	DeleteAfter       *bool   `json:"delete_after"`
	MapperJSON        *string `json:"mapper_json"`
	APIKey            *string `json:"api_key"`
	SigningSecret     *string `json:"signing_secret"`
	// SES receipt-bucket access (ses sources only).
	AccessKeyID     *string `json:"access_key_id"`
	SecretAccessKey *string `json:"secret_access_key"`
	Region          *string `json:"region"`
	TopicARN        *string `json:"topic_arn"`
	BucketName      *string `json:"bucket_name"`
	// SendGrid Inbound Parse signature verification key (sendgrid only).
	PublicKey *string `json:"public_key"`
	// Mailgun signing key (mailgun sources only).
	SigningKey *string `json:"signing_key"`
	// Postmark inbound HTTP Basic Auth pair (postmark sources only).
	WebhookUsername *string `json:"webhook_username"`
	WebhookPassword *string `json:"webhook_password"`
	// JMAP pull credentials (jmap sources only).
	AccessToken *string `json:"access_token"`
	MailboxID   *string `json:"mailbox_id"`
	AccountID   *string `json:"account_id"`
}

type createInboundSourceRequest struct {
	Name        string                           `json:"name"`
	Type        string                           `json:"type"`
	DomainID    *string                          `json:"domain_id"`
	Enabled     *bool                            `json:"enabled"`
	Host        *string                          `json:"host"`
	Port        *int                             `json:"port"`
	Username    *string                          `json:"username"`
	Credentials *inboundSourceCredentialsRequest `json:"credentials"`
}

type updateInboundSourceRequest struct {
	Name        *string                          `json:"name"`
	Type        *string                          `json:"type"`
	DomainID    *string                          `json:"domain_id"`
	Enabled     *bool                            `json:"enabled"`
	Host        *string                          `json:"host"`
	Port        *int                             `json:"port"`
	Username    *string                          `json:"username"`
	Credentials *inboundSourceCredentialsRequest `json:"credentials"`
}

// srcField trims an optional string field and enforces a character cap.
func srcField(s *string, maxRunes int) (*string, bool) {
	if s == nil {
		return nil, true
	}
	v := strings.TrimSpace(*s)
	if utf8.RuneCountInString(v) > maxRunes {
		return nil, false
	}
	return &v, true
}

// srcSecret copies a credential value without trimming: secrets are stored
// byte-for-byte as sent.
func srcSecret(s *string, maxRunes int) (*string, bool) {
	if s == nil {
		return nil, true
	}
	if utf8.RuneCountInString(*s) > maxRunes {
		return nil, false
	}
	v := *s
	return &v, true
}

func validInboundSourceType(t string) bool {
	switch t {
	case store.InboundSourcePush, store.InboundSourceSMTP, store.InboundSourceProvider, store.InboundSourceIMAP, store.InboundSourceSES, store.InboundSourceMailgun, store.InboundSourcePostmark, store.InboundSourceSendGrid, store.InboundSourceJMAP, store.InboundSourceGraph, store.InboundSourceGmail, store.InboundSourceWebhook:
		return true
	}
	return false
}

// tokenBearing reports whether the source type authenticates with a
// generated per-source token (push posts, ses names its SNS endpoint,
// mailgun/postmark name their provider webhook endpoints, sendgrid its
// Inbound Parse endpoint).
func tokenBearing(t string) bool {
	switch t {
	case store.InboundSourcePush, store.InboundSourceSES, store.InboundSourceMailgun, store.InboundSourcePostmark, store.InboundSourceSendGrid, store.InboundSourceWebhook:
		return true
	}
	return false
}

func (r *inboundSourceCredentialsRequest) credentials() (store.InboundSourceCredentials, bool) {
	password, okPassword := srcSecret(r.Password, 512)
	oauthID, okOAuthID := srcSecret(r.OAuthClientID, 512)
	oauthSecret, okOAuthSecret := srcSecret(r.OAuthClientSecret, 512)
	// Refresh tokens (notably Microsoft's) can run well past 512 chars.
	oauthRefresh, okOAuthRefresh := srcSecret(r.OAuthRefreshToken, 4096)
	oauthProvider, okOAuthProvider := srcSecret(r.OAuthProvider, 512)
	folder, okFolder := srcSecret(r.Folder, 512)
	moveToFolder, okMoveToFolder := srcSecret(r.MoveToFolder, 512)
	apiKey, okAPIKey := srcSecret(r.APIKey, 512)
	signing, okSigning := srcSecret(r.SigningSecret, 512)
	access, okAccess := srcSecret(r.AccessKeyID, 512)
	secretKey, okSecret := srcSecret(r.SecretAccessKey, 512)
	region, okRegion := srcSecret(r.Region, 512)
	topicARN, okTopicARN := srcSecret(r.TopicARN, 512)
	bucketName, okBucketName := srcSecret(r.BucketName, 63)
	signingKey, okSigningKey := srcSecret(r.SigningKey, 512)
	webhookUser, okWebhookUser := srcSecret(r.WebhookUsername, 512)
	webhookPass, okWebhookPass := srcSecret(r.WebhookPassword, 512)
	publicKey, okPublicKey := srcSecret(r.PublicKey, 1024)
	mapperJSON, okMapperJSON := srcSecret(r.MapperJSON, 8192)
	accessToken, okAccessToken := srcSecret(r.AccessToken, 4096)
	mailboxID, okMailboxID := srcSecret(r.MailboxID, 253)
	accountID, okAccountID := srcSecret(r.AccountID, 253)
	if !okPassword || !okOAuthID || !okOAuthSecret || !okOAuthRefresh || !okOAuthProvider || !okFolder || !okMoveToFolder || !okAPIKey || !okSigning || !okAccess || !okSecret || !okRegion || !okTopicARN || !okBucketName || !okSigningKey || !okWebhookUser || !okWebhookPass || !okPublicKey || !okMapperJSON || !okAccessToken || !okMailboxID || !okAccountID {
		return store.InboundSourceCredentials{}, false
	}
	creds := store.InboundSourceCredentials{}
	if password != nil {
		creds.Password = *password
	}
	if oauthID != nil {
		creds.OAuthClientID = *oauthID
	}
	if oauthSecret != nil {
		creds.OAuthClientSecret = *oauthSecret
	}
	if oauthRefresh != nil {
		creds.OAuthRefreshToken = *oauthRefresh
	}
	if oauthProvider != nil {
		creds.OAuthProvider = strings.ToLower(strings.TrimSpace(*oauthProvider))
	}
	if folder != nil {
		creds.Folder = *folder
	}
	if moveToFolder != nil {
		creds.MoveToFolder = *moveToFolder
	}
	if r.DeleteAfter != nil {
		creds.DeleteAfter = *r.DeleteAfter
	}
	if apiKey != nil {
		creds.APIKey = *apiKey
	}
	if signing != nil {
		creds.SigningSecret = *signing
	}
	if access != nil {
		creds.AccessKeyID = *access
	}
	if secretKey != nil {
		creds.SecretAccessKey = *secretKey
	}
	if region != nil {
		creds.Region = *region
	}
	if topicARN != nil {
		creds.TopicARN = strings.TrimSpace(*topicARN)
	}
	if bucketName != nil {
		creds.BucketName = strings.TrimSpace(*bucketName)
	}
	if signingKey != nil {
		creds.SigningKey = *signingKey
	}
	if webhookUser != nil {
		creds.WebhookUsername = *webhookUser
	}
	if webhookPass != nil {
		creds.WebhookPassword = *webhookPass
	}
	if publicKey != nil {
		creds.WebhookPublicKey = *publicKey
	}
	if mapperJSON != nil {
		creds.MapperJSON = *mapperJSON
	}
	if accessToken != nil {
		creds.AccessToken = *accessToken
	}
	if mailboxID != nil {
		creds.MailboxID = strings.TrimSpace(*mailboxID)
	}
	if accountID != nil {
		creds.AccountID = strings.TrimSpace(*accountID)
	}
	return creds, true
}

// mailgunCredentials merges a mailgun credential update onto the stored
// blob: an omitted signing key keeps its current value.
func (r *inboundSourceCredentialsRequest) mailgunCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	sent, ok := r.credentials()
	if !ok {
		return store.InboundSourceCredentials{}, false
	}
	if r.SigningKey != nil {
		current.SigningKey = sent.SigningKey
	}
	return current, true
}

// postmarkCredentials merges a postmark credential update onto the stored
// blob: omitted Basic Auth fields keep their current values.
func (r *inboundSourceCredentialsRequest) postmarkCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	sent, ok := r.credentials()
	if !ok {
		return store.InboundSourceCredentials{}, false
	}
	if r.WebhookUsername != nil {
		current.WebhookUsername = sent.WebhookUsername
	}
	if r.WebhookPassword != nil {
		current.WebhookPassword = sent.WebhookPassword
	}
	return current, true
}

// validPostmarkPair reports whether merged postmark credentials are a
// usable Basic Auth pair: both halves set or both empty (no pair, the
// source token alone authenticates), like a Postmark provider row.
func validPostmarkPair(c store.InboundSourceCredentials) bool {
	return (c.WebhookUsername == "") == (c.WebhookPassword == "")
}

var snsTopicARN = regexp.MustCompile(`^arn:aws(-[a-z-]+)?:sns:[a-z0-9-]+:[0-9]{12}:[a-zA-Z0-9_-]+(\.fifo)?$`)

// sesCredentials merges a ses credential update onto the stored blob:
// fields the request omits keep their current values, so rotating only
// the secret access key does not blank the access key id or region.
func (r *inboundSourceCredentialsRequest) sesCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	sent, ok := r.credentials()
	if !ok {
		return store.InboundSourceCredentials{}, false
	}
	if r.AccessKeyID != nil {
		current.AccessKeyID = sent.AccessKeyID
	}
	if r.SecretAccessKey != nil {
		current.SecretAccessKey = sent.SecretAccessKey
	}
	if r.Region != nil {
		current.Region = sent.Region
	}
	if r.TopicARN != nil {
		current.TopicARN = sent.TopicARN
	}
	if r.BucketName != nil {
		current.BucketName = sent.BucketName
	}
	if strings.ContainsAny(current.Region, " \t\r\n") {
		return store.InboundSourceCredentials{}, false
	}
	if current.Region == "" {
		current.Region = "us-east-1"
	}
	if !validAWSRegion(current.Region) || (current.TopicARN != "" && !snsTopicARN.MatchString(current.TopicARN)) ||
		(current.BucketName != "" && !blobstore.ValidBucketName(current.BucketName)) {
		return store.InboundSourceCredentials{}, false
	}
	return current, true
}

// sendgridCredentials merges a sendgrid credential update onto the
// stored blob: public_key is the only sendgrid field, so an omitted
// field keeps the stored key and an explicit empty value clears it
// (the token alone then authenticates). A non-empty key must parse as
// an ECDSA P-256 public key, the curve SendGrid signs with.
func (r *inboundSourceCredentialsRequest) sendgridCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	sent, ok := r.credentials()
	if !ok {
		return store.InboundSourceCredentials{}, false
	}
	if r.PublicKey != nil {
		current.WebhookPublicKey = sent.WebhookPublicKey
	}
	if strings.TrimSpace(current.WebhookPublicKey) != "" {
		if _, err := feedback.ParseSendGridPublicKey(current.WebhookPublicKey); err != nil {
			return store.InboundSourceCredentials{}, false
		}
	}
	return current, true
}

// validIMAPCredentials reports whether merged imap credentials can
// sign in: a mailbox password, or the full OAuth2 trio (a refresh
// token without its client id/secret can never exchange).
func validIMAPCredentials(c store.InboundSourceCredentials) bool {
	if c.OAuthProvider != "" && c.OAuthProvider != "google" && c.OAuthProvider != "microsoft" {
		return false
	}
	if c.OAuthRefreshToken != "" {
		return c.OAuthClientID != "" && c.OAuthClientSecret != ""
	}
	return c.Password != ""
}

// imapCredentials merges an imap credential update onto the stored blob:
// an omitted field keeps its current value, so a PATCH that only moves
// the host does not blank the mailbox password or OAuth2 credentials.
func (r *inboundSourceCredentialsRequest) imapCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	sent, ok := r.credentials()
	if !ok {
		return store.InboundSourceCredentials{}, false
	}
	if r.Password != nil {
		current.Password = sent.Password
	}
	if r.OAuthClientID != nil {
		current.OAuthClientID = sent.OAuthClientID
	}
	if r.OAuthClientSecret != nil {
		current.OAuthClientSecret = sent.OAuthClientSecret
	}
	if r.OAuthRefreshToken != nil {
		current.OAuthRefreshToken = sent.OAuthRefreshToken
	}
	if r.OAuthProvider != nil {
		current.OAuthProvider = sent.OAuthProvider
	}
	if r.Folder != nil {
		current.Folder = sent.Folder
	}
	if r.MoveToFolder != nil {
		current.MoveToFolder = sent.MoveToFolder
	}
	if r.DeleteAfter != nil {
		current.DeleteAfter = sent.DeleteAfter
	}
	return current, true
}

// validIMAPFolders reports whether the merged folder policy is
// usable: names carry no line breaks or NULs, and a move target
// differs from the polled folder.
func validIMAPFolders(c store.InboundSourceCredentials) bool {
	for _, f := range []string{c.Folder, c.MoveToFolder} {
		if strings.ContainsAny(f, "\r\n\x00") {
			return false
		}
	}
	return c.Folder == "" || c.MoveToFolder == "" || c.Folder != c.MoveToFolder
}

// validJMAPCredentials reports whether merged jmap credentials can
// sign in: a bearer access token, or a username (row field) with a
// password for HTTP Basic auth.
func validJMAPCredentials(c store.InboundSourceCredentials, username *string) bool {
	if strings.ContainsAny(c.MailboxID, " \t\r\n") || strings.ContainsAny(c.AccountID, " \t\r\n") {
		return false
	}
	if c.AccessToken != "" {
		return true
	}
	return c.Password != "" && username != nil && strings.TrimSpace(*username) != ""
}

// jmapCredentials merges a jmap credential update onto the stored
// blob: an omitted field keeps its current value.
func (r *inboundSourceCredentialsRequest) jmapCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	sent, ok := r.credentials()
	if !ok {
		return store.InboundSourceCredentials{}, false
	}
	if r.Password != nil {
		current.Password = sent.Password
	}
	if r.AccessToken != nil {
		current.AccessToken = sent.AccessToken
	}
	if r.MailboxID != nil {
		current.MailboxID = sent.MailboxID
	}
	if r.AccountID != nil {
		current.AccountID = sent.AccountID
	}
	return current, true
}

// graphCredentials merges a graph credential update onto the
// stored blob: only the bearer access token is read.
func (r *inboundSourceCredentialsRequest) graphCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	sent, ok := r.credentials()
	if !ok {
		return store.InboundSourceCredentials{}, false
	}
	if r.AccessToken != nil {
		current.AccessToken = sent.AccessToken
	}
	return current, true
}

// validGraphCredentials reports whether merged graph credentials
// carry a bearer token.
func validGraphCredentials(c store.InboundSourceCredentials) bool {
	return strings.TrimSpace(c.AccessToken) != ""
}

// webhookCredentials merges a webhook credential update onto the
// stored blob: only the mapper config is read.
func (r *inboundSourceCredentialsRequest) webhookCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	sent, ok := r.credentials()
	if !ok {
		return store.InboundSourceCredentials{}, false
	}
	if r.MapperJSON != nil {
		current.MapperJSON = sent.MapperJSON
	}
	return current, true
}

// validWebhookCredentials reports whether the merged mapper config
// parses and maps at least a raw message or a from+to pair.
func validWebhookCredentials(c store.InboundSourceCredentials) bool {
	if c.MapperJSON == "" {
		return false
	}
	_, err := parseWebhookMapper(c.MapperJSON)
	return err == nil
}

// gmailCredentials is graphCredentials under the gmail name: both
// pull sources read only the sealed bearer access token.
func (r *inboundSourceCredentialsRequest) gmailCredentials(current store.InboundSourceCredentials) (store.InboundSourceCredentials, bool) {
	return r.graphCredentials(current)
}

// A missing optional credential and an unreadable sealed credential must
// stay distinct. Authentication and partial updates both depend on this.
func (h *handlers) storedCredentials(src store.InboundSource) (store.InboundSourceCredentials, error) {
	if len(src.CredentialsEncrypted) == 0 {
		return store.InboundSourceCredentials{}, nil
	}
	plain, err := secret.OpenWith(h.secretKeyring, h.secretKey, src.CredentialsEncrypted)
	if err != nil {
		return store.InboundSourceCredentials{}, err
	}
	return store.UnmarshalInboundSourceCredentials(plain)
}

// inboundSourceJSON never includes credentials or token hashes: secrets
// are write-only. credentials_set reports whether any secret is stored,
// computed by decrypting the blob (a blob this instance cannot read
// reports false rather than failing reads).
func (h *handlers) inboundSourceJSON(src store.InboundSource) gin.H {
	set := false
	if plain, err := secret.OpenWith(h.secretKeyring, h.secretKey, src.CredentialsEncrypted); err == nil {
		if creds, err := store.UnmarshalInboundSourceCredentials(plain); err == nil {
			set = creds.Password != "" || creds.OAuthClientID != "" || creds.OAuthClientSecret != "" ||
				creds.OAuthRefreshToken != "" || creds.OAuthProvider != "" ||
				creds.APIKey != "" || creds.SigningSecret != "" ||
				creds.AccessKeyID != "" || creds.SecretAccessKey != "" || creds.Region != "" ||
				creds.TopicARN != "" || creds.BucketName != "" || creds.MapperJSON != "" ||
				creds.SigningKey != "" || creds.WebhookUsername != "" || creds.WebhookPassword != "" || creds.WebhookPublicKey != "" ||
				creds.AccessToken != "" || creds.MailboxID != "" || creds.AccountID != ""
		}
	}
	return gin.H{"id": src.ID, "name": src.Name, "type": src.Type, "domain_id": src.DomainID,
		"enabled": src.Enabled, "host": src.Host, "port": src.Port, "username": src.Username,
		"credentials_set": set, "token_prefix": src.TokenPrefix, "cursor": src.Cursor,
		"last_used_at": src.LastUsedAt, "created_at": src.CreatedAt, "updated_at": src.UpdatedAt}
}

func (h *handlers) sealInboundCredentials(creds store.InboundSourceCredentials) ([]byte, error) {
	plain, err := creds.Marshal()
	if err != nil {
		return nil, err
	}
	return secret.SealWith(h.secretKeyring, h.secretKey, plain)
}

func (h *handlers) createInboundSource(c *gin.Context) {
	var req createInboundSourceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid inbound source JSON.")
		return
	}
	invalid := func(msg string) {
		fail(c, http.StatusBadRequest, "invalid_request", msg)
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	name, okName := srcField(&req.Name, 120)
	typ := strings.ToLower(strings.TrimSpace(req.Type))
	host, okHost := srcField(req.Host, 253)
	username, okUsername := srcField(req.Username, 512)
	if !okName || name == nil || *name == "" || !validInboundSourceType(typ) {
		invalid("name and a type of push, smtp, provider, imap, ses, mailgun, postmark, sendgrid, jmap, graph, gmail or webhook are required.")
		return
	}
	if !okHost || !okUsername {
		invalid("host and username are too long.")
		return
	}
	if host != nil && strings.ContainsAny(*host, " \t\r\n") {
		invalid("host must be a hostname or IP without spaces.")
		return
	}
	if typ == store.InboundSourceIMAP && (host == nil || *host == "") {
		invalid("An imap source needs a host.")
		return
	}
	if typ == store.InboundSourceIMAP && (username == nil || *username == "") {
		invalid("An imap source needs a username (the mailbox address to sign in as).")
		return
	}
	if typ == store.InboundSourceGmail && host != nil && *host != "" && !strings.HasPrefix(strings.ToLower(*host), "https://") {
		invalid("A gmail source host must be an https:// base URL when set; cleartext Gmail endpoints are refused.")
		return
	}
	if typ == store.InboundSourceGraph && host != nil && *host != "" && !strings.HasPrefix(strings.ToLower(*host), "https://") {
		invalid("A graph source host must be an https:// base URL when set; cleartext Graph endpoints are refused.")
		return
	}
	if typ == store.InboundSourceJMAP {
		if host == nil || *host == "" {
			invalid("A jmap source needs a host (the JMAP server base URL, e.g. https://mail.example.com).")
			return
		}
		if !strings.HasPrefix(strings.ToLower(*host), "https://") {
			invalid("A jmap source host must be an https:// base URL; cleartext JMAP is refused.")
			return
		}
	}
	if req.Port != nil && (*req.Port < 1 || *req.Port > 65535) {
		invalid("port must be between 1 and 65535.")
		return
	}
	domainID, err := h.inboundSourceDomain(c, projectID, req.DomainID)
	if err != nil {
		return
	}
	src := store.InboundSource{
		ProjectID: projectID, DomainID: domainID, Name: *name, Type: typ, Enabled: true,
		Host: host, Port: req.Port, Username: username,
	}
	if req.Enabled != nil {
		src.Enabled = *req.Enabled
	}
	var token *string
	if tokenBearing(typ) {
		generated, prefix, hash := apikey.NewSourceToken()
		token = &generated
		src.TokenHash, src.TokenPrefix = hash, &prefix
	}
	if typ == store.InboundSourcePush && req.Credentials != nil {
		invalid("A push source authenticates with its generated token; credentials do not apply.")
		return
	}
	if typ == store.InboundSourceIMAP {
		if req.Credentials == nil {
			invalid("An imap source needs credentials.password (the mailbox or app password) or the OAuth2 trio oauth_client_id, oauth_client_secret and oauth_refresh_token to sign in.")
			return
		}
		creds, ok := req.Credentials.imapCredentials(store.InboundSourceCredentials{})
		if !ok || !validIMAPFolders(creds) {
			invalid("An imap source's folder and move_to_folder must not contain line breaks and must differ (each at most 512 characters).")
			return
		}
		if !ok || !validIMAPCredentials(creds) {
			invalid("An imap source needs a non-empty credentials.password, or oauth_client_id, oauth_client_secret and oauth_refresh_token (password/client fields at most 512 characters, refresh token at most 4096).")
			return
		}
		sealed, err := h.sealInboundCredentials(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
			return
		}
		src.CredentialsEncrypted = sealed
	} else if typ == store.InboundSourceWebhook {
		if req.Credentials == nil {
			invalid("A webhook source needs credentials.mapper_json with a field mapping (raw, or from+to).")
			return
		}
		creds, ok := req.Credentials.webhookCredentials(store.InboundSourceCredentials{})
		if !ok || !validWebhookCredentials(creds) {
			invalid("A webhook source needs a valid credentials.mapper_json mapping (raw, or from+to paths).")
			return
		}
		sealed, err := h.sealInboundCredentials(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
			return
		}
		src.CredentialsEncrypted = sealed
	} else if typ == store.InboundSourceGmail {
		if req.Credentials == nil {
			invalid("A gmail source needs credentials.access_token (a Gmail API bearer token with gmail.readonly scope).")
			return
		}
		creds, ok := req.Credentials.gmailCredentials(store.InboundSourceCredentials{})
		if !ok || !validGraphCredentials(creds) {
			invalid("A gmail source needs a non-empty credentials.access_token (at most 4096 characters).")
			return
		}
		sealed, err := h.sealInboundCredentials(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
			return
		}
		src.CredentialsEncrypted = sealed
	} else if typ == store.InboundSourceGraph {
		if req.Credentials == nil {
			invalid("A graph source needs credentials.access_token (a Microsoft Graph bearer token with Mail.Read scope).")
			return
		}
		creds, ok := req.Credentials.graphCredentials(store.InboundSourceCredentials{})
		if !ok || !validGraphCredentials(creds) {
			invalid("A graph source needs a non-empty credentials.access_token (at most 4096 characters).")
			return
		}
		sealed, err := h.sealInboundCredentials(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
			return
		}
		src.CredentialsEncrypted = sealed
	} else if typ == store.InboundSourceJMAP {
		if req.Credentials == nil {
			invalid("A jmap source needs credentials.access_token (a JMAP bearer token) or credentials.password with a username row field.")
			return
		}
		creds, ok := req.Credentials.jmapCredentials(store.InboundSourceCredentials{})
		if !ok || !validJMAPCredentials(creds, username) {
			invalid("A jmap source needs a non-empty credentials.access_token, or credentials.password together with a username (token at most 4096 characters, password at most 512).")
			return
		}
		sealed, err := h.sealInboundCredentials(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
			return
		}
		src.CredentialsEncrypted = sealed
	} else if typ == store.InboundSourceSES {
		if req.Credentials == nil {
			invalid("A ses source needs AWS credentials (access_key_id and secret_access_key, region optional) to read its receipt bucket.")
			return
		}
		creds, ok := req.Credentials.sesCredentials(store.InboundSourceCredentials{})
		if !ok || creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
			invalid("A ses source needs a non-empty access_key_id and secret_access_key (each at most 512 characters, region without spaces).")
			return
		}
		sealed, err := h.sealInboundCredentials(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
			return
		}
		src.CredentialsEncrypted = sealed
	} else if typ == store.InboundSourceMailgun {
		if req.Credentials == nil {
			invalid("A mailgun source needs credentials.signing_key (the Mailgun Routes signing key) to verify its posts.")
			return
		}
		creds, ok := req.Credentials.mailgunCredentials(store.InboundSourceCredentials{})
		if !ok || creds.SigningKey == "" {
			invalid("A mailgun source needs a non-empty signing_key (at most 512 characters).")
			return
		}
		sealed, err := h.sealInboundCredentials(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
			return
		}
		src.CredentialsEncrypted = sealed
	} else if typ == store.InboundSourcePostmark {
		var creds store.InboundSourceCredentials
		if req.Credentials != nil {
			var ok bool
			creds, ok = req.Credentials.postmarkCredentials(store.InboundSourceCredentials{})
			if !ok || !validPostmarkPair(creds) {
				invalid("A postmark source's webhook_username and webhook_password must be sent together (each at most 512 characters), or both omitted for no Basic Auth.")
				return
			}
		}
		if req.Credentials != nil {
			sealed, err := h.sealInboundCredentials(creds)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
				return
			}
			src.CredentialsEncrypted = sealed
		}
	} else if typ == store.InboundSourceSendGrid {
		// Credentials are optional: without public_key the token in the
		// endpoint path is the only credential. A stored key must be a
		// parseable ECDSA P-256 public key.
		if req.Credentials != nil {
			creds, ok := req.Credentials.sendgridCredentials(store.InboundSourceCredentials{})
			if !ok {
				invalid("A sendgrid source's public_key must be an ECDSA P-256 public key (base64 DER or PEM) of at most 1024 characters.")
				return
			}
			sealed, err := h.sealInboundCredentials(creds)
			if err != nil {
				fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
				return
			}
			src.CredentialsEncrypted = sealed
		}
	} else if req.Credentials != nil && typ != store.InboundSourcePush {
		creds, ok := req.Credentials.credentials()
		if !ok {
			invalid("Each credential must be at most 512 characters.")
			return
		}
		sealed, err := h.sealInboundCredentials(creds)
		if err != nil {
			fail(c, http.StatusServiceUnavailable, "unavailable", "Source credentials cannot be encrypted with this configuration.")
			return
		}
		src.CredentialsEncrypted = sealed
	}
	created, err := h.store.CreateInboundSource(ctx, src, actorOf(c))
	if errors.Is(err, store.ErrExists) {
		fail(c, http.StatusConflict, "inbound_source_exists", "An inbound source with that name already exists in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "create inbound source", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not create the inbound source. Try again shortly.")
		return
	}
	out := h.inboundSourceJSON(created)
	out["token"] = token
	c.JSON(http.StatusCreated, out)
}

// inboundSourceDomain resolves an optional domain_id: nil or blank binds
// nothing, a name outside this project is a 400. It writes the failure
// response itself and reports err != nil when it did.
func (h *handlers) inboundSourceDomain(c *gin.Context, projectID string, domainID *string) (*string, error) {
	if domainID == nil || strings.TrimSpace(*domainID) == "" {
		return nil, nil
	}
	id := strings.TrimSpace(*domainID)
	if _, err := h.store.GetDomain(c.Request.Context(), projectID, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusBadRequest, "invalid_request", "domain_id must name a domain in this project.")
		} else {
			h.log.ErrorContext(c.Request.Context(), "read domain for inbound source", "error", err)
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the domain. Try again shortly.")
		}
		return nil, err
	}
	return &id, nil
}

func (h *handlers) listInboundSources(c *gin.Context) {
	sources, err := h.store.ListInboundSources(c.Request.Context(), keyOf(c).ProjectID)
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "list inbound sources", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not list inbound sources. Try again shortly.")
		return
	}
	data := []gin.H{}
	for _, src := range sources {
		data = append(data, h.inboundSourceJSON(src))
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func (h *handlers) getInboundSource(c *gin.Context) {
	src, err := h.store.GetInboundSource(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound source with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "get inbound source", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound source. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.inboundSourceJSON(src))
}

// inboundPatchError is a validation (400) or unavailable (503)
// failure raised inside PatchInboundSource's mutate, which runs
// under the row lock; updateInboundSource renders it after the
// store transaction rolls back.
type inboundPatchError struct {
	status int
	code   string
	msg    string
}

func (e *inboundPatchError) Error() string { return e.msg }

func (h *handlers) updateInboundSource(c *gin.Context) {
	var req updateInboundSourceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid_json", "The request body is not valid inbound source JSON.")
		return
	}
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	// Read-validate-merge-seal runs inside PatchInboundSource under
	// the row lock, on the fresh locked row: concurrent PATCHes (and
	// poller credential rotations, which take the same row lock via
	// their UPDATE) serialise cleanly instead of racing an unlocked
	// read-then-write. A PATCH without credentials never writes the
	// blob or bumps cred_version (updateCredentials=false below).
	updated, err := h.store.PatchInboundSource(ctx, projectID, c.Param("id"), actorOf(c), func(cur store.InboundSource) (store.InboundSource, bool, error) {
		src := cur
		invalid := func(msg string) (store.InboundSource, bool, error) {
			return store.InboundSource{}, false, &inboundPatchError{status: http.StatusBadRequest, code: "invalid_request", msg: msg}
		}
		if req.Type != nil && strings.ToLower(strings.TrimSpace(*req.Type)) != src.Type {
			return invalid("An inbound source's type cannot be changed; create a new source instead.")
		}
		if req.Name != nil {
			name, ok := srcField(req.Name, 120)
			if !ok || name == nil || *name == "" {
				return invalid("name must be non-blank and at most 120 characters.")
			}
			src.Name = *name
		}
		if req.Enabled != nil {
			src.Enabled = *req.Enabled
		}
		if req.Host != nil {
			host, ok := srcField(req.Host, 253)
			if !ok || strings.ContainsAny(*host, " \t\r\n") {
				return invalid("host must be a hostname or IP without spaces.")
			}
			if *host == "" {
				host = nil
			}
			src.Host = host
		}
		if src.Type == store.InboundSourceIMAP && (src.Host == nil || *src.Host == "") {
			return invalid("An imap source needs a host.")
		}
		if req.Port != nil {
			if *req.Port < 1 || *req.Port > 65535 {
				return invalid("port must be between 1 and 65535.")
			}
			src.Port = req.Port
		}
		if req.Username != nil {
			username, ok := srcField(req.Username, 512)
			if !ok {
				return invalid("username must be at most 512 characters.")
			}
			if *username == "" {
				username = nil
			}
			src.Username = username
		}
		if src.Type == store.InboundSourceIMAP && (src.Username == nil || *src.Username == "") {
			return invalid("An imap source needs a username (the mailbox address to sign in as).")
		}
		if src.Type == store.InboundSourceGmail && src.Host != nil && *src.Host != "" && !strings.HasPrefix(strings.ToLower(*src.Host), "https://") {
			return invalid("A gmail source host must be an https:// base URL when set; cleartext Gmail endpoints are refused.")
		}
		if src.Type == store.InboundSourceGraph && src.Host != nil && *src.Host != "" && !strings.HasPrefix(strings.ToLower(*src.Host), "https://") {
			return invalid("A graph source host must be an https:// base URL when set; cleartext Graph endpoints are refused.")
		}
		if src.Type == store.InboundSourceJMAP {
			if src.Host == nil || *src.Host == "" {
				return invalid("A jmap source needs a host (the JMAP server base URL, e.g. https://mail.example.com).")
			}
			if !strings.HasPrefix(strings.ToLower(*src.Host), "https://") {
				return invalid("A jmap source host must be an https:// base URL; cleartext JMAP is refused.")
			}
		}
		if req.DomainID != nil {
			if strings.TrimSpace(*req.DomainID) == "" {
				src.DomainID = nil
			} else {
				domainID := strings.TrimSpace(*req.DomainID)
				if _, err := h.store.GetDomain(ctx, projectID, domainID); err != nil {
					if errors.Is(err, store.ErrNotFound) {
						return invalid("domain_id must name a domain in this project.")
					}
					h.log.ErrorContext(ctx, "read domain for inbound source", "error", err)
					return store.InboundSource{}, false, &inboundPatchError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not check the domain. Try again shortly."}
				}
				src.DomainID = &domainID
			}
		}
		if req.Credentials != nil {
			if src.Type == store.InboundSourcePush {
				return invalid("A push source authenticates with its generated token; credentials do not apply.")
			}
			stored, err := h.storedCredentials(src)
			if err != nil {
				return store.InboundSource{}, false, &inboundPatchError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Could not read the stored source credentials."}
			}
			var creds store.InboundSourceCredentials
			var ok bool
			if src.Type == store.InboundSourceWebhook {
				creds, ok = req.Credentials.webhookCredentials(stored)
				if !ok || !validWebhookCredentials(creds) {
					return invalid("A webhook source needs a valid credentials.mapper_json mapping (raw, or from+to paths).")
				}
			} else if src.Type == store.InboundSourceGmail {
				creds, ok = req.Credentials.gmailCredentials(stored)
				if !ok || !validGraphCredentials(creds) {
					return invalid("A gmail source needs a non-empty credentials.access_token (at most 4096 characters).")
				}
			} else if src.Type == store.InboundSourceGraph {
				creds, ok = req.Credentials.graphCredentials(stored)
				if !ok || !validGraphCredentials(creds) {
					return invalid("A graph source needs a non-empty credentials.access_token (at most 4096 characters).")
				}
			} else if src.Type == store.InboundSourceJMAP {
				creds, ok = req.Credentials.jmapCredentials(stored)
				if !ok || !validJMAPCredentials(creds, src.Username) {
					return invalid("A jmap source needs a non-empty credentials.access_token, or credentials.password together with a username (token at most 4096 characters, password at most 512).")
				}
			} else if src.Type == store.InboundSourceSES {
				// Merge onto the stored blob: omitted AWS fields keep their
				// current values, so rotating one key does not blank the rest.
				creds, ok = req.Credentials.sesCredentials(stored)
				if !ok || creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
					return invalid("A ses source needs a non-empty access_key_id and secret_access_key (each at most 512 characters, region without spaces).")
				}
			} else if src.Type == store.InboundSourceMailgun {
				creds, ok = req.Credentials.mailgunCredentials(stored)
				if !ok || creds.SigningKey == "" {
					return invalid("A mailgun source needs a non-empty signing_key (at most 512 characters).")
				}
			} else if src.Type == store.InboundSourcePostmark {
				creds, ok = req.Credentials.postmarkCredentials(stored)
				if !ok || !validPostmarkPair(creds) {
					return invalid("A postmark source's webhook_username and webhook_password must be sent together (each at most 512 characters), or both empty for no Basic Auth.")
				}
			} else if src.Type == store.InboundSourceSendGrid {
				// Merge onto the stored blob: an omitted public_key keeps
				// the stored key; an explicit empty value clears it.
				creds, ok = req.Credentials.sendgridCredentials(stored)
				if !ok {
					return invalid("A sendgrid source's public_key must be an ECDSA P-256 public key (base64 DER or PEM) of at most 1024 characters.")
				}
			} else if src.Type == store.InboundSourceIMAP {
				// Merge onto the stored blob: omitted fields keep their
				// current values, so a host-only PATCH does not blank the
				// password or the OAuth2 credentials.
				creds, ok = req.Credentials.imapCredentials(stored)
				if !ok || !validIMAPFolders(creds) {
					return invalid("An imap source's folder and move_to_folder must not contain line breaks and must differ (each at most 512 characters).")
				}
				if !ok || !validIMAPCredentials(creds) {
					return invalid("An imap source needs a non-empty credentials.password, or oauth_client_id, oauth_client_secret and oauth_refresh_token (password/client fields at most 512 characters, refresh token at most 4096).")
				}
			} else {
				creds, ok = req.Credentials.credentials()
				if !ok {
					return invalid("Each credential must be at most 512 characters.")
				}
			}
			sealed, err := h.sealInboundCredentials(creds)
			if err != nil {
				return store.InboundSource{}, false, &inboundPatchError{status: http.StatusServiceUnavailable, code: "unavailable", msg: "Source credentials cannot be encrypted with this configuration."}
			}
			src.CredentialsEncrypted = sealed
		}
		return src, req.Credentials != nil, nil
	})
	if err != nil {
		var patchErr *inboundPatchError
		if errors.As(err, &patchErr) {
			fail(c, patchErr.status, patchErr.code, patchErr.msg)
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no inbound source with that id in this project.")
			return
		}
		if errors.Is(err, store.ErrExists) {
			fail(c, http.StatusConflict, "inbound_source_exists", "An inbound source with that name already exists in this project.")
			return
		}
		h.log.ErrorContext(ctx, "update inbound source", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not update the inbound source. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, h.inboundSourceJSON(updated))
}

func (h *handlers) deleteInboundSource(c *gin.Context) {
	err := h.store.DeleteInboundSource(c.Request.Context(), keyOf(c).ProjectID, c.Param("id"), actorOf(c))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound source with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(c.Request.Context(), "delete inbound source", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not delete the inbound source. Try again shortly.")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handlers) rotateInboundSourceToken(c *gin.Context) {
	ctx := c.Request.Context()
	projectID := keyOf(c).ProjectID
	src, err := h.store.GetInboundSource(ctx, projectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound source with that id in this project.")
		return
	}
	if err != nil {
		h.log.ErrorContext(ctx, "get inbound source for token rotation", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound source. Try again shortly.")
		return
	}
	if !tokenBearing(src.Type) {
		fail(c, http.StatusBadRequest, "invalid_request", "Only a push, ses, mailgun, postmark, sendgrid or webhook source has a token to rotate.")
		return
	}
	token, prefix, hash := apikey.NewSourceToken()
	if err := h.store.RotateInboundSourceToken(ctx, projectID, src.ID, hash, prefix, actorOf(c)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fail(c, http.StatusNotFound, "not_found", "There is no inbound source with that id in this project.")
			return
		}
		h.log.ErrorContext(ctx, "rotate inbound source token", "error", err)
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not rotate the source token. Try again shortly.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"token": token, "token_prefix": prefix})
}

// authenticateInboundSource resolves a push source's own token. It guards
// only the push route, which lives outside the API-key group: the token
// must belong to the source named in the path, and disabled sources answer
// exactly like unknown tokens.
func authenticateInboundSource(log *slog.Logger, st *store.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		if !ok || !apikey.PlausibleSourceToken(token) {
			c.Header("WWW-Authenticate", `Bearer realm="herald"`)
			fail(c, http.StatusUnauthorized, "unauthorized", "Send the source token as `Authorization: Bearer ins_...`.")
			return
		}
		src, err := st.GetInboundSourceByTokenHash(c.Request.Context(), apikey.Hash(token))
		if errors.Is(err, store.ErrNotFound) || src.ID != c.Param("id") {
			c.Header("WWW-Authenticate", `Bearer realm="herald", error="invalid_token"`)
			fail(c, http.StatusUnauthorized, "unauthorized", "That source token is not valid for this source, or the source is disabled.")
			return
		}
		if err != nil {
			log.ErrorContext(c.Request.Context(), "authenticate inbound source", "error", err, "request_id", c.GetString(ctxRequestID))
			fail(c, http.StatusServiceUnavailable, "unavailable", "Could not check the source token. Try again shortly.")
			return
		}
		c.Set(ctxInboundSource, src)
		c.Next()
	}
}

func inboundSourceOf(c *gin.Context) store.InboundSource {
	v, _ := c.Get(ctxInboundSource)
	src, _ := v.(store.InboundSource)
	return src
}

// pushInboundSource is the push transport through one managed source: the
// same accept path as POST /v1/inbound, with the source named in the
// stored message and a last-used stamp on success.
func (h *handlers) pushInboundSource(c *gin.Context) {
	src := inboundSourceOf(c)
	h.acceptInboundRaw(c, src.ProjectID, src.ID)
	if c.Writer.Status() == http.StatusAccepted {
		if err := h.store.TouchInboundSource(c.Request.Context(), src.ID); err != nil {
			h.log.WarnContext(c.Request.Context(), "touch inbound source", "error", err, "source", src.ID)
		}
	}
}

// testInboundSource probes an SES inbound source's S3 access with its stored
// read-only credentials. Other types have no outbound AWS-style dependency to
// probe; their transport is proven by delivering a message.
func (h *handlers) testInboundSource(c *gin.Context) {
	start := time.Now()
	ctx := c.Request.Context()
	src, err := h.store.GetInboundSource(ctx, keyOf(c).ProjectID, c.Param("id"))
	if errors.Is(err, store.ErrNotFound) {
		fail(c, http.StatusNotFound, "not_found", "There is no inbound source with that id in this project.")
		return
	}
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "unavailable", "Could not read the inbound source. Try again shortly.")
		return
	}
	if src.Type != store.InboundSourceSES {
		fail(c, http.StatusBadRequest, "invalid_request", "Only an ses inbound source has an S3 bucket to probe; other source types are proven by delivering a test message.")
		return
	}
	result := func(ok bool, detail string) {
		body := gin.H{"id": src.ID, "type": src.Type, "ok": ok, "latency_ms": time.Since(start).Milliseconds()}
		if detail != "" {
			runes := []rune(detail)
			if len(runes) > 512 {
				detail = string(runes[:512])
			}
			body["detail"] = detail
		}
		c.JSON(http.StatusOK, body)
	}
	creds, err := h.storedCredentials(src)
	if err != nil {
		result(false, "The stored credentials cannot be read with this instance key.")
		return
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		result(false, "AWS credentials are not configured for this source.")
		return
	}
	if creds.BucketName == "" {
		result(false, "Set the S3 bucket allowlist to the receipt bucket so herald can verify bucket access.")
		return
	}
	region := creds.Region
	if region == "" {
		region = "us-east-1"
	}
	var client *http.Client
	if h.sesS3Endpoint != "" {
		client = &http.Client{Timeout: 15 * time.Second}
	} else {
		client = h.webhookGuard.HTTPClient(15 * time.Second)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = blobstore.CheckBucket(probeCtx, blobstore.Config{
		Endpoint: h.sesS3Endpoint, Region: region, Bucket: creds.BucketName,
		AccessKey: creds.AccessKeyID, SecretKey: creds.SecretAccessKey, HTTP: client,
	})
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			result(false, "S3 bucket \""+creds.BucketName+"\" was not found in "+region+". Check the bucket name and region.")
			return
		}
		result(false, "S3 bucket \""+creds.BucketName+"\" could not be checked: "+err.Error())
		return
	}
	result(true, "S3 bucket \""+creds.BucketName+"\" is reachable in "+region+".")
}

func (h *handlers) registerInboundSourceRoutes(v1 *gin.RouterGroup, r gin.IRouter) {
	v1.POST("/inbound-sources", need(apikey.InboundAdmin), h.createInboundSource)
	v1.GET("/inbound-sources", need(apikey.InboundRead), h.listInboundSources)
	v1.GET("/inbound-sources/:id", need(apikey.InboundRead), h.getInboundSource)
	v1.PATCH("/inbound-sources/:id", need(apikey.InboundAdmin), h.updateInboundSource)
	v1.DELETE("/inbound-sources/:id", need(apikey.InboundAdmin), h.deleteInboundSource)
	v1.POST("/inbound-sources/:id/rotate-token", need(apikey.InboundAdmin), h.rotateInboundSourceToken)
	v1.POST("/inbound-sources/:id/test", need(apikey.InboundAdmin), needLiveKey(), h.testInboundSource)
	r.POST("/v1/inbound-sources/:id/push", authenticateInboundSource(h.log, h.store), h.pushInboundSource)
	r.POST("/v1/inbound/webhook/:token", h.webhookInbound)
}
