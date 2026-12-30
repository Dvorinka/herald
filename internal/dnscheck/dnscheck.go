// Package dnscheck is the shared expected-records logic behind both the
// interactive domain verification (internal/api) and the daily domain
// health checker (internal/domainhealth), so the two paths can never
// disagree about what a domain should publish.
package dnscheck

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/Dvorinka/herald/internal/store"
)

// Options configures expected DNS record generation for a domain.
type Options struct {
	InstanceProvider string
	MXHost           string
}

// NormalizeMXHost returns a canonical lowercase MX target without trailing
// dot, or "" for empty/non-FQDN values such as localhost.
func NormalizeMXHost(raw string) string {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	if host == "" || host == "localhost" || !strings.Contains(host, ".") {
		return ""
	}
	return host
}

// Record is one expected DNS record for a domain.
type Record struct {
	Purpose  string
	Type     string
	Host     string
	Value    string
	Required bool
}

// Provider resolves a domain's effective provider type: its stored
// selection, else the instance provider.
func Provider(d store.Domain, instanceProvider string) string {
	if d.Provider != nil {
		if provider := strings.ToLower(strings.TrimSpace(*d.Provider)); provider != "" {
			return provider
		}
	}
	return instanceProvider
}

// Records returns the records a domain is expected to publish. SES manages
// its own DKIM identity in AWS and Postmark/Mailgun/Brevo/Cloudflare manage theirs in
// their service, so none gets a herald DKIM record here.
func Records(d store.Domain, instanceProvider string) []Record {
	return RecordsWithOptions(d, Options{InstanceProvider: instanceProvider})
}

// RecordsWithOptions returns the expected DNS records for d, including the
// required MX record when d.Receiving is true and opts.MXHost names a real
// FQDN. Domains with both Sending and Receiving false (legacy zero-value
// struct literals) keep sending records.
func RecordsWithOptions(d store.Domain, opts Options) []Record {
	instanceProvider := opts.InstanceProvider
	wantSending := d.Sending || !d.Receiving
	records := []Record{}
	if wantSending {
		spf := "v=spf1 mx ~all"
		providerName := Provider(d, instanceProvider)
		providerManagedDKIM := providerName == "ses" || providerName == "sesv2" || providerName == "postmark" || providerName == "mailgun" || providerName == "brevo" || providerName == "scaleway" || providerName == "cloudflare" || providerName == "resend" || providerName == "sendgrid" || providerName == "mailjet" || providerName == "sparkpost" || providerName == "gmail" || providerName == "msgraph" || providerName == "acs" || providerName == "mailersend"
		switch providerName {
		case "ses", "sesv2":
			spf = "v=spf1 include:amazonses.com ~all"
		case "postmark":
			spf = "v=spf1 include:spf.postmarkapp.com ~all"
		case "mailgun":
			spf = "v=spf1 include:mailgun.org ~all"
		case "brevo":
			spf = "v=spf1 include:spf.brevo.com ~all"
		case "cloudflare":
			spf = "v=spf1 include:_spf.mx.cloudflare.net ~all"
		case "resend":
			spf = "v=spf1 include:_spf.resend.com ~all"
		case "sendgrid":
			spf = "v=spf1 include:sendgrid.net ~all"
		case "mailjet":
			spf = "v=spf1 include:spf.mailjet.com ~all"
		case "sparkpost":
			spf = "v=spf1 include:_spf.sparkpostmail.com ~all"
		case "gmail":
			spf = "v=spf1 include:_spf.google.com ~all"
		case "msgraph":
			spf = "v=spf1 include:spf.protection.outlook.com ~all"
		}
		spfHost := d.Name
		dmarc := "v=DMARC1; p=quarantine; rua=mailto:postmaster@" + d.Name
		if providerName == "cloudflare" {
			// Cloudflare Email Sending puts its MX, SPF and DKIM records on the
			// cf-bounce return-path host, not the sending domain apex.
			spfHost = "cf-bounce." + d.Name
			dmarc = "v=DMARC1; p=reject;"
		}
		records = append(records, Record{Purpose: "SPF sender policy", Type: "TXT", Host: spfHost, Value: spf, Required: true})
		if !providerManagedDKIM && d.DKIMPublicKey != nil && *d.DKIMPublicKey != "" {
			records = append(records, Record{Purpose: "DKIM key 1", Type: "TXT", Host: d.DKIMSelector + "._domainkey." + d.Name,
				Value: "v=DKIM1; k=rsa; p=" + *d.DKIMPublicKey, Required: true})
		}
		records = append(records, Record{Purpose: "DMARC policy", Type: "TXT", Host: "_dmarc." + d.Name,
			Value: dmarc, Required: false})
	}
	if d.Receiving {
		if mx := NormalizeMXHost(opts.MXHost); mx != "" {
			records = append(records, Record{Purpose: "MX receiving mail", Type: "MX", Host: d.Name, Value: "10 " + mx, Required: !d.Sending})
		}
	}
	return records
}

