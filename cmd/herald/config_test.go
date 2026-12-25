package main

import (
	"log/slog"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	const url = "postgres://herald@localhost/herald"

	c, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url}))
	if err != nil || c.addr != ":8080" || c.logLevel != slog.LevelInfo || c.databaseURL != url || c.inboundMaxBytes != 40<<20 || c.secureCookies {
		t.Fatalf("defaults: %+v, %v", c, err)
	}
	if c.rateLimitKeyPerMinute != 600 || c.rateLimitProjectPerMinute != 3000 {
		t.Fatalf("rate limit defaults: key=%d project=%d, want 600/3000", c.rateLimitKeyPerMinute, c.rateLimitProjectPerMinute)
	}
	if len(c.trustedProxies) != 0 {
		t.Fatalf("trusted proxy default: %#v, want none", c.trustedProxies)
	}
	c, err = loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_ADDR": "127.0.0.1:9000", "HERALD_LOG_LEVEL": "DEBUG", "HERALD_INBOUND_MAX_BYTES": "1024", "HERALD_RATE_LIMIT_KEY_PER_MINUTE": "0", "HERALD_RATE_LIMIT_PROJECT_PER_MINUTE": "42"}))
	if err != nil || c.addr != "127.0.0.1:9000" || c.logLevel != slog.LevelDebug || c.inboundMaxBytes != 1024 || c.rateLimitKeyPerMinute != 0 || c.rateLimitProjectPerMinute != 42 {
		t.Fatalf("overrides: %+v, %v", c, err)
	}
	c, err = loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_SECURE_COOKIES": "true"}))
	if err != nil || !c.secureCookies {
		t.Fatalf("HERALD_SECURE_COOKIES=true: %+v, %v", c, err)
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_SECURE_COOKIES": "perhaps"})); err == nil {
		t.Fatal("bad HERALD_SECURE_COOKIES accepted")
	}
	c, err = loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_TRUSTED_PROXIES": "127.0.0.1, ::1, 10.0.0.0/8"}))
	if err != nil || len(c.trustedProxies) != 3 || c.trustedProxies[0] != "127.0.0.1" || c.trustedProxies[2] != "10.0.0.0/8" {
		t.Fatalf("trusted proxies: %+v, %v", c.trustedProxies, err)
	}
	for _, raw := range []string{"example.com", "10.0.0.0/33", "127.0.0.1,,10.0.0.1"} {
		if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_TRUSTED_PROXIES": raw})); err == nil {
			t.Fatalf("bad HERALD_TRUSTED_PROXIES %q accepted", raw)
		}
	}
	c, err = loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_DB_MAX_CONNS": "8", "HERALD_DB_MIN_CONNS": "2"}))
	if err != nil || c.dbMaxConns != 8 || c.dbMinConns != 2 {
		t.Fatalf("db pool sizing: %+v, %v", c, err)
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_DB_MAX_CONNS": "-1"})); err == nil {
		t.Fatal("negative HERALD_DB_MAX_CONNS accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_DB_MAX_CONNS": "4", "HERALD_DB_MIN_CONNS": "9"})); err == nil {
		t.Fatal("HERALD_DB_MIN_CONNS > HERALD_DB_MAX_CONNS accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_RATE_LIMIT_KEY_PER_MINUTE": "-1"})); err == nil {
		t.Fatal("negative HERALD_RATE_LIMIT_KEY_PER_MINUTE accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_RATE_LIMIT_PROJECT_PER_MINUTE": "many"})); err == nil {
		t.Fatal("non-numeric HERALD_RATE_LIMIT_PROJECT_PER_MINUTE accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_INBOUND_MAX_BYTES": "0"})); err == nil {
		t.Fatal("bad HERALD_INBOUND_MAX_BYTES accepted")
	}
	if _, err := loadConfig(env(nil)); err == nil {
		t.Fatal("missing HERALD_DATABASE_URL accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_LOG_LEVEL": "loud"})); err == nil {
		t.Fatal("bad HERALD_LOG_LEVEL accepted")
	}
	c, err = loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_STORAGE": "s3", "HERALD_S3_BUCKET": "b", "AWS_ACCESS_KEY_ID": "ak", "AWS_SECRET_ACCESS_KEY": "sk"}))
	if err != nil || c.storage != "s3" || c.s3Bucket != "b" || c.s3AccessKey != "ak" {
		t.Fatalf("s3 storage config: %+v, %v", c, err)
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_STORAGE": "s3"})); err == nil {
		t.Fatal("s3 storage without bucket accepted")
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_STORAGE": "carrier-pigeon"})); err == nil {
		t.Fatal("unknown storage backend accepted")
	}
	c, err = loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_SMTP_MX_ADDR": ":2525"}))
	if err != nil || c.mxAddr != ":2525" || c.mxDomain != "localhost" {
		t.Fatalf("mx defaults: %+v, %v", c, err)
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_SMTP_MX_TLS_CERT_FILE": "cert.pem"})); err == nil {
		t.Fatal("unpaired MX TLS cert accepted")
	}
	c, err = loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_BOUNCE_DOMAIN": "Bounces.EXAMPLE.com"}))
	if err != nil || c.bounceDomain != "bounces.example.com" {
		t.Fatalf("bounce domain override: %+v, %v", c, err)
	}
	if _, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_BOUNCE_DOMAIN": "localhost"})); err == nil {
		t.Fatal("bad HERALD_BOUNCE_DOMAIN accepted")
	}
}

