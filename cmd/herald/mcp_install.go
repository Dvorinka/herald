package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/Dvorinka/herald/internal/mcp"
)

// mcpCLI handles `herald mcp install <client>` and `herald mcp serve`.
func mcpCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	if helpFlagRequested(args) {
		return printCLIHelp(args, stdout)
	}
	if len(args) == 0 {
		return exitErr(exitUsage, errors.New("usage: herald mcp install <claude|codex|cursor|opencode|vscode> | herald mcp serve"))
	}
	switch args[0] {
	case "install":
		return mcpInstallCLI(args[1:], getenv, stdout)
	case "serve":
		if len(args) > 1 {
			return exitErr(exitUsage, errors.New("usage: herald mcp serve"))
		}
		base, token, project, _, err := resolveConnection(getenv)
		if err != nil {
			return err
		}
		maxRaw := int64(mcp.DefaultMaxRawBytes)
		if raw := strings.TrimSpace(getenv("HERALD_MCP_MAX_RAW_BYTES")); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				return exitErr(exitUsage, fmt.Errorf("HERALD_MCP_MAX_RAW_BYTES %q must be a positive integer byte count", raw))
			}
			maxRaw = n
		}
		client := mcp.NewClient(mcp.Config{
			BaseURL: base, APIKey: token, Project: project, MaxRawBytes: maxRaw,
			UIBaseURL: strings.TrimRight(strings.TrimSpace(getenv("HERALD_UI_URL")), "/"), ClientName: "herald-mcp/stdio",
		})
		s := &mcp.Server{Client: client, Version: version}
		return s.ServeStdio(ctx, cliStdin, stdout)
	default:
		return exitErr(exitUsage, fmt.Errorf("unknown mcp command %q; usage: herald mcp install <claude|codex|cursor|opencode|vscode> | herald mcp serve", args[0]))
	}
}

type mcpClientSpec struct {
	name  string
	style string // json-mcpServers | json-servers | json-opencode | toml
}

func mcpClient(name string) (mcpClientSpec, bool) {
	switch strings.ToLower(name) {
	case "claude", "claude-code", "claude_code":
		return mcpClientSpec{name: "claude", style: "json-mcpServers"}, true
	case "codex":
		return mcpClientSpec{name: "codex", style: "toml"}, true
	case "cursor":
		return mcpClientSpec{name: "cursor", style: "json-mcpServers"}, true
	case "opencode":
		return mcpClientSpec{name: "opencode", style: "json-opencode"}, true
	case "vscode", "vs-code", "code":
		return mcpClientSpec{name: "vscode", style: "json-servers"}, true
	}
	return mcpClientSpec{}, false
}

func mcpClientPath(spec mcpClientSpec, getenv func(string) string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot locate home directory: %w", err)
	}
	switch spec.name {
	case "claude":
		return filepath.Join(home, ".claude.json"), nil
	case "codex":
		return filepath.Join(home, ".codex", "config.toml"), nil
	case "cursor":
		return filepath.Join(home, ".cursor", "mcp.json"), nil
	case "opencode":
		if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
			return filepath.Join(xdg, "opencode", "opencode.json"), nil
		}
		return filepath.Join(home, ".config", "opencode", "opencode.json"), nil
	case "vscode":
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		return filepath.Join(wd, ".vscode", "mcp.json"), nil
	}
	return "", fmt.Errorf("unknown client %q", spec.name)
}

