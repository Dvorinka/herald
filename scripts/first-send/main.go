package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const composeProject = "herald-first-send"

var managedEnv = []string{
	"HERALD_SECRET_KEY",
	"HERALD_DB_PORT",
	"HERALD_PORT",
	"HERALD_MAILPIT_UI_PORT",
}

var initKeyPattern = regexp.MustCompile(`hk_(?:live|test)_[a-z2-7]+`)

func main() {
	if err := run(context.Background(), os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "first-send: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, getenv func(string) string, stdout, stderr io.Writer) error {
	started := time.Now()
	root, err := repoRoot()
	if err != nil {
		return err
	}

	secret, err := secretKey(getenv)
	if err != nil {
		return err
	}
	env := composeEnv(os.Environ(), secret)
	compose := composeArgs()

	fmt.Fprintln(stdout, "starting dev compose stack (postgres, migrate, api, mailpit)...")
	if out, errOut, err := runOutputStream(ctx, root, env, stdout, stderr, "docker", append(compose, "up", "-d", "--build", "--wait")...); err != nil {
		return commandError("docker compose up", out, errOut, err)
	}

	apiPort, err := composePort(ctx, root, env, compose, "api", "8080")
	if err != nil {
		return err
	}
	mailpitPort, err := composePort(ctx, root, env, compose, "mailpit", "8025")
	if err != nil {
		return err
	}
	apiURL := "http://127.0.0.1:" + apiPort
	mailpitURL := "http://127.0.0.1:" + mailpitPort

	client := &http.Client{Timeout: 5 * time.Second}
	if err := waitReady(ctx, client, apiURL+"/readyz"); err != nil {
		return fmt.Errorf("api did not become ready at %s: %w", apiURL, err)
	}

	slug := fmt.Sprintf("first-send-%d", time.Now().UnixNano())
	fmt.Fprintf(stdout, "creating project %s...\n", slug)
	initOut, initErr, err := runOutput(ctx, root, env, "docker", append(compose, "exec", "-T", "api", "/herald", "init", slug, "First send")...)
	if err != nil {
		return commandError("herald init", initOut, initErr, err)
	}
	key, err := parseInitKey(initOut)
	if err != nil {
		return err
	}

	domain := fmt.Sprintf("fs-%d.herald.test", time.Now().UnixNano())
	fmt.Fprintf(stdout, "registering sending domain %s...\n", domain)
	domainID, err := createDomain(ctx, client, apiURL, key, domain)
	if err != nil {
		return err
	}
	// Local smoke fixture only: herald.test has no public DNS records, so
	// mark the just-created domain verified in this throwaway Compose DB.
	sql := fmt.Sprintf("UPDATE domains SET status = 'verified' WHERE id = '%s'", strings.ReplaceAll(domainID, "'", "''"))
	if _, errOut, err := runOutput(ctx, root, env, "docker", append(compose, "exec", "-T", "db", "psql", "-U", "herald", "-d", "herald", "-c", sql)...); err != nil {
		return commandError("mark first-send domain verified", "", errOut, err)
	}

	fmt.Fprintln(stdout, "sending first email through POST /v1/emails...")
	emailID, err := sendEmail(ctx, client, apiURL, key, slug, domain)
	if err != nil {
		return err
	}

	sent, err := pollEmail(ctx, client, apiURL, key, emailID)
	if err != nil {
		return err
	}
	if err := checkMailpit(ctx, client, mailpitURL, sent.Subject); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "first send accepted by the local SMTP sink.\n")
	fmt.Fprintf(stdout, "  api:      %s\n", apiURL)
	fmt.Fprintf(stdout, "  mailpit:  %s\n", mailpitURL)
	fmt.Fprintf(stdout, "  email:    %s status=%s provider=%s provider_message_id=%s\n", sent.ID, sent.Status, deref(sent.Provider), deref(sent.ProviderMessageID))
	fmt.Fprintf(stdout, "  elapsed:  %s\n", time.Since(started).Round(time.Millisecond))
	fmt.Fprintln(stdout, "this proves herald's outbound path to a real SMTP acceptor; it is not mailbox delivery or the production dogfood proof.")
	fmt.Fprintln(stdout, "stop the stack with: docker compose -p "+composeProject+" -f docker-compose.yml -f docker-compose.dev.yml --profile dev down")
	return nil
}

func repoRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("cannot locate repository root")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..")), nil
}

