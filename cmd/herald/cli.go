package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/api"
	"github.com/Dvorinka/herald/internal/secret"
)

// apiClient is the small HTTP client the operator commands (send, events)
// share. The key comes from HERALD_API_KEY and is never printed.
type apiClient struct {
	base    string
	key     string
	project string
	hc      *http.Client
}

func newAPIClient(getenv func(string) string) (apiClient, error) {
	base, key, project, _, err := resolveConnection(getenv)
	if err != nil {
		return apiClient{}, err
	}
	return apiClient{base: base, key: key, project: project, hc: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c apiClient) applyHeaders(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("X-Herald-Client", "herald-cli/"+version)
	if c.project != "" {
		req.Header.Set("Herald-Project", c.project)
	}
}

func (c apiClient) open(req *http.Request) (*http.Response, error) {
	c.applyHeaders(req)
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w (is herald serving at %s?)", req.Method, req.URL.Path, err, c.base)
	}
	return resp, nil
}

func (c apiClient) do(req *http.Request) ([]byte, int, error) {
	resp, err := c.open(req)
	if err != nil {
		return nil, 0, err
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
	if _, err := secret.ParseKeyring(cfg.secretKey, cfg.secretKeys); err != nil {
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
	for _, w := range api.CheckExtendedSecurityPosture(api.SecurityPostureInput{
		PublicURL:             cfg.publicURL,
		SecureCookies:         cfg.secureCookies,
		TrustedProxies:        cfg.trustedProxies,
		StrictCallbackAuth:    cfg.strictCallbackAuth,
		RateLimitKeyPerMinute: cfg.rateLimitKeyPerMinute,
		CallbackRateLimitPM:   cfg.callbackRateLimitPerMinute,
		OIDCEnabled:           oidcConfigFrom(cfg).Enabled(),
		KeyRotationConfigured: strings.TrimSpace(cfg.secretKeys) != "",
	}) {
		fmt.Fprintf(stdout, "warning: %s\n", w)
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

func stripYesFlag(args []string) ([]string, bool) {
	out := args[:0:0]
	yes := false
	for _, a := range args {
		switch {
		case a == "--yes":
			yes = true
		case strings.HasPrefix(a, "--yes="):
			yes = !strings.EqualFold(strings.TrimPrefix(a, "--yes="), "false") && strings.TrimPrefix(a, "--yes=") != "0"
		default:
			out = append(out, a)
		}
	}
	return out, yes
}

func stripDryRunFlag(args []string) ([]string, bool) {
	out := args[:0:0]
	dry := false
	for _, a := range args {
		switch {
		case a == "--dry-run":
			dry = true
		case strings.HasPrefix(a, "--dry-run="):
			dry = !strings.EqualFold(strings.TrimPrefix(a, "--dry-run="), "false") && strings.TrimPrefix(a, "--dry-run=") != "0"
		default:
			out = append(out, a)
		}
	}
	return out, dry
}

func sendCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"send"}, args...), stdout)
	}
	args, jsonOut := stripJSONFlag(args)
	var dryRun bool
	args, dryRun = stripDryRunFlag(args)
	args, yes := stripYesFlag(args)
	f, err := parseFlags(args)
	if err != nil {
		return err
	}
	for _, req := range []string{"from", "to", "subject"} {
		if f[req] == "" {
			return fmt.Errorf("send needs --%s (usage: herald send --from a@b.co --to c@d.co --subject Hi --text \"hello\" [--html <p>hello</p>] [--cc x@y.z] [--reply-to r@x.z] [--message-id '<id@domain>'] [--idempotency-key k])", req)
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
	if f["message-id"] != "" {
		payload["message_id"] = f["message-id"]
	}
	raw, _ := json.Marshal(payload)
	c, err := newAPIClient(getenv)
	if err != nil {
		return err
	}
	if f["project"] != "" {
		c.project = f["project"]
	}
	if hc != nil {
		c.hc = hc
	}
	if dryRun {
		preview := map[string]any{"dry_run": true, "executed": false, "method": http.MethodPost, "path": "/v1/emails", "body": sanitizeCLIPreview(payload)}
		if jsonOut {
			b, _ := json.Marshal(preview)
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		fmt.Fprintf(stdout, "dry run: would POST %s/v1/emails (not executed)\n", c.base)
		return nil
	}
	if !yes {
		return exitErr(exitUsage, errors.New("send can deliver to real recipients or spend provider credit; review with --dry-run, then re-run with --yes"))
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
		return exitErr(statusExitCode(status), failBody(body))
	}
	if jsonOut {
		fmt.Fprintln(stdout, strings.TrimSpace(string(body)))
		return nil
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
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"keys"}, args...), stdout)
	}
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
		if f["name"] == "" {
			return errors.New("keys create needs --name (usage: herald keys create --name N [--scopes read,...]; omitted scopes default to read-only)")
		}
		if f["scopes"] == "" {
			// Tokens default to read-only; writes are opt-in.
			f["scopes"] = "read"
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
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"webhooks"}, args...), stdout)
	}
	const useReplay = "usage: herald webhooks replay <endpoint-id> [--status failed|delivered|retrying|pending] [--after <RFC3339>] [--before <RFC3339>] [--dry-run] | herald webhooks listen --forward <local-url> [--secret S] [--type T] [--once]"
	if len(args) > 0 && args[0] == "listen" {
		return webhooksListenCLI(ctx, args[1:], getenv, stdout, hc)
	}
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
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"replay"}, args...), stdout)
	}
	args, jsonOut := stripJSONFlag(args)
	var dryRun bool
	args, dryRun = stripDryRunFlag(args)
	args, yes := stripYesFlag(args)
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "--") {
		return exitErr(exitUsage, errors.New("usage: herald replay <delivery-id> [--dry-run] [--yes] [--json]"))
	}
	c, err := newAPIClient(getenv)
	if err != nil {
		return err
	}
	if hc != nil {
		c.hc = hc
	}
	if dryRun {
		preview := map[string]any{"dry_run": true, "executed": false, "method": http.MethodPost, "path": "/v1/webhook-deliveries/" + url.PathEscape(args[0]) + "/replay"}
		if jsonOut {
			b, _ := json.Marshal(preview)
			fmt.Fprintln(stdout, string(b))
			return nil
		}
		fmt.Fprintf(stdout, "dry run: would POST %s/v1/webhook-deliveries/%s/replay (not executed)\n", c.base, args[0])
		return nil
	}
	if !yes {
		return exitErr(exitUsage, errors.New("replaying a webhook delivery triggers real outbound traffic; review with --dry-run, then re-run with --yes"))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/webhook-deliveries/"+url.PathEscape(args[0])+"/replay", nil)
	if err != nil {
		return err
	}
	body, status, err := c.do(req)
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	if status != http.StatusAccepted {
		return exitErr(statusExitCode(status), failBody(body))
	}
	if jsonOut {
		fmt.Fprintln(stdout, strings.TrimSpace(string(body)))
		return nil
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

func printEventRow(stdout io.Writer, e eventRow, jsonOut bool) {
	if jsonOut {
		raw, _ := json.Marshal(e)
		fmt.Fprintln(stdout, string(raw))
		return
	}
	printEvent(stdout, e)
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
func streamEventsOnce(ctx context.Context, hc *http.Client, c apiClient, subject, typ, after string, stdout io.Writer, jsonOut bool) (last string, frames int, invalidCursor bool, fatal error) {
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
	req.Header.Set("X-Herald-Client", "herald-cli/"+version)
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
					printEventRow(stdout, e, jsonOut)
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
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"events", "tail"}, args...), stdout)
	}
	args, jsonOut := stripJSONFlag(args)
	if len(args) > 0 && args[0] != "tail" && args[0] != "list" {
		return fmt.Errorf("unknown events command %q; use `herald events tail [--subject <id>] [--type <type>] [--once] [--interval 2s] [--json]`", args[0])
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
		printEventRow(stdout, e, jsonOut)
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
		last, frames, invalidCursor, fatal := streamEventsOnce(ctx, &streamHC, c, subject, typ, after, stdout, jsonOut)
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

// --- Resource subcommands (v1.1): domains, providers, inbound,
// suppressions, sms, push. All call the public /v1 API; --project (or
// HERALD_PROJECT) selects the project and --json prints the raw JSON body.

type cliGlobals struct {
	project string
	jsonOut bool
}

func stripJSONFlag(args []string) ([]string, bool) {
	out := args[:0:0]
	jsonOut := false
	for _, a := range args {
		switch {
		case a == "--json":
			jsonOut = true
		case strings.HasPrefix(a, "--json="):
			jsonOut = a[len("--json="):] != "false"
		default:
			out = append(out, a)
		}
	}
	return out, jsonOut
}

func stripGlobalFlags(args []string) ([]string, cliGlobals, error) {
	g := cliGlobals{}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			g.jsonOut = true
		case strings.HasPrefix(a, "--json="):
			g.jsonOut = a[len("--json="):] != "false"
		case a == "--project":
			if i+1 >= len(args) {
				return nil, g, errors.New("--project needs a value")
			}
			i++
			g.project = args[i]
		case strings.HasPrefix(a, "--project="):
			g.project = strings.TrimPrefix(a, "--project=")
		default:
			out = append(out, a)
		}
	}
	return out, g, nil
}

