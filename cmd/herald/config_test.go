package main

import (
	"log/slog"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	const url = "postgres://herald@localhost/herald"

	c, err := loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url}))
	if err != nil || c.addr != ":8080" || c.logLevel != slog.LevelInfo || c.databaseURL != url || c.inboundMaxBytes != 40<<20 {
		t.Fatalf("defaults: %+v, %v", c, err)
	}
	c, err = loadConfig(env(map[string]string{"HERALD_DATABASE_URL": url, "HERALD_ADDR": "127.0.0.1:9000", "HERALD_LOG_LEVEL": "DEBUG", "HERALD_INBOUND_MAX_BYTES": "1024"}))
	if err != nil || c.addr != "127.0.0.1:9000" || c.logLevel != slog.LevelDebug || c.inboundMaxBytes != 1024 {
		t.Fatalf("overrides: %+v, %v", c, err)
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
}

func TestOutboundProviderConfig(t *testing.T) {
	if _, err := outboundProvider(config{}); err == nil {
		t.Fatal("missing provider accepted")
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
