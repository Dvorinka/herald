package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func dnsNotFound() error { return &net.DNSError{Err: "no such host", IsNotFound: true} }

func doctorFakeDeps(probeErr error) doctorDeps {
	return doctorDeps{
		lookupMX: func(_ context.Context, name string) ([]*net.MX, error) {
			if name == "probe.example.com" {
				return []*net.MX{{Pref: 10, Host: "mx.probe.example.com."}}, nil
			}
			return nil, dnsNotFound()
		},
		lookupTXT: func(_ context.Context, name string) ([]string, error) {
			switch name {
			case "example.com":
				return []string{"v=spf1 ip4:203.0.113.10 -all"}, nil
			case "herald._domainkey.example.com":
				return []string{"v=DKIM1; k=rsa; p=MIGfMA0GCSqGSIb3"}, nil
			}
			return nil, dnsNotFound()
		},
		lookupAddr: func(_ context.Context, addr string) ([]string, error) {
			if addr == "203.0.113.10" {
				return []string{"mail.example.com."}, nil
			}
			return nil, dnsNotFound()
		},
		lookupHost: func(_ context.Context, host string) ([]string, error) {
			switch host {
			case "mail.example.com":
				return []string{"203.0.113.10"}, nil
			}
			// Reverse-DNSBL queries and everything else: not found.
			return nil, dnsNotFound()
		},
		probeEHLO: func(_ context.Context, addr, helo string) (string, error) {
			if probeErr != nil {
				return "", probeErr
			}
			return "220 mx.probe.example.com ESMTP", nil
		},
		discoverIP: func(context.Context) (string, error) { return "", errors.New("offline") },
		timeout:    time.Second,
	}
}

func doctorOpts() doctorOptions {
	return doctorOptions{
		domain:      "example.com",
		helo:        "mail.example.com",
		publicIP:    "203.0.113.10",
		probeDomain: "probe.example.com",
		timeout:     time.Second,
	}
}

func doctorCheckByName(t *testing.T, rep doctorReport, name string) doctorCheck {
	t.Helper()
	for _, c := range rep.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check %q in %+v", name, rep.Checks)
	return doctorCheck{}
}

func TestDoctorDirectAllChecksPass(t *testing.T) {
	rep := runDoctorChecks(context.Background(), doctorOpts(), doctorFakeDeps(nil))
	if !rep.OK {
		t.Fatalf("report not OK: %+v", rep.Checks)
	}
	for _, c := range rep.Checks {
		if c.Status != doctorPass {
			t.Fatalf("%s: %s (%s), want pass", c.Name, c.Status, c.Detail)
		}
	}
}

func TestDoctorDirectClosedPortAndMissingSPFFail(t *testing.T) {
	deps := doctorFakeDeps(errors.New("dial tcp 203.0.113.99:25: connect: connection refused"))
	deps.lookupTXT = func(_ context.Context, name string) ([]string, error) {
		if name == "example.com" {
			return nil, dnsNotFound() // no SPF at all
		}
		return []string{"v=DKIM1; k=rsa; p=x"}, nil
	}
	rep := runDoctorChecks(context.Background(), doctorOpts(), deps)
	if rep.OK {
		t.Fatalf("report OK despite failures: %+v", rep.Checks)
	}
	if c := doctorCheckByName(t, rep, "outbound port 25"); c.Status != doctorFail {
		t.Fatalf("port 25 check: %+v, want fail", c)
	}
	if c := doctorCheckByName(t, rep, "SPF"); c.Status != doctorFail {
		t.Fatalf("SPF check: %+v, want fail", c)
	}
	if c := doctorCheckByName(t, rep, "HELO"); c.Status != doctorWarn {
		t.Fatalf("HELO check: %+v, want warn (untested)", c)
	}
}