func mcpInstallCLI(args []string, getenv func(string) string, stdout io.Writer) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"mcp", "install"}, args...), stdout)
	}
	args, jsonOut := stripJSONFlag(args)
	var pathOverride, baseOverride, projectOverride string
	dryRun := false
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") {
			positional = append(positional, a)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		switch name {
		case "dry-run", "yes":
			if hasVal {
				b, err := parseBoolFlag(val)
				if err != nil {
					return exitErr(exitUsage, fmt.Errorf("--%s takes true or false", name))
				}
				if name == "dry-run" {
					dryRun = b
				}
			} else if name == "dry-run" {
				dryRun = true
			}
		case "path", "base-url", "profile", "project":
			if !hasVal {
				if i+1 >= len(args) {
					return exitErr(exitUsage, fmt.Errorf("--%s needs a value", name))
				}
				i++
				val = args[i]
			}
			switch name {
			case "path":
				pathOverride = val
			case "base-url":
				baseOverride = val
			case "profile":
				cliProfileOverride = val
			case "project":
				projectOverride = val
			}
		default:
			return exitErr(exitUsage, fmt.Errorf("unknown mcp install flag --%s", name))
		}
	}
	if len(positional) != 1 {
		return exitErr(exitUsage, errors.New("usage: herald mcp install <claude|codex|cursor|opencode|vscode> [--path FILE] [--base-url URL] [--profile NAME] [--project SLUG] [--dry-run] [--json]"))
	}
	spec, ok := mcpClient(positional[0])
	if !ok {
		return exitErr(exitUsage, fmt.Errorf("unsupported MCP client %q; choose claude, codex, cursor, opencode or vscode", positional[0]))
	}
	base, token, project, _, err := resolveConnection(getenv)
	if err != nil {
		return err
	}
	if baseOverride != "" {
		base, err = validHTTPBase(baseOverride)
		if err != nil {
			return exitErr(exitUsage, err)
		}
	}
	if projectOverride != "" {
		project = projectOverride
	}
	path := pathOverride
	if path == "" {
		path, err = mcpClientPath(spec, getenv)
		if err != nil {
			return exitErr(exitUsage, err)
		}
	}
	oldRaw, readErr := os.ReadFile(path)
	exists := readErr == nil
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return exitErr(exitGeneral, fmt.Errorf("read %s: %w", path, readErr))
	}
	ent := map[string]string{"HERALD_API_KEY": token, "HERALD_BASE_URL": base}
	if project != "" {
		ent["HERALD_PROJECT"] = project
	}
	newRaw, err := mergeMCPClientConfig(spec, oldRaw, exists, ent)
	if err != nil {
		return exitErr(exitUsage, fmt.Errorf("%s: %w", path, err))
	}
	changed := !exists || !bytes.Equal(oldRaw, newRaw)
	diff := maskedDiff(path, maskConfigText(spec, oldRaw, token), maskConfigText(spec, newRaw, token), token)
	written := false
	if changed && !dryRun {
		if err := writeFileAtomic(path, newRaw, 0o600); err != nil {
			return exitErr(exitGeneral, fmt.Errorf("write %s: %w", path, err))
		}
		written = true
	}
	if jsonOut {
		raw, _ := json.Marshal(map[string]any{
			"client": spec.name, "path": path, "changed": changed, "dry_run": dryRun, "written": written,
			"diff": diff,
		})
		fmt.Fprintln(stdout, string(raw))
		return nil
	}
	if changed {
		for _, line := range diff {
			fmt.Fprintln(stdout, line)
		}
	} else {
		fmt.Fprintf(stdout, "no changes: %s already configures herald with these values\n", path)
	}
	switch {
	case dryRun:
		fmt.Fprintln(stdout, "(dry run; not written)")
	case written:
		fmt.Fprintf(stdout, "wrote %s (existing settings preserved, file mode 0600)\n", path)
	}
	return nil
}