func TestLoadConfigOutboundLimits(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	const url = "postgres://herald@localhost/herald"
	c, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url}))
	if err != nil || c.smsDailyCap != 5000 || c.voiceDailyCap != 500 || len(c.allowedDestPrefixes) != 0 {
		t.Fatalf("outbound limit defaults: sms=%d voice=%d prefixes=%v err=%v", c.smsDailyCap, c.voiceDailyCap, c.allowedDestPrefixes, err)
	}
	c, err = loadConfig(env(map[string]string{
		"HERALD_DATABASE_URL": url, "HERALD_SMS_DAILY_CAP": "0", "HERALD_VOICE_DAILY_CAP": "12",
		"HERALD_ALLOWED_DESTINATION_PREFIXES": "+1, +44, +420",
	}))
	if err != nil || c.smsDailyCap != 0 || c.voiceDailyCap != 12 || len(c.allowedDestPrefixes) != 3 || c.allowedDestPrefixes[1] != "+44" {
		t.Fatalf("outbound limit overrides: sms=%d voice=%d prefixes=%v err=%v", c.smsDailyCap, c.voiceDailyCap, c.allowedDestPrefixes, err)
	}
	for _, tc := range []map[string]string{
		{"HERALD_ALLOWED_DESTINATION_PREFIXES": "1"},
		{"HERALD_ALLOWED_DESTINATION_PREFIXES": "+0"},
		{"HERALD_ALLOWED_DESTINATION_PREFIXES": "+1x"},
		{"HERALD_SMS_DAILY_CAP": "-1"},
		{"HERALD_VOICE_DAILY_CAP": "many"},
	} {
		kv := map[string]string{"HERALD_DATABASE_URL": url}
		for k, v := range tc {
			kv[k] = v
		}
		if _, err := loadConfig(env(kv)); err == nil {
			t.Fatalf("invalid outbound limit accepted: %v", tc)
		}
	}
}

func TestLoadConfigOIDC(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	const url = "postgres://herald@localhost/herald"
	base := map[string]string{"HERALD_DATABASE_URL": url}

	oidcEnv := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	// Disabled by default: nothing set.
	c, err := loadConfig(env(base))
	if err != nil || c.oidcIssuer != "" {
		t.Fatalf("oidc defaults: %+v, %v", c, err)
	}
	if got := oidcConfigFrom(c); got.Enabled() {
		t.Fatalf("oidc should be disabled by default, got %+v", got)
	}

	// All three set: enabled, redirect URI derived from the public URL,
	// trailing slash on the issuer normalized away.
	c, err = loadConfig(env(oidcEnv(map[string]string{
		"HERALD_OIDC_ISSUER": "https://issuer.example.com/", "HERALD_OIDC_CLIENT_ID": "herald", "HERALD_OIDC_CLIENT_SECRET": "s3cret",
		"HERALD_PUBLIC_URL": "https://mail.example.com",
	})))
	if err != nil {
		t.Fatal(err)
	}
	got := oidcConfigFrom(c)
	if !got.Enabled() || got.IssuerURL() != "https://issuer.example.com" || got.RedirectURI != "https://mail.example.com/v1/auth/oidc/callback" {
		t.Fatalf("oidc enabled config: %+v", got)
	}

	// Partial configuration refuses to start.
	for _, kv := range []map[string]string{
		{"HERALD_OIDC_ISSUER": "https://issuer.example.com"},
		{"HERALD_OIDC_CLIENT_ID": "herald", "HERALD_OIDC_CLIENT_SECRET": "s3cret"},
		{"HERALD_OIDC_ISSUER": "https://issuer.example.com", "HERALD_OIDC_CLIENT_SECRET": "s3cret"},
	} {
		if _, err := loadConfig(env(oidcEnv(kv))); err == nil {
			t.Fatalf("partial oidc config %v accepted", kv)
		}
	}

	// Plain-http issuers are loopback-only.
	if _, err := loadConfig(env(oidcEnv(map[string]string{
		"HERALD_OIDC_ISSUER": "http://issuer.example.com", "HERALD_OIDC_CLIENT_ID": "herald", "HERALD_OIDC_CLIENT_SECRET": "s3cret",
	}))); err == nil {
		t.Fatal("plain-http remote issuer accepted")
	}
	if _, err := loadConfig(env(oidcEnv(map[string]string{
		"HERALD_OIDC_ISSUER": "http://127.0.0.1:8081", "HERALD_OIDC_CLIENT_ID": "herald", "HERALD_OIDC_CLIENT_SECRET": "s3cret",
	}))); err != nil {
		t.Fatalf("loopback http issuer refused: %v", err)
	}
}

