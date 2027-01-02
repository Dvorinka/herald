package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/surface"
)

func extractOutputFlags(args []string) ([]string, outputOptions, error) {
	opts := outputOptions{maxPages: 20}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			opts.format = "json"
		case a == "-q" || a == "--quiet":
			opts.quiet = true
		case a == "-o" || a == "--output":
			if i+1 >= len(args) {
				return nil, opts, exitErr(exitUsage, fmt.Errorf("%s needs a value (json|jsonl|table|yaml)", a))
			}
			i++
			if !validOutputFormat(args[i]) {
				return nil, opts, exitErr(exitUsage, fmt.Errorf("invalid output format %q: use json, jsonl, table, or yaml", args[i]))
			}
			opts.format = strings.ToLower(args[i])
		case strings.HasPrefix(a, "--output="):
			val := strings.TrimPrefix(a, "--output=")
			if !validOutputFormat(val) {
				return nil, opts, exitErr(exitUsage, fmt.Errorf("invalid output format %q: use json, jsonl, table, or yaml", val))
			}
			opts.format = strings.ToLower(val)
		case a == "--fields":
			if i+1 >= len(args) {
				return nil, opts, exitErr(exitUsage, errors.New("--fields needs a comma-separated list"))
			}
			i++
			opts.fields = parseFieldsCSV(args[i])
		case strings.HasPrefix(a, "--fields="):
			opts.fields = parseFieldsCSV(strings.TrimPrefix(a, "--fields="))
		default:
			out = append(out, a)
		}
	}
	return out, opts, nil
}

// schemaCLI prints a machine-readable schema of CLI commands directly from the
// embedded OpenAPI specification and coverage table (offline, zero network).
func schemaCLI(args []string, stdout io.Writer) error {
	if helpFlagRequested(args) {
		_, err := fmt.Fprintln(stdout, "usage: herald schema [noun] [verb] [--output json|yaml|table]")
		return err
	}
	args, opts, err := extractOutputFlags(args)
	if err != nil {
		return err
	}
	if opts.format == "" {
		opts.format = "json"
	}
	idx, _ := surfaceCommands()
	if idx == nil {
		return exitErr(exitGeneral, errors.New("could not load embedded OpenAPI surface"))
	}
	type fieldSchema struct {
		Name        string   `json:"name"`
		In          string   `json:"in"`
		Type        string   `json:"type"`
		Required    bool     `json:"required"`
		Enum        []string `json:"enum,omitempty"`
		Description string   `json:"description,omitempty"`
	}
	type cmdSchema struct {
		Command     string        `json:"command"`
		OperationID string        `json:"operation_id"`
		Method      string        `json:"method"`
		Path        string        `json:"path"`
		Summary     string        `json:"summary"`
		Since       string        `json:"since"`
		Risky       bool          `json:"risky"`
		Destructive bool          `json:"destructive"`
		Fields      []fieldSchema `json:"fields,omitempty"`
	}
	prefix := strings.ToLower(strings.Join(args, " "))
	items := make([]cmdSchema, 0)
	for _, cmd := range idx.Commands {
		if cmd.Op == nil {
			continue
		}
		if prefix != "" && cmd.Text != prefix && !strings.HasPrefix(cmd.Text, prefix+" ") {
			continue
		}
		op := cmd.Op
		fs := make([]fieldSchema, 0)
		for _, f := range op.AllFields() {
			fs = append(fs, fieldSchema{
				Name:        toKebab(f.Name),
				In:          f.In,
				Type:        f.Schema.Type,
				Required:    f.Required,
				Enum:        f.Schema.Enum,
				Description: strings.TrimSpace(f.Description),
			})
		}
		items = append(items, cmdSchema{
			Command:     "herald " + cmd.Text,
			OperationID: op.ID,
			Method:      op.Method,
			Path:        op.Path,
			Summary:     op.Summary,
			Since:       op.Since,
			Risky:       surface.IsRisky(op),
			Destructive: surface.IsDestructive(op),
			Fields:      fs,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Command < items[j].Command })
	if len(items) == 0 {
		return exitErr(exitNotFound, fmt.Errorf("no CLI commands match %q", prefix))
	}
	raw, _ := json.Marshal(map[string]any{"count": len(items), "data": items})
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&v)
	return writeFormattedOutput(stdout, v, opts)
}

