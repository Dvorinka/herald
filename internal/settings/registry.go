// Package settings owns Herald's single typed registry of instance settings,
// DB-over-ENV-over-default resolution, and atomic managed ENV file writeback.
package settings

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type ValueType string

const (
	TypeString   ValueType = "string"
	TypeInt      ValueType = "int"
	TypeBool     ValueType = "bool"
	TypeDuration ValueType = "duration"
	TypeEnum     ValueType = "enum"
	TypeCSV      ValueType = "csv"
	TypeURL      ValueType = "url"
)

type Entry struct {
	Key           string             `json:"key"`
	EnvVar        string             `json:"env_var"`
	Group         string             `json:"group"`
	Type          ValueType          `json:"type"`
	Enum          []string           `json:"enum,omitempty"`
	Default       string             `json:"default"`
	Secret        bool               `json:"secret"`
	BootstrapOnly bool               `json:"bootstrap_only"`
	HotReloadable bool               `json:"hot_reloadable"`
	Description   string             `json:"description"`
	Validate      func(string) error `json:"-"`
}

type GroupDef struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

var groups = []GroupDef{
	{ID: "core", Label: "Core & bootstrap"},
	{ID: "mail", Label: "Outbound mail"},
	{ID: "direct_mta", Label: "Direct delivery & MX"},
	{ID: "storage", Label: "Object storage"},
	{ID: "security", Label: "Security & post-quantum"},
	{ID: "sso", Label: "OIDC sign-in"},
	{ID: "push", Label: "Web Push (VAPID)"},
	{ID: "limits", Label: "Rate limits & caps"},
	{ID: "deliverability", Label: "Deliverability & DNSBL"},
	{ID: "observability", Label: "Observability & logging"},
}

// Groups returns the ordered registry group definitions.
func Groups() []GroupDef {
	out := make([]GroupDef, len(groups))
	copy(out, groups)
	return out
}

func validateIntRange(minVal, maxVal int) func(string) error {
	return func(v string) error {
		if v == "" {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("must be an integer")
		}
		if n < minVal || n > maxVal {
			return fmt.Errorf("must be between %d and %d", minVal, maxVal)
		}
		return nil
	}
}

func validateURL(v string) error {
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("must be an http:// or https:// URL")
	}
	return nil
}

func validateDurationMin(minDur time.Duration) func(string) error {
	return func(v string) error {
		if v == "" {
			return nil
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("must be a valid duration (for example 30m or 6h)")
		}
		if d < minDur {
			return fmt.Errorf("must be at least %s", minDur)
		}
		return nil
	}
}

