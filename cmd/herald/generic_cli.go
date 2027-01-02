package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/Dvorinka/herald/internal/surface"
)

// genericCLI implements every CLI command in internal/surface/coverage.yaml
// from the OpenAPI operation metadata: path placeholders become positional
// arguments, query/header/body fields become typed --flags, and --json
// returns the raw API JSON with stable field names.
func runGenericCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) (bool, error) {
	spec, err := surface.Load()
	if err != nil {
		return false, exitErr(exitGeneral, err)
	}
	cov, err := surface.Coverage()
	if err != nil {
		return false, exitErr(exitGeneral, err)
	}
	idx := surface.BuildCommands(spec, cov)
	cmd, consumed, ok := idx.Match(args)
	if !ok || cmd.Op == nil {
		return false, nil
	}
	op := cmd.Op
	if op.ID == "streamEvents" {
		// The SSE tail keeps its dedicated streaming implementation.
		return false, nil
	}
	rest := args[consumed:]
	parsed, err := parseGenericArgs(op, rest)
	if err != nil {
		return true, err
	}
	if parsed.help {
		printCommandHelp(stdout, cmd, parsed)
		return true, nil
	}
	if parsed.jsonOut {
		// profiles/global flags are already handled by the caller.
	}
	project := parsed.project
	c, err := cliClient(getenv, hc, project)
	if err != nil {
		if exitCodeOf(err) == 0 {
			return true, exitErr(exitAuth, err)
		}
		return true, err
	}
	return true, runGenericPlan(ctx, c, op, parsed, stdout)
}

type parsedFlags struct {
	values   map[string]any
	raw      map[string]string
	yes      bool
	dryRun   bool
	jsonOut  bool
	outOpts  outputOptions
	project  string
	data     any
	dataSet  bool
	help     bool
	position []string
	flags    map[string]fieldFlag
}

type fieldFlag struct {
	field surface.Field
	flag  string
}

