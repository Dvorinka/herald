// Package dmarc implements clean-room parsing and DNS lookup of DMARC
// policies (RFC 7489) used by herald's inbound authentication checks.
package dmarc

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
)

// AlignmentMode is the identifier alignment mode in a DMARC policy.
type AlignmentMode int

const (
	// AlignmentRelaxed aligns organizational domains.
	AlignmentRelaxed AlignmentMode = iota
	// AlignmentStrict requires an exact domain match.
	AlignmentStrict
)

// ErrNoPolicy reports that a domain has no DMARC policy record.
var ErrNoPolicy = errors.New("dmarc: no policy")

// Record is a parsed DMARC policy record.
type Record struct {
	Version           string
	Policy            string
	SubdomainPolicy   string
	SPFAlignment      AlignmentMode
	DKIMAlignment     AlignmentMode
	Percent           int
	ReportURI         []string
	ForensicURI       []string
	FailureOptions    []string
	ReportingInterval time.Duration
	Raw               string
}

// LookupOptions overrides DNS lookups for tests or custom resolvers.
type LookupOptions struct {
	LookupTXT func(domain string) ([]string, error)
}

// Parse parses one DMARC TXT record.
func Parse(txt string) (*Record, error) {
	tags := map[string]string{}
	for _, part := range strings.Split(txt, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		tags[k] = v
	}
	if !strings.EqualFold(tags["v"], "DMARC1") {
		return nil, errors.New("dmarc: record is not DMARC1")
	}
	rec := &Record{
		Version:           "DMARC1",
		Policy:            strings.ToLower(tags["p"]),
		SubdomainPolicy:   strings.ToLower(tags["sp"]),
		SPFAlignment:      AlignmentRelaxed,
		DKIMAlignment:     AlignmentRelaxed,
		Percent:           100,
		ReportingInterval: 24 * time.Hour,
		Raw:               txt,
	}
	switch rec.Policy {
	case "none", "quarantine", "reject":
	case "":
		return nil, errors.New("dmarc: missing p tag")
	default:
		return nil, errors.New("dmarc: invalid p tag")
	}
	if rec.SubdomainPolicy == "" {
		rec.SubdomainPolicy = rec.Policy
	} else if rec.SubdomainPolicy != "none" && rec.SubdomainPolicy != "quarantine" && rec.SubdomainPolicy != "reject" {
		return nil, errors.New("dmarc: invalid sp tag")
	}
	if v, ok := tags["aspf"]; ok {
		switch strings.ToLower(v) {
		case "r":
			rec.SPFAlignment = AlignmentRelaxed
		case "s":
			rec.SPFAlignment = AlignmentStrict
		default:
			return nil, errors.New("dmarc: invalid aspf tag")
		}
	}
	if v, ok := tags["adkim"]; ok {
		switch strings.ToLower(v) {
		case "r":
			rec.DKIMAlignment = AlignmentRelaxed
		case "s":
			rec.DKIMAlignment = AlignmentStrict
		default:
			return nil, errors.New("dmarc: invalid adkim tag")
		}
	}
	if v, ok := tags["pct"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			return nil, errors.New("dmarc: invalid pct tag")
		}
		rec.Percent = n
	}
	if v, ok := tags["rua"]; ok && v != "" {
		rec.ReportURI = splitURIList(v)
	}
	if v, ok := tags["ruf"]; ok && v != "" {
		rec.ForensicURI = splitURIList(v)
	}
	if v, ok := tags["fo"]; ok && v != "" {
		for _, item := range strings.Split(v, ":") {
			item = strings.ToLower(strings.TrimSpace(item))
			if item != "" {
				rec.FailureOptions = append(rec.FailureOptions, item)
			}
		}
	}
	if v, ok := tags["ri"]; ok && v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, errors.New("dmarc: invalid ri tag")
		}
		rec.ReportingInterval = time.Duration(n) * time.Second
	}
	return rec, nil
}

func splitURIList(v string) []string {
	var out []string
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

// Lookup queries the system resolver for _dmarc.<domain>.
func Lookup(domain string) (*Record, error) {
	return LookupWithOptions(domain, nil)
}

// LookupWithOptions queries _dmarc.<domain> and returns its DMARC policy.
// ErrNoPolicy is returned when no usable DMARC record is published.
func LookupWithOptions(domain string, opts *LookupOptions) (*Record, error) {
	domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	if domain == "" {
		return nil, ErrNoPolicy
	}
	lookup := net.LookupTXT
	if opts != nil && opts.LookupTXT != nil {
		lookup = opts.LookupTXT
	}
	records, err := lookup("_dmarc." + domain)
	if err != nil {
		return nil, classifyDNS(err)
	}
	var found *Record
	for _, txt := range records {
		txt = strings.TrimSpace(txt)
		upper := strings.ToUpper(txt)
		if !strings.HasPrefix(upper, "V=DMARC1") {
			continue
		}
		if len(txt) > len("v=DMARC1") {
			next := txt[len("v=DMARC1")]
			if next != ';' && next != ' ' && next != '\t' {
				continue
			}
		}
		rec, err := Parse(txt)
		if err != nil {
			continue
		}
		if found != nil {
			return nil, ErrNoPolicy
		}
		found = rec
	}
	if found == nil {
		return nil, ErrNoPolicy
	}
	return found, nil
}

func classifyDNS(err error) error {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsNotFound {
			return ErrNoPolicy
		}
		return err
	}
	return err
}