func validateFloatRange(minVal, maxVal float64) func(string) error {
	return func(v string) error {
		if v == "" {
			return nil
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < minVal || f > maxVal {
			return fmt.Errorf("must be a number between %g and %g", minVal, maxVal)
		}
		return nil
	}
}

var registry = []Entry{
	// Core & bootstrap
	{Key: "database_url", EnvVar: "HERALD_DATABASE_URL", Group: "core", Type: TypeString, Secret: true, BootstrapOnly: true, Description: "PostgreSQL connection string (ENV-only bootstrap setting)."},
	{Key: "secret_key", EnvVar: "HERALD_SECRET_KEY", Group: "core", Type: TypeString, Secret: true, BootstrapOnly: true, Description: "Legacy single 32-byte base64 encryption key (ENV-only bootstrap setting)."},
	{Key: "secret_keys", EnvVar: "HERALD_SECRET_KEYS", Group: "core", Type: TypeString, Secret: true, BootstrapOnly: true, Description: "Versioned encryption keyring k2=<b64>,k1=<b64> (ENV-only bootstrap setting)."},
	{Key: "addr", EnvVar: "HERALD_ADDR", Group: "core", Type: TypeString, Default: ":8080", BootstrapOnly: true, Description: "HTTP listen address (ENV-only bootstrap setting)."},
	{Key: "airgap", EnvVar: "HERALD_AIRGAP", Group: "core", Type: TypeBool, Default: "false", BootstrapOnly: true, Description: "Disable DNSBL and public-IP discovery lookups (ENV-only bootstrap setting)."},
	{Key: "bootstrap_token", EnvVar: "HERALD_BOOTSTRAP_TOKEN", Group: "core", Type: TypeString, Secret: true, BootstrapOnly: true, Description: "Optional initial admin bootstrap token (ENV-only)."},
	{Key: "config_path", EnvVar: "HERALD_CONFIG_PATH", Group: "core", Type: TypeString, BootstrapOnly: true, Description: "Optional config file path (ENV-only bootstrap setting)."},
	{Key: "env_file", EnvVar: "HERALD_ENV_FILE", Group: "core", Type: TypeString, BootstrapOnly: true, Description: "Path to the managed ENV file updated atomically by settings changes."},
	{Key: "public_url", EnvVar: "HERALD_PUBLIC_URL", Group: "core", Type: TypeURL, Validate: validateURL, Description: "Public base URL used for opt-in links, unsubscribe headers, OIDC callbacks, and MCP metadata."},
	{Key: "db_max_conns", EnvVar: "HERALD_DB_MAX_CONNS", Group: "core", Type: TypeInt, Default: "0", Validate: validateIntRange(0, 10000), Description: "Maximum PostgreSQL pool connections (0 = pgxpool default)."},
	{Key: "db_min_conns", EnvVar: "HERALD_DB_MIN_CONNS", Group: "core", Type: TypeInt, Default: "0", Validate: validateIntRange(0, 10000), Description: "Minimum PostgreSQL pool connections."},
	{Key: "inbound_max_bytes", EnvVar: "HERALD_INBOUND_MAX_BYTES", Group: "core", Type: TypeInt, Default: "41943040", Validate: validateIntRange(1024, 536870912), Description: "Maximum accepted raw inbound MIME message size in bytes."},
	{Key: "retention_inbound_days", EnvVar: "HERALD_RETENTION_INBOUND_DAYS", Group: "core", Type: TypeInt, Default: "90", HotReloadable: true, Validate: validateIntRange(0, 36500), Description: "Default inbound raw MIME retention days for new projects."},
	{Key: "retention_outbound_days", EnvVar: "HERALD_RETENTION_OUTBOUND_DAYS", Group: "core", Type: TypeInt, Default: "30", HotReloadable: true, Validate: validateIntRange(0, 36500), Description: "Default outbound body retention days for new projects."},
	{Key: "resend_api_key", EnvVar: "RESEND_API_KEY", Group: "core", Type: TypeString, Secret: true, Description: "Source API key used only by `herald import resend`."},
	{Key: "resend_base_url", EnvVar: "HERALD_RESEND_BASE_URL", Group: "core", Type: TypeURL, Default: "https://api.resend.com", Validate: validateURL, Description: "Resend API base URL for `herald import resend`."},

	// Outbound mail
	{Key: "outbound_provider", EnvVar: "HERALD_OUTBOUND_PROVIDER", Group: "mail", Type: TypeEnum, Enum: []string{"", "ses", "smtp", "direct"}, Description: "Default instance outbound transport (empty requires per-domain provider rows)."},
	{Key: "ses_region", EnvVar: "HERALD_SES_REGION", Group: "mail", Type: TypeString, Description: "AWS SES region for the instance default SES provider."},
	{Key: "ses_sns_topic_arn", EnvVar: "HERALD_SES_SNS_TOPIC_ARN", Group: "mail", Type: TypeString, Description: "Allowed SNS TopicArn for /feedback/ses callbacks."},
	{Key: "aws_access_key_id", EnvVar: "AWS_ACCESS_KEY_ID", Group: "mail", Type: TypeString, Description: "AWS access key ID for SES or S3 fallback."},
	{Key: "aws_secret_access_key", EnvVar: "AWS_SECRET_ACCESS_KEY", Group: "mail", Type: TypeString, Secret: true, Description: "AWS secret access key for SES or S3 fallback."},
	{Key: "smtp_host", EnvVar: "HERALD_SMTP_HOST", Group: "mail", Type: TypeString, Description: "Default SMTP relay hostname."},
	{Key: "smtp_port", EnvVar: "HERALD_SMTP_PORT", Group: "mail", Type: TypeInt, Default: "587", Validate: validateIntRange(1, 65535), Description: "Default SMTP relay port."},
	{Key: "smtp_username", EnvVar: "HERALD_SMTP_USERNAME", Group: "mail", Type: TypeString, Description: "Default SMTP relay username."},
	{Key: "smtp_password", EnvVar: "HERALD_SMTP_PASSWORD", Group: "mail", Type: TypeString, Secret: true, Description: "Default SMTP relay password."},
	{Key: "smtp_security", EnvVar: "HERALD_SMTP_SECURITY", Group: "mail", Type: TypeEnum, Enum: []string{"", "starttls", "tls", "none"}, Default: "starttls", Description: "Default SMTP transport security mode."},
	{Key: "bounce_domain", EnvVar: "HERALD_BOUNCE_DOMAIN", Group: "mail", Type: TypeString, Description: "Exact domain receiving recipient-bound VERP/DSN bounce messages."},
	{Key: "soft_bounce_threshold", EnvVar: "HERALD_SOFT_BOUNCE_THRESHOLD", Group: "mail", Type: TypeInt, Default: "3", HotReloadable: true, Validate: validateIntRange(1, 100), Description: "Soft bounces in 7 days before suppressing a recipient."},

	// Direct delivery & MX / submission
	{Key: "direct_helo", EnvVar: "HERALD_DIRECT_HELO", Group: "direct_mta", Type: TypeString, Default: "localhost", Description: "EHLO/HELO hostname announced by direct MX delivery."},
	{Key: "direct_proxy_url", EnvVar: "HERALD_DIRECT_PROXY_URL", Group: "direct_mta", Type: TypeString, Description: "Optional socks5:// or http(s):// proxy for direct MX delivery."},
	{Key: "direct_local_addr", EnvVar: "HERALD_DIRECT_LOCAL_ADDR", Group: "direct_mta", Type: TypeString, Description: "Optional source IP for outbound direct delivery sockets."},
	{Key: "direct_local_addrs", EnvVar: "HERALD_DIRECT_LOCAL_ADDRS", Group: "direct_mta", Type: TypeCSV, Description: "Comma-separated source IP pool (round-robin) for direct delivery."},
	{Key: "smtp_mx_addr", EnvVar: "HERALD_SMTP_MX_ADDR", Group: "direct_mta", Type: TypeString, Description: "Listen address for built-in inbound SMTP MX (empty disables)."},
	{Key: "smtp_mx_domain", EnvVar: "HERALD_SMTP_MX_DOMAIN", Group: "direct_mta", Type: TypeString, Default: "localhost", Description: "MX listener greeting/EHLO hostname."},
	{Key: "smtp_mx_tls_cert_file", EnvVar: "HERALD_SMTP_MX_TLS_CERT_FILE", Group: "direct_mta", Type: TypeString, Description: "TLS certificate path for inbound MX STARTTLS."},
	{Key: "smtp_mx_tls_key_file", EnvVar: "HERALD_SMTP_MX_TLS_KEY_FILE", Group: "direct_mta", Type: TypeString, Description: "TLS private key path for inbound MX STARTTLS."},
	{Key: "smtp_mx_acme", EnvVar: "HERALD_SMTP_MX_ACME", Group: "direct_mta", Type: TypeBool, Default: "false", Description: "Obtain MX TLS certificate via ACME TLS-ALPN-01."},
	{Key: "smtp_mx_acme_cache_dir", EnvVar: "HERALD_SMTP_MX_ACME_CACHE_DIR", Group: "direct_mta", Type: TypeString, Description: "Directory storing cached ACME MX certificates."},
	{Key: "smtp_mx_verify_auth", EnvVar: "HERALD_SMTP_MX_VERIFY_AUTH", Group: "direct_mta", Type: TypeBool, Default: "false", Description: "Run live SPF/DKIM/DMARC verification on inbound MX mail."},
	{Key: "smtp_mx_rspamd_url", EnvVar: "HERALD_SMTP_MX_RSPAMD_URL", Group: "direct_mta", Type: TypeURL, Validate: validateURL, Description: "Optional rspamd /checkv2 endpoint URL."},
	{Key: "smtp_mx_rspamd_password", EnvVar: "HERALD_SMTP_MX_RSPAMD_PASSWORD", Group: "direct_mta", Type: TypeString, Secret: true, Description: "Optional rspamd password header."},
	{Key: "submission_addr", EnvVar: "HERALD_SUBMISSION_ADDR", Group: "direct_mta", Type: TypeString, Description: "SMTP submission STARTTLS listen address (for example :587)."},
	{Key: "submission_tls_addr", EnvVar: "HERALD_SUBMISSION_TLS_ADDR", Group: "direct_mta", Type: TypeString, Description: "SMTP submission implicit TLS listen address (for example :465)."},
	{Key: "submission_domain", EnvVar: "HERALD_SUBMISSION_DOMAIN", Group: "direct_mta", Type: TypeString, Description: "SMTP submission EHLO greeting domain."},
	{Key: "submission_tls_cert_file", EnvVar: "HERALD_SUBMISSION_TLS_CERT_FILE", Group: "direct_mta", Type: TypeString, Description: "TLS certificate path for SMTP submission."},
	{Key: "submission_tls_key_file", EnvVar: "HERALD_SUBMISSION_TLS_KEY_FILE", Group: "direct_mta", Type: TypeString, Description: "TLS private key path for SMTP submission."},

	// Object storage
	{Key: "storage", EnvVar: "HERALD_STORAGE", Group: "storage", Type: TypeEnum, Enum: []string{"postgres", "s3"}, Default: "postgres", Description: "Blob backend for raw MIME and attachments."},
	{Key: "s3_endpoint", EnvVar: "HERALD_S3_ENDPOINT", Group: "storage", Type: TypeURL, Validate: validateURL, Description: "Custom S3-compatible endpoint (R2/MinIO); empty uses AWS S3."},
	{Key: "s3_region", EnvVar: "HERALD_S3_REGION", Group: "storage", Type: TypeString, Default: "us-east-1", Description: "S3 bucket region."},
	{Key: "s3_bucket", EnvVar: "HERALD_S3_BUCKET", Group: "storage", Type: TypeString, Description: "S3 bucket name when HERALD_STORAGE=s3."},
	{Key: "s3_access_key_id", EnvVar: "HERALD_S3_ACCESS_KEY_ID", Group: "storage", Type: TypeString, Description: "S3 access key ID (falls back to AWS_ACCESS_KEY_ID)."},
	{Key: "s3_secret_access_key", EnvVar: "HERALD_S3_SECRET_ACCESS_KEY", Group: "storage", Type: TypeString, Secret: true, Description: "S3 secret access key (falls back to AWS_SECRET_ACCESS_KEY)."},
	{Key: "s3_prefix", EnvVar: "HERALD_S3_PREFIX", Group: "storage", Type: TypeString, Description: "Optional key prefix inside the S3 bucket."},

	// Security & post-quantum
	{Key: "tls_pq_mode", EnvVar: "HERALD_TLS_PQ_MODE", Group: "security", Type: TypeEnum, Enum: []string{"hybrid", "strict", "classic"}, Default: "hybrid", HotReloadable: true, Description: "Post-quantum TLS key-exchange preference across clients and listeners."},
	{Key: "encrypt_bodies_at_rest", EnvVar: "HERALD_ENCRYPT_BODIES_AT_REST", Group: "security", Type: TypeBool, Default: "false", HotReloadable: true, Description: "Default application-level hbenc1: encryption for all new email and inbound bodies."},
	{Key: "webhook_pq_signing_key", EnvVar: "HERALD_WEBHOOK_PQ_SIGNING_KEY", Group: "security", Type: TypeString, Secret: true, Description: "Primary FIPS 204 ML-DSA-65 private key (hmldsa65sk_...) for dual-signed webhooks."},
	{Key: "webhook_pq_signing_keys", EnvVar: "HERALD_WEBHOOK_PQ_SIGNING_KEYS", Group: "security", Type: TypeCSV, Secret: true, Description: "Comma-separated ML-DSA-65 private keys for webhook signing rotation."},
	{Key: "audit_pq_signing_key", EnvVar: "HERALD_AUDIT_PQ_SIGNING_KEY", Group: "security", Type: TypeString, Secret: true, Description: "FIPS 204 ML-DSA-65 private key (hmldsa65sk_...) for audit chain checkpoints."},
	{Key: "strict_callback_auth", EnvVar: "HERALD_STRICT_CALLBACK_AUTH", Group: "security", Type: TypeBool, Default: "false", HotReloadable: true, Description: "Reject unsigned/unauthenticated provider callbacks with 401."},
	{Key: "secure_cookies", EnvVar: "HERALD_SECURE_COOKIES", Group: "security", Type: TypeBool, Default: "false", HotReloadable: true, Description: "Force Secure flag on dashboard cookies behind HTTPS reverse proxies."},
	{Key: "trusted_proxies", EnvVar: "HERALD_TRUSTED_PROXIES", Group: "security", Type: TypeCSV, Description: "Comma-separated reverse-proxy IPs or CIDRs trusted for forwarded client headers."},
	{Key: "webhook_private_allowlist", EnvVar: "HERALD_WEBHOOK_PRIVATE_ALLOWLIST", Group: "security", Type: TypeCSV, Description: "Comma-separated private hosts/IPs/CIDRs permitted by netguard."},
	{Key: "operator_token", EnvVar: "HERALD_OPERATOR_TOKEN", Group: "security", Type: TypeString, Secret: true, Description: "Token guarding instance-wide /v1/instance/audit-log/export."},

	// OIDC sign-in
	{Key: "oidc_issuer", EnvVar: "HERALD_OIDC_ISSUER", Group: "sso", Type: TypeURL, Validate: validateURL, Description: "OIDC issuer URL (all three OIDC vars must be set together)."},
	{Key: "oidc_client_id", EnvVar: "HERALD_OIDC_CLIENT_ID", Group: "sso", Type: TypeString, Description: "OIDC client identifier."},
	{Key: "oidc_client_secret", EnvVar: "HERALD_OIDC_CLIENT_SECRET", Group: "sso", Type: TypeString, Secret: true, Description: "OIDC client secret."},

	// Web Push (VAPID)
	{Key: "vapid_public_key", EnvVar: "HERALD_VAPID_PUBLIC_KEY", Group: "push", Type: TypeString, Description: "Web Push VAPID public key (PEM or raw base64url)."},
	{Key: "vapid_private_key", EnvVar: "HERALD_VAPID_PRIVATE_KEY", Group: "push", Type: TypeString, Secret: true, Description: "Web Push VAPID private key (never rotated automatically)."},
	{Key: "vapid_subject", EnvVar: "HERALD_VAPID_SUBJECT", Group: "push", Type: TypeString, Description: "mailto: or https: VAPID sub claim."},

	// Rate limits & caps
	{Key: "rate_limit_key_per_minute", EnvVar: "HERALD_RATE_LIMIT_KEY_PER_MINUTE", Group: "limits", Type: TypeInt, Default: "600", HotReloadable: true, Validate: validateIntRange(0, 1_000_000), Description: "Default per-API-key requests per minute (0 disables)."},
	{Key: "rate_limit_project_per_minute", EnvVar: "HERALD_RATE_LIMIT_PROJECT_PER_MINUTE", Group: "limits", Type: TypeInt, Default: "3000", HotReloadable: true, Validate: validateIntRange(0, 10_000_000), Description: "Default per-project requests per minute (0 disables)."},
	{Key: "callback_rate_limit_per_minute", EnvVar: "HERALD_CALLBACK_RATE_LIMIT_PER_MINUTE", Group: "limits", Type: TypeInt, Default: "1200", HotReloadable: true, Validate: validateIntRange(0, 1_000_000), Description: "Per-IP rate limit on unauthenticated provider callbacks."},
	{Key: "allowed_destination_prefixes", EnvVar: "HERALD_ALLOWED_DESTINATION_PREFIXES", Group: "limits", Type: TypeCSV, Description: "Optional E.164 prefixes permitted for live SMS/voice/OTP."},
	{Key: "sms_daily_cap", EnvVar: "HERALD_SMS_DAILY_CAP", Group: "limits", Type: TypeInt, Default: "5000", HotReloadable: true, Validate: validateIntRange(0, 10_000_000), Description: "Default per-project live SMS daily cap (0 disables)."},
	{Key: "voice_daily_cap", EnvVar: "HERALD_VOICE_DAILY_CAP", Group: "limits", Type: TypeInt, Default: "500", HotReloadable: true, Validate: validateIntRange(0, 1_000_000), Description: "Default per-project live voice calls daily cap (0 disables)."},

	// Deliverability & DNSBL
	{Key: "dnsbl_domain_zones", EnvVar: "HERALD_DNSBL_DOMAIN_ZONES", Group: "deliverability", Type: TypeCSV, Description: "Override domain DNSBL zones (use 'none' to disable)."},
	{Key: "dnsbl_ip_zones", EnvVar: "HERALD_DNSBL_IP_ZONES", Group: "deliverability", Type: TypeCSV, Description: "Override IP DNSBL zones (use 'none' to disable)."},
	{Key: "postmaster_client_id", EnvVar: "HERALD_POSTMASTER_CLIENT_ID", Group: "deliverability", Type: TypeString, Description: "Google Postmaster Tools OAuth client ID."},
	{Key: "postmaster_client_secret", EnvVar: "HERALD_POSTMASTER_CLIENT_SECRET", Group: "deliverability", Type: TypeString, Secret: true, Description: "Google Postmaster Tools OAuth client secret."},
	{Key: "postmaster_refresh_token", EnvVar: "HERALD_POSTMASTER_REFRESH_TOKEN", Group: "deliverability", Type: TypeString, Secret: true, Description: "Google Postmaster Tools OAuth refresh token."},
	{Key: "postmaster_poll_interval", EnvVar: "HERALD_POSTMASTER_POLL_INTERVAL", Group: "deliverability", Type: TypeDuration, Default: "6h", Validate: validateDurationMin(time.Minute), Description: "Polling interval for Google Postmaster Tools."},
	{Key: "postmaster_lookback_days", EnvVar: "HERALD_POSTMASTER_LOOKBACK_DAYS", Group: "deliverability", Type: TypeInt, Default: "7", Validate: validateIntRange(1, 90), Description: "Google Postmaster Tools lookback window in days."},
	{Key: "mailgun_inbox_api_key", EnvVar: "HERALD_MAILGUN_INBOX_API_KEY", Group: "deliverability", Type: TypeString, Secret: true, Description: "Mailgun Inbox Placement API key."},
	{Key: "mailgun_inbox_base_url", EnvVar: "HERALD_MAILGUN_INBOX_BASE_URL", Group: "deliverability", Type: TypeURL, Default: "https://api.mailgun.net", Validate: validateURL, Description: "Mailgun Inbox Placement API base URL."},
	{Key: "mailgun_inbox_from", EnvVar: "HERALD_MAILGUN_INBOX_FROM", Group: "deliverability", Type: TypeString, Description: "From address used by Mailgun Inbox Placement tests."},
	{Key: "mailgun_inbox_subject", EnvVar: "HERALD_MAILGUN_INBOX_SUBJECT", Group: "deliverability", Type: TypeString, Description: "Subject template for Mailgun Inbox Placement tests."},
	{Key: "mailgun_inbox_seed_list", EnvVar: "HERALD_MAILGUN_INBOX_SEED_LIST", Group: "deliverability", Type: TypeString, Description: "Seed list name for Mailgun Inbox Placement tests."},
	{Key: "mailgun_inbox_interval", EnvVar: "HERALD_MAILGUN_INBOX_INTERVAL", Group: "deliverability", Type: TypeDuration, Default: "24h", Validate: validateDurationMin(time.Minute), Description: "Interval between Mailgun Inbox Placement tests."},

	// Observability & logging
	{Key: "log_level", EnvVar: "HERALD_LOG_LEVEL", Group: "observability", Type: TypeEnum, Enum: []string{"debug", "info", "warn", "error"}, Default: "info", HotReloadable: true, Description: "Structured JSON log level."},
	{Key: "otlp_endpoint", EnvVar: "HERALD_OTLP_ENDPOINT", Group: "observability", Type: TypeURL, Validate: validateURL, Description: "OTLP/HTTP trace collector endpoint."},
	{Key: "otlp_sample_ratio", EnvVar: "HERALD_OTLP_SAMPLE_RATIO", Group: "observability", Type: TypeString, Validate: validateFloatRange(0, 1), Description: "Trace sampling ratio between 0 and 1."},
}

var byKey = func() map[string]Entry {
	m := make(map[string]Entry, len(registry))
	for _, e := range registry {
		m[e.Key] = e
	}
	return m
}()

var byEnv = func() map[string]Entry {
	m := make(map[string]Entry, len(registry))
	for _, e := range registry {
		m[e.EnvVar] = e
	}
	return m
}()

// Registry returns a copy of all registered settings in display order.
func Registry() []Entry {
	out := make([]Entry, len(registry))
	copy(out, registry)
	return out
}

// Lookup finds an entry by registry key or ENV variable name (case-insensitive for key).
func Lookup(keyOrEnv string) (Entry, bool) {
	k := strings.TrimSpace(keyOrEnv)
	if e, ok := byKey[strings.ToLower(k)]; ok {
		return e, true
	}
	if e, ok := byEnv[k]; ok {
		return e, true
	}
	return Entry{}, false
}

// OwnedEnvVars returns all non-bootstrap ENV variable names owned by the registry.
func OwnedEnvVars() map[string]bool {
	out := make(map[string]bool, len(registry))
	for _, e := range registry {
		if !e.BootstrapOnly {
			out[e.EnvVar] = true
		}
	}
	return out
}

// ValidateValue validates raw against entry's declared type, enum, and custom validator.
func ValidateValue(e Entry, raw string) error {
	val := strings.TrimSpace(raw)
	switch e.Type {
	case TypeBool:
		if val != "" {
			if _, err := strconv.ParseBool(val); err != nil {
				return fmt.Errorf("%s: must be true or false", e.Key)
			}
		}
	case TypeInt:
		if val != "" {
			if _, err := strconv.Atoi(val); err != nil {
				return fmt.Errorf("%s: must be an integer", e.Key)
			}
		}
	case TypeDuration:
		if val != "" {
			if _, err := time.ParseDuration(val); err != nil {
				return fmt.Errorf("%s: must be a duration", e.Key)
			}
		}
	case TypeEnum:
		ok := false
		for _, allowed := range e.Enum {
			if val == allowed || strings.EqualFold(val, allowed) {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("%s: must be one of %s", e.Key, strings.Join(e.Enum, ", "))
		}
	case TypeURL:
		if err := validateURL(val); err != nil {
			return fmt.Errorf("%s: %w", e.Key, err)
		}
	}
	if e.Validate != nil {
		if err := e.Validate(val); err != nil {
			return fmt.Errorf("%s: %w", e.Key, err)
		}
	}
	return nil
}
