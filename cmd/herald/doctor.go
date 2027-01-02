package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/domainhealth"
)

// doctor direct (v0.5): preflight checks for direct delivery. It is
// read-only, needs no database, and answers by exit code: PASS/WARN
// lines exit 0, any FAIL exits nonzero. Order follows the ROADMAP:
// outbound port 25, reverse DNS, HELO, SPF, then blocklists (DKIM sits
// with SPF: herald signs direct mail itself).
//
//	herald doctor direct [--json] [--offline] [--domain D] [--selector S]
//	                     [--helo H] [--ip IP] [--probe-domain D]
//	                     [--probe-addr host:port] [--timeout 5s]
//
// Env defaults: HERALD_BOUNCE_DOMAIN (domain), HERALD_DIRECT_HELO,
// HERALD_DIRECT_PUBLIC_IP, HERALD_DIRECT_PROBE_DOMAIN (gmail.com).
// --offline (or HERALD_AIRGAP=true) skips api.ipify.org public-IP discovery
// and DNSBL queries; pass --ip / HERALD_DIRECT_PUBLIC_IP / HERALD_PUBLIC_IP
// to still check reverse DNS and SPF offline.
type doctorOptions struct {
	asJSON      bool
	offline     bool
	domain      string
	selector    string
	helo        string
	publicIP    string
	probeDomain string
	probeAddr   string
	timeout     time.Duration
}

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"` // pass | warn | fail
	Detail string `json:"detail,omitempty"`
}

type doctorReport struct {
	OK     bool          `json:"ok"`
	Checks []doctorCheck `json:"checks"`
}

func (r doctorReport) failed() int {
	n := 0
	for _, c := range r.Checks {
		if c.Status == "fail" {
			n++
		}
	}
	return n
}

const (
	doctorPass = "pass"
	doctorWarn = "warn"
	doctorFail = "fail"
)

// doctorDeps are the network operations the checks need; tests inject
// fakes so no external network is touched.
type doctorDeps struct {
	lookupMX   func(ctx context.Context, name string) ([]*net.MX, error)
	lookupTXT  func(ctx context.Context, name string) ([]string, error)
	lookupAddr func(ctx context.Context, addr string) ([]string, error)
	lookupHost func(ctx context.Context, host string) ([]string, error)
	probeEHLO  func(ctx context.Context, addr, helo string) (string, error)
	discoverIP func(ctx context.Context) (string, error)
	timeout    time.Duration
}

func defaultDoctorDeps(timeout time.Duration) doctorDeps {
	return doctorDeps{
		lookupMX:   net.DefaultResolver.LookupMX,
		lookupTXT:  net.DefaultResolver.LookupTXT,
		lookupAddr: net.DefaultResolver.LookupAddr,
		lookupHost: net.DefaultResolver.LookupHost,
		probeEHLO:  probeSMTPAdvertisement,
		discoverIP: discoverPublicIP,
		timeout:    timeout,
	}
}

// discoverPublicIP best-effort learns this host's public IPv4 from a
// what-is-my-IP service. It is only a fallback for --ip /
// HERALD_DIRECT_PUBLIC_IP; failure just leaves the IP-dependent checks
// at WARN.
func discoverPublicIP(ctx context.Context) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, "https://api.ipify.org", nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(string(body))
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("unexpected response %q", ip)
	}
	return ip, nil
}

// probeSMTPAdvertisement dials addr, reads the greeting, and runs EHLO
// (HELO on a 5xx answer) with helo, then quits. It returns the greeting
// line on success.
func probeSMTPAdvertisement(ctx context.Context, addr, helo string) (string, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	r := newLineReader(conn)
	greeting, greetCode := r.readReply()
	if greetCode == 0 {
		return "", fmt.Errorf("read greeting: transport failure")
	}
	if codeOf(greeting) != 220 {
		return greeting, fmt.Errorf("greeting refused: %s", greeting)
	}
	if _, err := fmt.Fprintf(conn, "EHLO %s\r\n", helo); err != nil {
		return greeting, err
	}
	reply, code := r.readReply()
	if code >= 500 {
		if _, err := fmt.Fprintf(conn, "HELO %s\r\n", helo); err != nil {
			return greeting, err
		}
		reply, code = r.readReply()
	}
	_, _ = fmt.Fprintf(conn, "QUIT\r\n")
	if code != 250 {
		return greeting, fmt.Errorf("EHLO/HELO refused (%d): %s", code, strings.TrimSpace(reply))
	}
	return greeting, nil
}

