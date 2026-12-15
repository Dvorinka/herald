package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/oidc"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/telemetry"
)

// config is everything herald reads from the environment. Secrets come only
// from here and are never logged.
type config struct {
	addr                    string     // HERALD_ADDR, default ":8080"
	databaseURL             string     // HERALD_DATABASE_URL, required
	logLevel                slog.Level // HERALD_LOG_LEVEL: debug | info | warn | error, default info
	secretKey               string     // HERALD_SECRET_KEY, base64 32 bytes, required for serve
	inboundMaxBytes         int64      // HERALD_INBOUND_MAX_BYTES, default 40 MiB
	webhookPrivateAllowlist string     // HERALD_WEBHOOK_PRIVATE_ALLOWLIST, comma-separated hosts/IPs/CIDRs
	retentionInboundDays    int        // HERALD_RETENTION_INBOUND_DAYS, default 90 (new projects)
	retentionOutboundDays   int        // HERALD_RETENTION_OUTBOUND_DAYS, default 30 (new projects)
	mxAddr                  string     // HERALD_SMTP_MX_ADDR; empty disables the MX listener
	mxDomain                string     // HERALD_SMTP_MX_DOMAIN, default localhost
	mxTLSCertFile           string     // HERALD_SMTP_MX_TLS_CERT_FILE
	mxTLSKeyFile            string     // HERALD_SMTP_MX_TLS_KEY_FILE
	secureCookies           bool       // HERALD_SECURE_COOKIES, for HTTPS terminated at a reverse proxy
	trustedProxies          []string   // HERALD_TRUSTED_PROXIES, comma-separated reverse-proxy IPs/CIDRs

	rateLimitKeyPerMinute     int // HERALD_RATE_LIMIT_KEY_PER_MINUTE, default 600, 0 disables
	rateLimitProjectPerMinute int // HERALD_RATE_LIMIT_PROJECT_PER_MINUTE, default 3000, 0 disables

	storage     string // HERALD_STORAGE: postgres (default, bytea) | s3
	s3Endpoint  string // HERALD_S3_ENDPOINT: custom endpoint for R2/MinIO; empty = AWS S3
	s3Region    string // HERALD_S3_REGION, default us-east-1
	s3Bucket    string // HERALD_S3_BUCKET, required for s3 storage
	s3AccessKey string // HERALD_S3_ACCESS_KEY_ID, falls back to AWS_ACCESS_KEY_ID
	s3SecretKey string // HERALD_S3_SECRET_ACCESS_KEY, falls back to AWS_SECRET_ACCESS_KEY
	s3Prefix    string // HERALD_S3_PREFIX

	provider     string // HERALD_OUTBOUND_PROVIDER: ses | smtp | direct
	sesRegion    string // HERALD_SES_REGION
	awsAccess    string // AWS_ACCESS_KEY_ID
	awsSecret    string // AWS_SECRET_ACCESS_KEY
	smtpHost     string // HERALD_SMTP_HOST
	smtpPort     int    // HERALD_SMTP_PORT, default 587
	smtpUser     string // HERALD_SMTP_USERNAME
	smtpPass     string // HERALD_SMTP_PASSWORD
	smtpSecurity string // HERALD_SMTP_SECURITY: starttls | tls | none
	directHELO   string // HERALD_DIRECT_HELO: EHLO name for direct delivery, default localhost
	// SMTP SASL pin + XOAUTH2 refresh-token credentials for the instance
	// smtp provider. Secrets are never logged.
	smtpAuthMethod    string // HERALD_SMTP_AUTH_METHOD: auto | plain | login | cram-md5 | xoauth2 (empty = auto)
	smtpOAuthProvider string // HERALD_SMTP_OAUTH_PROVIDER: google | microsoft
	smtpOAuthTenant   string // HERALD_SMTP_OAUTH_TENANT_ID (microsoft only)
	smtpOAuthClientID string // HERALD_SMTP_OAUTH_CLIENT_ID
	smtpOAuthSecret   string // HERALD_SMTP_OAUTH_CLIENT_SECRET, never logged
	smtpOAuthRefresh  string // HERALD_SMTP_OAUTH_REFRESH_TOKEN, never logged
	smtpOAuthScope    string // HERALD_SMTP_OAUTH_SCOPE
	smtpOAuthTokenURL string // HERALD_SMTP_OAUTH_TOKEN_URL

	resendAPIKey        string // RESEND_API_KEY, only for `herald import resend`
	resendBaseURL       string // HERALD_RESEND_BASE_URL, default https://api.resend.com
	submissionAddr      string // HERALD_SUBMISSION_ADDR, e.g. ":587" (STARTTLS); empty disables
	submissionTLSAddr   string // HERALD_SUBMISSION_TLS_ADDR, e.g. ":465" (implicit TLS); empty disables
	submissionDomain    string // HERALD_SUBMISSION_DOMAIN, greeting/EHLO name
	submissionCertFile  string // HERALD_SUBMISSION_TLS_CERT_FILE
	submissionKeyFile   string // HERALD_SUBMISSION_TLS_KEY_FILE
	sesTopicARN         string // HERALD_SES_SNS_TOPIC_ARN: the one SNS topic /feedback/ses accepts
	softBounceThreshold int    // HERALD_SOFT_BOUNCE_THRESHOLD, default 3 in 7 days
	bounceDomain        string // HERALD_BOUNCE_DOMAIN: exact domain receiving recipient-bound DSNs
	publicURL           string // HERALD_PUBLIC_URL: base URL for public pages (preference center, opt-in links); empty disables them

	oidcIssuer       string // HERALD_OIDC_ISSUER: instance SSO issuer URL; empty (with the other two) disables SSO
	oidcClientID     string // HERALD_OIDC_CLIENT_ID
	oidcClientSecret string // HERALD_OIDC_CLIENT_SECRET, never logged

	vapidPublicKey  string // HERALD_VAPID_PUBLIC_KEY: WebPush VAPID public key (PEM or raw base64url); empty disables push
	vapidPrivateKey string // HERALD_VAPID_PRIVATE_KEY: WebPush VAPID private key (PEM or raw base64url), never logged; must be set together with the public key (keys must be stable - never generated)
	vapidSubject    string // HERALD_VAPID_SUBJECT: mailto:/https `sub` claim; default HERALD_PUBLIC_URL, else mailto:herald@localhost

	otel telemetry.Config // HERALD_OTLP_ENDPOINT (fallback OTEL_EXPORTER_OTLP_*), HERALD_OTLP_SAMPLE_RATIO; empty endpoint disables tracing
}

