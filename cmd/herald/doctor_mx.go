package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/dnscheck"
	"github.com/Dvorinka/herald/internal/pqc"
)

type doctorMXOptions struct {
	asJSON  bool
	domain  string
	mxHost  string
	addr    string
	timeout time.Duration
}

type doctorMXDeps struct {
	lookupMX   func(ctx context.Context, name string) ([]*net.MX, error)
	lookupHost func(ctx context.Context, host string) ([]string, error)
	probeMX    func(ctx context.Context, addr, serverName string, timeout time.Duration) (banner string, hasSTARTTLS bool, tlsInfo string, tlsErr error, err error)
	timeout    time.Duration
}

func defaultDoctorMXDeps(timeout time.Duration) doctorMXDeps {
	return doctorMXDeps{
		lookupMX:   net.DefaultResolver.LookupMX,
		lookupHost: net.DefaultResolver.LookupHost,
		probeMX:    probeMXSMTP,
		timeout:    timeout,
	}
}

func parseDoctorMXArgs(args []string, getenv func(string) string) (doctorMXOptions, error) {
	opts := doctorMXOptions{
		mxHost:  dnscheck.NormalizeMXHost(getenv("HERALD_SMTP_MX_DOMAIN")),
		timeout: 5 * time.Second,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			return opts, fmt.Errorf("unknown doctor mx argument %q\n%s", a, usage)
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
		case "domain":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(v), "."))
		case "mx-host":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.mxHost = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(v), "."))
		case "addr":
			v, err := take()
			if err != nil {
				return opts, err
			}
			opts.addr = strings.TrimSpace(v)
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
			return opts, fmt.Errorf("unknown doctor mx argument %q\n%s", a, usage)
		}
	}
	return opts, nil
}

func probeMXSMTP(ctx context.Context, addr, serverName string, timeout time.Duration) (banner string, hasSTARTTLS bool, tlsInfo string, tlsErr error, err error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", false, "", nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout * 2))
	r := newLineReader(conn)
	banner, greetCode := r.readReply()
	if greetCode != 220 {
		return banner, false, "", nil, fmt.Errorf("unexpected greeting (%d): %s", greetCode, strings.TrimSpace(banner))
	}
	helo := serverName
	if helo == "" {
		helo = "doctor.herald.local"
	}
	if _, err := fmt.Fprintf(conn, "EHLO %s\r\n", helo); err != nil {
		return banner, false, "", nil, err
	}
	ehloReply, ehloCode := r.readReply()
	if ehloCode != 250 {
		return banner, false, "", nil, fmt.Errorf("EHLO refused (%d): %s", ehloCode, strings.TrimSpace(ehloReply))
	}
	for _, line := range strings.Split(ehloReply, "\n") {
		fields := strings.Fields(line)
		for _, f := range fields {
			if strings.EqualFold(strings.TrimPrefix(f, "250-"), "STARTTLS") || strings.EqualFold(f, "STARTTLS") {
				hasSTARTTLS = true
			}
		}
	}
	if !hasSTARTTLS {
		_, _ = fmt.Fprintf(conn, "QUIT\r\n")
		return banner, false, "", nil, nil
	}
	if _, err := fmt.Fprintf(conn, "STARTTLS\r\n"); err != nil {
		return banner, true, "", err, nil
	}
	tlsReply, tlsCode := r.readReply()
	if tlsCode != 220 {
		return banner, true, "", fmt.Errorf("STARTTLS refused (%d): %s", tlsCode, strings.TrimSpace(tlsReply)), nil
	}
	tlsCfg := pqc.ClientTLSConfig("", &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: serverName,
	})
	tconn := tls.Client(conn, tlsCfg)
	if err := tconn.HandshakeContext(ctx); err != nil {
		return banner, true, "", err, nil
	}
	defer tconn.Close()
	state := tconn.ConnectionState()
	pqc.RecordHandshake(state)
	info := fmt.Sprintf("TLS %s (%s)", tls.VersionName(state.Version), pqc.CurveLabel(state.CurveID))
	if len(state.PeerCertificates) > 0 {
		days := int(time.Until(state.PeerCertificates[0].NotAfter).Hours() / 24)
		info = fmt.Sprintf("%s; certificate expires in %d days (%s)", info, days, state.PeerCertificates[0].NotAfter.UTC().Format("2006-01-02"))
	}
	_, _ = fmt.Fprintf(tconn, "QUIT\r\n")
	return banner, true, info, nil, nil
}