func mergeMCPClientConfig(spec mcpClientSpec, old []byte, exists bool, env map[string]string) ([]byte, error) {
	trimmed := bytes.TrimSpace(old)
	if spec.style == "toml" {
		var root map[string]any
		if exists && len(trimmed) > 0 {
			if err := toml.Unmarshal(old, &root); err != nil {
				return nil, fmt.Errorf("existing TOML config is invalid: %w", err)
			}
		}
		if root == nil {
			root = map[string]any{}
		}
		servers, _ := root["mcp_servers"].(map[string]any)
		if servers == nil {
			servers = map[string]any{}
		}
		servers["herald"] = map[string]any{
			"command": "herald",
			"args":    []string{"mcp", "serve"},
			"env":     env,
		}
		root["mcp_servers"] = servers
		out, err := toml.Marshal(root)
		if err != nil {
			return nil, err
		}
		if !bytes.HasSuffix(out, []byte("\n")) {
			out = append(out, '\n')
		}
		return out, nil
	}
	var root map[string]any
	if exists && len(trimmed) > 0 {
		if err := json.Unmarshal(old, &root); err != nil {
			return nil, fmt.Errorf("existing JSON config is invalid: %w", err)
		}
	}
	if root == nil {
		root = map[string]any{}
	}
	switch spec.style {
	case "json-opencode":
		mcpSection, _ := root["mcp"].(map[string]any)
		if mcpSection == nil {
			mcpSection = map[string]any{}
		}
		envAny := map[string]any{}
		for k, v := range env {
			envAny[k] = v
		}
		entry := map[string]any{
			"type":        "local",
			"command":     []any{"herald", "mcp", "serve"},
			"environment": envAny,
			"enabled":     true,
		}
		if prev, ok := mcpSection["herald"].(map[string]any); ok {
			for k, v := range prev {
				if _, exists := entry[k]; !exists {
					entry[k] = v
				}
			}
		}
		mcpSection["herald"] = entry
		root["mcp"] = mcpSection
	case "json-servers":
		servers, _ := root["servers"].(map[string]any)
		if servers == nil {
			servers = map[string]any{}
		}
		// VS Code workspace configs are routinely committed to git. Never
		// write the API key into .vscode/mcp.json: reference a password
		// prompt input instead so VS Code asks once and stores it in its
		// own secret storage.
		envAny := map[string]any{}
		for k, v := range env {
			if k == "HERALD_API_KEY" {
				envAny[k] = "${input:herald-api-key}"
				continue
			}
			envAny[k] = v
		}
		inputs, _ := root["inputs"].([]any)
		hasInput := false
		for _, in := range inputs {
			if m, ok := in.(map[string]any); ok && m["id"] == "herald-api-key" {
				hasInput = true
				break
			}
		}
		if !hasInput {
			inputs = append(inputs, map[string]any{
				"type":        "promptString",
				"id":          "herald-api-key",
				"description": "Herald API key",
				"password":    true,
			})
		}
		root["inputs"] = inputs
		entry := map[string]any{
			"type":    "stdio",
			"command": "herald",
			"args":    []any{"mcp", "serve"},
			"env":     envAny,
		}
		if prev, ok := servers["herald"].(map[string]any); ok {
			for k, v := range prev {
				if _, exists := entry[k]; !exists {
					entry[k] = v
				}
			}
		}
		servers["herald"] = entry
		root["servers"] = servers
	default: // json-mcpServers
		servers, _ := root["mcpServers"].(map[string]any)
		if servers == nil {
			servers = map[string]any{}
		}
		envAny := map[string]any{}
		for k, v := range env {
			envAny[k] = v
		}
		entry := map[string]any{
			"command": "herald",
			"args":    []any{"mcp", "serve"},
			"env":     envAny,
		}
		if prev, ok := servers["herald"].(map[string]any); ok {
			for k, v := range prev {
				if _, exists := entry[k]; !exists {
					entry[k] = v
				}
			}
		}
		servers["herald"] = entry
		root["mcpServers"] = servers
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	out = append(out, '\n')
	return out, nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
		// Keep the existing file mode unless it is more permissive than 0600
		// (the config may now hold a token).
		if st.Mode().Perm()&0o077 == 0 {
			mode = st.Mode().Perm()
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".herald-mcp-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

var (
	tokenLike       = regexp.MustCompile(`hk_(live|test)_[A-Za-z0-9]+`)
	otherSecretLike = regexp.MustCompile(`(?i)(gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|sk-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{20,}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})`)
	bearerLike      = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._-]{8,}`)
	urlUserinfoLike = regexp.MustCompile(`(https?://[^/\s:@]+):([^/\s@]+)@`)
)

const redactedValue = "[redacted]"

func sensitiveConfigKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	if lk == "" {
		return false
	}
	switch lk {
	case "key", "apikey", "api_key", "api-key", "token", "secret", "password", "passwd", "authorization", "auth", "cookie", "credentials", "credential":
		return true
	}
	return strings.HasSuffix(lk, "_secret") || strings.HasSuffix(lk, "_token") || strings.HasSuffix(lk, "_key") ||
		strings.HasSuffix(lk, "_password") || strings.HasSuffix(lk, "_passwd") || strings.HasSuffix(lk, "-token") ||
		strings.HasSuffix(lk, "-key") || strings.HasSuffix(lk, "-secret") || strings.Contains(lk, "secret") ||
		strings.Contains(lk, "token") || strings.Contains(lk, "password") || strings.Contains(lk, "api_key") ||
		strings.Contains(lk, "api-key")
}

func maskSecretText(s, token string) string {
	if token != "" {
		s = strings.ReplaceAll(s, token, redactedValue)
	}
	s = tokenLike.ReplaceAllString(s, "hk_$1_[redacted]")
	s = urlUserinfoLike.ReplaceAllString(s, "$1:"+redactedValue+"@")
	s = bearerLike.ReplaceAllString(s, "Bearer "+redactedValue)
	return otherSecretLike.ReplaceAllString(s, redactedValue)
}

func maskConfigText(spec mcpClientSpec, raw []byte, token string) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var root map[string]any
	if spec.style == "toml" {
		if err := toml.Unmarshal(raw, &root); err != nil {
			return maskSecretText(string(raw), token)
		}
	} else if err := json.Unmarshal(raw, &root); err != nil {
		return maskSecretText(string(raw), token)
	}
	root = maskConfigValue(root, token).(map[string]any)
	if spec.style == "toml" {
		out, err := toml.Marshal(root)
		if err != nil {
			return maskSecretText(string(raw), token)
		}
		if !bytes.HasSuffix(out, []byte("\n")) {
			out = append(out, '\n')
		}
		return string(out)
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return maskSecretText(string(raw), token)
	}
	return string(append(out, '\n'))
}

func maskConfigValue(v any, token string) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if sensitiveConfigKey(k) && val != nil {
				out[k] = redactedValue
				continue
			}
			out[k] = maskConfigValue(val, token)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, el := range t {
			out[i] = maskConfigValue(el, token)
		}
		return out
	case string:
		return maskSecretText(t, token)
	default:
		return v
	}
}

