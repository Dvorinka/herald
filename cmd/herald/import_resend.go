package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

var resendDomainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

type resendDomain struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type domainCreator interface {
	CreateDomain(ctx context.Context, projectID, name string, provider, providerID, region *string, privateEncrypted []byte, publicKey *string, actors ...store.EventActor) (store.Domain, error)
}

// fetchResendDomains reads the domain list from a Resend account API.
// Response shape: {"object":"list","data":[{...}]} (Resend public API).
func fetchResendDomains(ctx context.Context, baseURL, apiKey string, client *http.Client) ([]resendDomain, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/domains", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("resend request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("resend list domains: status %d", resp.StatusCode)
	}
	var payload struct {
		Data []resendDomain `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("resend list domains: %w", err)
	}
	return payload.Data, nil
}

// importResendDomains creates herald domains for each valid Resend domain.
// Existing domains are reported and skipped; invalid names are reported.
func importResendDomains(ctx context.Context, c domainCreator, projectID, provider string, kr *secret.Keyring, domains []resendDomain, dryRun bool, stdout io.Writer) (created, skipped, invalid int, err error) {
	for _, d := range domains {
		name := strings.ToLower(strings.TrimSpace(d.Name))
		if !resendDomainName.MatchString(name) {
			fmt.Fprintf(stdout, "skip %q: not a valid domain name\n", d.Name)
			invalid++
			continue
		}
		if dryRun {
			fmt.Fprintf(stdout, "would import %s (resend status %s)\n", name, d.Status)
			created++
			continue
		}
		var sealed []byte
		var pub *string
		if provider != "ses" && provider != "sesv2" {
			priv, gerr := rsa.GenerateKey(rand.Reader, 2048)
			if gerr != nil {
				return created, skipped, invalid, gerr
			}
			privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)})
			pubDER, gerr := x509.MarshalPKIXPublicKey(&priv.PublicKey)
			if gerr != nil {
				return created, skipped, invalid, gerr
			}
			sealed, gerr = secret.SealWith(kr, kr.PrimaryKey(), privPEM)
			if gerr != nil {
				return created, skipped, invalid, gerr
			}
			s := base64.StdEncoding.EncodeToString(pubDER)
			pub = &s
		}
		prov := provider
		_, cerr := c.CreateDomain(ctx, projectID, name, &prov, nil, nil, sealed, pub)
		if errors.Is(cerr, store.ErrExists) {
			fmt.Fprintf(stdout, "skip %s: already exists\n", name)
			skipped++
			continue
		}
		if cerr != nil {
			return created, skipped, invalid, fmt.Errorf("create domain %s: %w", name, cerr)
		}
		fmt.Fprintf(stdout, "imported %s\n", name)
		created++
	}
	return created, skipped, invalid, nil
}

func importResend(ctx context.Context, args []string, cfg config, st *store.Store, stdout io.Writer) error {
	// args: resend <project-slug> [--dry-run]
	if len(args) < 2 || args[0] != "resend" || !slug.MatchString(args[1]) {
		return errors.New("usage: herald import resend <project-slug> [--dry-run]")
	}
	dryRun := false
	for _, a := range args[2:] {
		if a == "--dry-run" {
			dryRun = true
		} else {
			return fmt.Errorf("unknown import flag %q", a)
		}
	}
	apiKey := cfg.resendAPIKey
	if apiKey == "" {
		return errors.New("RESEND_API_KEY is not set")
	}
	if cfg.provider == "" {
		return errors.New("HERALD_OUTBOUND_PROVIDER is not set; choose ses, smtp or direct (see .env.example)")
	}
	project, err := st.ProjectBySlug(ctx, args[1])
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("project %q not found", args[1])
		}
		return err
	}
	domains, err := fetchResendDomains(ctx, cfg.resendBaseURL, apiKey, nil)
	if err != nil {
		return err
	}
	kr, err := secret.ParseKeyring(cfg.secretKey, cfg.secretKeys)
	if err != nil && !dryRun {
		return err
	}
	created, skipped, invalid, err := importResendDomains(ctx, st, project.ID, cfg.provider, kr, domains, dryRun, stdout)
	if err != nil {
		return err
	}
	verb := "imported"
	if dryRun {
		verb = "would import"
	}
	fmt.Fprintf(stdout, "done: %d %s, %d skipped (already exists), %d invalid names\n", created, verb, skipped, invalid)
	return nil
}