func parseGenericArgs(op *surface.Operation, args []string) (*parsedFlags, error) {
	p := &parsedFlags{values: map[string]any{}, raw: map[string]string{}, flags: map[string]fieldFlag{}, outOpts: outputOptions{maxPages: 20}}
	for _, f := range op.AllFields() {
		for _, name := range flagAliases(f) {
			p.flags[name] = fieldFlag{field: f, flag: name}
		}
	}
	endFlags := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if endFlags {
			p.position = append(p.position, a)
			continue
		}
		if a == "--" {
			endFlags = true
			continue
		}
		if a == "-h" || a == "--help" {
			p.help = true
			continue
		}
		if a == "-q" {
			p.outOpts.quiet = true
			continue
		}
		if a == "-o" {
			if i+1 >= len(args) {
				return nil, exitErr(exitUsage, errors.New("-o needs a value (json|jsonl|table|yaml)"))
			}
			i++
			if !validOutputFormat(args[i]) {
				return nil, exitErr(exitUsage, fmt.Errorf("invalid output format %q: use json, jsonl, table, or yaml", args[i]))
			}
			p.outOpts.format = strings.ToLower(args[i])
			p.jsonOut = p.outOpts.format == "json"
			continue
		}
		if !strings.HasPrefix(a, "--") {
			p.position = append(p.position, a)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		switch name {
		case "yes", "json", "dry-run", "quiet", "all":
			b := true
			if hasVal {
				parsed, err := parseBoolFlag(val)
				if err != nil {
					return nil, exitErr(exitUsage, fmt.Errorf("--%s takes true or false", name))
				}
				b = parsed
			}
			switch name {
			case "yes":
				p.yes = b
			case "json":
				p.jsonOut = b
				if b && p.outOpts.format == "" {
					p.outOpts.format = "json"
				}
			case "dry-run":
				p.dryRun = b
			case "quiet":
				p.outOpts.quiet = b
			case "all":
				p.outOpts.all = b
			}
			continue
		case "output":
			if !hasVal {
				if i+1 >= len(args) {
					return nil, exitErr(exitUsage, errors.New("--output needs a value (json|jsonl|table|yaml)"))
				}
				i++
				val = args[i]
			}
			if !validOutputFormat(val) {
				return nil, exitErr(exitUsage, fmt.Errorf("invalid output format %q: use json, jsonl, table, or yaml", val))
			}
			p.outOpts.format = strings.ToLower(val)
			p.jsonOut = p.outOpts.format == "json"
			continue
		case "fields":
			if !hasVal {
				if i+1 >= len(args) {
					return nil, exitErr(exitUsage, errors.New("--fields needs a comma-separated list"))
				}
				i++
				val = args[i]
			}
			p.outOpts.fields = parseFieldsCSV(val)
			continue
		case "max-pages":
			if !hasVal {
				if i+1 >= len(args) {
					return nil, exitErr(exitUsage, errors.New("--max-pages needs an integer"))
				}
				i++
				val = args[i]
			}
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 || n > 500 {
				return nil, exitErr(exitUsage, errors.New("--max-pages must be between 1 and 500"))
			}
			p.outOpts.maxPages = n
			continue
		case "project", "profile":
			if !hasVal {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return nil, exitErr(exitUsage, fmt.Errorf("--%s needs a value", name))
				}
				i++
				val = args[i]
			}
			if name == "project" {
				p.project = val
			} else {
				cliProfileOverride = val
			}
			continue
		case "data", "json-body":
			if !hasVal {
				if i+1 >= len(args) {
					return nil, exitErr(exitUsage, fmt.Errorf("--%s needs a JSON value or - to read stdin", name))
				}
				i++
				val = args[i]
			}
			if val == "-" {
				raw, err := io.ReadAll(io.LimitReader(cliStdin, 4<<20))
				if err != nil {
					return nil, exitErr(exitUsage, fmt.Errorf("read --%s from stdin: %w", name, err))
				}
				val = string(raw)
			}
			var decoded any
			dec := json.NewDecoder(strings.NewReader(val))
			dec.UseNumber()
			if err := dec.Decode(&decoded); err != nil {
				return nil, exitErr(exitUsage, fmt.Errorf("--%s must be valid JSON: %w", name, err))
			}
			p.data = decoded
			p.dataSet = true
			continue
		}
		ff, ok := p.flags[name]
		if !ok {
			return nil, exitErr(exitUsage, fmt.Errorf("unknown flag --%s for %s; pass --help after the command for usage", name, op.ID))
		}
		f := ff.field
		if f.Schema.Type == "boolean" {
			b := true
			if hasVal {
				parsed, err := parseBoolFlag(val)
				if err != nil {
					return nil, exitErr(exitUsage, fmt.Errorf("--%s takes true or false", name))
				}
				b = parsed
			} else if i+1 < len(args) && (args[i+1] == "true" || args[i+1] == "false") {
				i++
				parsed, _ := parseBoolFlag(args[i])
				b = parsed
			}
			p.values[fieldKey(f)] = b
			p.raw[fieldKey(f)] = strconv.FormatBool(b)
			continue
		}
		if !hasVal {
			if i+1 >= len(args) {
				return nil, exitErr(exitUsage, fmt.Errorf("--%s needs a value", name))
			}
			i++
			val = args[i]
		}
		existing, had := p.values[fieldKey(f)]
		v, err := parseFlagValue(f, val, had, existing)
		if err != nil {
			return nil, exitErr(exitUsage, fmt.Errorf("--%s: %w", name, err))
		}
		p.values[fieldKey(f)] = v
		if f.In == "header" {
			p.raw[fieldKey(f)] = fmt.Sprint(v)
		}
	}
	// Positional arguments fill path parameters that were not passed by flag.
	if len(p.position) > 0 {
		missing := make([]surface.Field, 0, len(op.PathParams))
		for _, f := range op.PathParams {
			if _, ok := p.values[fieldKey(f)]; !ok {
				missing = append(missing, f)
			}
		}
		if len(p.position) != len(missing) {
			if len(op.PathParams) == 0 {
				return nil, exitErr(exitUsage, fmt.Errorf("unexpected argument %q for %s; run `herald %s --help`", p.position[0], op.ID, opFlagHint(op)))
			}
			return nil, exitErr(exitUsage, fmt.Errorf("expected %d positional path argument(s) for %s, got %d", len(missing), op.ID, len(p.position)))
		}
		for i, f := range missing {
			v, err := parseFlagValue(f, p.position[i], false, nil)
			if err != nil {
				return nil, exitErr(exitUsage, fmt.Errorf("argument %s: %w", f.Name, err))
			}
			p.values[fieldKey(f)] = v
		}
	}
	return p, nil
}