type lineReader struct {
	conn net.Conn
	buf  []byte
}

func newLineReader(conn net.Conn) *lineReader { return &lineReader{conn: conn} }

// readReply reads one (possibly multiline) SMTP reply, returning its
// joined text and numeric code (0 on transport failure).
func (r *lineReader) readReply() (string, int) {
	var parts []string
	code := 0
	for {
		line, err := r.readLine()
		if err != nil {
			return strings.Join(parts, "\n"), 0
		}
		line = strings.TrimRight(line, "\r\n")
		if len(line) < 3 {
			return strings.Join(parts, "\n"), 0
		}
		n, cerr := strconv.Atoi(line[:3])
		if cerr != nil {
			return strings.Join(parts, "\n"), 0
		}
		code = n
		parts = append(parts, line)
		if len(line) < 4 || line[3] != '-' {
			break
		}
	}
	return strings.Join(parts, "\n"), code
}

func (r *lineReader) readLine() (string, error) {
	for {
		if i := indexByte(r.buf, '\n'); i >= 0 {
			line := string(r.buf[:i+1])
			r.buf = r.buf[i+1:]
			return line, nil
		}
		tmp := make([]byte, 512)
		n, err := r.conn.Read(tmp)
		if n > 0 {
			r.buf = append(r.buf, tmp[:n]...)
		}
		if err != nil {
			return "", err
		}
	}
}

func indexByte(b []byte, c byte) int {
	for i := range b {
		if b[i] == c {
			return i
		}
	}
	return -1
}

func codeOf(line string) int {
	if len(line) < 3 {
		return 0
	}
	n, err := strconv.Atoi(line[:3])
	if err != nil {
		return 0
	}
	return n
}

func isDNSNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// runDoctorChecks executes every preflight check in order against deps.
func runDoctorChecks(ctx context.Context, opts doctorOptions, deps doctorDeps) doctorReport {
	if deps.timeout <= 0 {
		deps.timeout = 5 * time.Second
	}
	ip := strings.TrimSpace(opts.publicIP)
	if ip == "" && !opts.offline && deps.discoverIP != nil {
		if discovered, err := deps.discoverIP(ctx); err == nil {
			ip = discovered
		}
	}
	var checks []doctorCheck
	probeAddr, probeErr := doctorProbeTarget(ctx, opts, deps)
	var greeting string
	if probeErr == nil {
		greeting, probeErr = deps.probeEHLO(ctx, probeAddr, opts.helo)
	}
	if probeErr != nil {
		checks = append(checks, doctorCheck{Name: "outbound port 25", Status: doctorFail,
			Detail: fmt.Sprintf("cannot speak SMTP to probe MX (%v). Outbound port 25 is blocked by many clouds and ISPs: allow egress 25, or send through a ses/smtp/postmark/mailgun provider instead.", probeErr)})
	} else {
		checks = append(checks, doctorCheck{Name: "outbound port 25", Status: doctorPass,
			Detail: fmt.Sprintf("connected to %s; greeting %q; EHLO %s accepted", probeAddr, strings.TrimSpace(greeting), opts.helo)})
	}
	checks = append(checks, doctorHELOCheck(ctx, opts, deps, ip, probeErr))
	checks = append(checks, doctorReverseDNSCheck(ctx, ip, deps))
	checks = append(checks, doctorSPFCheck(ctx, opts, ip, deps))
	checks = append(checks, doctorDKIMCheck(ctx, opts, deps))
	checks = append(checks, doctorBlocklistCheck(ctx, opts.domain, ip, opts.offline, deps))
	rep := doctorReport{Checks: checks}
	rep.OK = rep.failed() == 0
	return rep
}

