package main

import (
	"bufio"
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
		// No instance default: domains select provider rows, or sends fail per-domain.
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
	case "direct":
		// No credentials to check; direct delivery needs outbound
		// port 25 and matching reverse DNS (`herald doctor direct`).
		if strings.ContainsAny(cfg.directHELO, " \t\r\n") {
			problems = append(problems, fmt.Sprintf("HERALD_DIRECT_HELO %q must be a single hostname without spaces", cfg.directHELO))
		}
	default:
		problems = append(problems, fmt.Sprintf("HERALD_OUTBOUND_PROVIDER %q: use ses, smtp or direct", cfg.provider))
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

// webhooksCLI replays deliveries to one endpoint in bulk via
// POST /v1/webhook-endpoints/{id}/replay. Status and the created_at window
// are optional filters the server validates; --dry-run previews the match
// count (200) without replaying, a real replay answers 202.
func webhooksCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	const useReplay = "usage: herald webhooks replay <endpoint-id> [--status failed|delivered|retrying|pending] [--after <RFC3339>] [--before <RFC3339>] [--dry-run]"
	if len(args) == 0 || args[0] != "replay" {
		if len(args) > 0 {
			return fmt.Errorf("unknown webhooks command %q\n%s", args[0], useReplay)
		}
		return errors.New(useReplay)
	}
	if len(args) < 2 || args[1] == "" || strings.HasPrefix(args[1], "--") {
		return errors.New(useReplay)
	}
	endpoint := args[1]
	payload := map[string]any{}
	for i := 2; i < len(args); i++ {
		a := args[i]
		name, val, hasVal := strings.TrimPrefix(a, "--"), "", false
		if n, v, found := strings.Cut(name, "="); found {
			name, val, hasVal = n, v, true
		}
		switch name {
		case "dry-run":
			if hasVal {
				return fmt.Errorf("--dry-run takes no value\n%s", useReplay)
			}
			payload["dry_run"] = true
		case "status", "after", "before":
			if !hasVal {
				if i+1 >= len(args) {
					return fmt.Errorf("--%s needs a value\n%s", name, useReplay)
				}
				i++
				val = args[i]
			}
			if val == "" {
				return fmt.Errorf("--%s needs a value\n%s", name, useReplay)
			}
			payload[name] = val
		default:
			return fmt.Errorf("unknown flag %q\n%s", a, useReplay)
		}
	}
	raw, _ := json.Marshal(payload)
	c, err := newAPIClient(getenv)
	if err != nil {
		return err
	}
	if hc != nil {
		c.hc = hc
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/webhook-endpoints/"+url.PathEscape(endpoint)+"/replay", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	body, status, err := c.do(req)
	if err != nil {
		return err
	}
	if status != http.StatusAccepted && status != http.StatusOK {
		return failBody(body)
	}
	var res struct {
		Matched   int  `json:"matched"`
		Replayed  int  `json:"replayed"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return fmt.Errorf("decode bulk replay response: %w", err)
	}
	line := fmt.Sprintf("matched=%d replayed=%d truncated=%t", res.Matched, res.Replayed, res.Truncated)
	if payload["dry_run"] == true {
		line += " (dry run)"
	}
	fmt.Fprintln(stdout, line)
	return nil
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

func printEvent(stdout io.Writer, e eventRow) {
	line := fmt.Sprintf("%s %s %s", e.CreatedAt, e.Type, e.SubjectID)
	if e.Detail != "" {
		line += " — " + e.Detail
	}
	fmt.Fprintln(stdout, line)
}

// eventsPage fetches one GET /v1/events page (limit 100) and returns it
// oldest first plus the newest id on it. Without a subject the API pages
// newest first; with one it pages oldest first (store.ListEvents).
func eventsPage(ctx context.Context, c apiClient, subject, typ string) ([]eventRow, string, error) {
	q := url.Values{"limit": {"100"}}
	if subject != "" {
		q.Set("subject_id", subject)
	}
	if typ != "" {
		q.Set("type", typ)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/events?"+q.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	body, status, err := c.do(req)
	if err != nil {
		return nil, "", err
	}
	if status != http.StatusOK {
		return nil, "", failBody(body)
	}
	var list struct {
		Data []eventRow `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, "", fmt.Errorf("decode events: %w", err)
	}
	if subject == "" {
		for i, j := 0, len(list.Data)-1; i < j; i, j = i+1, j-1 {
			list.Data[i], list.Data[j] = list.Data[j], list.Data[i]
		}
	}
	newest := ""
	if len(list.Data) > 0 {
		newest = list.Data[len(list.Data)-1].ID
	}
	return list.Data, newest, nil
}

// streamEventsOnce follows GET /v1/events/stream from `after` until the
// server closes the stream, the context is cancelled, or reading fails.
// It prints each data frame as it arrives and returns the last frame id
// seen (or `after` when none arrived). A network drop or EOF is reported
// as a clean end so the caller reconnects with that id; a non-200 other
// than a 5xx or an invalid cursor is fatal, because retrying the same
// request cannot fix auth or routing mistakes.
func streamEventsOnce(ctx context.Context, hc *http.Client, c apiClient, subject, typ, after string, stdout io.Writer) (last string, frames int, invalidCursor bool, fatal error) {
	q := url.Values{}
	if subject != "" {
		q.Set("subject_id", subject)
	}
	if typ != "" {
		q.Set("type", typ)
	}
	if after != "" {
		q.Set("after", after)
	}
	u := c.base + "/v1/events/stream"
	if enc := q.Encode(); enc != "" {
		u += "?" + enc
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return after, 0, false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return after, 0, false, nil
		}
		return after, 0, false, nil // reconnect with the same cursor
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		ferr := failBody(body)
		switch {
		case resp.StatusCode == http.StatusBadRequest && strings.HasPrefix(ferr.Error(), "invalid_cursor:"):
			return after, 0, true, nil
		case resp.StatusCode >= 500:
			return after, 0, false, nil // transient: reconnect
		default:
			return after, 0, false, ferr
		}
	}
	last = after
	r := bufio.NewReader(resp.Body)
	var data strings.Builder
	hasData := false
	for {
		line, readErr := r.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if hasData {
				var e eventRow
				if json.Unmarshal([]byte(data.String()), &e) == nil && e.ID != "" {
					printEvent(stdout, e)
					last = e.ID
					frames++
				}
				data.Reset()
				hasData = false
			}
		case strings.HasPrefix(line, ":"):
			// Connected/heartbeat comment: keep-alive only, no event.
		case strings.HasPrefix(line, "data:"):
			v := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			if hasData {
				data.WriteString("\n")
			}
			data.WriteString(v)
			hasData = true
		}
		if readErr != nil {
			return last, frames, false, nil
		}
	}
}