func fieldKey(f surface.Field) string { return f.In + ":" + f.RawName }

func flagAliases(f surface.Field) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, raw := range []string{f.Name, f.RawName} {
		name := toKebab(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func toKebab(s string) string {
	var b strings.Builder
	prevLower := false
	for _, r := range s {
		if r == '_' || r == '-' || r == ' ' {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
			prevLower = false
			continue
		}
		if unicode.IsUpper(r) && prevLower {
			if !strings.HasSuffix(b.String(), "-") {
				b.WriteByte('-')
			}
		}
		b.WriteRune(unicode.ToLower(r))
		prevLower = unicode.IsLower(r) || unicode.IsDigit(r)
	}
	return strings.Trim(b.String(), "-")
}

func opFlagHint(op *surface.Operation) string { return op.ID }

func parseBoolFlag(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes":
		return true, nil
	case "false", "0", "no":
		return false, nil
	}
	return false, errors.New("not a boolean")
}

func parseFlagValue(f surface.Field, val string, had bool, existing any) (any, error) {
	switch f.Schema.Type {
	case "integer":
		n, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
		if err != nil {
			return nil, errors.New("must be an integer")
		}
		if f.Schema.Minimum != nil && float64(n) < *f.Schema.Minimum {
			return nil, fmt.Errorf("must be at least %v", *f.Schema.Minimum)
		}
		if f.Schema.Maximum != nil && float64(n) > *f.Schema.Maximum {
			return nil, fmt.Errorf("must be at most %v", *f.Schema.Maximum)
		}
		return n, nil
	case "number":
		fl, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
		if err != nil {
			return nil, errors.New("must be a number")
		}
		return fl, nil
	case "array":
		var items []any
		trimmed := strings.TrimSpace(val)
		if strings.HasPrefix(trimmed, "[") {
			dec := json.NewDecoder(strings.NewReader(trimmed))
			dec.UseNumber()
			var arr []any
			if err := dec.Decode(&arr); err != nil {
				return nil, errors.New("must be a JSON array")
			}
			items = arr
		} else if f.Schema.Items != nil && f.Schema.Items.Type == "string" {
			for _, part := range strings.Split(val, ",") {
				if part = strings.TrimSpace(part); part != "" {
					items = append(items, part)
				}
			}
		} else {
			items = []any{val}
		}
		if had {
			if arr, ok := existing.([]any); ok {
				items = append(arr, items...)
			}
		}
		return items, nil
	case "object":
		dec := json.NewDecoder(strings.NewReader(val))
		dec.UseNumber()
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			return nil, errors.New("must be a JSON object")
		}
		return obj, nil
	default:
		if len(f.Schema.Enum) > 0 {
			found := false
			for _, e := range f.Schema.Enum {
				if val == e {
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("must be one of %s", strings.Join(f.Schema.Enum, ", "))
			}
		}
		return val, nil
	}
}

func runGenericPlan(ctx context.Context, c apiClient, op *surface.Operation, p *parsedFlags, stdout io.Writer) error {
	path := op.Path
	for _, f := range op.PathParams {
		v, ok := p.values[fieldKey(f)]
		if !ok || v == nil || fmt.Sprint(v) == "" {
			return exitErr(exitUsage, fmt.Errorf("%s requires %s; usage: herald %s", op.ID, f.Name, genericUsage(op)))
		}
		path = strings.ReplaceAll(path, "{"+f.RawName+"}", url.PathEscape(fmt.Sprint(v)))
	}
	query := url.Values{}
	for _, f := range op.QueryParams {
		v, ok := p.values[fieldKey(f)]
		if !ok || v == nil {
			if f.Required {
				return exitErr(exitUsage, fmt.Errorf("%s requires --%s", op.ID, toKebab(f.RawName)))
			}
			continue
		}
		addQueryValue(query, f.RawName, v)
	}
	if query.Get("limit") == "" {
		for _, f := range op.QueryParams {
			if f.RawName == "limit" {
				query.Set("limit", "25")
				break
			}
		}
	}
	extra := map[string]string{}
	for _, f := range op.HeaderParams {
		if v, ok := p.raw[fieldKey(f)]; ok && v != "" {
			extra[f.RawName] = v
		}
	}
	var payload any
	if op.HasBody {
		body := map[string]any{}
		for _, f := range op.BodyFields {
			v, ok := p.values[fieldKey(f)]
			if !ok || v == nil {
				continue
			}
			body[f.RawName] = v
		}
		if p.dataSet {
			if m, ok := p.data.(map[string]any); ok {
				for k, v := range m {
					body[k] = v
				}
			} else if op.BodyFreeform {
				payload = p.data
			} else {
				return exitErr(exitUsage, errors.New("--data must be a JSON object for this operation"))
			}
		}
		for _, f := range op.BodyFields {
			if !f.Required {
				continue
			}
			v, ok := body[f.RawName]
			if !ok || isEmptyCLIValue(v) {
				return exitErr(exitUsage, fmt.Errorf("%s requires --%s", op.ID, toKebab(f.RawName)))
			}
		}
		if len(body) > 0 && payload == nil {
			payload = body
		}
	}
	if op.Method == http.MethodPost && extra["Idempotency-Key"] == "" {
		for _, f := range op.HeaderParams {
			if strings.EqualFold(f.RawName, "Idempotency-Key") {
				extra["Idempotency-Key"] = newCLIIdempotencyKey()
				break
			}
		}
	}
	// --dry-run: operations that accept a server-side dry_run field execute
	// that safe preview; everything else prints a client-side preview.
	apiDryRun := false
	if p.dryRun && op.HasBody {
		for _, f := range op.BodyFields {
			if f.RawName == "dry_run" && f.Schema.Type == "boolean" {
				m, ok := payload.(map[string]any)
				if !ok {
					m = map[string]any{}
					payload = m
				}
				m["dry_run"] = true
				apiDryRun = true
				break
			}
		}
	}
	if p.dryRun && !apiDryRun {
		preview := map[string]any{
			"dry_run": true, "executed": false, "method": op.Method, "path": path,
			"query": queryMap(query), "body": sanitizeCLIPreview(payload),
		}
		return printCLIPreview(stdout, p.jsonOut, preview)
	}
	if surface.IsRisky(op) && !p.yes && !(p.dryRun && apiDryRun) {
		return exitErr(exitUsage, fmt.Errorf("%s is %s; review with `herald %s --dry-run`, then re-run with --yes", op.ID, riskLabel(op), genericUsage(op)))
	}
	if op.ID == "getInboundRaw" {
		return cliRawInbound(ctx, c, path, query, p.jsonOut, stdout)
	}
	var rdr io.Reader
	if payload != nil {
		raw, _ := json.Marshal(payload)
		rdr = bytes.NewReader(raw)
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, op.Method, u, rdr)
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := c.open(req)
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		base := failBody(body)
		return exitErr(statusExitCode(resp.StatusCode), fmt.Errorf("%v (HTTP %d)", base, resp.StatusCode))
	}
	if streamOnlyOps[op.ID] || isStreamContentType(resp.Header.Get("Content-Type")) {
		return writeCLIStream(stdout, p.jsonOut, resp)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return exitErr(exitGeneral, err)
	}
	if p.outOpts.all && op.Method == http.MethodGet {
		body, err = fetchRemainingPages(ctx, c, path, query, extra, body, p.outOpts.maxPages)
		if err != nil {
			return err
		}
	}
	if p.outOpts.format != "" || len(p.outOpts.fields) > 0 || p.outOpts.quiet {
		// Preserve exact raw API JSON bytes when plain --json is used without projection.
		if p.outOpts.format == "json" && len(p.outOpts.fields) == 0 && !p.outOpts.quiet {
			return printGenericResult(stdout, true, body, resp.StatusCode, op)
		}
		trimmed := strings.TrimSpace(string(body))
		if trimmed == "" {
			fmt.Fprintln(stdout, "{}")
			return nil
		}
		v, decErr := parseJSONBody([]byte(trimmed))
		if decErr != nil {
			fmt.Fprintln(stdout, trimmed)
			return nil
		}
		if err := writeFormattedOutput(stdout, v, p.outOpts); err != nil {
			return exitErr(exitGeneral, err)
		}
		return nil
	}
	return printGenericResult(stdout, p.jsonOut, body, resp.StatusCode, op)
}