// statusCLI prints one combined health, auth, bootstrap, queue, and PQ posture snapshot.
func statusCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		_, err := fmt.Fprintln(stdout, "usage: herald status [--project SLUG] [--output json|yaml|table]")
		return err
	}
	args, opts, err := extractOutputFlags(args)
	if err != nil {
		return err
	}
	project := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--project" && i+1 < len(args) {
			i++
			project = args[i]
		} else if strings.HasPrefix(args[i], "--project=") {
			project = strings.TrimPrefix(args[i], "--project=")
		} else {
			return exitErr(exitUsage, fmt.Errorf("unexpected argument %q", args[i]))
		}
	}
	c, err := cliClient(getenv, hc, project)
	if err != nil {
		return exitErr(exitAuth, err)
	}
	getJSON := func(path string) (map[string]any, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
		if err != nil {
			return nil, 0, err
		}
		body, code, err := c.do(req)
		if err != nil {
			return nil, code, err
		}
		var out map[string]any
		_ = json.Unmarshal(body, &out)
		return out, code, nil
	}
	health, healthCode, err := getJSON("/healthz")
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	ready, readyCode, _ := getJSON("/readyz")
	boot, bootCode, _ := getJSON("/v1/dashboard/bootstrap")
	posture, postureCode, _ := getJSON("/v1/instance/posture")
	summary := map[string]any{
		"base_url": c.base,
		"project":  c.project,
		"health":   map[string]any{"status_code": healthCode, "ok": healthCode == 200, "body": health},
		"ready":    map[string]any{"status_code": readyCode, "ok": readyCode == 200, "body": ready},
	}
	if bootCode == 200 {
		summary["bootstrap"] = boot
	} else {
		summary["bootstrap_status"] = bootCode
	}
	if postureCode == 200 {
		summary["posture"] = posture
	} else {
		summary["posture_status"] = postureCode
	}
	if opts.format != "" || len(opts.fields) > 0 || opts.quiet {
		return writeFormattedOutput(stdout, summary, opts)
	}
	fmt.Fprintf(stdout, "url: %s\n", c.base)
	if c.project != "" {
		fmt.Fprintf(stdout, "project: %s\n", c.project)
	}
	fmt.Fprintf(stdout, "healthz: %d\nreadyz: %d\n", healthCode, readyCode)
	if bootCode == 200 {
		if qd, ok := boot["queue_depth"]; ok {
			fmt.Fprintf(stdout, "queue_depth: %v\n", qd)
		}
		if cnts, ok := boot["counts"].(map[string]any); ok {
			fmt.Fprintf(stdout, "domains: %v  providers: %v  emails: %v\n", cnts["domains"], cnts["providers"], cnts["emails"])
		}
	}
	if postureCode == 200 {
		if ctrls, ok := posture["controls"].(map[string]any); ok {
			if mode, ok := ctrls["tls_pq_mode"]; ok {
				fmt.Fprintf(stdout, "tls_pq_mode: %v\n", mode)
			}
		}
	}
	return nil
}

// setupCLI runs non-interactive or stdin-driven onboarding, saves the profile,
// verifies server reachability and prints the next actions.
func setupCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		_, err := fmt.Fprintln(stdout, "usage: herald setup --url URL [--profile NAME] [--project SLUG] [--key-stdin] [--non-interactive] [--json]")
		return err
	}
	args, opts, err := extractOutputFlags(args)
	if err != nil {
		return err
	}
	var baseURL, profileName, project string
	var keyStdin, nonInteractive bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--key-stdin":
			keyStdin = true
		case a == "--non-interactive":
			nonInteractive = true
		case a == "--url" && i+1 < len(args):
			i++
			baseURL = strings.TrimRight(args[i], "/")
		case strings.HasPrefix(a, "--url="):
			baseURL = strings.TrimRight(strings.TrimPrefix(a, "--url="), "/")
		case a == "--profile" && i+1 < len(args):
			i++
			profileName = args[i]
		case strings.HasPrefix(a, "--profile="):
			profileName = strings.TrimPrefix(a, "--profile=")
		case a == "--project" && i+1 < len(args):
			i++
			project = args[i]
		case strings.HasPrefix(a, "--project="):
			project = strings.TrimPrefix(a, "--project=")
		default:
			return exitErr(exitUsage, fmt.Errorf("unknown flag %q", a))
		}
	}
	_ = nonInteractive
	if baseURL == "" {
		baseURL = strings.TrimRight(strings.TrimSpace(getenv("HERALD_API_URL")), "/")
	}
	if baseURL == "" {
		return exitErr(exitUsage, errors.New("setup needs --url URL (or HERALD_API_URL)"))
	}
	if profileName == "" {
		profileName = "default"
	}
	token := strings.TrimSpace(getenv("HERALD_API_KEY"))
	if keyStdin {
		raw, err := io.ReadAll(io.LimitReader(cliStdin, 4096))
		if err != nil {
			return exitErr(exitGeneral, fmt.Errorf("read key from stdin: %w", err))
		}
		token = strings.TrimSpace(string(raw))
	}
	if token == "" {
		return exitErr(exitAuth, errors.New("provide an API key via HERALD_API_KEY or --key-stdin"))
	}
	client := hc
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	c := apiClient{base: baseURL, key: token, project: project, hc: client}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/v1/dashboard/bootstrap", nil)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	body, code, err := c.do(req)
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	if code < 200 || code >= 300 {
		return exitErr(statusExitCode(code), failBody(body))
	}
	pf, path, err := loadProfileFile(getenv)
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	pf.Profiles[profileName] = storedProfile{URL: baseURL, Token: token, Project: project}
	pf.Current = profileName
	if err := saveProfileFile(path, pf); err != nil {
		return exitErr(exitGeneral, err)
	}
	nextSteps := []string{
		"herald status",
		"herald domains list",
		"herald providers list",
		"herald doctor pq",
	}
	result := map[string]any{
		"ok":         true,
		"profile":    profileName,
		"base_url":   baseURL,
		"project":    project,
		"saved_to":   path,
		"next_steps": nextSteps,
	}
	if opts.format != "" {
		return writeFormattedOutput(stdout, result, opts)
	}
	fmt.Fprintf(stdout, "setup complete: profile=%s url=%s\nnext:\n", profileName, baseURL)
	for _, cmd := range nextSteps {
		fmt.Fprintf(stdout, "  %s\n", cmd)
	}
	return nil
}

