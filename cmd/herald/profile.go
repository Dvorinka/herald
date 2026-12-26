package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Profile storage lives under the user config directory by default, or
// HERALD_CONFIG_PATH when set. Tokens are never printed and the file is 0600.
type storedProfile struct {
	URL     string `json:"url"`
	Token   string `json:"token"`
	Project string `json:"project,omitempty"`
}

type profileFile struct {
	Current  string                   `json:"current"`
	Profiles map[string]storedProfile `json:"profiles"`
}

var (
	cliProfileOverride string
	cliStdin           io.Reader = os.Stdin
)

func profileConfigPath(getenv func(string) string) (string, error) {
	if p := strings.TrimSpace(getenv("HERALD_CONFIG_PATH")); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot locate user config directory: %w (set HERALD_CONFIG_PATH)", err)
	}
	return filepath.Join(dir, "herald", "profiles.json"), nil
}

func loadProfileFile(getenv func(string) string) (profileFile, string, error) {
	path, err := profileConfigPath(getenv)
	if err != nil {
		return profileFile{}, "", err
	}
	pf := profileFile{Profiles: map[string]storedProfile{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return pf, path, nil
	}
	if err != nil {
		return pf, path, fmt.Errorf("read profile file %s: %w", path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return pf, path, nil
	}
	if err := json.Unmarshal(raw, &pf); err != nil {
		return profileFile{}, path, fmt.Errorf("profile file %s is not valid JSON: %w", path, err)
	}
	if pf.Profiles == nil {
		pf.Profiles = map[string]storedProfile{}
	}
	return pf, path, nil
}

func saveProfileFile(path string, pf profileFile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create profile directory: %w", err)
	}
	raw, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".profiles-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp profile file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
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
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("save profile file: %w", err)
	}
	return nil
}

// resolveConnection merges the selected profile with HERALD_API_URL /
// HERALD_API_KEY / HERALD_PROJECT (environment wins), so a one-off command
// can override a stored profile. The token never comes from an argument.
func resolveConnection(getenv func(string) string) (base, token, project, profileName string, err error) {
	pf, _, err := loadProfileFile(getenv)
	if err != nil {
		return "", "", "", "", err
	}
	profileName = strings.TrimSpace(cliProfileOverride)
	if profileName == "" {
		profileName = strings.TrimSpace(getenv("HERALD_PROFILE"))
	}
	if profileName == "" {
		profileName = pf.Current
	}
	var prof storedProfile
	if profileName != "" {
		if p, ok := pf.Profiles[profileName]; ok {
			prof = p
		} else if strings.TrimSpace(getenv("HERALD_API_KEY")) == "" {
			return "", "", "", profileName, exitErr(exitAuth, fmt.Errorf("profile %q is not configured; run `herald login --profile %s` or set HERALD_API_KEY", profileName, profileName))
		}
	}
	base = strings.TrimRight(strings.TrimSpace(prof.URL), "/")
	if v := strings.TrimRight(strings.TrimSpace(getenv("HERALD_API_URL")), "/"); v != "" {
		base = v
	} else if v := strings.TrimRight(strings.TrimSpace(getenv("HERALD_BASE_URL")), "/"); v != "" {
		base = v
	}
	if base == "" {
		base = "http://localhost:8080"
	}
	token = strings.TrimSpace(prof.Token)
	if v := strings.TrimSpace(getenv("HERALD_API_KEY")); v != "" {
		token = v
	}
	if token == "" {
		return "", "", "", profileName, exitErr(exitAuth, fmt.Errorf("no API token configured; run `herald login` (reads HERALD_API_KEY or stdin), set HERALD_API_KEY, or pass --profile"))
	}
	project = strings.TrimSpace(prof.Project)
	if v := strings.TrimSpace(getenv("HERALD_PROJECT")); v != "" {
		project = v
	}
	return base, token, project, profileName, nil
}

func validHTTPBase(raw string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("--url %q must be an http(s) base URL like https://mail.example.com", raw)
	}
	return base, nil
}

func loginCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"login"}, args...), stdout)
	}
	args, jsonOut := stripJSONFlag(args)
	opts := map[string]string{}
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--url" || a == "--profile" || a == "--project":
			if i+1 >= len(args) {
				return exitErr(exitUsage, fmt.Errorf("%s needs a value", a))
			}
			opts[a[2:]] = args[i+1]
			i++
		case strings.HasPrefix(a, "--url="), strings.HasPrefix(a, "--profile="), strings.HasPrefix(a, "--project="):
			k, v, _ := strings.Cut(strings.TrimPrefix(a, "--"), "=")
			opts[k] = v
		case a == "--token" || strings.HasPrefix(a, "--token="):
			return exitErr(exitUsage, errors.New("never pass a token as an argument; put it in HERALD_API_KEY or pipe it on stdin"))
		case strings.HasPrefix(a, "-"):
			return exitErr(exitUsage, fmt.Errorf("unknown login flag %q", a))
		default:
			positional = append(positional, a)
		}
	}
	if len(positional) > 0 {
		return exitErr(exitUsage, fmt.Errorf("unexpected argument %q; usage: herald login [--url URL] [--profile NAME] [--project SLUG] [--json]", positional[0]))
	}
	pf, path, err := loadProfileFile(getenv)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(opts["profile"])
	if name == "" {
		name = strings.TrimSpace(getenv("HERALD_PROFILE"))
	}
	if name == "" {
		name = pf.Current
	}
	if name == "" {
		name = "default"
	}
	if strings.ContainsAny(name, " \t\r\n/") || len(name) > 64 {
		return exitErr(exitUsage, fmt.Errorf("profile name %q must be 1-64 chars without spaces or slashes", name))
	}
	rawURL := opts["url"]
	if rawURL == "" {
		rawURL = getenv("HERALD_API_URL")
	}
	if rawURL == "" {
		if p, ok := pf.Profiles[name]; ok && p.URL != "" {
			rawURL = p.URL
		}
	}
	if rawURL == "" {
		rawURL = "http://localhost:8080"
	}
	base, err := validHTTPBase(rawURL)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	token := strings.TrimSpace(getenv("HERALD_API_KEY"))
	fromStdin := false
	if token == "" {
		// Non-interactive by default: read one line from stdin. A terminal
		// gets the same contract: pipe or env, never argv.
		r := bufio.NewReader(cliStdin)
		line, rerr := r.ReadString('\n')
		if rerr != nil && rerr != io.EOF {
			return exitErr(exitUsage, fmt.Errorf("read token from stdin: %w", rerr))
		}
		token = strings.TrimSpace(line)
		fromStdin = true
	}
	if token == "" {
		if fromStdin {
			return exitErr(exitAuth, errors.New("no token provided; set HERALD_API_KEY or pipe the API key on stdin"))
		}
		return exitErr(exitAuth, errors.New("no token provided; set HERALD_API_KEY or pipe the API key on stdin"))
	}
	// Verify the server answers before storing the profile. A health probe
	// needs no DB or key and never sends the token.
	probeClient := hc
	if probeClient == nil {
		probeClient = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return exitErr(exitUsage, err)
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return exitErr(exitGeneral, fmt.Errorf("cannot reach %s/healthz: %w", base, err))
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return exitErr(exitGeneral, fmt.Errorf("%s/healthz answered HTTP %d; check --url", base, resp.StatusCode))
	}
	// Optional live auth probe: if it answers 401 the key is definitely bad.
	authReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/instance/health", nil)
	if err == nil {
		authReq.Header.Set("Authorization", "Bearer "+token)
		authReq.Header.Set("X-Herald-Client", "herald-cli/login")
		if proj := strings.TrimSpace(opts["project"]); proj != "" {
			authReq.Header.Set("Herald-Project", proj)
		} else if proj := strings.TrimSpace(getenv("HERALD_PROJECT")); proj != "" {
			authReq.Header.Set("Herald-Project", proj)
		}
		if ar, aerr := probeClient.Do(authReq); aerr == nil {
			io.Copy(io.Discard, io.LimitReader(ar.Body, 1<<20))
			ar.Body.Close()
			if ar.StatusCode == http.StatusUnauthorized {
				return exitErr(exitAuth, errors.New("the server rejected that API key (401); create a new key in the Connect page or with `herald keys create`"))
			}
		}
	}
	pf.Profiles[name] = storedProfile{URL: base, Token: token, Project: strings.TrimSpace(opts["project"])}
	pf.Current = name
	if err := saveProfileFile(path, pf); err != nil {
		return err
	}
	if jsonOut {
		enc, _ := json.Marshal(map[string]any{"profile": name, "url": base, "project": pf.Profiles[name].Project, "current": true})
		fmt.Fprintln(stdout, string(enc))
		return nil
	}
	fmt.Fprintf(stdout, "logged in profile %s at %s (token saved to %s, never printed)\n", name, base, path)
	return nil
}

func profilesCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	_ = ctx
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"profiles"}, args...), stdout)
	}
	args, jsonOut := stripJSONFlag(args)
	usage := "usage: herald profiles list | use <name> | remove <name> [--json]"
	if len(args) == 0 {
		return exitErr(exitUsage, errors.New(usage))
	}
	pf, path, err := loadProfileFile(getenv)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		if len(args) != 1 {
			return exitErr(exitUsage, errors.New(usage))
		}
		names := make([]string, 0, len(pf.Profiles))
		for n := range pf.Profiles {
			names = append(names, n)
		}
		sortStrings(names)
		if jsonOut {
			rows := make([]map[string]any, 0, len(names))
			for _, n := range names {
				p := pf.Profiles[n]
				rows = append(rows, map[string]any{"profile": n, "url": p.URL, "project": p.Project, "current": n == pf.Current})
			}
			raw, _ := json.Marshal(map[string]any{"current": pf.Current, "profiles": rows})
			fmt.Fprintln(stdout, string(raw))
			return nil
		}
		if len(names) == 0 {
			fmt.Fprintln(stdout, "(no profiles; run `herald login`)")
			return nil
		}
		for _, n := range names {
			p := pf.Profiles[n]
			mark := " "
			if n == pf.Current {
				mark = "*"
			}
			line := fmt.Sprintf("%s %s %s", mark, n, p.URL)
			if p.Project != "" {
				line += " project=" + p.Project
			}
			fmt.Fprintln(stdout, line)
		}
		return nil
	case "use":
		if len(args) != 2 || strings.HasPrefix(args[1], "--") {
			return exitErr(exitUsage, errors.New(usage))
		}
		if _, ok := pf.Profiles[args[1]]; !ok {
			return exitErr(exitNotFound, fmt.Errorf("profile %q does not exist; run `herald profiles list`", args[1]))
		}
		pf.Current = args[1]
		if err := saveProfileFile(path, pf); err != nil {
			return err
		}
		if jsonOut {
			raw, _ := json.Marshal(map[string]any{"current": pf.Current})
			fmt.Fprintln(stdout, string(raw))
		} else {
			fmt.Fprintf(stdout, "current profile: %s\n", pf.Current)
		}
		return nil
	case "remove":
		if len(args) < 2 || strings.HasPrefix(args[1], "--") {
			return exitErr(exitUsage, errors.New(usage))
		}
		yes := false
		for _, a := range args[2:] {
			if a == "--yes" {
				yes = true
			} else {
				return exitErr(exitUsage, fmt.Errorf("unknown profiles remove flag %q", a))
			}
		}
		if !yes {
			return exitErr(exitUsage, fmt.Errorf("removing profile %q deletes its stored token; re-run with --yes", args[1]))
		}
		if _, ok := pf.Profiles[args[1]]; !ok {
			return exitErr(exitNotFound, fmt.Errorf("profile %q does not exist", args[1]))
		}
		delete(pf.Profiles, args[1])
		if pf.Current == args[1] {
			pf.Current = ""
			names := make([]string, 0, len(pf.Profiles))
			for n := range pf.Profiles {
				names = append(names, n)
			}
			sortStrings(names)
			if len(names) > 0 {
				pf.Current = names[0]
			}
		}
		if err := saveProfileFile(path, pf); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "removed profile %s\n", args[1])
		return nil
	default:
		return exitErr(exitUsage, fmt.Errorf("unknown profiles command %q\n%s", args[0], usage))
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// doctorServerCLI checks the local profile/token against a running server.
func doctorServerCLI(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, hc *http.Client) error {
	if helpFlagRequested(args) {
		return printCLIHelp(append([]string{"doctor"}, args...), stdout)
	}
	args, jsonOut := stripJSONFlag(args)
	if len(args) > 0 {
		return exitErr(exitUsage, fmt.Errorf("unknown doctor flag %q\nusage: herald doctor [--json] | herald doctor direct [...]", args[0]))
	}
	type check struct {
		Name    string `json:"name"`
		OK      bool   `json:"ok"`
		Status  int    `json:"status,omitempty"`
		Message string `json:"message"`
	}
	base, token, project, profileName, rerr := resolveConnection(getenv)
	checks := []check{{Name: "profile", OK: rerr == nil, Message: "profile " + profileName}}
	ok := rerr == nil
	failCode := exitGeneral
	if rerr != nil {
		if c := exitCodeOf(rerr); c != 0 {
			failCode = c
		}
	}
	client := hc
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if rerr == nil {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
		resp, err := client.Do(req)
		if err != nil {
			checks = append(checks, check{Name: "server", OK: false, Message: "cannot reach " + base + ": " + err.Error()})
			ok = false
		} else {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			healthy := resp.StatusCode >= 200 && resp.StatusCode < 300
			checks = append(checks, check{Name: "server", OK: healthy, Status: resp.StatusCode, Message: fmt.Sprintf("GET %s/healthz -> %d", base, resp.StatusCode)})
			if !healthy {
				ok = false
			}
		}
		req, _ = http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/instance/health", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Herald-Client", "herald-cli/doctor")
		if project != "" {
			req.Header.Set("Herald-Project", project)
		}
		resp, err = client.Do(req)
		if err != nil {
			checks = append(checks, check{Name: "auth", OK: false, Message: "cannot check token: " + err.Error()})
			ok = false
		} else {
			io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			switch {
			case resp.StatusCode == http.StatusUnauthorized:
				checks = append(checks, check{Name: "auth", OK: false, Status: resp.StatusCode, Message: "the API key is invalid or revoked"})
				ok = false
				failCode = exitAuth
			case resp.StatusCode == http.StatusForbidden:
				checks = append(checks, check{Name: "auth", OK: true, Status: resp.StatusCode, Message: "token accepted, but this key lacks instance:read so the health detail was not returned (use a read or admin scoped key for full doctor checks)"})
			case resp.StatusCode >= 200 && resp.StatusCode < 300:
				checks = append(checks, check{Name: "auth", OK: true, Status: resp.StatusCode, Message: "API key accepted"})
			default:
				checks = append(checks, check{Name: "auth", OK: false, Status: resp.StatusCode, Message: fmt.Sprintf("unexpected HTTP %d", resp.StatusCode)})
				ok = false
			}
		}
	} else {
		checks = append(checks, check{Name: "auth", OK: false, Message: rerr.Error()})
	}
	if jsonOut {
		raw, _ := json.Marshal(map[string]any{"ok": ok, "base_url": base, "profile": profileName, "checks": checks})
		fmt.Fprintln(stdout, string(raw))
	} else {
		for _, c := range checks {
			label := "OK"
			if !c.OK {
				label = "FAIL"
			}
			fmt.Fprintf(stdout, "%s %s: %s\n", label, c.Name, c.Message)
		}
	}
	if !ok {
		return exitErr(failCode, errors.New("doctor found failing checks"))
	}
	return nil
}