func fetchRemainingPages(ctx context.Context, c apiClient, path string, baseQuery url.Values, extra map[string]string, firstBody []byte, maxPages int) ([]byte, error) {
	v, err := parseJSONBody(firstBody)
	if err != nil {
		return firstBody, nil
	}
	root, ok := v.(map[string]any)
	if !ok {
		return firstBody, nil
	}
	items, ok := root["data"].([]any)
	if !ok {
		return firstBody, nil
	}
	cursor, _ := root["next_cursor"].(string)
	pages := 1
	for cursor != "" && pages < maxPages {
		pages++
		q := make(url.Values, len(baseQuery)+1)
		for k, vals := range baseQuery {
			q[k] = append([]string(nil), vals...)
		}
		q.Set("cursor", cursor)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+"?"+q.Encode(), nil)
		if err != nil {
			return nil, exitErr(exitGeneral, err)
		}
		for k, val := range extra {
			req.Header.Set(k, val)
		}
		resp, err := c.open(req)
		if err != nil {
			return nil, exitErr(exitGeneral, err)
		}
		pageBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, exitErr(exitGeneral, readErr)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, exitErr(statusExitCode(resp.StatusCode), fmt.Errorf("%v (HTTP %d)", failBody(pageBody), resp.StatusCode))
		}
		pv, err := parseJSONBody(pageBody)
		if err != nil {
			break
		}
		pm, ok := pv.(map[string]any)
		if !ok {
			break
		}
		if more, ok := pm["data"].([]any); ok {
			items = append(items, more...)
		}
		cursor, _ = pm["next_cursor"].(string)
	}
	root["data"] = items
	if cursor == "" {
		delete(root, "next_cursor")
	} else {
		root["next_cursor"] = cursor
	}
	merged, err := json.Marshal(root)
	if err != nil {
		return firstBody, nil
	}
	return merged, nil
}

