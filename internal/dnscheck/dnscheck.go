// Package dnscheck is the shared expected-records logic behind both the
// interactive domain verification (internal/api) and the daily domain
// health checker (internal/domainhealth), so the two paths can never
// disagree about what a domain should publish.
package dnscheck

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/Dvorinka/herald/internal/store"
)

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
	spf := "v=spf1 mx ~all"
	providerManagedDKIM := Provider(d, instanceProvider) == "ses" || Provider(d, instanceProvider) == "sesv2" || Provider(d, instanceProvider) == "postmark" || Provider(d, instanceProvider) == "mailgun" || Provider(d, instanceProvider) == "brevo" || Provider(d, instanceProvider) == "scaleway" || Provider(d, instanceProvider) == "cloudflare" || Provider(d, instanceProvider) == "resend" || Provider(d, instanceProvider) == "sendgrid" || Provider(d, instanceProvider) == "mailjet" || Provider(d, instanceProvider) == "sparkpost" || Provider(d, instanceProvider) == "gmail" || Provider(d, instanceProvider) == "msgraph" || Provider(d, instanceProvider) == "acs" || Provider(d, instanceProvider) == "mailersend"
	switch Provider(d, instanceProvider) {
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
	if Provider(d, instanceProvider) == "cloudflare" {
		// Cloudflare Email Sending puts its MX, SPF and DKIM records on the
		// cf-bounce return-path host, not the sending domain apex.
		spfHost = "cf-bounce." + d.Name
		dmarc = "v=DMARC1; p=reject;"
	}
	records := []Record{
		{Purpose: "SPF sender policy", Type: "TXT", Host: spfHost, Value: spf, Required: true},
	}
	if !providerManagedDKIM && d.DKIMPublicKey != nil && *d.DKIMPublicKey != "" {
		records = append(records, Record{Purpose: "DKIM key 1", Type: "TXT", Host: d.DKIMSelector + "._domainkey." + d.Name,
			Value: "v=DKIM1; k=rsa; p=" + *d.DKIMPublicKey, Required: true})
	}
	return append(records, Record{Purpose: "DMARC policy", Type: "TXT", Host: "_dmarc." + d.Name,
		Value: dmarc, Required: false})
}

// LookupTXT is the default resolver lookup, shared by the API handlers and
// the health checker; both accept an injected replacement for tests.
func LookupTXT(ctx context.Context, host string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, host)
}

// LookupCNAME is the default resolver CNAME lookup behind custom tracking
// domain verification; an injected replacement serves tests.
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
	for _, r := range Records(d, instanceProvider) {
		if !r.Required {
			continue
		}
		required++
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
