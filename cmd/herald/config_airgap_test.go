package main

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

func TestLoadConfigAirgapDisablesDNSBLAndParses(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	baseEnv := map[string]string{
		"HERALD_DATABASE_URL":       "postgres://x",
		"HERALD_SECRET_KEY":         key,
		"HERALD_DNSBL_DOMAIN_ZONES": "dbl.example.invalid",
		"HERALD_DNSBL_IP_ZONES":     "zen.example.invalid",
	}
	cfg, err := loadConfig(func(k string) string { return baseEnv[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.airgap || len(cfg.dnsblDomainZones) != 1 || len(cfg.dnsblIPZones) != 1 {
		t.Fatalf("baseline airgap=%v zones=%v/%v", cfg.airgap, cfg.dnsblDomainZones, cfg.dnsblIPZones)
	}
	airgapEnv := map[string]string{
		"HERALD_DATABASE_URL":       "postgres://x",
		"HERALD_SECRET_KEY":         key,
		"HERALD_DNSBL_DOMAIN_ZONES": "dbl.example.invalid",
		"HERALD_DNSBL_IP_ZONES":     "zen.example.invalid",
		"HERALD_AIRGAP":             "true",
	}
	cfg, err = loadConfig(func(k string) string { return airgapEnv[k] })
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.airgap || len(cfg.dnsblDomainZones) != 0 || len(cfg.dnsblIPZones) != 0 {
		t.Fatalf("airgap config = airgap %v zones %v/%v, want forced empty", cfg.airgap, cfg.dnsblDomainZones, cfg.dnsblIPZones)
	}
	airgapEnv["HERALD_AIRGAP"] = "maybe"
	if _, err := loadConfig(func(k string) string { return airgapEnv[k] }); err == nil || !strings.Contains(err.Error(), "HERALD_AIRGAP") {
		t.Fatalf("invalid airgap err = %v", err)
	}
}

// One test from the env flag through both optional outbound helpers: DNSBL
// zones are emptied and doctor discovery/DNSBL probes make zero calls.
func TestAirgapEnvMakesZeroOptionalOutboundCalls(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	env := map[string]string{
		"HERALD_DATABASE_URL":       "postgres://x",
		"HERALD_SECRET_KEY":         key,
		"HERALD_AIRGAP":             "true",
		"HERALD_DNSBL_DOMAIN_ZONES": "dbl.example.invalid",
		"HERALD_DNSBL_IP_ZONES":     "zen.example.invalid",
	}
	get := func(k string) string { return env[k] }
	cfg, err := loadConfig(get)
	if err != nil || !cfg.airgap || len(cfg.dnsblDomainZones) != 0 || len(cfg.dnsblIPZones) != 0 {
		t.Fatalf("airgap config = %+v err=%v", cfg, err)
	}
	opts, err := parseDoctorArgs(nil, get)
	if err != nil || !opts.offline {
		t.Fatalf("doctor opts under airgap = %+v err=%v", opts, err)
	}
	discoverCalls := 0
	deps := doctorFakeDeps(nil)
	deps.discoverIP = func(context.Context) (string, error) {
		discoverCalls++
		return "203.0.113.10", nil
	}
	blocklistQueries := 0
	baseHost := deps.lookupHost
	deps.lookupHost = func(ctx context.Context, host string) ([]string, error) {
		if strings.Contains(host, "spamhaus.org") {
			blocklistQueries++
		}
		return baseHost(ctx, host)
	}
	_ = runDoctorChecks(context.Background(), opts, deps)
	if discoverCalls != 0 {
		t.Fatalf("airgap doctor made %d public-IP discovery calls", discoverCalls)
	}
	if blocklistQueries != 0 {
		t.Fatalf("airgap doctor made %d DNSBL queries", blocklistQueries)
	}
}
