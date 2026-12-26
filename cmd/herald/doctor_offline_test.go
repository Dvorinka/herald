package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDoctorOfflineSkipsDiscoveryAndDNSBL(t *testing.T) {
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
	opts := doctorOpts()
	opts.offline = true
	opts.publicIP = "" // no ip: offline skips discovery, rDNS warns, no DNSBL queries
	rep := runDoctorChecks(context.Background(), opts, deps)
	if discoverCalls != 0 {
		t.Fatalf("discoverIP called %d times in offline mode", discoverCalls)
	}
	if blocklistQueries != 0 {
		t.Fatalf("DNSBL queried %d times in offline mode", blocklistQueries)
	}
	if c := doctorCheckByName(t, rep, "reverse DNS"); c.Status != doctorWarn {
		t.Fatalf("reverse DNS = %+v, want warn without ip", c)
	}
	if c := doctorCheckByName(t, rep, "blocklists"); c.Status != doctorWarn || !strings.Contains(c.Detail, "offline") {
		t.Fatalf("blocklists = %+v, want offline warn", c)
	}

	// Offline with an explicit IP still checks reverse DNS/SPF/DKIM but not DNSBL.
	opts.publicIP = "203.0.113.10"
	rep = runDoctorChecks(context.Background(), opts, deps)
	if discoverCalls != 0 || blocklistQueries != 0 {
		t.Fatalf("offline with ip did discovery=%d blocklist=%d", discoverCalls, blocklistQueries)
	}
	if c := doctorCheckByName(t, rep, "reverse DNS"); c.Status != doctorPass {
		t.Fatalf("reverse DNS with ip = %+v, want pass", c)
	}
	if c := doctorCheckByName(t, rep, "blocklists"); c.Status != doctorWarn {
		t.Fatalf("blocklists with ip = %+v, want warn (skipped offline)", c)
	}
}

func TestDoctorParseOfflineAndAirgap(t *testing.T) {
	env := map[string]string{"HERALD_BOUNCE_DOMAIN": "example.com", "HERALD_DIRECT_PUBLIC_IP": "203.0.113.10"}
	opts, err := parseDoctorArgs([]string{"--offline", "--domain", "example.org"}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if !opts.offline || opts.domain != "example.org" || opts.publicIP != "203.0.113.10" {
		t.Fatalf("opts = %+v", opts)
	}
	env["HERALD_AIRGAP"] = "true"
	opts, err = parseDoctorArgs(nil, func(k string) string { return env[k] })
	if err != nil || !opts.offline {
		t.Fatalf("airgap opts = %+v err=%v, want offline", opts, err)
	}
	env["HERALD_AIRGAP"] = "not-a-bool"
	if _, err := parseDoctorArgs(nil, func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), "HERALD_AIRGAP") {
		t.Fatalf("invalid airgap err = %v", err)
	}
	env["HERALD_AIRGAP"] = ""
	env["HERALD_DIRECT_PROBE_DOMAIN"] = "probe.example.com"
	env["HERALD_DIRECT_HELO"] = "mail.example.com"
	// doctorCLI --offline runs with injected deps without touching the network.
	deps := doctorFakeDeps(nil)
	called := false
	deps.discoverIP = func(context.Context) (string, error) { called = true; return "", nil }
	opts = doctorOpts()
	opts.timeout = time.Second
	var out strings.Builder
	err = doctorCLIWithDeps(context.Background(), []string{"direct", "--offline", "--ip", "203.0.113.10"}, func(k string) string { return env[k] }, &out, &deps)
	if err != nil {
		t.Fatalf("offline doctor CLI: %v\n%s", err, out.String())
	}
	if called {
		t.Fatal("offline CLI called discoverIP")
	}
	if !strings.Contains(out.String(), "WARN blocklists") {
		t.Fatalf("offline output missing WARN blocklists:\n%s", out.String())
	}
}