func doctorProbeTarget(ctx context.Context, opts doctorOptions, deps doctorDeps) (string, error) {
	if opts.probeAddr != "" {
		if _, _, err := net.SplitHostPort(opts.probeAddr); err != nil {
			return "", fmt.Errorf("--probe-addr %q must be host:port", opts.probeAddr)
		}
		return opts.probeAddr, nil
	}
	cctx, cancel := context.WithTimeout(ctx, deps.timeout)
	defer cancel()
	mxs, err := deps.lookupMX(cctx, opts.probeDomain)
	if err != nil {
		return "", fmt.Errorf("MX lookup for probe domain %s: %w (choose another with --probe-domain)", opts.probeDomain, err)
	}
	if len(mxs) == 0 {
		return "", fmt.Errorf("probe domain %s publishes no MX records", opts.probeDomain)
	}
	sorted := append([]*net.MX{}, mxs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Pref < sorted[j].Pref })
	return net.JoinHostPort(strings.TrimSuffix(sorted[0].Host, "."), "25"), nil
}

func doctorHELOCheck(ctx context.Context, opts doctorOptions, deps doctorDeps, ip string, probeErr error) doctorCheck {
	name := "HELO"
	if probeErr != nil {
		return doctorCheck{Name: name, Status: doctorWarn, Detail: "not tested: the probe connection failed (see outbound port 25)"}
	}
	if !strings.Contains(opts.helo, ".") {
		return doctorCheck{Name: name, Status: doctorWarn,
			Detail: fmt.Sprintf("HELO name %q is not a fully-qualified hostname; set HERALD_DIRECT_HELO (or --helo) to a name that forward-resolves to this host", opts.helo)}
	}
	if ip != "" {
		cctx, cancel := context.WithTimeout(ctx, deps.timeout)
		defer cancel()
		addrs, err := deps.lookupHost(cctx, opts.helo)
		if err != nil || len(addrs) == 0 {
			return doctorCheck{Name: name, Status: doctorWarn,
				Detail: fmt.Sprintf("HELO %s does not resolve; recipients may reject or spam-score mail presented as %s — publish an A record for it pointing at %s", opts.helo, opts.helo, ip)}
		}
		for _, a := range addrs {
			if a == ip {
				return doctorCheck{Name: name, Status: doctorPass, Detail: fmt.Sprintf("probe MX accepted EHLO %s and it forward-resolves to %s", opts.helo, ip)}
			}
		}
		return doctorCheck{Name: name, Status: doctorWarn,
			Detail: fmt.Sprintf("HELO %s resolves to %s, not this host's %s; align the HELO name with reverse DNS", opts.helo, strings.Join(addrs, ", "), ip)}
	}
	return doctorCheck{Name: name, Status: doctorPass, Detail: fmt.Sprintf("probe MX accepted EHLO %s", opts.helo)}
}

func doctorReverseDNSCheck(ctx context.Context, ip string, deps doctorDeps) doctorCheck {
	name := "reverse DNS"
	if ip == "" {
		return doctorCheck{Name: name, Status: doctorWarn, Detail: "public IP not known (api.ipify.org discovery is skipped offline/airgap or unreachable): pass --ip or set HERALD_DIRECT_PUBLIC_IP (or HERALD_PUBLIC_IP) so reverse DNS can be checked offline"}
	}
	cctx, cancel := context.WithTimeout(ctx, deps.timeout)
	defer cancel()
	ptrs, err := deps.lookupAddr(cctx, ip)
	if err != nil {
		if isDNSNotFound(err) {
			return doctorCheck{Name: name, Status: doctorFail, Detail: fmt.Sprintf("no PTR record for %s; ask the host/IP provider to set reverse DNS for this IP — recipients reject direct mail without it", ip)}
		}
		return doctorCheck{Name: name, Status: doctorWarn, Detail: fmt.Sprintf("PTR lookup for %s failed: %v", ip, err)}
	}
	if len(ptrs) == 0 {
		return doctorCheck{Name: name, Status: doctorFail, Detail: fmt.Sprintf("no PTR record for %s; ask the host/IP provider to set reverse DNS for this IP", ip)}
	}
	for _, ptr := range ptrs {
		host := strings.TrimSuffix(ptr, ".")
		addrs, lerr := deps.lookupHost(cctx, host)
		if lerr != nil {
			continue
		}
		for _, a := range addrs {
			if a == ip {
				return doctorCheck{Name: name, Status: doctorPass, Detail: fmt.Sprintf("PTR %s forward-confirms to %s", host, ip)}
			}
		}
	}
	return doctorCheck{Name: name, Status: doctorFail, Detail: fmt.Sprintf("PTR %s does not resolve back to %s (forward-confirmed reverse DNS required); fix the PTR or its A record", strings.TrimSuffix(ptrs[0], "."), ip)}
}