var streamOnlyOps = map[string]bool{
	"getEmailAttachment":     true,
	"getInboundAttachment":   true,
	"getVoiceCallRecording":  true,
	"exportAuditLog":         true,
	"exportInstanceAuditLog": true,
}

func isStreamContentType(ct string) bool {
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return false
	}
	media, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return !strings.HasPrefix(strings.ToLower(ct), "application/json")
	}
	media = strings.ToLower(media)
	switch {
	case media == "application/json" || strings.HasSuffix(media, "+json"):
		return false
	case media == "text/plain", media == "text/html", media == "application/xml", strings.HasSuffix(media, "+xml"):
		// Preserve the existing text/JSON handling path for plain-text
		// payloads that may still be JSON (for example a tiny test server
		// sniffing text/plain); binary and tabular streams below are explicit.
		return false
	default:
		return true
	}
}

func writeCLIStream(stdout io.Writer, jsonOut bool, resp *http.Response) error {
	if !jsonOut {
		_, err := io.Copy(stdout, resp.Body)
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		return nil
	}
	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	fields := [][2]any{{"content_type", ct}}
	if ct != "" {
		if media, params, err := mime.ParseMediaType(ct); err == nil {
			fields = append(fields, [2]any{"media_type", media})
			if cs := params["charset"]; cs != "" {
				fields = append(fields, [2]any{"charset", cs})
			}
		}
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if fn := params["filename"]; fn != "" {
				fields = append(fields, [2]any{"filename", fn})
			}
		}
	}
	if _, err := io.WriteString(stdout, "{"); err != nil {
		return exitErr(exitGeneral, err)
	}
	first := true
	for _, f := range fields {
		if !first {
			if _, err := io.WriteString(stdout, ","); err != nil {
				return exitErr(exitGeneral, err)
			}
		}
		first = false
		key, err := json.Marshal(f[0])
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		val, err := json.Marshal(f[1])
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		if _, err := stdout.Write(append(append(key, ':'), val...)); err != nil {
			return exitErr(exitGeneral, err)
		}
	}
	if _, err := io.WriteString(stdout, `,"content_base64":"`); err != nil {
		return exitErr(exitGeneral, err)
	}
	enc := base64.NewEncoder(base64.StdEncoding, stdout)
	n, copyErr := io.Copy(enc, resp.Body)
	closeErr := enc.Close()
	if copyErr != nil {
		return exitErr(exitGeneral, copyErr)
	}
	if closeErr != nil {
		return exitErr(exitGeneral, closeErr)
	}
	if _, err := fmt.Fprintf(stdout, `","bytes":%d}
`, n); err != nil {
		return exitErr(exitGeneral, err)
	}
	return nil
}