func maskedDiff(path, oldText, newText, token string) []string {
	lines := []string{"--- " + path + " (before)", "+++ " + path + " (after)"}
	oldLines := map[string]int{}
	for _, l := range strings.Split(strings.TrimRight(oldText, "\n"), "\n") {
		if l != "" {
			oldLines[l]++
		}
	}
	newLines := map[string]int{}
	for _, l := range strings.Split(strings.TrimRight(newText, "\n"), "\n") {
		if l != "" {
			newLines[l]++
		}
	}
	printedOld := map[string]bool{}
	for _, l := range strings.Split(strings.TrimRight(oldText, "\n"), "\n") {
		if oldLines[l] > newLines[l] && !printedOld[l] {
			printedOld[l] = true
			lines = append(lines, "-"+maskSecretText(l, token))
		}
	}
	printedNew := map[string]bool{}
	for _, l := range strings.Split(strings.TrimRight(newText, "\n"), "\n") {
		if newLines[l] > oldLines[l] && !printedNew[l] {
			printedNew[l] = true
			lines = append(lines, "+"+maskSecretText(l, token))
		}
	}
	if len(lines) == 2 {
		// Same lines reordered: show a compact diff marker with masked content.
		lines = append(lines, "+"+maskSecretText(strings.Split(strings.TrimRight(newText, "\n"), "\n")[0], token))
	}
	return lines
}