// eventsTail prints the newest page of GET /v1/events oldest first, then
// follows GET /v1/events/stream from the newest id on that page until ctx
// is cancelled. With --once it prints the page and returns without
// opening the stream (a live-only stream would hang). A dropped stream
// reconnects with after=<last frame id>; --interval is the reconnect
// delay, doubling up to 30s on repeated drops and resetting after a
// stream that delivered an event. Only Ctrl-C (ctx) ends a healthy tail.
func eventsTail(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if len(args) > 0 && args[0] != "tail" && args[0] != "list" {
		return fmt.Errorf("unknown events command %q; use `herald events tail [--subject <id>] [--type <type>] [--once] [--interval 2s]`", args[0])
	}
	if len(args) > 0 {
		args = args[1:]
	}
	interval := 2 * time.Second
	once := false
	subject, typ := "", ""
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
		case "--type":
			if i+1 >= len(args) {
				return errors.New("--type needs a value")
			}
			i++
			typ = args[i]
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
	page, newest, err := eventsPage(ctx, c, subject, typ)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	for _, e := range page {
		printEvent(stdout, e)
	}
	if once {
		return nil
	}
	// The shared client has a 30s timeout for request/response calls; a
	// stream must be allowed to stay open indefinitely.
	streamHC := *c.hc
	streamHC.Timeout = 0
	after, delay := newest, interval
	for {
		last, frames, invalidCursor, fatal := streamEventsOnce(ctx, &streamHC, c, subject, typ, after, stdout)
		if ctx.Err() != nil {
			return nil
		}
		if fatal != nil {
			return fatal
		}
		if invalidCursor {
			// The resume cursor is unknown to this project (key or
			// project changed under us); restart live-only rather
			// than retrying a cursor the server will always reject.
			after = ""
		} else if last != "" {
			after = last
		}
		if frames > 0 {
			delay = interval
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay *= 2
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
	}
}
