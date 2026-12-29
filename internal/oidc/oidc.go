// Package oidc is herald's instance-level SSO client: the OpenID Connect
// authorization-code flow with PKCE, discovery, and ID-token verification.
//
// It is deliberately stdlib-only. golang.org/x/oauth2 and go-oidc are not
// vendored in this module, and this flow needs no more than net/http,
// crypto/rsa, and encoding/json. Only RS256 ID tokens are accepted: the
// signature is checked against the issuer's JWKS, never an HMAC secret the
// token itself could downgrade to.
package oidc

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const discoveryPath = "/.well-known/openid-configuration"

// cacheTTL bounds how long a fetched discovery document and JWKS are
// reused before the next sign-in refreshes them. An unknown kid refreshes
// the JWKS immediately and once per verification, which covers key
// rotation without waiting out the TTL.
const cacheTTL = time.Hour

// maxClockSkew tolerates an issuer clock a little ahead of herald's when
// checking exp/nbf. It never rescues a token the signature check rejects.
const maxClockSkew = 2 * time.Minute

// Config is the operator's instance SSO settings, from the environment.
// The zero value is disabled. RedirectURI is derived by cmd/herald from
// HERALD_PUBLIC_URL when that is set; empty means the API handler derives
// it per request. ClientSecret is never logged or returned by any route.
type Config struct {
	Issuer       string // HERALD_OIDC_ISSUER, no trailing slash required of the operator
	ClientID     string // HERALD_OIDC_CLIENT_ID
	ClientSecret string // HERALD_OIDC_CLIENT_SECRET
	RedirectURI  string // derived: {public URL}/v1/auth/oidc/callback
	HTTPClient   *http.Client
	// GroupRoleMap optionally maps IdP group names to herald project
	// roles (owner|admin|developer|viewer). Empty (the default) disables
	// group-to-role sync entirely: sign-in never touches memberships.
	GroupRoleMap map[string]string
}

// validRoles is the closed project-role set a group may map to.
var validRoles = map[string]bool{"owner": true, "admin": true, "developer": true, "viewer": true}

// roleRank orders roles for the highest-match rule.
var roleRank = map[string]int{"viewer": 1, "developer": 2, "admin": 3, "owner": 4}