func isLoopbackTarget(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

// webhooksListenCLI subscribes to /v1/events/stream and forwards each event as
// a Standard Webhooks-signed POST to a local receiver URL.
func webhooksListenCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		_, err := fmt.Fprintln(stdout, "usage: herald webhooks listen --forward <local-url> [--secret S] [--type T] [--once] [--allow-remote] [--project SLUG]")
		return err
	}
	var forwardURL, secretVal, eventType, project string
	var once, allowRemote bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--once":
			once = true
		case a == "--allow-remote":
			allowRemote = true
		case a == "--forward" && i+1 < len(args):
			i++
			forwardURL = args[i]
		case strings.HasPrefix(a, "--forward="):
			forwardURL = strings.TrimPrefix(a, "--forward=")
		case a == "--secret" && i+1 < len(args):
			i++
			secretVal = args[i]
		case strings.HasPrefix(a, "--secret="):
			secretVal = strings.TrimPrefix(a, "--secret=")
		case a == "--type" && i+1 < len(args):
			i++
			eventType = args[i]
		case strings.HasPrefix(a, "--type="):
			eventType = strings.TrimPrefix(a, "--type=")
		case a == "--project" && i+1 < len(args):
			i++
			project = args[i]
		case strings.HasPrefix(a, "--project="):
			project = strings.TrimPrefix(a, "--project=")
		default:
			return exitErr(exitUsage, fmt.Errorf("unknown flag %q", a))
		}
	}
	if forwardURL == "" {
		return exitErr(exitUsage, errors.New("webhooks listen requires --forward <url>"))
	}
	if !allowRemote && !isLoopbackTarget(forwardURL) {
		return exitErr(exitUsage, errors.New("--forward must target loopback (localhost, 127.0.0.1, ::1) unless --allow-remote is set"))
	}
	c, err := cliClient(getenv, hc, project)
	if err != nil {
		return exitErr(exitAuth, err)
	}
	q := url.Values{}
	if eventType != "" {
		q.Set("type", eventType)
	}
	streamURL := c.base + "/v1/events/stream"
	if len(q) > 0 {
		streamURL += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.open(req)
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return exitErr(statusExitCode(resp.StatusCode), failBody(body))
	}
	fwdClient := c.hc
	if fwdClient == nil {
		fwdClient = &http.Client{Timeout: 10 * time.Second}
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 2<<20)
	var dataBuf strings.Builder
	var eventID string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "id:") {
			eventID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			if dataBuf.Len() > 0 {
				dataBuf.WriteByte('\n')
			}
			dataBuf.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			continue
		}
		if line != "" || dataBuf.Len() == 0 {
			continue
		}
		payload := []byte(dataBuf.String())
		dataBuf.Reset()
		idVal := eventID
		eventID = ""
		if idVal == "" {
			idVal = fmt.Sprintf("evt_%d", time.Now().UnixNano())
		}
		fwdReq, err := http.NewRequestWithContext(ctx, http.MethodPost, forwardURL, bytes.NewReader(payload))
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		fwdReq.Header.Set("Content-Type", "application/json")
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		fwdReq.Header.Set("webhook-id", idVal)
		fwdReq.Header.Set("webhook-timestamp", ts)
		if secretVal != "" {
			mac := hmac.New(sha256.New, []byte(secretVal))
			_, _ = fmt.Fprintf(mac, "%s.%s.%s", idVal, ts, string(payload))
			fwdReq.Header.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
		}
		fwdResp, err := fwdClient.Do(fwdReq)
		if err != nil {
			fmt.Fprintf(stdout, "forward_error id=%s err=%v\n", idVal, err)
		} else {
			_ = fwdResp.Body.Close()
			fmt.Fprintf(stdout, "forwarded id=%s status=%d\n", idVal, fwdResp.StatusCode)
		}
		if once {
			return nil
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return exitErr(exitGeneral, err)
	}
	_ = os.Stdout // keep imports clean if adjusted later
	return nil
}
