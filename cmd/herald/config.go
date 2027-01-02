package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/oidc"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/telemetry"
)

// config is everything herald reads from the environment. Secrets come only
// from here and are never logged.
type config struct {
	addr                    string     // HERALD_ADDR, default ":8080"
	databaseURL             string     // HERALD_DATABASE_URL, required
	dbMaxConns              int32      // HERALD_DB_MAX_CONNS, 0 = pgxpool default
	dbMinConns              int32      // HERALD_DB_MIN_CONNS, 0 = pgxpool default
	logLevel                slog.Level // HERALD_LOG_LEVEL: debug | info | warn | error, default info
	secretKey               string     // HERALD_SECRET_KEY, base64 32 bytes, required for serve
	secretKeys              string     // HERALD_SECRET_KEYS, "k2=<b64>,k1=<b64>" multi-key ring; first entry seals, all open
	inboundMaxBytes         int64      // HERALD_INBOUND_MAX_BYTES, default 40 MiB
	webhookPrivateAllowlist string     // HERALD_WEBHOOK_PRIVATE_ALLOWLIST, comma-separated hosts/IPs/CIDRs
	retentionInboundDays    int        // HERALD_RETENTION_INBOUND_DAYS, default 90 (new projects)
	retentionOutboundDays   int        // HERALD_RETENTION_OUTBOUND_DAYS, default 30 (new projects)
	mxAddr                  string     // HERALD_SMTP_MX_ADDR; empty disables the MX listener
	mxDomain                string     // HERALD_SMTP_MX_DOMAIN, default localhost
	mxTLSCertFile           string     // HERALD_SMTP_MX_TLS_CERT_FILE
	mxTLSKeyFile            string     // HERALD_SMTP_MX_TLS_KEY_FILE
	mxACME                  bool       // HERALD_SMTP_MX_ACME: obtain the MX certificate via ACME (TLS-ALPN) for mxDomain
	mxACMECacheDir          string     // HERALD_SMTP_MX_ACME_CACHE_DIR; empty = os.UserCacheDir()/herald/acme
	mxVerifyAuth            bool       // HERALD_SMTP_MX_VERIFY_AUTH: live SPF/DKIM/DMARC on the MX listener
	mxRspamdURL             string     // HERALD_SMTP_MX_RSPAMD_URL: optional rspamd /checkv2 endpoint
	mxRspamdPassword        string     // HERALD_SMTP_MX_RSPAMD_PASSWORD: optional rspamd password header
	secureCookies           bool       // HERALD_SECURE_COOKIES, for HTTPS terminated at a reverse proxy
	trustedProxies          []string   // HERALD_TRUSTED_PROXIES, comma-separated reverse-proxy IPs/CIDRs

	rateLimitKeyPerMinute      int // HERALD_RATE_LIMIT_KEY_PER_MINUTE, default 600, 0 disables
	callbackRateLimitPerMinute int // HERALD_CALLBACK_RATE_LIMIT_PER_MINUTE, default 1200, 0 disables
	rateLimitProjectPerMinute  int // HERALD_RATE_LIMIT_PROJECT_PER_MINUTE, default 3000, 0 disables

	storage     string // HERALD_STORAGE: postgres (default, bytea) | s3
	s3Endpoint  string // HERALD_S3_ENDPOINT: custom endpoint for R2/MinIO; empty = AWS S3
	s3Region    string // HERALD_S3_REGION, default us-east-1
	s3Bucket    string // HERALD_S3_BUCKET, required for s3 storage
	s3AccessKey string // HERALD_S3_ACCESS_KEY_ID, falls back to AWS_ACCESS_KEY_ID
	s3SecretKey string // HERALD_S3_SECRET_ACCESS_KEY, falls back to AWS_SECRET_ACCESS_KEY
	s3Prefix    string // HERALD_S3_PREFIX

	provider     string   // HERALD_OUTBOUND_PROVIDER: ses | smtp | direct
	sesRegion    string   // HERALD_SES_REGION
	awsAccess    string   // AWS_ACCESS_KEY_ID
	awsSecret    string   // AWS_SECRET_ACCESS_KEY
	smtpHost     string   // HERALD_SMTP_HOST
	smtpPort     int      // HERALD_SMTP_PORT, default 587
	smtpUser     string   // HERALD_SMTP_USERNAME
	smtpPass     string   // HERALD_SMTP_PASSWORD
	smtpSecurity string   // HERALD_SMTP_SECURITY: starttls | tls | none
	directHELO   string   // HERALD_DIRECT_HELO: EHLO name for direct delivery, default localhost
	directProxy  string   // HERALD_DIRECT_PROXY_URL: socks5:// or http(s):// proxy for direct delivery MX traffic
	directBind   string   // HERALD_DIRECT_LOCAL_ADDR: source IP/address to bind direct delivery dials to
	directBinds  []string // HERALD_DIRECT_LOCAL_ADDRS: comma-separated source IP pool (round-robin), overrides directBind

	postmasterClientID     string        // HERALD_POSTMASTER_CLIENT_ID
	postmasterClientSecret string        // HERALD_POSTMASTER_CLIENT_SECRET, never logged
	postmasterRefreshToken string        // HERALD_POSTMASTER_REFRESH_TOKEN, never logged
	postmasterPollInterval time.Duration // HERALD_POSTMASTER_POLL_INTERVAL, default 6h
	postmasterLookbackDays int           // HERALD_POSTMASTER_LOOKBACK_DAYS, default 7

	mailgunInboxAPIKey   string        // HERALD_MAILGUN_INBOX_API_KEY, never logged
	mailgunInboxBaseURL  string        // HERALD_MAILGUN_INBOX_BASE_URL, default https://api.mailgun.net
	mailgunInboxFrom     string        // HERALD_MAILGUN_INBOX_FROM
	mailgunInboxSubject  string        // HERALD_MAILGUN_INBOX_SUBJECT
	mailgunInboxSeedList string        // HERALD_MAILGUN_INBOX_SEED_LIST
	mailgunInboxInterval time.Duration // HERALD_MAILGUN_INBOX_INTERVAL, default 24h

	dnsblDomainZones []string // HERALD_DNSBL_DOMAIN_ZONES: comma-separated override, "none" disables (nil = defaults)
	dnsblIPZones     []string // HERALD_DNSBL_IP_ZONES: comma-separated override, "none" disables (nil = defaults)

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

	airgap              bool                // HERALD_AIRGAP=true: disables DNSBL lookups and public-IP discovery
	strictCallbackAuth  bool                // HERALD_STRICT_CALLBACK_AUTH=true: reject unsigned/unauthenticated provider callbacks
	tlsPQMode           pqc.TLSMode         // HERALD_TLS_PQ_MODE: hybrid (default) | strict | classic
	webhookPQKeys       []*pqc.MLDSAKeypair // HERALD_WEBHOOK_PQ_SIGNING_KEY / HERALD_WEBHOOK_PQ_SIGNING_KEYS (first signs, all published)
	auditPQKey          *pqc.MLDSAKeypair   // HERALD_AUDIT_PQ_SIGNING_KEY: optional ML-DSA-65 audit checkpoint signer
	encryptBodiesAtRest bool                // HERALD_ENCRYPT_BODIES_AT_REST: encrypt all new email/inbound bodies with hbenc1:

	allowedDestPrefixes []string // HERALD_ALLOWED_DESTINATION_PREFIXES: E.164 prefixes allowed for live SMS/voice/OTP; empty allows all
	smsDailyCap         int      // HERALD_SMS_DAILY_CAP: per-project live SMS rows per UTC day, default 5000, 0 disables
	voiceDailyCap       int      // HERALD_VOICE_DAILY_CAP: per-project live voice calls per UTC day, default 500, 0 disables

	otel telemetry.Config // HERALD_OTLP_ENDPOINT (fallback OTEL_EXPORTER_OTLP_*), HERALD_OTLP_SAMPLE_RATIO; empty endpoint disables tracing
}