func TestDoctorDirectUnknownIPWarns(t *testing.T) {
	opts := doctorOpts()
	opts.publicIP = ""
	rep := runDoctorChecks(context.Background(), opts, doctorFakeDeps(nil))
	if !rep.OK {
		t.Fatalf("warns alone must not fail the verdict: %+v", rep.Checks)
	}
	if c := doctorCheckByName(t, rep, "reverse DNS"); c.Status != doctorWarn {
		t.Fatalf("reverse DNS: %+v, want warn", c)
	}
	// With a domain known, its blocklist zones are still checked even
	// though the IP zones cannot be.
	if c := doctorCheckByName(t, rep, "blocklists"); c.Status != doctorPass {
		t.Fatalf("blocklists: %+v, want pass via domain zones", c)
	}
}

func TestDoctorDirectBlocklistedIPFails(t *testing.T) {
	deps := doctorFakeDeps(nil)
	base := deps.lookupHost
	deps.lookupHost = func(ctx context.Context, host string) ([]string, error) {
		if strings.HasSuffix(host, ".zen.spamhaus.org") {
			return []string{"127.0.0.2"}, nil
		}
		return base(ctx, host)
	}
	rep := runDoctorChecks(context.Background(), doctorOpts(), deps)
	if c := doctorCheckByName(t, rep, "blocklists"); c.Status != doctorFail || !strings.Contains(c.Detail, "zen.spamhaus.org") {
		t.Fatalf("blocklists: %+v, want fail naming the zone", c)
	}
}