func statusExitCode(status int) int {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return exitAuth
	case http.StatusNotFound:
		return exitNotFound
	case http.StatusConflict:
		return exitConflict
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return exitUsage
	default:
		return exitGeneral
	}
}

func riskLabel(op *surface.Operation) string {
	if surface.IsDestructive(op) {
		return "destructive"
	}
	return "a risky action that can send to real recipients, spend money, or trigger outbound traffic"
}

func isEmptyCLIValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

func addQueryValue(q url.Values, name string, v any) {
	switch t := v.(type) {
	case []any:
		for _, el := range t {
			q.Add(name, fmt.Sprint(el))
		}
	case []string:
		for _, el := range t {
			q.Add(name, el)
		}
	default:
		q.Set(name, fmt.Sprint(v))
	}
}

func queryMap(q url.Values) map[string]any {
	out := map[string]any{}
	for k, vals := range q {
		if len(vals) == 1 {
			out[k] = vals[0]
		} else {
			out[k] = vals
		}
	}
	return out
}

func newCLIIdempotencyKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("cli-%d", len(cliProfileOverride)*1000+1234567)
	}
	return "cli-" + hex.EncodeToString(b[:])
}

var previewSensitive = map[string]bool{
	"key": true, "token": true, "secret": true, "password": true, "credentials": true,
	"signing_secret": true, "client_secret": true, "secret_access_key": true, "private_key": true,
	"authorization": true, "cookie": true, "operator_token": true,
}

func sanitizeCLIPreview(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			lk := strings.ToLower(k)
			if previewSensitive[lk] || strings.HasSuffix(lk, "_secret") || strings.HasSuffix(lk, "_token") {
				out[k] = "[redacted]"
				continue
			}
			out[k] = sanitizeCLIPreview(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, el := range t {
			out[i] = sanitizeCLIPreview(el)
		}
		return out
	default:
		return v
	}
}