func validDestinationPrefix(p string) bool {
	if len(p) < 2 || len(p) > 16 || p[0] != '+' {
		return false
	}
	for i := 1; i < len(p); i++ {
		if p[i] < '0' || p[i] > '9' {
			return false
		}
	}
	return p[1] != '0'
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

// splitCSV splits a comma-separated env value into trimmed,
// non-empty entries.
func splitCSV(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// splitZones parses an optional DNSBL zone override env var. Unset/empty
// returns nil (keep defaults), "none" returns a non-nil empty slice (disable
// lookups), and otherwise splits comma-separated zone names.
func splitZones(v string) []string {
	t := strings.TrimSpace(v)
	if t == "" {
		return nil
	}
	if strings.EqualFold(t, "none") {
		return []string{}
	}
	return splitCSV(strings.ToLower(t))
}

func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		addr: getenv("HERALD_ADDR"), databaseURL: getenv("HERALD_DATABASE_URL"), secretKey: getenv("HERALD_SECRET_KEY"),
		secretKeys: strings.TrimSpace(getenv("HERALD_SECRET_KEYS")),
		provider:   strings.ToLower(getenv("HERALD_OUTBOUND_PROVIDER")), sesRegion: getenv("HERALD_SES_REGION"),
		awsAccess: getenv("AWS_ACCESS_KEY_ID"), awsSecret: getenv("AWS_SECRET_ACCESS_KEY"),
		smtpHost: getenv("HERALD_SMTP_HOST"), smtpUser: getenv("HERALD_SMTP_USERNAME"), smtpPass: getenv("HERALD_SMTP_PASSWORD"),
		smtpSecurity: strings.ToLower(getenv("HERALD_SMTP_SECURITY")), directHELO: strings.TrimSpace(getenv("HERALD_DIRECT_HELO")), directProxy: strings.TrimSpace(getenv("HERALD_DIRECT_PROXY_URL")), directBind: strings.TrimSpace(getenv("HERALD_DIRECT_LOCAL_ADDR")),
		directBinds:             splitCSV(getenv("HERALD_DIRECT_LOCAL_ADDRS")),
		postmasterClientID:      strings.TrimSpace(getenv("HERALD_POSTMASTER_CLIENT_ID")),
		postmasterClientSecret:  getenv("HERALD_POSTMASTER_CLIENT_SECRET"),
		postmasterRefreshToken:  getenv("HERALD_POSTMASTER_REFRESH_TOKEN"),
		mailgunInboxAPIKey:      getenv("HERALD_MAILGUN_INBOX_API_KEY"),
		mailgunInboxBaseURL:     strings.TrimRight(strings.TrimSpace(getenv("HERALD_MAILGUN_INBOX_BASE_URL")), "/"),
		mailgunInboxFrom:        strings.TrimSpace(getenv("HERALD_MAILGUN_INBOX_FROM")),
		mailgunInboxSubject:     strings.TrimSpace(getenv("HERALD_MAILGUN_INBOX_SUBJECT")),
		mailgunInboxSeedList:    strings.TrimSpace(getenv("HERALD_MAILGUN_INBOX_SEED_LIST")),
		dnsblDomainZones:        splitZones(getenv("HERALD_DNSBL_DOMAIN_ZONES")),
		dnsblIPZones:            splitZones(getenv("HERALD_DNSBL_IP_ZONES")),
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
		mxACMECacheDir:   strings.TrimSpace(getenv("HERALD_SMTP_MX_ACME_CACHE_DIR")),
		mxRspamdURL:      strings.TrimRight(strings.TrimSpace(getenv("HERALD_SMTP_MX_RSPAMD_URL")), "/"),
		mxRspamdPassword: getenv("HERALD_SMTP_MX_RSPAMD_PASSWORD"),
	}
	if c.mxDomain == "" {
		c.mxDomain = "localhost"
	}
	postmasterSet := c.postmasterClientID != ""
	if postmasterSet != (c.postmasterClientSecret != "") || postmasterSet != (c.postmasterRefreshToken != "") {
		return config{}, errors.New("HERALD_POSTMASTER_CLIENT_ID, HERALD_POSTMASTER_CLIENT_SECRET and HERALD_POSTMASTER_REFRESH_TOKEN must be set together")
	}
	c.postmasterPollInterval = 6 * time.Hour
	if v := strings.TrimSpace(getenv("HERALD_POSTMASTER_POLL_INTERVAL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute {
			return config{}, fmt.Errorf("HERALD_POSTMASTER_POLL_INTERVAL %q is not a duration of at least 1m", v)
		}
		c.postmasterPollInterval = d
	}
	c.postmasterLookbackDays = 7
	if v := strings.TrimSpace(getenv("HERALD_POSTMASTER_LOOKBACK_DAYS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 90 {
			return config{}, fmt.Errorf("HERALD_POSTMASTER_LOOKBACK_DAYS %q is not an integer between 1 and 90", v)
		}
		c.postmasterLookbackDays = n
	}
	mailgunInboxSet := c.mailgunInboxAPIKey != ""
	if mailgunInboxSet != (c.mailgunInboxFrom != "") {
		return config{}, errors.New("HERALD_MAILGUN_INBOX_API_KEY and HERALD_MAILGUN_INBOX_FROM must be set together")
	}
	if c.mailgunInboxBaseURL == "" {
		c.mailgunInboxBaseURL = "https://api.mailgun.net"
	}
	if u, err := url.Parse(c.mailgunInboxBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return config{}, fmt.Errorf("HERALD_MAILGUN_INBOX_BASE_URL %q is not an http(s) URL", c.mailgunInboxBaseURL)
	}
	c.mailgunInboxInterval = 24 * time.Hour
	if v := strings.TrimSpace(getenv("HERALD_MAILGUN_INBOX_INTERVAL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute {
			return config{}, fmt.Errorf("HERALD_MAILGUN_INBOX_INTERVAL %q is not a duration of at least 1m", v)
		}
		c.mailgunInboxInterval = d
	}
	if (c.mxTLSCertFile == "") != (c.mxTLSKeyFile == "") {
		return config{}, errors.New("HERALD_SMTP_MX_TLS_CERT_FILE and HERALD_SMTP_MX_TLS_KEY_FILE must be set together")
	}
	for _, tc := range []struct {
		env string
		dst *bool
	}{
		{"HERALD_SMTP_MX_ACME", &c.mxACME},
		{"HERALD_SMTP_MX_VERIFY_AUTH", &c.mxVerifyAuth},
		{"HERALD_AIRGAP", &c.airgap},
		{"HERALD_STRICT_CALLBACK_AUTH", &c.strictCallbackAuth},
	} {
		if v := strings.TrimSpace(getenv(tc.env)); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return config{}, fmt.Errorf("%s %q is not a boolean", tc.env, v)
			}
			*tc.dst = b
		}
	}
	if c.airgap {
		// Air-gap mode always disables DNSBL lookups regardless of zone env.
		c.dnsblDomainZones = []string{}
		c.dnsblIPZones = []string{}
	}
	if c.mxACME && c.mxTLSCertFile != "" {
		return config{}, errors.New("HERALD_SMTP_MX_ACME and HERALD_SMTP_MX_TLS_CERT_FILE are mutually exclusive; pick file certificates or ACME")
	}
	if c.mxACME && c.mxDomain == "localhost" {
		return config{}, errors.New("HERALD_SMTP_MX_ACME needs a real HERALD_SMTP_MX_DOMAIN (ACME cannot issue for localhost)")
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
	c.callbackRateLimitPerMinute = 1200
	if v := getenv("HERALD_CALLBACK_RATE_LIMIT_PER_MINUTE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return config{}, fmt.Errorf("HERALD_CALLBACK_RATE_LIMIT_PER_MINUTE %q is not a non-negative integer", v)
		}
		c.callbackRateLimitPerMinute = n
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
	for _, p := range splitCSV(getenv("HERALD_ALLOWED_DESTINATION_PREFIXES")) {
		if !validDestinationPrefix(p) {
			return config{}, fmt.Errorf("HERALD_ALLOWED_DESTINATION_PREFIXES item %q is not a valid E.164 prefix like +1 or +44", p)
		}
		c.allowedDestPrefixes = append(c.allowedDestPrefixes, p)
	}
	c.smsDailyCap = 5000
	if v := strings.TrimSpace(getenv("HERALD_SMS_DAILY_CAP")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return config{}, fmt.Errorf("HERALD_SMS_DAILY_CAP %q is not a non-negative integer", v)
		}
		c.smsDailyCap = n
	}
	c.voiceDailyCap = 500
	if v := strings.TrimSpace(getenv("HERALD_VOICE_DAILY_CAP")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return config{}, fmt.Errorf("HERALD_VOICE_DAILY_CAP %q is not a non-negative integer", v)
		}
		c.voiceDailyCap = n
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
	// Validate the encryption keyring format when configured (never
	// log key material): HERALD_SECRET_KEYS entries must be
	// <id>=<base64 32-byte key>, and HERALD_SECRET_KEY alone must be a
	// valid legacy key when both are set.
	if c.secretKeys != "" {
		if _, err := secret.ParseKeyring(c.secretKey, c.secretKeys); err != nil {
			return c, err
		}
	}
	for _, tc := range []struct {
		env string
		dst *int32
	}{
		{"HERALD_DB_MAX_CONNS", &c.dbMaxConns},
		{"HERALD_DB_MIN_CONNS", &c.dbMinConns},
	} {
		if v := strings.TrimSpace(getenv(tc.env)); v != "" {
			n, err := strconv.ParseInt(v, 10, 32)
			if err != nil || n < 0 {
				return c, fmt.Errorf("%s %q is not a non-negative count", tc.env, v)
			}
			*tc.dst = int32(n)
		}
	}
	if c.dbMaxConns > 0 && c.dbMinConns > c.dbMaxConns {
		return c, fmt.Errorf("HERALD_DB_MIN_CONNS (%d) must not exceed HERALD_DB_MAX_CONNS (%d)", c.dbMinConns, c.dbMaxConns)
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
	pqMode, err := pqc.ParseTLSMode(getenv("HERALD_TLS_PQ_MODE"))
	if err != nil {
		return config{}, err
	}
	c.tlsPQMode = pqMode
	if raw := strings.TrimSpace(getenv("HERALD_ENCRYPT_BODIES_AT_REST")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return config{}, fmt.Errorf("HERALD_ENCRYPT_BODIES_AT_REST %q: use true or false", raw)
		}
		c.encryptBodiesAtRest = b
	}
	if primary := strings.TrimSpace(getenv("HERALD_WEBHOOK_PQ_SIGNING_KEY")); primary != "" {
		kp, err := pqc.ParseMLDSA65PrivateKey(primary)
		if err != nil {
			return config{}, fmt.Errorf("HERALD_WEBHOOK_PQ_SIGNING_KEY: %w", err)
		}
		c.webhookPQKeys = append(c.webhookPQKeys, kp)
	}
	for _, rawKey := range splitCSV(getenv("HERALD_WEBHOOK_PQ_SIGNING_KEYS")) {
		kp, err := pqc.ParseMLDSA65PrivateKey(rawKey)
		if err != nil {
			return config{}, fmt.Errorf("HERALD_WEBHOOK_PQ_SIGNING_KEYS: %w", err)
		}
		dup := false
		for _, have := range c.webhookPQKeys {
			if have.KeyID == kp.KeyID {
				dup = true
				break
			}
		}
		if !dup {
			c.webhookPQKeys = append(c.webhookPQKeys, kp)
		}
	}
	if raw := strings.TrimSpace(getenv("HERALD_AUDIT_PQ_SIGNING_KEY")); raw != "" {
		kp, err := pqc.ParseMLDSA65PrivateKey(raw)
		if err != nil {
			return config{}, fmt.Errorf("HERALD_AUDIT_PQ_SIGNING_KEY: %w", err)
		}
		c.auditPQKey = kp
	}
	otelCfg, err := telemetry.ConfigFromEnv(getenv)
	if err != nil {
		return config{}, err
	}
	c.otel = otelCfg
	return c, nil
}