// ParseGroupRoleMap parses an operator-supplied group-to-role mapping:
// either a JSON object ({"eng":"developer"}) or comma-separated
// group=role pairs ("eng=developer,ops=admin"). Roles must be one of
// owner|admin|developer|viewer; empty input yields an empty (disabled)
// map. This is stdlib-only so cmd/herald can validate env config early.
func ParseGroupRoleMap(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	out := map[string]string{}
	if raw == "" {
		return out, nil
	}
	add := func(group, role string) error {
		group = strings.TrimSpace(group)
		role = strings.TrimSpace(role)
		if group == "" {
			return errors.New("group role map: empty group name")
		}
		if !validRoles[role] {
			return fmt.Errorf("group role map: role %q for group %q is not one of owner, admin, developer, viewer", role, group)
		}
		out[group] = role
		return nil
	}
	if strings.HasPrefix(raw, "{") {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, fmt.Errorf("group role map: %w", err)
		}
		for g, r := range m {
			if err := add(g, r); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	for _, pair := range strings.Split(raw, ",") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		g, r, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, fmt.Errorf("group role map: entry %q is not group=role", strings.TrimSpace(pair))
		}
		if err := add(g, r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// RoleForGroups returns the highest role the operator mapping assigns to
// any of the claim's groups (owner > admin > developer > viewer), and
// whether any group matched. With no mapping configured it never matches.
func (c Config) RoleForGroups(groups []string) (string, bool) {
	best, ok := HighestRole(c.GroupRoleMap, groups)
	return best, ok
}

// HighestRole resolves groups against a group-to-role map.
func HighestRole(m map[string]string, groups []string) (string, bool) {
	best := ""
	for _, g := range groups {
		role, mapped := m[strings.TrimSpace(g)]
		if !mapped {
			continue
		}
		if best == "" || roleRank[role] > roleRank[best] {
			best = role
		}
	}
	return best, best != ""
}

// Enabled reports whether all three operator values are present. A partial
// configuration is disabled (and cmd/herald refuses to start on one), so a
// half-set environment can never run a half-trusted flow.
func (c Config) Enabled() bool {
	return strings.TrimSpace(c.Issuer) != "" && c.ClientID != "" && c.ClientSecret != ""
}

// IssuerURL is the configured issuer with any trailing slash removed, the
// form discovery documents and iss claims use.
func (c Config) IssuerURL() string {
	return strings.TrimRight(strings.TrimSpace(c.Issuer), "/")
}

func (c Config) httpClient() *http.Client {
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if client.CheckRedirect != nil {
		return client
	}
	// Discovery, JWKS and the token exchange (which carries the client
	// secret in its POST body) must not follow redirects to another host.
	cloned := *client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cloned
}

// Discovery is the issuer's .well-known/openid-configuration subset this
// flow needs.
type Discovery struct {
	Issuer                string
	AuthorizationEndpoint string
	TokenEndpoint         string
	JWKSURI               string
}

type discoveryJSON struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// Claims is the verified ID-token claim set the login handler links on.
// EmailVerified is true only for an explicit boolean true or the string
// "true" some issuers emit; a missing claim is unverified, and unverified
// email never links or creates an account.
type Claims struct {
	Issuer        string
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	// Groups is the verified `groups` claim: string entries only,
	// trimmed, de-duplicated in first-seen order; non-string entries
	// are ignored.
	Groups []string
}

// Client fetches and caches discovery + JWKS for one Config. It is safe
// for concurrent sign-ins; tests build their own per fake issuer.
type Client struct {
	cfg Config
	now func() time.Time

	mu          sync.Mutex
	discovery   Discovery
	discoveryAt time.Time
	keys        map[string]*rsa.PublicKey
	keysAt      time.Time
}

// New builds a client for cfg. A nil cfg.HTTPClient gets a 10s-timeout
// client; tests inject a client pointed at their fake issuer.
func New(cfg Config) *Client {
	return &Client{cfg: cfg, now: time.Now}
}

func (cl *Client) nowTime() time.Time {
	if cl.now != nil {
		return cl.now()
	}
	return time.Now()
}

// Discovery returns the cached discovery document, refetching when stale.
// The document's issuer must equal the configured issuer: a redirect of
// HERALD_OIDC_ISSUER to another tenant's endpoints must fail closed here,
// not at token verification time.
func (cl *Client) Discovery(ctx context.Context) (Discovery, error) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if cl.discovery.AuthorizationEndpoint != "" && cl.nowTime().Sub(cl.discoveryAt) < cacheTTL {
		return cl.discovery, nil
	}
	d, err := cl.fetchDiscoveryLocked(ctx)
	if err != nil {
		return Discovery{}, err
	}
	cl.discovery = d
	cl.discoveryAt = cl.nowTime()
	return d, nil
}

func isLoopbackHTTP(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func validDiscoveryEndpoint(raw string, allowLoopbackHTTP bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return allowLoopbackHTTP && u.Scheme == "http" && isLoopbackHTTP(raw)
}

func (cl *Client) fetchDiscoveryLocked(ctx context.Context) (Discovery, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cl.cfg.IssuerURL()+discoveryPath, nil)
	if err != nil {
		return Discovery{}, fmt.Errorf("discovery request: %w", err)
	}
	resp, err := cl.cfg.httpClient().Do(req)
	if err != nil {
		return Discovery{}, fmt.Errorf("discovery fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return Discovery{}, fmt.Errorf("discovery fetch: issuer answered %d", resp.StatusCode)
	}
	var doc discoveryJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return Discovery{}, fmt.Errorf("discovery document: %w", err)
	}
	d := Discovery{
		Issuer:                strings.TrimRight(doc.Issuer, "/"),
		AuthorizationEndpoint: doc.AuthorizationEndpoint,
		TokenEndpoint:         doc.TokenEndpoint,
		JWKSURI:               doc.JWKSURI,
	}
	if d.Issuer != cl.cfg.IssuerURL() {
		return Discovery{}, errors.New("discovery issuer does not match the configured issuer")
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" || d.JWKSURI == "" {
		return Discovery{}, errors.New("discovery document lacks authorization, token, or JWKS endpoints")
	}
	allowHTTP := isLoopbackHTTP(cl.cfg.IssuerURL())
	if !validDiscoveryEndpoint(d.AuthorizationEndpoint, allowHTTP) ||
		!validDiscoveryEndpoint(d.TokenEndpoint, allowHTTP) ||
		!validDiscoveryEndpoint(d.JWKSURI, allowHTTP) {
		return Discovery{}, errors.New("discovery endpoint must use https with no credentials")
	}
	return d, nil
}

type jwkJSON struct {
	KID string `json:"kid"`
	KTY string `json:"kty"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (cl *Client) jwks(ctx context.Context, force bool) (map[string]*rsa.PublicKey, error) {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if !force && cl.keys != nil && cl.nowTime().Sub(cl.keysAt) < cacheTTL {
		return cl.keys, nil
	}
	d := cl.discovery
	if d.JWKSURI == "" {
		fetched, err := cl.fetchDiscoveryLocked(ctx)
		if err != nil {
			return nil, err
		}
		d = fetched
		cl.discovery = fetched
		cl.discoveryAt = cl.nowTime()
	}
	keys, err := cl.fetchJWKS(ctx, d.JWKSURI)
	if err != nil {
		return nil, err
	}
	cl.keys = keys
	cl.keysAt = cl.nowTime()
	return keys, nil
}

func (cl *Client) fetchJWKS(ctx context.Context, jwksURI string) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, fmt.Errorf("jwks request: %w", err)
	}
	resp, err := cl.cfg.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("jwks fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, fmt.Errorf("jwks fetch: issuer answered %d", resp.StatusCode)
	}
	var set struct {
		Keys []jwkJSON `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, fmt.Errorf("jwks document: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		// Only RSA signing keys verify ID tokens here. Other key types
		// (including missing kty) are skipped, never treated as a fallback.
		if k.KTY != "RSA" {
			continue
		}
		if k.Alg != "" && k.Alg != "RS256" {
			continue
		}
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		n, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(n) == 0 {
			continue
		}
		mod := new(big.Int).SetBytes(n)
		if mod.BitLen() < 2048 {
			continue
		}
		e, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		exp := 0
		for _, b := range e {
			exp = exp<<8 | int(b)
		}
		if exp < 3 || exp%2 == 0 {
			continue
		}
		keys[k.KID] = &rsa.PublicKey{N: mod, E: exp}
	}
	if len(keys) == 0 {
		return nil, errors.New("jwks document has no usable RSA signing keys")
	}
	return keys, nil
}

// ExchangeCode swaps an authorization code for the issuer's tokens. The
// PKCE verifier goes to the token endpoint as code_verifier; the client
// secret authenticates in the form body (the endpoint may also accept
// Basic auth, but one method everywhere keeps the fake-issuer contract
// simple and auditable). Only the ID token is returned; access tokens are
// not needed for linker sign-in and are discarded without logging.
func (cl *Client) ExchangeCode(ctx context.Context, code, redirectURI, verifier string) (string, error) {
	d, err := cl.Discovery(ctx)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {cl.cfg.ClientID},
		"client_secret": {cl.cfg.ClientSecret},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := cl.cfg.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("token exchange: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return "", fmt.Errorf("token exchange: issuer answered %d", resp.StatusCode)
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tok); err != nil {
		return "", fmt.Errorf("token response: %w", err)
	}
	if tok.IDToken == "" {
		return "", errors.New("token response has no id_token")
	}
	return tok.IDToken, nil
}

// VerifyIDToken checks an ID token end to end and returns its claims.
// Every check failing is the same error kind to the caller (the callback
// logs the reason, answers one generic redirect): signature (RS256
// against the JWKS key named by kid), issuer, audience (the client id,
// alone or in a list), expiry with small clock skew, and — when
// expectedNonce is non-empty — the nonce issued at login. It never
// returns claims from a token that failed any check.
func (cl *Client) VerifyIDToken(ctx context.Context, idToken, expectedNonce string) (Claims, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return Claims{}, errors.New("id_token is not a compact JWS")
	}
	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, fmt.Errorf("id_token header: %w", err)
	}
	var header struct {
		Alg string `json:"alg"`
		KID string `json:"kid"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerRaw, &header); err != nil {
		return Claims{}, fmt.Errorf("id_token header: %w", err)
	}
	if header.Alg != "RS256" {
		return Claims{}, fmt.Errorf("id_token alg %q is not RS256", header.Alg)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) == 0 {
		return Claims{}, errors.New("id_token signature is not base64url")
	}
	key, err := cl.signingKey(ctx, header.KID)
	if err != nil {
		return Claims{}, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return Claims{}, fmt.Errorf("id_token signature: %w", err)
	}

	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, fmt.Errorf("id_token claims: %w", err)
	}
	var raw struct {
		Issuer          string          `json:"iss"`
		Subject         string          `json:"sub"`
		Audience        json.RawMessage `json:"aud"`
		AuthorizedParty string          `json:"azp"`
		Expires         int64           `json:"exp"`
		NotBefore       int64           `json:"nbf"`
		Nonce           string          `json:"nonce"`
		Email           string          `json:"email"`
		EmailVerified   json.RawMessage `json:"email_verified"`
		Name            string          `json:"name"`
		GivenName       string          `json:"given_name"`
		FamilyName      string          `json:"family_name"`
		Groups          json.RawMessage `json:"groups"`
	}
	if err := json.Unmarshal(payloadRaw, &raw); err != nil {
		return Claims{}, fmt.Errorf("id_token claims: %w", err)
	}
	if raw.Issuer != cl.cfg.IssuerURL() {
		return Claims{}, errors.New("id_token issuer does not match the configured issuer")
	}
	audCount, audOK := audienceCheck(raw.Audience, cl.cfg.ClientID)
	if !audOK {
		return Claims{}, errors.New("id_token audience does not include this client")
	}
	// OIDC Core 1.0 §3.1.3.7: multiple audiences require azp == client_id;
	// whenever azp is present it must equal client_id.
	if audCount > 1 && raw.AuthorizedParty == "" {
		return Claims{}, errors.New("id_token with multiple audiences requires azp claim")
	}
	if raw.AuthorizedParty != "" && raw.AuthorizedParty != cl.cfg.ClientID {
		return Claims{}, errors.New("id_token azp does not match this client")
	}
	now := cl.nowTime()
	if raw.Expires == 0 {
		return Claims{}, errors.New("id_token has no expiry")
	}
	if now.After(time.Unix(raw.Expires, 0).Add(maxClockSkew)) {
		return Claims{}, errors.New("id_token is expired")
	}
	if raw.NotBefore != 0 && now.Add(maxClockSkew).Before(time.Unix(raw.NotBefore, 0)) {
		return Claims{}, errors.New("id_token is not yet valid")
	}
	if expectedNonce != "" && subtle.ConstantTimeCompare([]byte(raw.Nonce), []byte(expectedNonce)) != 1 {
		return Claims{}, errors.New("id_token nonce does not match the login nonce")
	}
	if raw.Subject == "" {
		return Claims{}, errors.New("id_token has no subject")
	}
	claims := Claims{
		Issuer:        raw.Issuer,
		Subject:       raw.Subject,
		Email:         raw.Email,
		EmailVerified: emailVerified(raw.EmailVerified),
		Name:          displayName(raw.Name, raw.GivenName, raw.FamilyName),
		Groups:        parseGroupsClaim(raw.Groups),
	}
	return claims, nil
}

// parseGroupsClaim reads the `groups` claim tolerantly: an array keeps
// only its string entries (trimmed, non-empty, de-duplicated), a bare
// string is one group, and anything else is no groups.
func parseGroupsClaim(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if g := strings.TrimSpace(single); g != "" {
			return []string{g}
		}
		return nil
	}
	var list []any
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			continue
		}
		if g := strings.TrimSpace(s); g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	return out
}

func (cl *Client) signingKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	keys, err := cl.jwks(ctx, false)
	if err != nil {
		return nil, err
	}
	if kid != "" {
		if key, ok := keys[kid]; ok {
			return key, nil
		}
	}
	// Unknown or absent kid: refresh the JWKS once (key rotation), then
	// fail if the named key is still not there. With no kid at all, a
	// single-key JWKS is unambiguous; more than one is not.
	keys, err = cl.jwks(ctx, true)
	if err != nil {
		return nil, err
	}
	if kid != "" {
		if key, ok := keys[kid]; ok {
			return key, nil
		}
		return nil, fmt.Errorf("jwks has no key for kid %q", kid)
	}
	if len(keys) == 1 {
		for _, key := range keys {
			return key, nil
		}
	}
	return nil, errors.New("id_token has no kid and the jwks is ambiguous")
}

func audienceCheck(raw json.RawMessage, want string) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return 1, single == want
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return 0, false
	}
	for _, aud := range list {
		if aud == want {
			return len(list), true
		}
	}
	return len(list), false
}

func audienceContains(raw json.RawMessage, want string) bool {
	_, ok := audienceCheck(raw, want)
	return ok
}

func emailVerified(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s == "true"
	}
	return false
}

func displayName(name, given, family string) string {
	if n := strings.TrimSpace(name); n != "" {
		return n
	}
	parts := []string{}
	if g := strings.TrimSpace(given); g != "" {
		parts = append(parts, g)
	}
	if f := strings.TrimSpace(family); f != "" {
		parts = append(parts, f)
	}
	return strings.Join(parts, " ")
}