func secretKey(getenv func(string) string) (string, error) {
	if key := getenv("HERALD_SECRET_KEY"); key != "" {
		raw, err := base64.StdEncoding.DecodeString(key)
		if err != nil || len(raw) != 32 {
			return "", errors.New("HERALD_SECRET_KEY must be base64 for 32 random bytes")
		}
		return key, nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate HERALD_SECRET_KEY: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

func composeEnv(environ []string, secret string) []string {
	managed := map[string]string{
		"HERALD_SECRET_KEY":      secret,
		"HERALD_DB_PORT":         "0",
		"HERALD_PORT":            "0",
		"HERALD_MAILPIT_UI_PORT": "0",
	}
	out := make([]string, 0, len(environ)+len(managedEnv))
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := managed[name]; ok {
			continue
		}
		out = append(out, kv)
	}
	for _, name := range managedEnv {
		out = append(out, name+"="+managed[name])
	}
	return out
}

func composeArgs() []string {
	return []string{
		"compose",
		"-p", composeProject,
		"-f", "docker-compose.yml",
		"-f", "docker-compose.dev.yml",
		"--profile", "dev",
	}
}

func runOutput(ctx context.Context, dir string, env []string, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func runOutputStream(ctx context.Context, dir string, env []string, stdout, stderr io.Writer, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = io.MultiWriter(&outBuf, stdout)
	cmd.Stderr = io.MultiWriter(&errBuf, stderr)
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

func commandError(name, stdout, stderr string, err error) error {
	parts := []string{name + " failed: " + err.Error()}
	if out := strings.TrimSpace(stdout); out != "" {
		parts = append(parts, "stdout: "+out)
	}
	if out := strings.TrimSpace(stderr); out != "" {
		parts = append(parts, "stderr: "+out)
	}
	return errors.New(strings.Join(parts, "\n"))
}

func composePort(ctx context.Context, dir string, env, compose []string, service, containerPort string) (string, error) {
	out, errOut, err := runOutput(ctx, dir, env, "docker", append(compose, "port", service, containerPort)...)
	if err != nil {
		return "", commandError("docker compose port "+service, out, errOut, err)
	}
	return parseHostPort(out)
}

func parseHostPort(out string) (string, error) {
	line := strings.TrimSpace(strings.Split(out, "\n")[0])
	if line == "" {
		return "", errors.New("docker compose port returned no address")
	}
	if i := strings.LastIndex(line, ":"); i >= 0 && i+1 < len(line) {
		return line[i+1:], nil
	}
	return "", fmt.Errorf("cannot parse docker compose port output %q", line)
}

func waitReady(ctx context.Context, client *http.Client, url string) error {
	deadline := time.Now().Add(60 * time.Second)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s", url)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func parseInitKey(out string) (string, error) {
	key := initKeyPattern.FindString(out)
	if key == "" {
		return "", fmt.Errorf("herald init did not print an API key:\n%s", out)
	}
	return key, nil
}

type sendEmailRequest struct {
	From    string            `json:"from"`
	To      []string          `json:"to"`
	Subject string            `json:"subject"`
	Text    string            `json:"text"`
	Tags    map[string]string `json:"tags,omitempty"`
}

func createDomain(ctx context.Context, client *http.Client, apiURL, key, name string) (string, error) {
	body, err := json.Marshal(map[string]any{"name": name})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/v1/domains", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("POST /v1/domains: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("POST /v1/domains returned %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(respBody, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("POST /v1/domains returned invalid JSON: %s", strings.TrimSpace(string(respBody)))
	}
	return created.ID, nil
}

func sendEmail(ctx context.Context, client *http.Client, apiURL, key, slug, domain string) (string, error) {
	body, err := json.Marshal(sendEmailRequest{
		From:    "Herald Smoke <smoke@" + domain + ">",
		To:      []string{"sink@example.com"},
		Subject: "herald first-send smoke",
		Text:    "Credential-free Compose first-send proof.",
		Tags:    map[string]string{"first-send": "true", "slug": slug},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/v1/emails", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", slug)

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("POST /v1/emails: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusAccepted {
		return "", fmt.Errorf("POST /v1/emails returned %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(respBody, &created); err != nil || created.ID == "" {
		return "", fmt.Errorf("POST /v1/emails returned invalid JSON: %s", strings.TrimSpace(string(respBody)))
	}
	return created.ID, nil
}

type emailStatus struct {
	ID                string  `json:"id"`
	Status            string  `json:"status"`
	Provider          *string `json:"provider"`
	ProviderMessageID *string `json:"provider_message_id"`
	Subject           string  `json:"subject"`
}

func pollEmail(ctx context.Context, client *http.Client, apiURL, key, emailID string) (emailStatus, error) {
	deadline := time.Now().Add(45 * time.Second)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/v1/emails/"+emailID, nil)
		if err != nil {
			return emailStatus{}, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := client.Do(req)
		if err != nil {
			return emailStatus{}, fmt.Errorf("GET /v1/emails/%s: %w", emailID, err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return emailStatus{}, fmt.Errorf("GET /v1/emails/%s returned %d: %s", emailID, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var email emailStatus
		if err := json.Unmarshal(body, &email); err != nil {
			return emailStatus{}, fmt.Errorf("GET /v1/emails/%s returned invalid JSON: %w", emailID, err)
		}
		switch email.Status {
		case "sent":
			if deref(email.Provider) != "smtp" || deref(email.ProviderMessageID) == "" {
				return emailStatus{}, fmt.Errorf("email %s marked sent without smtp provider acceptance: %+v", emailID, email)
			}
			return email, nil
		case "failed", "suppressed":
			return emailStatus{}, fmt.Errorf("email %s reached terminal status %s", emailID, email.Status)
		}
		if time.Now().After(deadline) {
			return emailStatus{}, fmt.Errorf("timed out waiting for email %s (last status %s)", emailID, email.Status)
		}
		select {
		case <-ctx.Done():
			return emailStatus{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

type mailpitMessages struct {
	Messages []struct {
		Subject string `json:"Subject"`
		To      []struct {
			Address string `json:"Address"`
		} `json:"To"`
	} `json:"messages"`
}

func checkMailpit(ctx context.Context, client *http.Client, baseURL, subject string) error {
	deadline := time.Now().Add(10 * time.Second)
	url := baseURL + "/api/v1/messages?limit=20"
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("mailpit messages: %w", err)
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("mailpit messages returned %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var messages mailpitMessages
		if err := json.Unmarshal(body, &messages); err != nil {
			return fmt.Errorf("mailpit messages returned invalid JSON: %w", err)
		}
		for _, message := range messages.Messages {
			if message.Subject != subject {
				continue
			}
			for _, to := range message.To {
				if to.Address == "sink@example.com" {
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("mailpit did not capture %q for sink@example.com", subject)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