func doctorSPFCheck(ctx context.Context, opts doctorOptions, ip string, deps doctorDeps) doctorCheck {
	name := "SPF"
	if opts.domain == "" {
		return doctorCheck{Name: name, Status: doctorWarn, Detail: "no sending domain to check: pass --domain or set HERALD_BOUNCE_DOMAIN"}
	}
	cctx, cancel := context.WithTimeout(ctx, deps.timeout)
	defer cancel()
	txts, err := deps.lookupTXT(cctx, opts.domain)
	if err != nil {
		if isDNSNotFound(err) {
			return doctorCheck{Name: name, Status: doctorFail, Detail: fmt.Sprintf("no SPF record at %s; publish a v=spf1 record authorizing this host (the domain screen shows the exact record)", opts.domain)}
		}
		return doctorCheck{Name: name, Status: doctorWarn, Detail: fmt.Sprintf("SPF lookup at %s failed: %v", opts.domain, err)}
	}
	for _, txt := range txts {
		if !strings.HasPrefix(strings.TrimSpace(txt), "v=spf1") {
			continue
		}
		if ip == "" {
			return doctorCheck{Name: name, Status: doctorPass, Detail: fmt.Sprintf("SPF record present at %s", opts.domain)}
		}
		if strings.Contains(txt, "ip4:"+ip) || strings.Contains(txt, "ip6:"+ip) || hasSPFMechanism(txt, "mx") || hasSPFMechanism(txt, "a") {
			return doctorCheck{Name: name, Status: doctorPass, Detail: fmt.Sprintf("SPF at %s includes this host (%s)", opts.domain, ip)}
		}
		return doctorCheck{Name: name, Status: doctorWarn, Detail: fmt.Sprintf("SPF exists at %s (%s) but does not obviously include %s; check the sending IP is authorized", opts.domain, txt, ip)}
	}
	return doctorCheck{Name: name, Status: doctorFail, Detail: fmt.Sprintf("no SPF record at %s; publish a v=spf1 record authorizing this host (the domain screen shows the exact record)", opts.domain)}
}

func hasSPFMechanism(record, mech string) bool {
	for _, field := range strings.Fields(record) {
		if field == mech || strings.HasPrefix(field, mech+":") || strings.HasPrefix(field, mech+"/") {
			return true
		}
	}
	return false
}

func doctorDKIMCheck(ctx context.Context, opts doctorOptions, deps doctorDeps) doctorCheck {
	name := "DKIM"
	if opts.domain == "" {
		return doctorCheck{Name: name, Status: doctorWarn, Detail: "no sending domain to check: pass --domain or set HERALD_BOUNCE_DOMAIN"}
	}
	selector := opts.selector
	if selector == "" {
		selector = "herald"
	}
	host := selector + "._domainkey." + opts.domain
	cctx, cancel := context.WithTimeout(ctx, deps.timeout)
	defer cancel()
	txts, err := deps.lookupTXT(cctx, host)
	if err != nil {
		if isDNSNotFound(err) {
			return doctorCheck{Name: name, Status: doctorFail, Detail: fmt.Sprintf("no DKIM TXT record at %s; publish the herald DKIM record from the domain screen (direct delivery signs with it)", host)}
		}
		return doctorCheck{Name: name, Status: doctorWarn, Detail: fmt.Sprintf("DKIM lookup at %s failed: %v", host, err)}
	}
	for _, txt := range txts {
		if strings.Contains(txt, "v=DKIM1") {
			return doctorCheck{Name: name, Status: doctorPass, Detail: fmt.Sprintf("DKIM TXT found for selector %s at %s", selector, host)}
		}
	}
	return doctorCheck{Name: name, Status: doctorFail, Detail: fmt.Sprintf("no DKIM key record at %s; publish the herald DKIM record from the domain screen", host)}
}