func printCLIPreview(stdout io.Writer, jsonOut bool, preview map[string]any) error {
	if jsonOut {
		raw, _ := json.Marshal(preview)
		fmt.Fprintln(stdout, string(raw))
		return nil
	}
	fmt.Fprintf(stdout, "dry run: would %s %s", preview["method"], preview["path"])
	if q, ok := preview["query"].(map[string]any); ok && len(q) > 0 {
		keys := make([]string, 0, len(q))
		for k := range q {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+fmt.Sprint(q[k]))
		}
		fmt.Fprintf(stdout, "?%s", strings.Join(parts, "&"))
	}
	fmt.Fprintln(stdout, " (not executed)")
	if body, ok := preview["body"]; ok && body != nil {
		raw, _ := json.MarshalIndent(body, "", "  ")
		fmt.Fprintln(stdout, string(raw))
	}
	return nil
}

func printGenericResult(stdout io.Writer, jsonOut bool, body []byte, status int, op *surface.Operation) error {
	trimmed := strings.TrimSpace(string(body))
	if jsonOut {
		if trimmed == "" {
			fmt.Fprintln(stdout, "{}")
			return nil
		}
		fmt.Fprintln(stdout, trimmed)
		return nil
	}
	if trimmed == "" {
		if op.Method == http.MethodDelete {
			fmt.Fprintln(stdout, "ok")
		} else {
			fmt.Fprintf(stdout, "ok (HTTP %d)\n", status)
		}
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		fmt.Fprintln(stdout, trimmed)
		return nil
	}
	switch m := v.(type) {
	case map[string]any:
		if _, ok := m["matched"]; ok {
			if _, hasReplayed := m["replayed"]; hasReplayed {
				line := fmt.Sprintf("matched=%v replayed=%v truncated=%v", m["matched"], m["replayed"], m["truncated"])
				if m["dry_run"] == true {
					line += " (dry run)"
				}
				fmt.Fprintln(stdout, line)
				return nil
			}
		}
		if data, ok := m["data"].([]any); ok {
			if len(data) == 0 {
				fmt.Fprintln(stdout, "(no items)")
			}
			for _, item := range data {
				if row, ok := item.(map[string]any); ok {
					fmt.Fprintln(stdout, formatListRow(row))
				} else {
					fmt.Fprintln(stdout, fmt.Sprint(item))
				}
			}
			if next, ok := m["next_cursor"].(string); ok && next != "" {
				fmt.Fprintf(stdout, "next_cursor=%s\n", next)
			}
			return nil
		}
		id, _ := m["id"].(string)
		st, _ := m["status"].(string)
		switch {
		case id != "" && st != "":
			fmt.Fprintf(stdout, "%s %s\n", id, st)
			return nil
		case id != "":
			fmt.Fprintf(stdout, "%s\n", id)
			return nil
		case st != "":
			fmt.Fprintf(stdout, "status %s\n", st)
			return nil
		}
	}
	raw, _ := json.MarshalIndent(v, "", "  ")
	fmt.Fprintln(stdout, string(raw))
	return nil
}

func formatListRow(row map[string]any) string {
	keys := []string{"id", "type", "name", "status", "email", "domain", "subject", "created_at"}
	parts := []string{}
	for _, k := range keys {
		if v, ok := row[k]; ok && v != nil && fmt.Sprint(v) != "" {
			parts = append(parts, fmt.Sprint(v))
		}
	}
	if len(parts) == 0 {
		raw, _ := json.Marshal(row)
		return string(raw)
	}
	return strings.Join(parts, "\t")
}