// oidcConfigFrom derives the API layer's SSO config from the validated
// environment config. The redirect URI is the public URL's callback path
// when a public URL is set (register exactly that URI at the issuer);
// empty leaves the handler to derive it per request.
func vapidConfigFrom(c config) pushprovider.Config {
	return pushprovider.Config{PublicKey: c.vapidPublicKey, PrivateKey: c.vapidPrivateKey, Subject: c.vapidSubject}
}

func oidcConfigFrom(c config) oidc.Config {
	cfg := oidc.Config{Issuer: c.oidcIssuer, ClientID: c.oidcClientID, ClientSecret: c.oidcClientSecret}
	if c.publicURL != "" {
		cfg.RedirectURI = c.publicURL + "/v1/auth/oidc/callback"
	}
	return cfg
}

// parseTrustedProxies validates the reverse proxies whose forwarded-client
// headers herald may trust. Empty means trust none: a directly exposed
// instance must never let callers spoof their IP with X-Forwarded-For.
func parseTrustedProxies(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var out []string
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			return nil, errors.New("HERALD_TRUSTED_PROXIES contains an empty item")
		}
		if strings.Contains(item, "/") {
			if _, _, err := net.ParseCIDR(item); err != nil {
				return nil, fmt.Errorf("HERALD_TRUSTED_PROXIES item %q is not an IP or CIDR", item)
			}
		} else if net.ParseIP(item) == nil {
			return nil, fmt.Errorf("HERALD_TRUSTED_PROXIES item %q is not an IP or CIDR", item)
		}
		out = append(out, item)
	}
	return out, nil
}