func runDoctorMXChecks(ctx context.Context, opts doctorMXOptions, deps doctorMXDeps) doctorReport {
	if deps.timeout <= 0 {
		deps.timeout = 5 * time.Second
	}
	var checks []doctorCheck
	mxHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(opts.mxHost), "."))

	// 1. Receiving domain MX record check.
	if opts.domain == "" {
		checks = append(checks, doctorCheck{
			Name:   "MX DNS record",
			Status: doctorWarn,
			Detail: "no receiving domain specified; pass --domain to verify its MX record points at Herald",
		})
	} else {
		cctx, cancel := context.WithTimeout(ctx, deps.timeout)
		mxs, err := deps.lookupMX(cctx, opts.domain)
		cancel()
		if err != nil {
			checks = append(checks, doctorCheck{
				Name:   "MX DNS record",
				Status: doctorFail,
				Detail: fmt.Sprintf("MX lookup for %s failed: %v", opts.domain, err),
			})
		} else if len(mxs) == 0 {
			checks = append(checks, doctorCheck{
				Name:   "MX DNS record",
				Status: doctorFail,
				Detail: fmt.Sprintf("no MX records published for %s", opts.domain),
			})
		} else if mxHost != "" {
			if ok, found := dnscheck.MatchMX("10 "+mxHost, mxs); ok {
				checks = append(checks, doctorCheck{
					Name:   "MX DNS record",
					Status: doctorPass,
					Detail: fmt.Sprintf("%s routes inbound mail to %s", opts.domain, mxHost),
				})
			} else {
				checks = append(checks, doctorCheck{
					Name:   "MX DNS record",
					Status: doctorFail,
					Detail: fmt.Sprintf("%s MX points to [%s], expected %s", opts.domain, found, mxHost),
				})
			}
		} else {
			_, found := dnscheck.MatchMX("10 invalid.invalid", mxs)
			checks = append(checks, doctorCheck{
				Name:   "MX DNS record",
				Status: doctorPass,
				Detail: fmt.Sprintf("%s publishes MX [%s]", opts.domain, found),
			})
			mxHost = strings.ToLower(strings.TrimSuffix(mxs[0].Host, "."))
		}
	}

	// 2. MX host address resolution.
	if mxHost == "" && opts.addr == "" {
		checks = append(checks, doctorCheck{
			Name:   "MX host DNS",
			Status: doctorFail,
			Detail: "no MX host or address specified; set HERALD_SMTP_MX_DOMAIN or pass --mx-host / --addr",
		})
	} else if mxHost != "" {
		cctx, cancel := context.WithTimeout(ctx, deps.timeout)
		addrs, err := deps.lookupHost(cctx, mxHost)
		cancel()
		if err != nil || len(addrs) == 0 {
			checks = append(checks, doctorCheck{
				Name:   "MX host DNS",
				Status: doctorFail,
				Detail: fmt.Sprintf("MX host %s does not resolve (%v)", mxHost, err),
			})
		} else {
			checks = append(checks, doctorCheck{
				Name:   "MX host DNS",
				Status: doctorPass,
				Detail: fmt.Sprintf("%s resolves to %s", mxHost, strings.Join(addrs, ", ")),
			})
		}
	} else {
		checks = append(checks, doctorCheck{
			Name:   "MX host DNS",
			Status: doctorWarn,
			Detail: "skipped: --addr supplied without --mx-host",
		})
	}

	// 3. SMTP port 25 banner/EHLO and 4. STARTTLS check.
	target := opts.addr
	if target == "" && mxHost != "" {
		target = net.JoinHostPort(mxHost, "25")
	}
	if target == "" {
		checks = append(checks, doctorCheck{Name: "SMTP port 25", Status: doctorWarn, Detail: "skipped: no target address"})
		checks = append(checks, doctorCheck{Name: "STARTTLS", Status: doctorWarn, Detail: "skipped: no target address"})
	} else {
		banner, hasSTARTTLS, tlsInfo, tlsErr, err := deps.probeMX(ctx, target, mxHost, deps.timeout)
		if err != nil {
			checks = append(checks, doctorCheck{
				Name:   "SMTP port 25",
				Status: doctorFail,
				Detail: fmt.Sprintf("cannot speak SMTP to %s: %v", target, err),
			})
			checks = append(checks, doctorCheck{
				Name:   "STARTTLS",
				Status: doctorWarn,
				Detail: "not tested: SMTP connection failed",
			})
		} else {
			checks = append(checks, doctorCheck{
				Name:   "SMTP port 25",
				Status: doctorPass,
				Detail: fmt.Sprintf("connected to %s; greeting %q", target, strings.TrimSpace(banner)),
			})
			switch {
			case !hasSTARTTLS:
				checks = append(checks, doctorCheck{
					Name:   "STARTTLS",
					Status: doctorWarn,
					Detail: "STARTTLS not advertised; configure HERALD_SMTP_MX_TLS_CERT_FILE and HERALD_SMTP_MX_TLS_KEY_FILE for encrypted inbound transport",
				})
			case tlsErr != nil:
				checks = append(checks, doctorCheck{
					Name:   "STARTTLS",
					Status: doctorFail,
					Detail: fmt.Sprintf("STARTTLS handshake failed: %v", tlsErr),
				})
			default:
				checks = append(checks, doctorCheck{
					Name:   "STARTTLS",
					Status: doctorPass,
					Detail: tlsInfo,
				})
			}
		}
	}

	rep := doctorReport{Checks: checks}
	rep.OK = rep.failed() == 0
	return rep
}

func printDoctorMXReport(stdout io.Writer, rep doctorReport, asJSON bool) error {
	if asJSON {
		return printDoctorReport(stdout, rep, true)
	}
	if _, err := fmt.Fprintln(stdout, "herald doctor mx"); err != nil {
		return err
	}
	for _, c := range rep.Checks {
		if _, err := fmt.Fprintf(stdout, "%s %s: %s\n", strings.ToUpper(c.Status), c.Name, c.Detail); err != nil {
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

func doctorMXCLIWithDeps(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, deps *doctorMXDeps) error {
	opts, err := parseDoctorMXArgs(args, getenv)
	if err != nil {
		return err
	}
	d := deps
	if d == nil {
		def := defaultDoctorMXDeps(opts.timeout)
		d = &def
	} else if d.timeout <= 0 {
		d.timeout = opts.timeout
	}
	rep := runDoctorMXChecks(ctx, opts, *d)
	if err := printDoctorMXReport(stdout, rep, opts.asJSON); err != nil {
		return err
	}
	if !rep.OK {
		return errors.New("doctor mx found failing checks")
	}
	return nil
}
