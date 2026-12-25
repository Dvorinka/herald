package smsprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// LookupResult is carrier metadata returned by a provider lookup API.
type LookupResult struct {
	Valid       bool
	E164        string
	CountryCode string
	Carrier     string
	LineType    string
}

// LookupSender is implemented by adapters that support carrier lookup.
type LookupSender interface {
	Lookup(ctx context.Context, number string) (LookupResult, error)
}

func (t *Twilio) Lookup(ctx context.Context, number string) (LookupResult, error) {
	base := t.cfg.BaseURL
	if base == "" || base == defaultTwilioBaseURL {
		base = "https://lookups.twilio.com"
	}
	base = strings.TrimRight(base, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v2/PhoneNumbers/"+url.PathEscape(number)+"?Fields=line_type_intelligence", nil)
	if err != nil {
		return LookupResult{}, Permanent(fmt.Errorf("twilio lookup request: %w", err), "")
	}
	req.SetBasicAuth(t.cfg.AccountSID, t.cfg.AuthToken)
	resp, err := t.client.Do(req)
	if err != nil {
		return LookupResult{}, Transient(fmt.Errorf("twilio lookup: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return LookupResult{}, lookupHTTPError("twilio lookup", resp.StatusCode, body)
	}
	var out struct {
		PhoneNumber string `json:"phone_number"`
		Valid       bool   `json:"valid"`
		CountryCode string `json:"country_code"`
		LineType    struct {
			Type        string `json:"type"`
			CarrierName string `json:"carrier_name"`
		} `json:"line_type_intelligence"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return LookupResult{}, Transient(fmt.Errorf("twilio lookup decode: %w", err))
	}
	return LookupResult{Valid: out.Valid, E164: out.PhoneNumber, CountryCode: out.CountryCode, Carrier: out.LineType.CarrierName, LineType: out.LineType.Type}, nil
}

func (p *Telnyx) Lookup(ctx context.Context, number string) (LookupResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.cfg.BaseURL+"/v2/number_lookup/"+url.PathEscape(number), nil)
	if err != nil {
		return LookupResult{}, Permanent(fmt.Errorf("telnyx lookup request: %w", err), "")
	}
	req.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	resp, err := p.client.Do(req)
	if err != nil {
		return LookupResult{}, Transient(fmt.Errorf("telnyx lookup: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return LookupResult{}, lookupHTTPError("telnyx lookup", resp.StatusCode, body)
	}
	var out struct {
		Data struct {
			PhoneNumber string `json:"phone_number"`
			CountryCode string `json:"country_code"`
			Carrier     struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"carrier"`
			Portability struct {
				Status string `json:"status"`
			} `json:"portability"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return LookupResult{}, Transient(fmt.Errorf("telnyx lookup decode: %w", err))
	}
	line := out.Data.Carrier.Type
	if line == "" {
		line = out.Data.Portability.Status
	}
	return LookupResult{Valid: out.Data.PhoneNumber != "", E164: out.Data.PhoneNumber, CountryCode: out.Data.CountryCode, Carrier: out.Data.Carrier.Name, LineType: line}, nil
}

func lookupHTTPError(name string, status int, body []byte) error {
	err := fmt.Errorf("%s HTTP %d: %s", name, status, strings.TrimSpace(string(body)))
	if status == 429 || status >= 500 {
		return Transient(err)
	}
	return Permanent(err, "")
}