// MatchMX reports whether mxs includes the target host in expectedValue
// (ignoring preference and trailing dot). When absent, foundSummary formats
// the discovered records sorted by preference then host.
func MatchMX(expectedValue string, mxs []*net.MX) (bool, string) {
	fields := strings.Fields(expectedValue)
	want := ""
	if len(fields) > 0 {
		want = strings.ToLower(strings.TrimSuffix(fields[len(fields)-1], "."))
	}
	sorted := slices.Clone(mxs)
	slices.SortFunc(sorted, func(a, b *net.MX) int {
		if a.Pref != b.Pref {
			if a.Pref < b.Pref {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Host), strings.ToLower(b.Host))
	})
	parts := make([]string, 0, len(sorted))
	matched := false
	for _, mx := range sorted {
		host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(mx.Host), "."))
		if host == "" {
			continue
		}
		if host == want && want != "" {
			matched = true
		}
		parts = append(parts, fmt.Sprintf("%d %s", mx.Pref, host))
	}
	if matched {
		return true, ""
	}
	return false, strings.Join(parts, ", ")
}

// LookupTXT is the default resolver lookup, shared by the API handlers and
// the health checker; both accept an injected replacement for tests.
func LookupTXT(ctx context.Context, host string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, host)
}

// LookupCNAME is the default resolver CNAME lookup behind custom tracking
// domain verification; an injected replacement serves tests.
// LookupCAA returns the CAA records ("flag tag value") for a host so
// tracking-domain verification can show whether an operator's CA is
// authorised. The Go standard resolver has no CAA method, so this sends one
// type-257 query to the first nameserver in /etc/resolv.conf. A host with no
// CAA records returns nil, nil.
func LookupCAA(ctx context.Context, host string) ([]string, error) {
	host = strings.TrimSuffix(strings.TrimSpace(host), ".")
	if host == "" {
		return nil, nil
	}
	server := "127.0.0.53:53"
	if b, err := os.ReadFile("/etc/resolv.conf"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[0] == "nameserver" {
				server = net.JoinHostPort(fields[1], "53")
				break
			}
		}
	}
	name, err := dnsmessage.NewName(host + ".")
	if err != nil {
		return nil, err
	}
	var qb dnsmessage.Builder
	qb = dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: uint16(0x4845), RecursionDesired: true})
	if err := qb.StartQuestions(); err != nil {
		return nil, err
	}
	if err := qb.Question(dnsmessage.Question{Name: name, Type: dnsmessage.Type(257), Class: dnsmessage.ClassINET}); err != nil {
		return nil, err
	}
	msg, err := qb.Finish()
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "udp", server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write(msg); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		return nil, err
	}
	var p dnsmessage.Parser
	if _, err := p.Start(buf[:n]); err != nil {
		return nil, err
	}
	if _, err := p.AllQuestions(); err != nil {
		return nil, err
	}
	answers, err := p.AllAnswers()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range answers {
		if a.Header.Type != dnsmessage.Type(257) {
			continue
		}
		var raw []byte
		switch body := a.Body.(type) {
		case *dnsmessage.UnknownResource:
			raw = body.Data
		default:
			continue
		}
		if len(raw) < 2 {
			continue
		}
		tagLen := int(raw[1])
		if len(raw) < 2+tagLen {
			continue
		}
		out = append(out, fmt.Sprintf("%d %s %s", raw[0], string(raw[2:2+tagLen]), string(raw[2+tagLen:])))
	}
	return out, nil
}

