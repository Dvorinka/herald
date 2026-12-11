package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/secret"
)

// apiClient is the small HTTP client the operator commands (send, events)
// share. The key comes from HERALD_API_KEY and is never printed.
type apiClient struct {
	base string
	key  string
	hc   *http.Client
}

func newAPIClient(getenv func(string) string) (apiClient, error) {
	base := strings.TrimRight(getenv("HERALD_API_URL"), "/")
	if base == "" {
		base = "http://localhost:8080"
	}
	key := getenv("HERALD_API_KEY")
	if key == "" {
		return apiClient{}, errors.New("HERALD_API_KEY is not set; create a key with `herald init` or the API keys screen")
	}
	return apiClient{base: base, key: key, hc: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c apiClient) do(req *http.Request) ([]byte, int, error) {
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%s %s: %w (is herald serving at %s?)", req.Method, req.URL.Path, err, c.base)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return body, resp.StatusCode, err
}

func failBody(body []byte) error {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error.Code != "" {
		return fmt.Errorf("%s: %s", e.Error.Code, e.Error.Message)
	}
	return fmt.Errorf("unexpected response: %s", strings.TrimSpace(string(body)))
}

// configCheck validates the server configuration without touching the
// database. It reports every problem it finds, not just the first.
func configCheck(getenv func(string) string, stdout io.Writer) error {
	cfg, err := loadConfig(getenv)
	var problems []string
	if err != nil {
		problems = append(problems, err.Error())
	}
	if _, err := secret.ParseKey(cfg.secretKey); err != nil {
		problems = append(problems, err.Error())
	}
	switch cfg.provider {
	case "":
		problems = append(problems, "HERALD_OUTBOUND_PROVIDER is not set; choose ses or smtp (see .env.example)")
	case "ses":
		if cfg.sesRegion == "" {
			problems = append(problems, "HERALD_SES_REGION is not set (required for the ses provider)")
		}
		if cfg.awsAccess == "" || cfg.awsSecret == "" {
			problems = append(problems, "AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY must both be set for the ses provider")
		}
	case "smtp":
		if cfg.smtpHost == "" {
			problems = append(problems, "HERALD_SMTP_HOST is not set (required for the smtp provider)")
		}
		switch cfg.smtpSecurity {
		case "", "starttls", "tls", "none":
		default:
			problems = append(problems, fmt.Sprintf("HERALD_SMTP_SECURITY %q: use starttls, tls or none", cfg.smtpSecurity))
		}
	default:
		problems = append(problems, fmt.Sprintf("HERALD_OUTBOUND_PROVIDER %q: use ses or smtp", cfg.provider))
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintf(os.Stderr, "  - %s\n", p)
		}
		return fmt.Errorf("config check failed with %d problem(s)", len(problems))
	}
	fmt.Fprintf(stdout, "config ok: addr=%s provider=%s log_level=%s\n", cfg.addr, cfg.provider, cfg.logLevel)
	return nil
}

func parseFlags(args []string) (map[string]string, error) {
	out := map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			return nil, fmt.Errorf("unexpected argument %q", a)
		}
		name := a[2:]
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			out[name[:eq]] = name[eq+1:]
			continue
		}
		if i+1 >= len(args) {
			return nil, fmt.Errorf("--%s needs a value", name)
		}
		i++
		out[name] = args[i]
	}
	return out, nil
}

func sendCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	f, err := parseFlags(args)
	if err != nil {
		return err
	}
	for _, req := range []string{"from", "to", "subject"} {
		if f[req] == "" {
			return fmt.Errorf("send needs --%s (usage: herald send --from a@b.co --to c@d.co --subject Hi --text \"hello\" [--html <p>hello</p>] [--cc x@y.z] [--reply-to r@x.z] [--idempotency-key k])", req)
		}
	}
	if f["text"] == "" && f["html"] == "" {
		return errors.New("send needs at least one of --text or --html")
	}
	var to []string
	for _, p := range strings.Split(f["to"], ",") {
		if p = strings.TrimSpace(p); p != "" {
			to = append(to, p)
		}
	}
	payload := map[string]any{"from": f["from"], "to": to, "subject": f["subject"]}
	if f["text"] != "" {
		payload["text"] = f["text"]
	}
	if f["html"] != "" {
		payload["html"] = f["html"]
	}
	if f["cc"] != "" {
		payload["cc"] = []string{f["cc"]}
	}
	if f["reply-to"] != "" {
		payload["reply_to"] = f["reply-to"]
	}
	raw, _ := json.Marshal(payload)
	c, err := newAPIClient(getenv)
	if err != nil {
		return err
	}
	if hc != nil {
		c.hc = hc
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/emails", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if k := f["idempotency-key"]; k != "" {
		req.Header.Set("Idempotency-Key", k)
	}
	body, status, err := c.do(req)
	if err != nil {
		return err
	}
	if status != http.StatusAccepted && status != http.StatusOK {
		return failBody(body)
	}
	var res struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return fmt.Errorf("decode send response: %w", err)
	}
	fmt.Fprintf(stdout, "%s %s\n", res.ID, res.Status)
	return nil
}