func TestLoadConfigOtelTraces(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	const url = "postgres://herald@localhost/herald"
	base := map[string]string{"HERALD_DATABASE_URL": url}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	// Disabled by default.
	c, err := loadConfig(env(base))
	if err != nil || c.otel.Enabled() || c.otel.SampleRatio != 1 {
		t.Fatalf("otel defaults: %+v, %v", c.otel, err)
	}
	c, err = loadConfig(env(with(map[string]string{"HERALD_OTLP_ENDPOINT": "collector:4318", "HERALD_OTLP_SAMPLE_RATIO": "0.25"})))
	if err != nil || !c.otel.Enabled() || c.otel.Endpoint != "collector:4318" || c.otel.SampleRatio != 0.25 {
		t.Fatalf("otel overrides: %+v, %v", c.otel, err)
	}
	// Standard fallback applies when the HERALD_ name is unset.
	c, err = loadConfig(env(with(map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector:4318"})))
	if err != nil || c.otel.Endpoint != "http://collector:4318" {
		t.Fatalf("otel fallback: %+v, %v", c.otel, err)
	}
	// Invalid ratio and endpoint are config errors.
	if _, err := loadConfig(env(with(map[string]string{"HERALD_OTLP_ENDPOINT": "collector:4318", "HERALD_OTLP_SAMPLE_RATIO": "1.5"}))); err == nil {
		t.Fatal("out-of-range HERALD_OTLP_SAMPLE_RATIO accepted")
	}
	if _, err := loadConfig(env(with(map[string]string{"HERALD_OTLP_ENDPOINT": "ftp://collector:4318"}))); err == nil {
		t.Fatal("invalid HERALD_OTLP_ENDPOINT accepted")
	}
}

func TestSecretKeysConfig(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	const url = "postgres://herald@localhost/herald"
	b64 := "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	c, err := loadConfig(env(map[string]string{
		"HERALD_DATABASE_URL": url, "HERALD_SECRET_KEY": b64,
		"HERALD_SECRET_KEYS": "k2=" + b64 + ",k1=" + b64,
	}))
	if err != nil {
		t.Fatalf("valid keyring rejected: %v", err)
	}
	if c.secretKeys == "" {
		t.Fatal("secretKeys not captured")
	}
	for _, bad := range []string{"k2", "k2=!!not-base64!!", "=abc", "k2=" + b64 + ",k2=" + b64} {
		if _, err := loadConfig(env(map[string]string{
			"HERALD_DATABASE_URL": url, "HERALD_SECRET_KEYS": bad,
		})); err == nil {
			t.Fatalf("bad HERALD_SECRET_KEYS %q accepted", bad)
		}
	}
}

func TestOutboundProviderConfig(t *testing.T) {
	// No instance provider is allowed: domains then select provider rows.
	if p, err := outboundProvider(config{}); err != nil || p != nil {
		t.Fatalf("empty provider: %v %#v, want nil provider and no error", err, p)
	}
	if _, err := outboundProvider(config{provider: "carrier-pigeon"}); err == nil {
		t.Fatal("unknown provider accepted")
	}
	if _, err := outboundProvider(config{provider: "smtp"}); err == nil {
		t.Fatal("smtp without host accepted")
	}
	p, err := outboundProvider(config{provider: "smtp", smtpHost: "127.0.0.1", smtpSecurity: "none"})
	if err != nil || p.Name() != "smtp" {
		t.Fatalf("smtp provider: %v %#v", err, p)
	}
	if _, err := outboundProvider(config{provider: "ses"}); err == nil {
		t.Fatal("ses without credentials accepted")
	}
}
