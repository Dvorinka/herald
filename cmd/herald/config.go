package main

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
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

	storage     string // HERALD_STORAGE: postgres (default, bytea) | s3
	s3Endpoint  string // HERALD_S3_ENDPOINT: custom endpoint for R2/MinIO; empty = AWS S3
	s3Region    string // HERALD_S3_REGION, default us-east-1
	s3Bucket    string // HERALD_S3_BUCKET, required for s3 storage
	s3AccessKey string // HERALD_S3_ACCESS_KEY_ID, falls back to AWS_ACCESS_KEY_ID
	s3SecretKey string // HERALD_S3_SECRET_ACCESS_KEY, falls back to AWS_SECRET_ACCESS_KEY
	s3Prefix    string // HERALD_S3_PREFIX

	provider     string // HERALD_OUTBOUND_PROVIDER: ses | smtp
	sesRegion    string // HERALD_SES_REGION
	awsAccess    string // AWS_ACCESS_KEY_ID
	awsSecret    string // AWS_SECRET_ACCESS_KEY
	smtpHost     string // HERALD_SMTP_HOST
	smtpPort     int    // HERALD_SMTP_PORT, default 587
	smtpUser     string // HERALD_SMTP_USERNAME
	smtpPass     string // HERALD_SMTP_PASSWORD
	smtpSecurity string // HERALD_SMTP_SECURITY: starttls | tls | none
}

func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		addr: getenv("HERALD_ADDR"), databaseURL: getenv("HERALD_DATABASE_URL"), secretKey: getenv("HERALD_SECRET_KEY"),
		provider: strings.ToLower(getenv("HERALD_OUTBOUND_PROVIDER")), sesRegion: getenv("HERALD_SES_REGION"),
		awsAccess: getenv("AWS_ACCESS_KEY_ID"), awsSecret: getenv("AWS_SECRET_ACCESS_KEY"),
		smtpHost: getenv("HERALD_SMTP_HOST"), smtpUser: getenv("HERALD_SMTP_USERNAME"), smtpPass: getenv("HERALD_SMTP_PASSWORD"),
		smtpSecurity: strings.ToLower(getenv("HERALD_SMTP_SECURITY")), webhookPrivateAllowlist: getenv("HERALD_WEBHOOK_PRIVATE_ALLOWLIST"),
		storage: strings.ToLower(getenv("HERALD_STORAGE")), s3Endpoint: strings.TrimRight(getenv("HERALD_S3_ENDPOINT"), "/"),
		s3Region: getenv("HERALD_S3_REGION"), s3Bucket: getenv("HERALD_S3_BUCKET"), s3Prefix: getenv("HERALD_S3_PREFIX"),
		s3AccessKey: getenv("HERALD_S3_ACCESS_KEY_ID"), s3SecretKey: getenv("HERALD_S3_SECRET_ACCESS_KEY"),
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
	if port := getenv("HERALD_SMTP_PORT"); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return config{}, fmt.Errorf("HERALD_SMTP_PORT %q is not a TCP port", port)
		}
		c.smtpPort = n
	}
	c.inboundMaxBytes = 40 << 20
	if limit := getenv("HERALD_INBOUND_MAX_BYTES"); limit != "" {
		n, err := strconv.ParseInt(limit, 10, 64)
		if err != nil || n < 1 || n > (1<<31)-1 {
			return config{}, fmt.Errorf("HERALD_INBOUND_MAX_BYTES %q is not a byte count between 1 and 2147483647", limit)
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
	if c.addr == "" {
		c.addr = ":8080"
	}
	if c.databaseURL == "" {
		return config{}, errors.New("HERALD_DATABASE_URL is not set (see .env.example)")
	}
	if lvl := getenv("HERALD_LOG_LEVEL"); lvl != "" {
		if err := c.logLevel.UnmarshalText([]byte(strings.ToLower(lvl))); err != nil {
			return config{}, fmt.Errorf("HERALD_LOG_LEVEL %q: use debug, info, warn or error", lvl)
		}
	}
	return c, nil
}