func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		addr: getenv("HERALD_ADDR"), databaseURL: getenv("HERALD_DATABASE_URL"), secretKey: getenv("HERALD_SECRET_KEY"),
		provider: strings.ToLower(getenv("HERALD_OUTBOUND_PROVIDER")), sesRegion: getenv("HERALD_SES_REGION"),
		awsAccess: getenv("AWS_ACCESS_KEY_ID"), awsSecret: getenv("AWS_SECRET_ACCESS_KEY"),
		smtpHost: getenv("HERALD_SMTP_HOST"), smtpUser: getenv("HERALD_SMTP_USERNAME"), smtpPass: getenv("HERALD_SMTP_PASSWORD"),
		smtpSecurity: strings.ToLower(getenv("HERALD_SMTP_SECURITY")), directHELO: strings.TrimSpace(getenv("HERALD_DIRECT_HELO")),
		smtpAuthMethod: strings.ToLower(strings.TrimSpace(getenv("HERALD_SMTP_AUTH_METHOD"))), smtpOAuthProvider: strings.ToLower(strings.TrimSpace(getenv("HERALD_SMTP_OAUTH_PROVIDER"))),
		smtpOAuthTenant: strings.TrimSpace(getenv("HERALD_SMTP_OAUTH_TENANT_ID")), smtpOAuthClientID: strings.TrimSpace(getenv("HERALD_SMTP_OAUTH_CLIENT_ID")),
		smtpOAuthSecret: getenv("HERALD_SMTP_OAUTH_CLIENT_SECRET"), smtpOAuthRefresh: getenv("HERALD_SMTP_OAUTH_REFRESH_TOKEN"),
		smtpOAuthScope: strings.TrimSpace(getenv("HERALD_SMTP_OAUTH_SCOPE")), smtpOAuthTokenURL: strings.TrimSpace(getenv("HERALD_SMTP_OAUTH_TOKEN_URL")),
		webhookPrivateAllowlist: getenv("HERALD_WEBHOOK_PRIVATE_ALLOWLIST"),
		storage:                 strings.ToLower(getenv("HERALD_STORAGE")), s3Endpoint: strings.TrimRight(getenv("HERALD_S3_ENDPOINT"), "/"),
		s3Region: getenv("HERALD_S3_REGION"), s3Bucket: getenv("HERALD_S3_BUCKET"), s3Prefix: getenv("HERALD_S3_PREFIX"),
		s3AccessKey: getenv("HERALD_S3_ACCESS_KEY_ID"), s3SecretKey: getenv("HERALD_S3_SECRET_ACCESS_KEY"),
		resendAPIKey: getenv("RESEND_API_KEY"), resendBaseURL: getenv("HERALD_RESEND_BASE_URL"),
		submissionAddr: getenv("HERALD_SUBMISSION_ADDR"), submissionTLSAddr: getenv("HERALD_SUBMISSION_TLS_ADDR"),
		submissionDomain: getenv("HERALD_SUBMISSION_DOMAIN"), submissionCertFile: getenv("HERALD_SUBMISSION_TLS_CERT_FILE"),
		submissionKeyFile: getenv("HERALD_SUBMISSION_TLS_KEY_FILE"),
		sesTopicARN:       strings.TrimSpace(getenv("HERALD_SES_SNS_TOPIC_ARN")),
		oidcIssuer:        strings.TrimRight(strings.TrimSpace(getenv("HERALD_OIDC_ISSUER")), "/"),
		oidcClientID:      strings.TrimSpace(getenv("HERALD_OIDC_CLIENT_ID")),
		oidcClientSecret:  getenv("HERALD_OIDC_CLIENT_SECRET"),
		vapidPublicKey:    strings.TrimSpace(getenv("HERALD_VAPID_PUBLIC_KEY")),
		vapidPrivateKey:   strings.TrimSpace(getenv("HERALD_VAPID_PRIVATE_KEY")),
		vapidSubject:      strings.TrimSpace(getenv("HERALD_VAPID_SUBJECT")),
		mxAddr:            getenv("HERALD_SMTP_MX_ADDR"), mxDomain: getenv("HERALD_SMTP_MX_DOMAIN"),
		mxTLSCertFile: getenv("HERALD_SMTP_MX_TLS_CERT_FILE"), mxTLSKeyFile: getenv("HERALD_SMTP_MX_TLS_KEY_FILE"),
	}
	if c.mxDomain == "" {
		c.mxDomain = "localhost"
	}
	if (c.mxTLSCertFile == "") != (c.mxTLSKeyFile == "") {
		return config{}, errors.New("HERALD_SMTP_MX_TLS_CERT_FILE and HERALD_SMTP_MX_TLS_KEY_FILE must be set together")
	}
	if c.s3AccessKey == "" {
		c.s3AccessKey = getenv("AWS_ACCESS_KEY_ID")
	}
	if c.s3SecretKey == "" {
		c.s3SecretKey = getenv("AWS_SECRET_ACCESS_KEY")
	}
	switch c.storage {
	case "", "postgres":
		c.storage = "postgres"
	case "s3":
		if c.s3Bucket == "" {
			return config{}, errors.New("HERALD_STORAGE=s3 requires HERALD_S3_BUCKET")
		}
		if c.s3AccessKey == "" || c.s3SecretKey == "" {
			return config{}, errors.New("HERALD_STORAGE=s3 requires HERALD_S3_ACCESS_KEY_ID/HERALD_S3_SECRET_ACCESS_KEY (or the AWS_ fallbacks)")
		}
	default:
		return config{}, fmt.Errorf("HERALD_STORAGE %q: use postgres or s3", c.storage)
	}
	if c.resendBaseURL == "" {
		c.resendBaseURL = "https://api.resend.com"
	}
	if port := getenv("HERALD_SMTP_PORT"); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return c, fmt.Errorf("HERALD_SMTP_PORT %q is not a TCP port", port)
		}
		c.smtpPort = n
	}
	switch c.smtpAuthMethod {
	case "", "auto", "plain", "login", "cram-md5", "xoauth2":
	default:
		return config{}, fmt.Errorf("HERALD_SMTP_AUTH_METHOD %q: use auto, plain, login, cram-md5 or xoauth2", c.smtpAuthMethod)
	}
	switch c.smtpOAuthProvider {
	case "", "google", "microsoft":
	default:
		return config{}, fmt.Errorf("HERALD_SMTP_OAUTH_PROVIDER %q: use google or microsoft", c.smtpOAuthProvider)
	}
	if c.smtpAuthMethod == "xoauth2" && (strings.TrimSpace(c.smtpOAuthClientID) == "" || strings.TrimSpace(c.smtpOAuthSecret) == "" || strings.TrimSpace(c.smtpOAuthRefresh) == "") {
		return config{}, errors.New("HERALD_SMTP_AUTH_METHOD=xoauth2 requires HERALD_SMTP_OAUTH_CLIENT_ID, HERALD_SMTP_OAUTH_CLIENT_SECRET and HERALD_SMTP_OAUTH_REFRESH_TOKEN")
	}
	c.inboundMaxBytes = 40 << 20
	if limit := getenv("HERALD_INBOUND_MAX_BYTES"); limit != "" {
		n, err := strconv.ParseInt(limit, 10, 64)
		if err != nil || n < 1 || n > (1<<31)-1 {
			return c, fmt.Errorf("HERALD_INBOUND_MAX_BYTES %q is not a byte count between 1 and 2147483647", limit)
		}
		c.inboundMaxBytes = n
	}
	c.retentionInboundDays, c.retentionOutboundDays = 90, 30
	for _, e := range []struct {
		name string
		dst  *int
	}{{"HERALD_RETENTION_INBOUND_DAYS", &c.retentionInboundDays}, {"HERALD_RETENTION_OUTBOUND_DAYS", &c.retentionOutboundDays}} {
		if v := getenv(e.name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 36500 {
				return config{}, fmt.Errorf("%s %q is not a day count between 0 and 36500", e.name, v)
			}
			*e.dst = n
		}
	}
	c.rateLimitKeyPerMinute = 600
	if v := getenv("HERALD_RATE_LIMIT_KEY_PER_MINUTE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return config{}, fmt.Errorf("HERALD_RATE_LIMIT_KEY_PER_MINUTE %q is not a non-negative integer", v)
		}
		c.rateLimitKeyPerMinute = n
	}
	c.rateLimitProjectPerMinute = 3000
	if v := getenv("HERALD_RATE_LIMIT_PROJECT_PER_MINUTE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return config{}, fmt.Errorf("HERALD_RATE_LIMIT_PROJECT_PER_MINUTE %q is not a non-negative integer", v)
		}
		c.rateLimitProjectPerMinute = n
	}
	trustedProxies, err := parseTrustedProxies(getenv("HERALD_TRUSTED_PROXIES"))
	if err != nil {
		return c, err
	}
	c.trustedProxies = trustedProxies
	if c.addr == "" {
		c.addr = ":8080"
	}
	if v := getenv("HERALD_SECURE_COOKIES"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return config{}, fmt.Errorf("HERALD_SECURE_COOKIES %q is not a boolean", v)
		}
		c.secureCookies = b
	}
	if c.databaseURL == "" {
		return c, errors.New("HERALD_DATABASE_URL is not set (see .env.example)")
	}
	if threshold := getenv("HERALD_SOFT_BOUNCE_THRESHOLD"); threshold != "" {
		n, err := strconv.Atoi(threshold)
		if err != nil || n < 1 || n > 100 {
			return config{}, fmt.Errorf("HERALD_SOFT_BOUNCE_THRESHOLD %q is not a count between 1 and 100", threshold)
		}
		c.softBounceThreshold = n
	}
	bounceDomain, err := bounce.NormalizeDomain(getenv("HERALD_BOUNCE_DOMAIN"))
	if err != nil {
		return config{}, fmt.Errorf("HERALD_BOUNCE_DOMAIN: %w", err)
	}
	c.bounceDomain = bounceDomain
	if v := strings.TrimRight(strings.TrimSpace(getenv("HERALD_PUBLIC_URL")), "/"); v != "" {
		u, err := url.Parse(v)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return config{}, fmt.Errorf("HERALD_PUBLIC_URL %q must be an http(s) base URL like https://mail.example.com", v)
		}
		c.publicURL = v
	}
	// Instance SSO is all-or-none: a partial configuration would run a
	// half-trusted flow, so refuse to start instead. The issuer must be
	// HTTPS (plain HTTP only for a loopback issuer in dev/tests): sign-in
	// tokens must never cross the wire in clear.
	oidcSet := []bool{c.oidcIssuer != "", c.oidcClientID != "", c.oidcClientSecret != ""}
	if oidcSet[0] || oidcSet[1] || oidcSet[2] {
		if !oidcSet[0] || !oidcSet[1] || !oidcSet[2] {
			return config{}, errors.New("HERALD_OIDC_ISSUER, HERALD_OIDC_CLIENT_ID and HERALD_OIDC_CLIENT_SECRET must be set together (or all unset to disable SSO)")
		}
		u, err := url.Parse(c.oidcIssuer)
		if err != nil || u.Host == "" || u.User != nil {
			return config{}, fmt.Errorf("HERALD_OIDC_ISSUER %q must be an issuer URL like https://issuer.example.com", c.oidcIssuer)
		}
		loopback := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
		if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
			return config{}, fmt.Errorf("HERALD_OIDC_ISSUER %q must use https (http is allowed only for a loopback issuer)", c.oidcIssuer)
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return config{}, fmt.Errorf("HERALD_OIDC_ISSUER %q must not carry a query or fragment", c.oidcIssuer)
		}
		c.oidcIssuer = strings.TrimRight(u.String(), "/")
	}
	// VAPID is all-or-none like OIDC: a half-configured push channel would
	// silently drop notifications. Both unset disables push entirely (the
	// API answers push_not_configured on sends; reads still work).
	if (c.vapidPublicKey == "") != (c.vapidPrivateKey == "") {
		return config{}, errors.New("HERALD_VAPID_PUBLIC_KEY and HERALD_VAPID_PRIVATE_KEY must be set together (or both unset to disable push)")
	}
	if c.vapidSubject == "" {
		c.vapidSubject = c.publicURL
	}
	if lvl := getenv("HERALD_LOG_LEVEL"); lvl != "" {
		if err := c.logLevel.UnmarshalText([]byte(strings.ToLower(lvl))); err != nil {
			return c, fmt.Errorf("HERALD_LOG_LEVEL %q: use debug, info, warn or error", lvl)
		}
	}
	otelCfg, err := telemetry.ConfigFromEnv(getenv)
	if err != nil {
		return config{}, err
	}
	c.otel = otelCfg
	return c, nil
}
