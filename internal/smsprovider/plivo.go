package smsprovider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// PlivoConfig configures the Plivo SMS adapter
// (POST /v1/Account/{auth_id}/Message/).
type PlivoConfig struct {
	AuthID     string
	AuthToken  string
	BaseURL    string // default https://api.plivo.com
	HTTPClient *http.Client
	From       string
}

type Plivo struct {
	cfg    PlivoConfig
	client *http.Client
}

const defaultPlivoBaseURL = "https://api.plivo.com"

func NewPlivo(cfg PlivoConfig) (*Plivo, error) {
	if strings.TrimSpace(cfg.AuthID) == "" || strings.TrimSpace(cfg.AuthToken) == "" {
		return nil, fmt.Errorf("plivo needs auth_id and auth_token")
	}
	if strings.TrimSpace(cfg.From) == "" {
		return nil, fmt.Errorf("plivo needs a from number")
	}
	if !validProviderID(cfg.AuthID) {
		return nil, fmt.Errorf("plivo auth_id has invalid characters")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultPlivoBaseURL
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Plivo{cfg: cfg, client: defaultClient(cfg.HTTPClient)}, nil
}

func (p *Plivo) Name() string { return "plivo" }

type plivoSendRequest struct {
	Src       string   `json:"src"`
	Dst       string   `json:"dst"`
	Text      string   `json:"text"`
	Type      string   `json:"type,omitempty"` // "mms" when media present
	MediaURLs []string `json:"media_urls,omitempty"`
}

type plivoSendResponse struct {
	MessageUUID []string `json:"message_uuid"`
	Message     string   `json:"message"`
}

func (p *Plivo) Send(ctx context.Context, msg Message) (string, error) {
	from := msg.From
	if from == "" {
		from = p.cfg.From
	}
	reqBody := plivoSendRequest{Src: from, Dst: msg.To, Text: msg.Body}
	if len(msg.MediaURLs) > 0 {
		reqBody.Type = "mms"
		reqBody.MediaURLs = msg.MediaURLs
	}
	raw, _ := json.Marshal(reqBody)
	u := p.cfg.BaseURL + "/v1/Account/" + url.PathEscape(p.cfg.AuthID) + "/Message/"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return "", Permanent(fmt.Errorf("plivo build request: %w", err), "")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(p.cfg.AuthID, p.cfg.AuthToken)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return "", Transient(fmt.Errorf("plivo send: %w", err))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("plivo HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			return "", Transient(err)
		}
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			return "", Permanent(err, "")
		}
		return "", Permanent(err, msg.To)
	}
	var out plivoSendResponse
	_ = json.Unmarshal(body, &out)
	if len(out.MessageUUID) == 0 || out.MessageUUID[0] == "" {
		return "", Transient(fmt.Errorf("plivo response carries no message_uuid"))
	}
	return out.MessageUUID[0], nil
}

// TestConnection probes GET /v1/Account/{auth_id}/; no message sent.
func (p *Plivo) TestConnection(ctx context.Context) error {
	u := p.cfg.BaseURL + "/v1/Account/" + url.PathEscape(p.cfg.AuthID) + "/"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Permanent(fmt.Errorf("plivo build request: %w", err), "")
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.SetBasicAuth(p.cfg.AuthID, p.cfg.AuthToken)
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Transient(fmt.Errorf("plivo connect: %w", err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		return Transient(fmt.Errorf("plivo probe: HTTP %d", resp.StatusCode))
	default:
		return Permanent(fmt.Errorf("plivo probe: HTTP %d", resp.StatusCode), "")
	}
}

// VerifyPlivoV2Signature verifies a Plivo (Messaging/SMS) v2 webhook
// signature: base64(HMAC-SHA256(authToken, baseURL+nonce)) where
// baseURL is scheme://host/path with query and fragment stripped.
func VerifyPlivoV2Signature(authToken, fullURL, nonce, sigHeader string) bool {
	if authToken == "" || nonce == "" || strings.TrimSpace(sigHeader) == "" {
		return false
	}
	u, err := url.Parse(fullURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	baseURL := u.Scheme + "://" + u.Host + u.Path
	mac := hmac.New(sha256.New, []byte(authToken))
	mac.Write([]byte(baseURL + nonce))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(sigHeader)))
}

func sortedQueryString(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := values[k]
		if len(vals) == 0 {
			continue
		}
		// Plivo's signature_v3 signs only vals[0] per key, not every
		// duplicate value.
		parts = append(parts, k+"="+vals[0])
	}
	return strings.Join(parts, "&")
}

func sortedPostString(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		vals := append([]string{}, values[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			b.WriteString(k + v)
		}
	}
	return b.String()
}

// VerifyPlivoV3Signature verifies a Plivo (Voice) v3 webhook signature:
// base64(HMAC-SHA256(authToken, base+"."+nonce)) where base is built
// from the sorted query (and sorted POST params for POST), compared in
// constant time against any comma-separated candidate.
func VerifyPlivoV3Signature(authToken, method, fullURL, nonce string, postParams url.Values, sigHeader string) bool {
	if authToken == "" || nonce == "" || strings.TrimSpace(sigHeader) == "" {
		return false
	}
	u, err := url.Parse(fullURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	baseURL := u.Scheme + "://" + u.Host + u.Path
	sortedQuery := sortedQueryString(u.Query())
	var base string
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET":
		base = baseURL
		if sortedQuery != "" {
			base += "?" + sortedQuery
		}
	case "POST":
		base = baseURL
		sortedPost := sortedPostString(postParams)
		switch {
		case sortedQuery == "" && sortedPost != "":
			base += "?" + sortedPost
		case sortedQuery != "" && sortedPost != "":
			base += "?" + sortedQuery + "." + sortedPost
		case sortedQuery != "":
			base += "?" + sortedQuery
		}
	default:
		return false
	}
	mac := hmac.New(sha256.New, []byte(authToken))
	mac.Write([]byte(base + "." + nonce))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	for _, cand := range strings.Split(sigHeader, ",") {
		if hmac.Equal([]byte(expected), []byte(strings.TrimSpace(cand))) {
			return true
		}
	}
	return false
}
