package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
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
}

func writeTestCertPair(t *testing.T, certFile, keyFile string, serial int64, mtime time.Time) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: "mx.example.com"},
		DNSNames:     []string{"mx.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(certFile, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(keyFile, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestReloadingMXTLSCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "mx.crt")
	keyFile := filepath.Join(dir, "mx.key")
	t0 := time.Now().Add(-time.Minute).Truncate(time.Second)
	writeTestCertPair(t, certFile, keyFile, 101, t0)

	rc, err := newReloadingCert(certFile, keyFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := t0
	rc.now = func() time.Time { return now }
	rc.lastCheck = now

	got, err := rc.getCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(got.Certificate[0])
	if err != nil || parsed.SerialNumber.Int64() != 101 {
		t.Fatalf("initial serial = %v err=%v, want 101", parsed, err)
	}

	// Replace with renewed cert and advance clock past reload check interval.
	writeTestCertPair(t, certFile, keyFile, 202, t0.Add(time.Minute))
	now = now.Add(mxTLSReloadCheckInterval + time.Second)
	got, err = rc.getCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err = x509.ParseCertificate(got.Certificate[0])
	if err != nil || parsed.SerialNumber.Int64() != 202 {
		t.Fatalf("reloaded serial = %v err=%v, want 202", parsed, err)
	}

	// Corrupt overwrite keeps previous good certificate.
	if err := os.WriteFile(certFile, []byte("not a cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	t2 := t0.Add(2 * time.Minute)
	if err := os.Chtimes(certFile, t2, t2); err != nil {
		t.Fatal(err)
	}
	now = now.Add(mxTLSReloadCheckInterval + time.Second)
	got, err = rc.getCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err = x509.ParseCertificate(got.Certificate[0])
	if err != nil || parsed.SerialNumber.Int64() != 202 {
		t.Fatalf("after corrupt overwrite serial = %v err=%v, want 202", parsed, err)
	}
}