func doctorBlocklistCheck(ctx context.Context, domain, ip string, offline bool, deps doctorDeps) doctorCheck {
	name := "blocklists"
	if offline {
		return doctorCheck{Name: name, Status: doctorWarn, Detail: "not checked: offline mode (or HERALD_AIRGAP=true) skips DNSBL queries"}
	}
	// The zones are the daily domain-health checker's (exported from
	// internal/domainhealth): IP zones query the reversed IPv4, domain
	// zones query the sending domain itself. Any answer is a listing.
	if ip == "" && domain == "" {
		return doctorCheck{Name: name, Status: doctorWarn, Detail: "not checked: public IP and domain unknown (pass --ip/--domain or set HERALD_DIRECT_PUBLIC_IP)"}
	}
	var listed, unknown []string
	queried := []string{}
	query := func(host, zone string, ipZone bool) {
		queried = append(queried, zone)
		cctx, cancel := context.WithTimeout(ctx, deps.timeout)
		defer cancel()
		answers, err := deps.lookupHost(cctx, host)
		if err != nil {
			if !isDNSNotFound(err) {
				unknown = append(unknown, zone)
			}
			return
		}
		for _, a := range answers {
			parsed := net.ParseIP(a)
			if domainhealth.IsDiagnosticBlocklistIP(parsed) {
				unknown = append(unknown, zone)
				return
			}
			if ipZone && !strings.HasPrefix(a, "127.") {
				continue
			}
			listed = append(listed, zone)
			return
		}
	}
	if domain != "" {
		for _, zone := range domainhealth.DomainBlocklistZones {
			query(domain+"."+zone, zone, false)
		}
	}
	if ip != "" {
		addr := net.ParseIP(ip)
		if addr == nil || addr.To4() == nil {
			if len(listed) == 0 && len(unknown) == 0 {
				return doctorCheck{Name: name, Status: doctorWarn, Detail: "only IPv4 reversal blocklists are checked; verify IPv6 lists manually"}
			}
		} else {
			v4 := addr.To4()
			reversed := fmt.Sprintf("%d.%d.%d.%d", v4[3], v4[2], v4[1], v4[0])
			for _, zone := range domainhealth.IPBlocklistZones {
				query(reversed+"."+zone, zone, true)
			}
		}
	}
	if len(listed) > 0 {
		return doctorCheck{Name: name, Status: doctorFail, Detail: fmt.Sprintf("listed on %s; delist at the zone operator before sending — recipients will refuse direct mail", strings.Join(listed, ", "))}
	}
	if len(unknown) > 0 {
		return doctorCheck{Name: name, Status: doctorWarn, Detail: fmt.Sprintf("could not query %s; check manually", strings.Join(unknown, ", "))}
	}
	if len(queried) == 0 {
		return doctorCheck{Name: name, Status: doctorWarn, Detail: "not checked: public IP unknown (pass --ip or set HERALD_DIRECT_PUBLIC_IP)"}
	}
	return doctorCheck{Name: name, Status: doctorPass, Detail: fmt.Sprintf("not listed on %s", strings.Join(queried, ", "))}
}