func TestDoctorCLIJSONAndExitCode(t *testing.T) {
	deps := doctorFakeDeps(nil)
	var out strings.Builder
	err := doctorCLIWithDeps(context.Background(),
		[]string{"direct", "--json", "--domain", "example.com", "--helo", "mail.example.com", "--ip", "203.0.113.10", "--probe-domain", "probe.example.com"},
		func(string) string { return "" }, &out, &deps)
	if err != nil {
		t.Fatalf("doctorCLI: %v (output %s)", err, out.String())
	}
	var rep doctorReport
	if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
		t.Fatalf("json output: %v\n%s", err, out.String())
	}
	if !rep.OK || len(rep.Checks) != 6 {
		t.Fatalf("report: %+v", rep)
	}

	// A failing check exits nonzero and still prints the human lines.
	deps = doctorFakeDeps(errors.New("dial tcp: connection refused"))
	out.Reset()
	err = doctorCLIWithDeps(context.Background(),
		[]string{"direct", "--domain", "example.com", "--ip", "203.0.113.10", "--probe-domain", "probe.example.com"},
		func(string) string { return "" }, &out, &deps)
	if err == nil {
		t.Fatal("failing doctor returned nil error")
	}
	if !strings.Contains(out.String(), "FAIL outbound port 25") || !strings.Contains(out.String(), "verdict: FAIL") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestDoctorParseArgsDefaultsFromEnv(t *testing.T) {
	opts, err := parseDoctorArgs(nil, func(k string) string {
		switch k {
		case "HERALD_BOUNCE_DOMAIN":
			return "Bounce.Example.COM"
		case "HERALD_DIRECT_HELO":
			return "mx.example.com"
		case "HERALD_DIRECT_PUBLIC_IP":
			return "198.51.100.7"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if opts.domain != "bounce.example.com" || opts.helo != "mx.example.com" || opts.publicIP != "198.51.100.7" || opts.probeDomain != "gmail.com" {
		t.Fatalf("opts: %+v", opts)
	}
	if _, err := parseDoctorArgs([]string{"--nope"}, func(string) string { return "" }); err == nil {
		t.Fatal("unknown flag accepted")
	}
}

// TestProbeSMTPAdvertisementAgainstFakeServer exercises the real probe
// against a localhost SMTP listener (greeting + EHLO), and a closed
// port.
func TestProbeSMTPAdvertisementAgainstFakeServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		fmt.Fprint(conn, "220 mx.test ESMTP\r\n")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				fmt.Fprint(conn, "250-mx.test\r\n250 STARTTLS\r\n")
			case strings.HasPrefix(line, "QUIT"):
				fmt.Fprint(conn, "221 Bye\r\n")
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	greeting, err := probeSMTPAdvertisement(ctx, ln.Addr().String(), "mail.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(greeting, "220") {
		t.Fatalf("greeting %q", greeting)
	}

	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := closed.Addr().String()
	_ = closed.Close()
	if _, err := probeSMTPAdvertisement(ctx, addr, "mail.example.com"); err == nil {
		t.Fatal("closed port probe succeeded")
	}
}

func TestDoctorMXChecks(t *testing.T) {
	deps := doctorMXDeps{
		lookupMX: func(_ context.Context, name string) ([]*net.MX, error) {
			if name == "in.invico.org" {
				return []*net.MX{{Pref: 10, Host: "mx.herald.example."}}, nil
			}
			return nil, dnsNotFound()
		},
		lookupHost: func(_ context.Context, host string) ([]string, error) {
			if host == "mx.herald.example" {
				return []string{"203.0.113.10"}, nil
			}
			return nil, dnsNotFound()
		},
		probeMX: func(_ context.Context, addr, serverName string, _ time.Duration) (string, bool, string, error, error) {
			return "220 mx.herald.example ESMTP", true, "TLS TLS 1.3; certificate expires in 80 days", nil, nil
		},
		timeout: time.Second,
	}
	var out strings.Builder
	if err := doctorMXCLIWithDeps(context.Background(), []string{"--json", "--domain", "in.invico.org", "--mx-host", "mx.herald.example"}, func(string) string { return "" }, &out, &deps); err != nil {
		t.Fatalf("doctor mx pass: %v (%s)", err, out.String())
	}
	var rep doctorReport
	if err := json.Unmarshal([]byte(out.String()), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.OK || len(rep.Checks) != 4 {
		t.Fatalf("doctor mx report: %+v", rep)
	}

	// Wrong MX fails.
	depsWrong := deps
	depsWrong.lookupMX = func(_ context.Context, name string) ([]*net.MX, error) {
		return []*net.MX{{Pref: 10, Host: "wrong.example."}}, nil
	}
	out.Reset()
	if err := doctorMXCLIWithDeps(context.Background(), []string{"--domain", "in.invico.org", "--mx-host", "mx.herald.example"}, func(string) string { return "" }, &out, &depsWrong); err == nil {
		t.Fatal("wrong MX returned nil error")
	}
	if !strings.Contains(out.String(), "FAIL MX DNS record") {
		t.Fatalf("output missing MX failure:\n%s", out.String())
	}

	// Missing STARTTLS warns without failing.
	depsNoTLS := deps
	depsNoTLS.probeMX = func(_ context.Context, addr, serverName string, _ time.Duration) (string, bool, string, error, error) {
		return "220 mx.herald.example ESMTP", false, "", nil, nil
	}
	out.Reset()
	if err := doctorMXCLIWithDeps(context.Background(), []string{"--domain", "in.invico.org", "--mx-host", "mx.herald.example"}, func(string) string { return "" }, &out, &depsNoTLS); err != nil {
		t.Fatalf("plaintext MX should warn not fail: %v (%s)", err, out.String())
	}
	if !strings.Contains(out.String(), "WARN STARTTLS") {
		t.Fatalf("output missing STARTTLS warning:\n%s", out.String())
	}
}

func TestProbeMXSMTPPlaintextServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		_, _ = fmt.Fprint(conn, "220 mx.test ESMTP\r\n")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO"):
				_, _ = fmt.Fprint(conn, "250-mx.test\r\n250 8BITMIME\r\n")
			case strings.HasPrefix(line, "QUIT"):
				_, _ = fmt.Fprint(conn, "221 Bye\r\n")
				return
			}
		}
	}()
	banner, hasTLS, _, tlsErr, err := probeMXSMTP(context.Background(), ln.Addr().String(), "mx.test", 2*time.Second)
	if err != nil || tlsErr != nil || hasTLS || !strings.Contains(banner, "220") {
		t.Fatalf("probeMXSMTP = banner=%q hasTLS=%v tlsErr=%v err=%v", banner, hasTLS, tlsErr, err)
	}
}