func LookupCNAME(ctx context.Context, host string) (string, error) {
	return net.DefaultResolver.LookupCNAME(ctx, host)
}

// LookupIP is the default A/AAAA lookup behind the blocklist checker's IP
// expansion; both accept an injected replacement for tests.
func LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// LookupMX is the default MX lookup behind the blocklist checker's IP
// expansion; an injected replacement serves tests.
func LookupMX(ctx context.Context, host string) ([]*net.MX, error) {
	return net.DefaultResolver.LookupMX(ctx, host)
}

// ValueMatches reports whether a resolved TXT value satisfies an expected
// record. Values match exactly, except SPF records: a domain that also sends
// through another provider may publish a combined SPF record, so every
// non-"all" mechanism in the expected record must appear in the actual one.
func ValueMatches(expected, actual string) bool {
	if expected == actual {
		return true
	}
	exp := strings.Fields(strings.ToLower(expected))
	act := strings.Fields(strings.ToLower(actual))
	if len(exp) < 2 || len(act) < 2 || exp[0] != "v=spf1" || act[0] != "v=spf1" {
		return false
	}
	for _, mech := range exp[1:] {
		if strings.TrimLeft(mech, "+-?~") == "all" {
			continue
		}
		want := strings.TrimPrefix(mech, "+")
		found := false
		for _, have := range act[1:] {
			if strings.TrimLeft(have, "+-?~") == "all" {
				break
			}
			if strings.TrimLeft(have, "+-?~") == want {
				found = strings.TrimPrefix(have, "+") == want
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// MatchValues checks the entire TXT answer. Multiple SPF policies are a
// permanent SPF error even if one of them would match on its own.
func MatchValues(expected string, values []string) (bool, string) {
	if strings.HasPrefix(expected, "v=spf1 ") {
		var policies []string
		for _, value := range values {
			fields := strings.Fields(value)
			if len(fields) > 0 && strings.EqualFold(fields[0], "v=spf1") {
				policies = append(policies, value)
			}
		}
		if len(policies) == 1 && ValueMatches(expected, policies[0]) {
			return true, ""
		}
		return false, strings.Join(policies, "\n")
	}
	prefix, _, _ := strings.Cut(expected, ";")
	var mismatch string
	for _, value := range values {
		if value == expected {
			return true, ""
		}
		if strings.HasPrefix(value, prefix) {
			mismatch = value
		}
	}
	return false, mismatch
}

// CheckRequired resolves every required record and reports how many match
// their expected value (exact, or an SPF superset as accepted by
// ValueMatches). A not-found answer counts as missing; any other lookup
// failure (resolver down, timeout, SERVFAIL) reports lookupFailed, because an
// instance problem is never evidence a record is absent — the same rule the
// verify path applies before it marks status.
func CheckRequired(ctx context.Context, d store.Domain, instanceProvider string, lookupTXT func(context.Context, string) ([]string, error)) (found, required int, lookupFailed bool) {
	return CheckRequiredWithOptions(ctx, d, Options{InstanceProvider: instanceProvider}, lookupTXT, LookupMX)
}

func CheckRequiredWithOptions(ctx context.Context, d store.Domain, opts Options, lookupTXT func(context.Context, string) ([]string, error), lookupMX func(context.Context, string) ([]*net.MX, error)) (found, required int, lookupFailed bool) {
	if lookupMX == nil {
		lookupMX = LookupMX
	}
	for _, r := range RecordsWithOptions(d, opts) {
		if !r.Required {
			continue
		}
		required++
		if r.Type == "MX" {
			mxs, err := lookupMX(ctx, r.Host)
			if err != nil {
				var dnsErr *net.DNSError
				if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
					lookupFailed = true
				}
				continue
			}
			if matched, _ := MatchMX(r.Value, mxs); matched {
				found++
			}
			continue
		}
		values, err := lookupTXT(ctx, r.Host)
		if err != nil {
			var dnsErr *net.DNSError
			if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
				lookupFailed = true
			}
			continue
		}
		if matched, _ := MatchValues(r.Value, values); matched {
			found++
		}
	}
	return found, required, lookupFailed
}