func parseDoctorArgs(args []string, getenv func(string) string) (doctorOptions, error) {
	pubIP := strings.TrimSpace(getenv("HERALD_DIRECT_PUBLIC_IP"))
	if pubIP == "" {
		pubIP = strings.TrimSpace(getenv("HERALD_PUBLIC_IP"))
	}
	opts := doctorOptions{
		domain:      strings.ToLower(strings.TrimSpace(getenv("HERALD_BOUNCE_DOMAIN"))),
		helo:        strings.TrimSpace(getenv("HERALD_DIRECT_HELO")),
		publicIP:    pubIP,
		probeDomain: strings.TrimSpace(getenv("HERALD_DIRECT_PROBE_DOMAIN")),
		timeout:     5 * time.Second,
	}
	if v := strings.TrimSpace(getenv("HERALD_AIRGAP")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return opts, fmt.Errorf("HERALD_AIRGAP %q is not a boolean", v)
		}
		if b {
			opts.offline = true
		}
	}
	if opts.helo == "" {
		opts.helo = "localhost"
	}
	if opts.probeDomain == "" {
		opts.probeDomain = "gmail.com"
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			return opts, fmt.Errorf("unknown doctor argument %q\n%s", a, usage)
		}
		name, val, hasVal := strings.TrimPrefix(a, "--"), "", false
		if n, v, found := strings.Cut(name, "="); found {
			name, val, hasVal = n, v, true
		}
		take := func() (string, error) {
			if hasVal {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("--%s needs a value\n%s", name, usage)
			}
			i++
			return args[i], nil
		}
		switch name {
		case "json":
			if hasVal {
				return opts, fmt.Errorf("--json takes no value\n%s", usage)
			}
			opts.asJSON = true
		case "offline":
			if hasVal {
				return opts, fmt.Errorf("--offline takes no value\n%s", usage)
			}
			opts.offline = true
		case "domain":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.domain = strings.ToLower(strings.TrimSpace(v))
		case "selector":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.selector = strings.TrimSpace(v)
		case "helo":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.helo = strings.TrimSpace(v)
		case "ip":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.publicIP = strings.TrimSpace(v)
		case "probe-domain":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.probeDomain = strings.TrimSpace(v)
		case "probe-addr":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.probeAddr = strings.TrimSpace(v)
		case "timeout":
			v, err := take()
			if err != nil {
				return opts, err
			}
			d, derr := time.ParseDuration(v)
			if derr != nil || d <= 0 {
				return opts, fmt.Errorf("--timeout %q is not a positive duration\n%s", v, usage)
			}
			opts.timeout = d
		default:
			return opts, fmt.Errorf("unknown doctor argument %q\n%s", a, usage)
		}
	}
	return opts, nil
}

func printDoctorReport(stdout io.Writer, rep doctorReport, asJSON bool) error {
	if asJSON {
		raw, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, string(raw))
		return err
	}
	if _, err := fmt.Fprintln(stdout, "herald doctor direct"); err != nil {
		return err
	}
	for _, c := range rep.Checks {
		status := strings.ToUpper(c.Status)
		if _, err := fmt.Fprintf(stdout, "%s %s: %s\n", status, c.Name, c.Detail); err != nil {
			return err
		}
	}
	if rep.OK {
		_, err := fmt.Fprintln(stdout, "verdict: PASS")
		return err
	}
	_, err := fmt.Fprintf(stdout, "verdict: FAIL (%d of %d checks failed)\n", rep.failed(), len(rep.Checks))
	return err
}

// doctorCLI runs `herald doctor direct`: read-only preflight for direct
// delivery. It needs no database, so it runs before loadConfig.
func doctorCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	return doctorCLIWithDeps(ctx, args, getenv, stdout, nil)
}

func doctorCLIWithDeps(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, deps *doctorDeps) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"doctor"}, args...), stdout)
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "--") {
		return doctorServerCLI(ctx, args, getenv, stdout, nil)
	}
	if args[0] == "mx" {
		return doctorMXCLIWithDeps(ctx, args[1:], getenv, stdout, nil)
	}
	if args[0] == "pq" {
		return doctorPQCLI(ctx, args[1:], getenv, stdout)
	}
	if args[0] != "direct" {
		return fmt.Errorf("unknown doctor command %q\nusage: herald doctor [--json] | herald doctor direct [--json] [--offline] [--domain D] [--helo H] [--ip IP] | herald doctor mx [--json] [--domain D] [--mx-host H] [--addr host:port] | herald doctor pq [--json] [--target host:port]", args[0])
	}
	opts, err := parseDoctorArgs(args[1:], getenv)
	if err != nil {
		return err
	}
	d := deps
	if d == nil {
		def := defaultDoctorDeps(opts.timeout)
		d = &def
	} else if d.timeout <= 0 {
		d.timeout = opts.timeout
	}
	rep := runDoctorChecks(ctx, opts, *d)
	if err := printDoctorReport(stdout, rep, opts.asJSON); err != nil {
		return err
	}
	if !rep.OK {
		return errors.New("doctor direct found failing checks")
	}
	return nil
}