func cliClient(getenv func(string) string, hc *http.Client, project string) (apiClient, error) {
	c, err := newAPIClient(getenv)
	if err != nil {
		return c, err
	}
	if project != "" {
		c.project = project
	}
	if hc != nil {
		c.hc = hc
	}
	return c, nil
}

func apiCall(ctx context.Context, c apiClient, method, path string, q url.Values, payload any, extra map[string]string) ([]byte, int, error) {
	var rdr io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		rdr = bytes.NewReader(raw)
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return nil, 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	return c.do(req)
}

func printCLIResult(stdout io.Writer, g cliGlobals, body []byte, fallback string) error {
	text := strings.TrimSpace(string(body))
	if text == "" {
		text = fallback
	}
	if g.jsonOut && text == fallback && fallback != "" && !strings.HasPrefix(text, "{") {
		text = "{}"
	}
	_, err := fmt.Fprintln(stdout, text)
	return err
}

func callAndPrint(ctx context.Context, c apiClient, stdout io.Writer, g cliGlobals, method, path string, q url.Values, payload any, extra map[string]string, fallback string) error {
	body, status, err := apiCall(ctx, c, method, path, q, payload, extra)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return failBody(body)
	}
	return printCLIResult(stdout, g, body, fallback)
}

func flagQuery(f map[string]string, pairs ...[2]string) url.Values {
	q := url.Values{}
	for _, p := range pairs {
		if v := f[p[0]]; v != "" {
			q.Set(p[1], v)
		}
	}
	return q
}

func domainsCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"domains"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	const use = "usage: herald domains list | create --name mail.example.com [--provider smtp] [--provider-id id] [--region r] | records <id> | verify <id> [--project slug] [--json]"
	if len(args) == 0 {
		return errors.New(use)
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return errors.New(use)
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/domains", nil, nil, nil, `{"data":[]}`)
	case "create":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		if f["name"] == "" {
			return errors.New("domains create needs --name\n" + use)
		}
		payload := map[string]any{"name": f["name"]}
		if f["provider"] != "" {
			payload["provider"] = f["provider"]
		}
		if f["provider-id"] != "" {
			payload["provider_id"] = f["provider-id"]
		}
		if f["region"] != "" {
			payload["region"] = f["region"]
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/domains", nil, payload, nil, "")
	case "records", "verify":
		if len(args) != 2 || args[1] == "" || strings.HasPrefix(args[1], "--") {
			return errors.New(use)
		}
		if args[0] == "records" {
			return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/domains/"+url.PathEscape(args[1])+"/records", nil, nil, nil, "")
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/domains/"+url.PathEscape(args[1])+"/verify", nil, nil, nil, "")
	default:
		return fmt.Errorf("unknown domains command %q\n%s", args[0], use)
	}
}

func providersCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"providers"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	if len(args) != 1 || args[0] != "list" {
		return errors.New("usage: herald providers list [--project slug] [--json]")
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/providers", nil, nil, nil, `{"data":[]}`)
}

func warmupCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"warmup"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	const use = "usage: herald warmup list | create --scope ip|domain --target T [--start-date YYYY-MM-DD] [--initial-cap N] [--daily-increment N] [--max-cap N] [--enabled true|false] | update <id> [fields] | delete <id> [--project slug] [--json]"
	if len(args) == 0 {
		return errors.New(use)
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	payloadFromFlags := func(f map[string]string) (map[string]any, error) {
		payload := map[string]any{}
		for _, k := range []string{"scope", "target", "start-date"} {
			if f[k] != "" {
				key := k
				if k == "start-date" {
					key = "start_date"
				}
				payload[key] = f[k]
			}
		}
		for _, k := range []string{"initial-cap", "daily-increment", "max-cap"} {
			if f[k] == "" {
				continue
			}
			n, err := strconv.Atoi(f[k])
			if err != nil {
				return nil, fmt.Errorf("--%s must be an integer", k)
			}
			payload[strings.ReplaceAll(k, "-", "_")] = n
		}
		if f["enabled"] != "" {
			switch strings.ToLower(f["enabled"]) {
			case "true", "1", "yes":
				payload["enabled"] = true
			case "false", "0", "no":
				payload["enabled"] = false
			default:
				return nil, errors.New("--enabled must be true or false")
			}
		}
		return payload, nil
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return errors.New(use)
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/direct-warmup-schedules", nil, nil, nil, `{"data":[]}`)
	case "create":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		if f["scope"] == "" || f["target"] == "" {
			return errors.New("warmup create needs --scope and --target\n" + use)
		}
		payload, err := payloadFromFlags(f)
		if err != nil {
			return err
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/direct-warmup-schedules", nil, payload, nil, "")
	case "update":
		if len(args) < 2 || strings.HasPrefix(args[1], "--") {
			return errors.New(use)
		}
		f, err := parseFlags(args[2:])
		if err != nil {
			return err
		}
		payload, err := payloadFromFlags(f)
		if err != nil {
			return err
		}
		if len(payload) == 0 {
			return errors.New("warmup update needs at least one field to change\n" + use)
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPatch, "/v1/direct-warmup-schedules/"+url.PathEscape(args[1]), nil, payload, nil, "")
	case "delete":
		if len(args) != 2 || strings.HasPrefix(args[1], "--") {
			return errors.New(use)
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodDelete, "/v1/direct-warmup-schedules/"+url.PathEscape(args[1]), nil, nil, nil, "deleted "+args[1])
	default:
		return fmt.Errorf("unknown warmup command %q\n%s", args[0], use)
	}
}

func inboundCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"inbound"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	const use = "usage: herald inbound list [--status s] [--q text] [--limit n] [--cursor c] | raw <id> | reprocess <id> [--project slug] [--json]"
	if len(args) == 0 {
		return errors.New(use)
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		q := flagQuery(f,
			[2]string{"status", "status"}, [2]string{"q", "q"}, [2]string{"limit", "limit"},
			[2]string{"cursor", "cursor"}, [2]string{"from", "from"}, [2]string{"domain", "domain"},
			[2]string{"to", "to"}, [2]string{"subject", "subject"})
		return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/inbound", q, nil, nil, `{"data":[]}`)
	case "raw":
		if len(args) != 2 || args[1] == "" || strings.HasPrefix(args[1], "--") {
			return errors.New(use)
		}
		// Raw MIME can exceed apiCall's 1 MiB JSON cap; fetch directly and
		// stream (or read whole for --json) without that limit.
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/inbound/"+url.PathEscape(args[1])+"/raw", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.key)
		req.Header.Set("X-Herald-Client", "herald-cli/"+version)
		if c.project != "" {
			req.Header.Set("Herald-Project", c.project)
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return fmt.Errorf("%s %s: %w (is herald serving at %s?)", req.Method, req.URL.Path, err, c.base)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			return failBody(body)
		}
		if g.jsonOut {
			const maxRawResponse = 64 << 20
			body, err := io.ReadAll(io.LimitReader(resp.Body, maxRawResponse+1))
			if err != nil {
				return err
			}
			if len(body) > maxRawResponse {
				return fmt.Errorf("response exceeds %d bytes", maxRawResponse)
			}
			raw, _ := json.Marshal(map[string]any{"id": args[1], "raw_base64": base64.StdEncoding.EncodeToString(body)})
			_, err = fmt.Fprintln(stdout, string(raw))
			return err
		}
		_, err = io.Copy(stdout, resp.Body)
		return err
	case "reprocess":
		if len(args) != 2 || args[1] == "" || strings.HasPrefix(args[1], "--") {
			return errors.New(use)
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/inbound/"+url.PathEscape(args[1])+"/reprocess", nil, nil, nil, "")
	default:
		return fmt.Errorf("unknown inbound command %q\n%s", args[0], use)
	}
}

func suppressionsCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"suppressions"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	const use = "usage: herald suppressions list [--type manual|bounce|complaint|sms] [--q text] | add --reason R (--address A | --domain D) [--type T] [--notes N] | remove <id> [--project slug] [--json]"
	if len(args) == 0 {
		return errors.New(use)
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		q := flagQuery(f, [2]string{"type", "type"}, [2]string{"q", "q"}, [2]string{"limit", "limit"}, [2]string{"cursor", "cursor"})
		return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/suppressions", q, nil, nil, `{"data":[]}`)
	case "add":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		if f["reason"] == "" {
			return errors.New("suppressions add needs --reason\n" + use)
		}
		if f["address"] == "" && f["domain"] == "" {
			return errors.New("suppressions add needs --address or --domain\n" + use)
		}
		payload := map[string]any{"reason": f["reason"]}
		if f["type"] != "" {
			payload["type"] = f["type"]
		}
		if f["address"] != "" {
			payload["address"] = f["address"]
		}
		if f["domain"] != "" {
			payload["domain"] = f["domain"]
		}
		if f["notes"] != "" {
			payload["notes"] = f["notes"]
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/suppressions", nil, payload, nil, "")
	case "remove":
		if len(args) != 2 || args[1] == "" || strings.HasPrefix(args[1], "--") {
			return errors.New(use)
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodDelete, "/v1/suppressions/"+url.PathEscape(args[1]), nil, nil, nil, "removed "+args[1])
	default:
		return fmt.Errorf("unknown suppressions command %q\n%s", args[0], use)
	}
}

func smsCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"sms"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	const use = "usage: herald sms list [--status s] [--sender-id id] [--to number] | send --body B (--to number | --in-reply-to id) [--sender-id id] [--idempotency-key k] [--project slug] [--json]"
	if len(args) == 0 {
		return errors.New(use)
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		q := flagQuery(f, [2]string{"status", "status"}, [2]string{"sender-id", "sender_id"}, [2]string{"to", "to"}, [2]string{"limit", "limit"}, [2]string{"cursor", "cursor"})
		return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/sms/messages", q, nil, nil, `{"data":[]}`)
	case "send":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		if f["body"] == "" {
			return errors.New("sms send needs --body\n" + use)
		}
		if f["to"] == "" && f["in-reply-to"] == "" {
			return errors.New("sms send needs --to or --in-reply-to\n" + use)
		}
		payload := map[string]any{"body": f["body"]}
		if f["to"] != "" {
			payload["to"] = f["to"]
		}
		if f["sender-id"] != "" {
			payload["sender_id"] = f["sender-id"]
		}
		if f["in-reply-to"] != "" {
			payload["in_reply_to"] = f["in-reply-to"]
		}
		var extra map[string]string
		if f["idempotency-key"] != "" {
			extra = map[string]string{"Idempotency-Key": f["idempotency-key"]}
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/sms/messages", nil, payload, extra, "")
	default:
		return fmt.Errorf("unknown sms command %q\n%s", args[0], use)
	}
}

func pushCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"push"}, args...), stdout)
	}
	args, g, err := stripGlobalFlags(args)
	if err != nil {
		return err
	}
	const use = "usage: herald push list [--status s] [--subscription-id id] [--sender-id id] | send --subscription-id ID --title T --body B [--url U] [--sender-id ID] [--idempotency-key k] [--project slug] [--json]"
	if len(args) == 0 {
		return errors.New(use)
	}
	c, err := cliClient(getenv, hc, g.project)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		q := flagQuery(f, [2]string{"status", "status"}, [2]string{"subscription-id", "subscription_id"}, [2]string{"sender-id", "sender_id"}, [2]string{"limit", "limit"}, [2]string{"cursor", "cursor"})
		return callAndPrint(ctx, c, stdout, g, http.MethodGet, "/v1/push/messages", q, nil, nil, `{"data":[]}`)
	case "send":
		f, err := parseFlags(args[1:])
		if err != nil {
			return err
		}
		if f["subscription-id"] == "" || f["title"] == "" || f["body"] == "" {
			return errors.New("push send needs --subscription-id, --title and --body\n" + use)
		}
		payload := map[string]any{"subscription_id": f["subscription-id"], "title": f["title"], "body": f["body"]}
		if f["sender-id"] != "" {
			payload["sender_id"] = f["sender-id"]
		}
		if f["url"] != "" {
			payload["url"] = f["url"]
		}
		var extra map[string]string
		if f["idempotency-key"] != "" {
			extra = map[string]string{"Idempotency-Key": f["idempotency-key"]}
		}
		return callAndPrint(ctx, c, stdout, g, http.MethodPost, "/v1/push/messages", nil, payload, extra, "")
	default:
		return fmt.Errorf("unknown push command %q\n%s", args[0], use)
	}
}
