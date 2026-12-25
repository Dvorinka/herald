package main

import (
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
