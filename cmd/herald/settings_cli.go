package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Dvorinka/herald/internal/settings"
)

// settingsCLI handles `herald settings list|get|set|unset|sync|diff|schema`.
// It returns handled=false for project-settings sub-nouns (`retention`,
// `alerts`, `tracking`, `campaigns`, `limits`, `security`) so runGenericCLI
// dispatches them normally.
func settingsCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, client *http.Client) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	sub := args[0]
	switch sub {
	case "list", "get", "set", "unset", "sync", "diff", "schema":
	default:
		return false, nil
	}
	rest, jsonOut := stripJSONFlag(args[1:])
	rest, yes := stripBoolFlag(rest, "--yes", "-y")
	rest, dryRun := stripBoolFlag(rest, "--dry-run")
	rest, useStdin := stripBoolFlag(rest, "--stdin")

	c, err := cliClient(getenv, client, "")
	if err != nil {
		return true, err
	}
	doJSON := func(method, path string, payload any, out any) error {
		body, code, err := apiCall(ctx, c, method, path, nil, payload, nil)
		if err != nil {
			return err
		}
		if code >= 400 {
			exitCode := exitGeneral
			if code == http.StatusBadRequest {
				exitCode = exitUsage
			}
			return exitErr(exitCode, apiErrorMessage(body, code))
		}
		if out != nil && len(body) > 0 {
			return json.Unmarshal(body, out)
		}
		return nil
	}
	switch sub {
	case "schema":
		var out map[string]any
		if err := doJSON(http.MethodGet, "/v1/settings/schema", nil, &out); err != nil {
			return true, err
		}
		if jsonOut {
			return true, json.NewEncoder(stdout).Encode(out)
		}
		for _, e := range settings.Registry() {
			flags := ""
			if e.BootstrapOnly {
				flags += " [bootstrap]"
			}
			if e.Secret {
				flags += " [secret]"
			}
			if e.HotReloadable {
				flags += " [hot]"
			}
			fmt.Fprintf(stdout, "%-32s %-38s %-10s%s\n", e.Key, e.EnvVar, e.Type, flags)
		}
		return true, nil

	case "list", "diff":
		f, err := parseFlags(rest)
		if err != nil {
			return true, exitErr(exitUsage, err)
		}
		var out struct {
			Settings        []settings.ResolvedEntry `json:"settings"`
			EnvSync         settings.SyncResult      `json:"env_sync"`
			RestartRequired bool                     `json:"restart_required"`
		}
		if err := doJSON(http.MethodGet, "/v1/settings/instance", nil, &out); err != nil {
			return true, err
		}
		if sub == "diff" {
			filtered := []settings.ResolvedEntry{}
			for _, s := range out.Settings {
				if s.Source == settings.SourceOverride || s.Drifted {
					filtered = append(filtered, s)
				}
			}
			out.Settings = filtered
		} else if grp := strings.TrimSpace(f["group"]); grp != "" {
			filtered := []settings.ResolvedEntry{}
			for _, s := range out.Settings {
				if s.Group == grp {
					filtered = append(filtered, s)
				}
			}
			out.Settings = filtered
		}
		if jsonOut {
			return true, json.NewEncoder(stdout).Encode(out)
		}
		for _, s := range out.Settings {
			val := s.Value
			if s.Secret {
				val = "(not set)"
				if s.SecretSet {
					val = "(set)"
				}
			}
			tag := s.Source
			if s.Drifted {
				tag += ",drifted"
			}
			if s.RestartRequired {
				tag += ",restart"
			}
			fmt.Fprintf(stdout, "%-32s %-18s %s\n", s.Key, tag, val)
		}
		fmt.Fprintf(stdout, "env_sync: %s", out.EnvSync.Status)
		if out.EnvSync.Path != "" {
			fmt.Fprintf(stdout, " (%s)", out.EnvSync.Path)
		}
		if out.EnvSync.Error != "" {
			fmt.Fprintf(stdout, " error=%s", out.EnvSync.Error)
		}
		fmt.Fprintln(stdout)
		return true, nil

	case "get":
		if len(rest) != 1 {
			return true, exitErr(exitUsage, errors.New("usage: herald settings get <key> [--json]"))
		}
		var out struct {
			Settings []settings.ResolvedEntry `json:"settings"`
			EnvSync  settings.SyncResult      `json:"env_sync"`
		}
		if err := doJSON(http.MethodGet, "/v1/settings/instance", nil, &out); err != nil {
			return true, err
		}
		target := strings.ToLower(strings.TrimSpace(rest[0]))
		for _, s := range out.Settings {
			if s.Key == target || strings.EqualFold(s.EnvVar, rest[0]) {
				if jsonOut {
					return true, json.NewEncoder(stdout).Encode(s)
				}
				val := s.Value
				if s.Secret {
					val = "(not set)"
					if s.SecretSet {
						val = "(set)"
					}
				}
				fmt.Fprintf(stdout, "%s=%s (source=%s env=%s)\n", s.Key, val, s.Source, s.EnvVar)
				return true, nil
			}
		}
		return true, exitErr(exitGeneral, fmt.Errorf("unknown setting %q", rest[0]))

	case "set":
		if len(rest) < 1 || len(rest) > 2 {
			return true, exitErr(exitUsage, errors.New("usage: herald settings set <key> [<value>|--stdin] [--dry-run] [--yes] [--json]"))
		}
		entry, ok := settings.Lookup(rest[0])
		if !ok {
			return true, exitErr(exitUsage, fmt.Errorf("unknown setting %q", rest[0]))
		}
		if entry.Secret && len(rest) == 2 {
			return true, exitErr(exitUsage, fmt.Errorf("refusing secret value for %s on argv; pass --stdin", entry.Key))
		}
		var val string
		if useStdin || (entry.Secret && len(rest) == 1) {
			b, err := io.ReadAll(io.LimitReader(cliStdin, 1<<20))
			if err != nil {
				return true, err
			}
			val = strings.TrimSpace(string(b))
		} else if len(rest) == 2 {
			val = rest[1]
		} else {
			return true, exitErr(exitUsage, errors.New("missing value (pass <value> or --stdin)"))
		}
		_ = yes
		var out map[string]any
		body := map[string]any{"values": map[string]string{entry.Key: val}, "dry_run": dryRun}
		if err := doJSON(http.MethodPatch, "/v1/settings/instance", body, &out); err != nil {
			return true, err
		}
		if jsonOut {
			return true, json.NewEncoder(stdout).Encode(out)
		}
		verb := "saved"
		if dryRun {
			verb = "preview"
		}
		fmt.Fprintf(stdout, "%s %s (%s)\n", verb, entry.Key, entry.EnvVar)
		return true, nil

	case "unset":
		if len(rest) != 1 {
			return true, exitErr(exitUsage, errors.New("usage: herald settings unset <key> [--yes] [--json]"))
		}
		entry, ok := settings.Lookup(rest[0])
		if !ok {
			return true, exitErr(exitUsage, fmt.Errorf("unknown setting %q", rest[0]))
		}
		var out map[string]any
		if err := doJSON(http.MethodDelete, "/v1/settings/instance/"+entry.Key, nil, &out); err != nil {
			return true, err
		}
		if jsonOut {
			return true, json.NewEncoder(stdout).Encode(out)
		}
		fmt.Fprintf(stdout, "unset %s (%s)\n", entry.Key, entry.EnvVar)
		return true, nil

	case "sync":
		var out map[string]any
		if err := doJSON(http.MethodPost, "/v1/settings/instance/sync", map[string]any{}, &out); err != nil {
			return true, err
		}
		if jsonOut {
			return true, json.NewEncoder(stdout).Encode(out)
		}
		fmt.Fprintf(stdout, "env_sync completed\n")
		return true, nil
	}
	return false, nil
}

func apiErrorMessage(body []byte, code int) error {
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) == nil && env.Error.Message != "" {
		return fmt.Errorf("%s: %s", env.Error.Code, env.Error.Message)
	}
	return fmt.Errorf("http %d: %s", code, strings.TrimSpace(string(body)))
}

func stripBoolFlag(args []string, names ...string) ([]string, bool) {
	out := make([]string, 0, len(args))
	found := false
	for _, a := range args {
		matched := false
		for _, n := range names {
			if a == n {
				matched = true
				found = true
				break
			}
		}
		if !matched {
			out = append(out, a)
		}
	}
	return out, found
}