func cliRawInbound(ctx context.Context, c apiClient, path string, query url.Values, jsonOut bool, stdout io.Writer) error {
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("X-Herald-Client", "herald-cli/"+version)
	if c.project != "" {
		req.Header.Set("Herald-Project", c.project)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return exitErr(exitGeneral, fmt.Errorf("%s %s: %w (is herald serving at %s?)", req.Method, req.URL.Path, err, c.base))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return exitErr(statusExitCode(resp.StatusCode), failBody(body))
	}
	if jsonOut {
		const maxRawResponse = 64 << 20
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxRawResponse+1))
		if err != nil {
			return exitErr(exitGeneral, err)
		}
		if len(body) > maxRawResponse {
			return exitErr(exitGeneral, fmt.Errorf("response exceeds %d bytes", maxRawResponse))
		}
		parts := strings.Split(strings.Trim(path, "/"), "/")
		id := ""
		if len(parts) >= 3 {
			id = parts[len(parts)-2]
		}
		raw, _ := json.Marshal(map[string]any{"id": id, "raw_base64": base64.StdEncoding.EncodeToString(body)})
		_, err = fmt.Fprintln(stdout, string(raw))
		return err
	}
	_, err = io.Copy(stdout, resp.Body)
	return err
}

func genericUsage(op *surface.Operation) string {
	idx, cov := surfaceCommands()
	if idx == nil || cov == nil {
		return op.ID
	}
	for _, cmd := range idx.Commands {
		if cmd.OpID == op.ID {
			return cmd.Text
		}
	}
	return op.ID
}

func surfaceCommands() (*surface.CommandIndex, *surface.CoverageTable) {
	spec, err := surface.Load()
	if err != nil {
		return nil, nil
	}
	cov, err := surface.Coverage()
	if err != nil {
		return nil, nil
	}
	return surface.BuildCommands(spec, cov), cov
}

func printCommandHelp(stdout io.Writer, cmd surface.Command, p *parsedFlags) {
	op := cmd.Op
	fmt.Fprintf(stdout, "usage: herald %s", cmd.Text)
	for _, f := range op.PathParams {
		fmt.Fprintf(stdout, " <%s>", f.Name)
	}
	fmt.Fprintln(stdout)
	fmt.Fprintf(stdout, "%s %s - %s (x-herald-since %s)\n", op.Method, op.Path, op.Summary, op.Since)
	if op.Description != "" {
		desc := op.Description
		if i := strings.Index(desc, "\n\n"); i > 0 {
			desc = desc[:i]
		}
		fmt.Fprintln(stdout, strings.TrimSpace(desc))
	}
	seen := map[string]bool{}
	printField := func(f surface.Field) {
		flag := toKebab(f.Name)
		if flag == "" || seen[f.In+":"+flag] {
			return
		}
		seen[f.In+":"+flag] = true
		req := ""
		if f.Required {
			req = " (required)"
		}
		typ := f.Schema.Type
		if len(f.Schema.Enum) > 0 {
			typ = strings.Join(f.Schema.Enum, "|")
		}
		if typ == "" {
			typ = "value"
		}
		fmt.Fprintf(stdout, "  --%s <%s>%s\t%s\n", flag, typ, req, strings.TrimSpace(f.Description))
	}
	for _, group := range [][]surface.Field{op.PathParams, op.QueryParams, op.HeaderParams, op.BodyFields} {
		for _, f := range group {
			printField(f)
		}
	}
	fmt.Fprintln(stdout, "  --project <slug>      project header override")
	fmt.Fprintln(stdout, "  --json                print raw API JSON")
	fmt.Fprintln(stdout, "  --output, -o <fmt>    json, jsonl, table, or yaml")
	fmt.Fprintln(stdout, "  --fields <a,b.c>      project comma-separated dot-path fields")
	fmt.Fprintln(stdout, "  --quiet, -q           print IDs only")
	fmt.Fprintln(stdout, "  --all                 follow next_cursor pagination (up to --max-pages, default 20)")
	if surface.IsRisky(op) {
		fmt.Fprintln(stdout, "  --yes                 confirm this destructive/risky action")
		fmt.Fprintln(stdout, "  --dry-run             show a preview without executing")
	} else if surface.IsMutating(op) {
		fmt.Fprintln(stdout, "  --dry-run             show the request without executing")
	}
}

func parseJSONBody(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	err := dec.Decode(&v)
	return v, err
}