// keysCLI manages API keys over the admin-scoped API: list (no secrets),
// create (the plaintext key is printed once, to stdout, for the operator
// running the command), and revoke by id.
func keysCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if len(args) == 0 {
		return errors.New("usage: herald keys list | herald keys create --name N --scopes send,read | herald keys revoke <id>")
	}
	c, err := newAPIClient(getenv)
	if err != nil {
		return err
	}
	if hc != nil {
		c.hc = hc
	}
	do := func(method, path string, body []byte) ([]byte, int, error) {
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
		if err != nil {
			return nil, 0, err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		return c.do(req)
	}
	switch args[0] {
	case "list":
		body, status, err := do(http.MethodGet, "/v1/api-keys", nil)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return failBody(body)
		}
		var list struct {
			Data []struct {
				ID        string   `json:"id"`
				Name      string   `json:"name"`
				Prefix    string   `json:"prefix"`
				Scopes    []string `json:"scopes"`
				CreatedAt string   `json:"created_at"`
				RevokedAt string   `json:"revoked_at"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return fmt.Errorf("decode api keys: %w", err)
		}
		for _, k := range list.Data {
			line := fmt.Sprintf("%s %s %s scopes=%s created=%s", k.ID, k.Prefix, k.Name, strings.Join(k.Scopes, ","), k.CreatedAt)
			if k.RevokedAt != "" {
				line += " revoked=" + k.RevokedAt
			}
			fmt.Fprintln(stdout, line)
		}
		return nil
	case "create":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		if f["name"] == "" || f["scopes"] == "" {
			return errors.New("keys create needs --name and --scopes (usage: herald keys create --name N --scopes send,read)")
		}
		var scopes []string
		for _, s := range strings.Split(f["scopes"], ",") {
			if s = strings.TrimSpace(s); s != "" {
				scopes = append(scopes, s)
			}
		}
		raw, _ := json.Marshal(map[string]any{"name": f["name"], "scopes": scopes})
		body, status, err := do(http.MethodPost, "/v1/api-keys", raw)
		if err != nil {
			return err
		}
		if status != http.StatusCreated {
			return failBody(body)
		}
		var res struct {
			ID     string `json:"id"`
			Prefix string `json:"prefix"`
			Key    string `json:"key"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			return fmt.Errorf("decode create key response: %w", err)
		}
		if res.Key == "" {
			return errors.New("create key response carried no key; refusing to print a partial result")
		}
		fmt.Fprintf(stdout, "%s %s\n%s\n", res.ID, res.Prefix, res.Key)
		return nil
	case "revoke":
		if len(args) != 2 || args[1] == "" {
			return errors.New("usage: herald keys revoke <id>")
		}
		body, status, err := do(http.MethodDelete, "/v1/api-keys/"+url.PathEscape(args[1]), nil)
		if err != nil {
			return err
		}
		if status != http.StatusNoContent {
			return failBody(body)
		}
		fmt.Fprintf(stdout, "revoked %s\n", args[1])
		return nil
	default:
		return fmt.Errorf("unknown keys command %q; use list, create or revoke", args[0])
	}
}

// replayCLI re-queues one webhook delivery via
// POST /v1/webhook-deliveries/{id}/replay and prints the new delivery id.
func replayCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New("usage: herald replay <delivery-id>")
	}
	c, err := newAPIClient(getenv)
	if err != nil {
		return err
	}
	if hc != nil {
		c.hc = hc
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/webhook-deliveries/"+url.PathEscape(args[0])+"/replay", nil)
	if err != nil {
		return err
	}
	body, status, err := c.do(req)
	if err != nil {
		return err
	}
	if status != http.StatusAccepted {
		return failBody(body)
	}
	var res struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return fmt.Errorf("decode replay response: %w", err)
	}
	fmt.Fprintf(stdout, "%s %s\n", res.ID, res.Status)
	return nil
}

type eventRow struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	SubjectID string `json:"subject_id"`
	CreatedAt string `json:"created_at"`
	Detail    string `json:"detail"`
	Response  string `json:"response"`
}

// eventsTail polls GET /v1/events. With --once it prints one page and
// returns; otherwise it follows until ctx is cancelled. Already-seen
// event ids are suppressed across polls.
func eventsTail(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if len(args) > 0 && args[0] != "tail" && args[0] != "list" {
		return fmt.Errorf("unknown events command %q; use `herald events tail [--subject <id>] [--once] [--interval 2s]`", args[0])
	}
	if len(args) > 0 {
		args = args[1:]
	}
	interval := 2 * time.Second
	once := false
	subject := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--once":
			once = true
		case "--subject":
			if i+1 >= len(args) {
				return errors.New("--subject needs a value")
			}
			i++
			subject = args[i]
		case "--interval":
			if i+1 >= len(args) {
				return errors.New("--interval needs a value")
			}
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil || d <= 0 {
				return fmt.Errorf("--interval %q is not a positive duration", args[i])
			}
			interval = d
		default:
			return fmt.Errorf("unknown flag %q", args[i])
		}
	}
	c, err := newAPIClient(getenv)
	if err != nil {
		return err
	}
	if hc != nil {
		c.hc = hc
	}
	seen := map[string]bool{}
	for {
		u := c.base + "/v1/events?limit=100"
		if subject != "" {
			u += "&subject_id=" + url.QueryEscape(subject)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		body, status, err := c.do(req)
		if err != nil {
			return err
		}
		if status != http.StatusOK {
			return failBody(body)
		}
		var list struct {
			Data []eventRow `json:"data"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return fmt.Errorf("decode events: %w", err)
		}
		// API returns newest first; print oldest first so tail reads chronologically.
		for i := len(list.Data) - 1; i >= 0; i-- {
			e := list.Data[i]
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			line := fmt.Sprintf("%s %s %s", e.CreatedAt, e.Type, e.SubjectID)
			if e.Detail != "" {
				line += " — " + e.Detail
			}
			fmt.Fprintln(stdout, line)
		}
		if once {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}
