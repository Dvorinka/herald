package main

import (
	"context"
	"path/filepath"
	"testing"
)

func TestMXACMEHostPolicy(t *testing.T) {
	dir := t.TempDir()
	mgr, err := mxACME("mail.example.com", dir)
	if err != nil {
		t.Fatal(err)
	}
	if mgr == nil || mgr.Cache == nil || mgr.HostPolicy == nil {
		t.Fatalf("manager incomplete: %+v", mgr)
	}
	ctx := context.Background()
	if err := mgr.HostPolicy(ctx, "mail.example.com"); err != nil {
		t.Fatalf("configured host rejected: %v", err)
	}
	if err := mgr.HostPolicy(ctx, "evil.example.com"); err == nil {
		t.Fatal("foreign host accepted by ACME host policy")
	}
	if tlsCfg := mgr.TLSConfig(); tlsCfg == nil || tlsCfg.GetCertificate == nil {
		t.Fatalf("TLSConfig without GetCertificate: %+v", tlsCfg)
	}
}

func TestMXACMEConfigValidation(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	const url = "postgres://herald@localhost/herald"
	if _, err := loadConfig(env(map[string]string{
		"HERALD_DATABASE_URL": url, "HERALD_SMTP_MX_ACME": "true",
		"HERALD_SMTP_MX_TLS_CERT_FILE": "c.pem", "HERALD_SMTP_MX_TLS_KEY_FILE": "k.pem",
	})); err == nil {
		t.Fatal("ACME + cert files accepted together")
	}
	if _, err := loadConfig(env(map[string]string{
		"HERALD_DATABASE_URL": url, "HERALD_SMTP_MX_ACME": "true",
	})); err == nil {
		t.Fatal("ACME with default localhost domain accepted")
	}
	c, err := loadConfig(env(map[string]string{
		"HERALD_DATABASE_URL": url, "HERALD_SMTP_MX_ACME": "true",
		"HERALD_SMTP_MX_DOMAIN": "mail.example.com", "HERALD_SMTP_MX_VERIFY_AUTH": "true",
		"HERALD_SMTP_MX_RSPAMD_URL": "http://127.0.0.1:11334/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !c.mxACME || !c.mxVerifyAuth || c.mxDomain != "mail.example.com" || c.mxRspamdURL != "http://127.0.0.1:11334" {
		t.Fatalf("config: acme=%v verify=%v domain=%q rspamd=%q", c.mxACME, c.mxVerifyAuth, c.mxDomain, c.mxRspamdURL)
	}
	_ = filepath.Join
}
