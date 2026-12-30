// Package dkim provides clean-room DKIM message signing and verification
// (RFC 6376 and RFC 8463) for herald's outbound signing and inbound auth
// evaluation. It supports RSA-SHA256 and Ed25519-SHA256 with simple and
// relaxed header and body canonicalization.
package dkim

import (
	"crypto"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	// maxSignatures caps how many DKIM-Signature headers are verified per
	// message to prevent DNS lookup amplification.
	maxSignatures = 10
	// maxMessageBytes bounds memory allocation when reading raw messages.
	maxMessageBytes = 50 << 20
)

// ErrNoSignature reports a message with no DKIM-Signature field.
var ErrNoSignature = errors.New("dkim: no signature")

type tempFailError struct{ err error }

func (e *tempFailError) Error() string { return "dkim: temporary failure: " + e.err.Error() }
func (e *tempFailError) Unwrap() error { return e.err }

// IsTempFail reports whether err represents a temporary verification failure
// (typically a DNS timeout or resolver error).
func IsTempFail(err error) bool {
	if err == nil {
		return false
	}
	var tf *tempFailError
	if errors.As(err, &tf) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout() || netErr.Temporary()
	}
	return false
}

// Verification is the result of verifying one DKIM signature.
type Verification struct {
	Domain     string
	Selector   string
	Identifier string
	HeaderKeys []string
	Err        error
}

// SignOptions configures DKIM signing.
type SignOptions struct {
	Domain                 string
	Selector               string
	Signer                 crypto.Signer
	HeaderCanonicalization Canonicalization
	BodyCanonicalization   Canonicalization
	HeaderKeys             []string
	Identifier             string
}

// VerifyOptions configures DKIM verification.
type VerifyOptions struct {
	LookupTXT func(domain string) ([]string, error)
}

var defaultHeaderKeys = []string{
	"From", "Sender", "Reply-To", "Subject", "Date", "To", "Cc",
	"MIME-Version", "Content-Type", "Content-Transfer-Encoding",
	"In-Reply-To", "References", "Message-ID", "List-Id", "List-Help",
	"List-Unsubscribe", "List-Unsubscribe-Post", "List-Subscribe",
	"Auto-Submitted",
}

func normalizeCanon(c Canonicalization) (Canonicalization, error) {
	if c == "" {
		return CanonicalizationSimple, nil
	}
	if !validCanonicalization(c) {
		return "", fmt.Errorf("dkim: unknown canonicalization %q", c)
	}
	return c, nil
}

// selectHeaders chooses the header instances to sign in h= order. When keys
// is nil the default header set is used. Repeated names consume instances
// from the bottom of the header block upward.
func selectHeaders(fields []headerField, keys []string) ([]headerField, []string) {
	if keys == nil {
		keys = defaultHeaderKeys
	}
	positions := map[string][]int{}
	for i, f := range fields {
		positions[f.key] = append(positions[f.key], i)
	}
	used := map[string]int{}
	var selected []headerField
	var names []string
	for _, name := range keys {
		k := strings.ToLower(strings.TrimSpace(name))
		list := positions[k]
		pos := len(list) - 1 - used[k]
		if pos < 0 {
			continue
		}
		used[k]++
		selected = append(selected, fields[list[pos]])
		names = append(names, k)
	}
	return selected, names
}

// Sign canonicalizes and signs the message from r, writing the original raw
// message with a prepended DKIM-Signature header to w.
func Sign(w io.Writer, r io.Reader, options *SignOptions) error {
	if options == nil {
		return errors.New("dkim: nil sign options")
	}
	if strings.TrimSpace(options.Domain) == "" || strings.TrimSpace(options.Selector) == "" {
		return errors.New("dkim: domain and selector are required")
	}
	if options.Signer == nil {
		return errors.New("dkim: signer is required")
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxMessageBytes+1))
	if err != nil {
		return fmt.Errorf("dkim: read message: %w", err)
	}
	if len(raw) > maxMessageBytes {
		return fmt.Errorf("dkim: message exceeds %d bytes", maxMessageBytes)
	}
	fields, body, err := parseMessage(raw)
	if err != nil {
		return err
	}
	hc, err := normalizeCanon(options.HeaderCanonicalization)
	if err != nil {
		return err
	}
	bc, err := normalizeCanon(options.BodyCanonicalization)
	if err != nil {
		return err
	}
	alg, err := signerAlgorithm(options.Signer)
	if err != nil {
		return err
	}
	selected, names := selectHeaders(fields, options.HeaderKeys)
	if len(selected) == 0 {
		return errors.New("dkim: no headers selected for signing")
	}

	bodySum := sha256.Sum256(canonicalizeBody(body, bc))
	bh := base64.StdEncoding.EncodeToString(bodySum[:])
	domain := strings.TrimSpace(options.Domain)
	selector := strings.TrimSpace(options.Selector)
	idTag := ""
	if id := strings.TrimSpace(options.Identifier); id != "" {
		idTag = "; i=" + id
	}
	tags := "v=1; a=" + alg + "; c=" + string(hc) + "/" + string(bc) +
		"; d=" + domain + "; s=" + selector + idTag +
		"; h=" + strings.Join(names, ":") +
		"; bh=" + bh + "; b="
	sigField := newHeaderField("DKIM-Signature", " "+tags)

	h := sha256.New()
	for _, f := range selected {
		_, _ = io.WriteString(h, canonicalizeHeader(f, hc))
	}
	mod := newHeaderField(sigField.rawName, removeBTagValue(sigField.rawValue))
	canonSig := canonicalizeHeader(mod, hc)
	canonSig = strings.TrimSuffix(canonSig, "\r\n")
	_, _ = io.WriteString(h, canonSig)
	digest := h.Sum(nil)
	sig, err := signDigest(options.Signer, alg, digest)
	if err != nil {
		return fmt.Errorf("dkim: sign: %w", err)
	}
	header := "DKIM-Signature: " + tags + base64.StdEncoding.EncodeToString(sig) + "\r\n"
	if _, err := io.WriteString(w, header); err != nil {
		return fmt.Errorf("dkim: write signature: %w", err)
	}
	if _, err := w.Write(raw); err != nil {
		return fmt.Errorf("dkim: write message: %w", err)
	}
	return nil
}

func signerAlgorithm(signer crypto.Signer) (string, error) {
	switch signer.Public().(type) {
	case *rsa.PublicKey, rsa.PublicKey:
		return "rsa-sha256", nil
	case ed25519.PublicKey, *ed25519.PublicKey:
		return "ed25519-sha256", nil
	default:
		return "", fmt.Errorf("dkim: unsupported signer key type %T", signer.Public())
	}
}

func signDigest(signer crypto.Signer, alg string, digest []byte) ([]byte, error) {
	switch alg {
	case "rsa-sha256":
		if priv, ok := signer.(*rsa.PrivateKey); ok {
			return rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, digest)
		}
		return signer.Sign(rand.Reader, digest, crypto.SHA256)
	case "ed25519-sha256":
		if priv, ok := signer.(ed25519.PrivateKey); ok {
			return ed25519.Sign(priv, digest), nil
		}
		return signer.Sign(rand.Reader, digest, crypto.Hash(0))
	default:
		return nil, fmt.Errorf("dkim: unsupported algorithm %q", alg)
	}
}

// Verify verifies all DKIM signatures using the system DNS resolver.
func Verify(r io.Reader) ([]*Verification, error) {
	return VerifyWithOptions(r, nil)
}

// VerifyWithOptions verifies all DKIM signatures using options.
func VerifyWithOptions(r io.Reader, options *VerifyOptions) ([]*Verification, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxMessageBytes+1))
	if err != nil {
		return nil, fmt.Errorf("dkim: read message: %w", err)
	}
	if len(raw) > maxMessageBytes {
		return nil, fmt.Errorf("dkim: message exceeds %d bytes", maxMessageBytes)
	}
	fields, body, err := parseMessage(raw)
	if err != nil {
		return nil, err
	}
	var sigFields []headerField
	for _, f := range fields {
		if f.key == "dkim-signature" {
			sigFields = append(sigFields, f)
		}
	}
	if len(sigFields) == 0 {
		return nil, ErrNoSignature
	}
	if len(sigFields) > maxSignatures {
		sigFields = sigFields[:maxSignatures]
	}
	lookupTXT := net.LookupTXT
	if options != nil && options.LookupTXT != nil {
		lookupTXT = options.LookupTXT
	}
	var out []*Verification
	for _, sf := range sigFields {
		out = append(out, verifyOne(fields, body, sf, lookupTXT))
	}
	return out, nil
}

func verifyOne(fields []headerField, body []byte, sigField headerField, lookupTXT func(string) ([]string, error)) *Verification {
	tags := parseTagList(sigField.rawValue)
	v := &Verification{
		Domain:     strings.ToLower(strings.TrimSpace(tags["d"])),
		Selector:   strings.TrimSpace(tags["s"]),
		Identifier: strings.TrimSpace(tags["i"]),
		HeaderKeys: parseHeaderList(tags["h"]),
	}
	v.Err = verifyWithKey(fields, body, sigField, tags, lookupTXT)
	return v
}

func verifyWithKey(fields []headerField, body []byte, sigField headerField, tags map[string]string, lookupTXT func(string) ([]string, error)) error {
	if strings.TrimSpace(tags["v"]) != "1" {
		return errors.New("dkim: missing or unsupported v tag")
	}
	alg := strings.ToLower(strings.TrimSpace(tags["a"]))
	var hashFunc crypto.Hash
	switch alg {
	case "rsa-sha256", "ed25519-sha256":
		hashFunc = crypto.SHA256
	default:
		return fmt.Errorf("dkim: unsupported algorithm %q", alg)
	}
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(tags["d"])), ".")
	selector := strings.TrimSpace(tags["s"])
	if domain == "" || selector == "" {
		return errors.New("dkim: missing d or s tag")
	}
	hNames := parseHeaderList(tags["h"])
	if len(hNames) == 0 {
		return errors.New("dkim: missing h tag")
	}
	hasFrom := false
	for _, name := range hNames {
		if name == "from" {
			hasFrom = true
			break
		}
	}
	if !hasFrom {
		return errors.New("dkim: From header is not signed")
	}
	if id, ok := tags["i"]; ok && strings.TrimSpace(id) != "" {
		id = strings.TrimSpace(id)
		at := strings.LastIndexByte(id, '@')
		if at < 0 || at == len(id)-1 {
			return errors.New("dkim: invalid i tag")
		}
		idDomain := strings.TrimSuffix(strings.ToLower(id[at+1:]), ".")
		if idDomain != domain && !strings.HasSuffix(idDomain, "."+domain) {
			return errors.New("dkim: i domain is not aligned with d")
		}
	}
	hc, bc, err := parseCanonTag(tags["c"])
	if err != nil {
		return err
	}
	bhRaw := stripWSP(tags["bh"])
	bRaw := stripWSP(tags["b"])
	if bhRaw == "" || bRaw == "" {
		return errors.New("dkim: missing bh or b tag")
	}
	expectedBH, err := base64.StdEncoding.DecodeString(bhRaw)
	if err != nil {
		return fmt.Errorf("dkim: decode bh: %w", err)
	}
	sigBytes, err := base64.StdEncoding.DecodeString(bRaw)
	if err != nil {
		return fmt.Errorf("dkim: decode b: %w", err)
	}
	if xStr, ok := tags["x"]; ok && strings.TrimSpace(xStr) != "" {
		exp, err := strconv.ParseInt(strings.TrimSpace(xStr), 10, 64)
		if err != nil || exp < 0 {
			return errors.New("dkim: invalid x tag")
		}
		if time.Now().Unix() > exp {
			return errors.New("dkim: signature expired")
		}
	}
	canonBody := canonicalizeBody(body, bc)
	if lStr, ok := tags["l"]; ok && strings.TrimSpace(lStr) != "" {
		l, err := strconv.ParseInt(strings.TrimSpace(lStr), 10, 64)
		if err != nil || l <= 0 {
			return errors.New("dkim: invalid l tag")
		}
		if l > int64(len(canonBody)) {
			return errors.New("dkim: body length exceeds body")
		}
		canonBody = canonBody[:l]
	}
	sum := sha256.Sum256(canonBody)
	bodyDigest := sum[:]
	if !hmac.Equal(bodyDigest, expectedBH) {
		return errors.New("dkim: body hash did not verify")
	}

	keyType, pub, err := lookupPublicKey(selector, domain, alg, lookupTXT)
	if err != nil {
		return err
	}
	_ = keyType

	positions := map[string][]int{}
	for i, f := range fields {
		positions[f.key] = append(positions[f.key], i)
	}
	used := map[string]int{}
	h := hashFunc.New()
	for _, name := range hNames {
		list := positions[name]
		pos := len(list) - 1 - used[name]
		if pos < 0 {
			// A missing occurrence is hashed as the empty string (RFC 6376 5.4).
			continue
		}
		used[name]++
		_, _ = io.WriteString(h, canonicalizeHeader(fields[list[pos]], hc))
	}
	mod := newHeaderField(sigField.rawName, removeBTagValue(sigField.rawValue))
	canonSig := canonicalizeHeader(mod, hc)
	canonSig = strings.TrimSuffix(canonSig, "\r\n")
	_, _ = io.WriteString(h, canonSig)
	digest := h.Sum(nil)

	switch pub := pub.(type) {
	case *rsa.PublicKey:
		if alg != "rsa-sha256" {
			return errors.New("dkim: key type does not match algorithm")
		}
		if err := rsa.VerifyPKCS1v15(pub, hashFunc, digest, sigBytes); err != nil {
			return errors.New("dkim: signature did not verify")
		}
		return nil
	case ed25519.PublicKey:
		if alg != "ed25519-sha256" {
			return errors.New("dkim: key type does not match algorithm")
		}
		if len(sigBytes) != ed25519.SignatureSize || !ed25519.Verify(pub, digest, sigBytes) {
			return errors.New("dkim: signature did not verify")
		}
		return nil
	default:
		return errors.New("dkim: unsupported public key")
	}
}

func parseCanonTag(c string) (Canonicalization, Canonicalization, error) {
	c = strings.ToLower(strings.TrimSpace(c))
	if c == "" {
		return CanonicalizationSimple, CanonicalizationSimple, nil
	}
	parts := strings.Split(c, "/")
	switch len(parts) {
	case 1:
		hc := Canonicalization(strings.TrimSpace(parts[0]))
		if !validCanonicalization(hc) {
			return "", "", fmt.Errorf("dkim: invalid canonicalization %q", c)
		}
		return hc, hc, nil
	case 2:
		hc := Canonicalization(strings.TrimSpace(parts[0]))
		bc := Canonicalization(strings.TrimSpace(parts[1]))
		if !validCanonicalization(hc) || !validCanonicalization(bc) {
			return "", "", fmt.Errorf("dkim: invalid canonicalization %q", c)
		}
		return hc, bc, nil
	default:
		return "", "", fmt.Errorf("dkim: invalid canonicalization %q", c)
	}
}

func lookupPublicKey(selector, domain, alg string, lookupTXT func(string) ([]string, error)) (string, any, error) {
	query := selector + "._domainkey." + domain
	records, err := lookupTXT(query)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return "", nil, fmt.Errorf("dkim: key not found for %s", query)
		}
		return "", nil, &tempFailError{err: err}
	}
	if len(records) == 0 {
		return "", nil, fmt.Errorf("dkim: key not found for %s", query)
	}
	var lastErr error
	for _, txt := range records {
		keyType, pub, err := parseKeyRecordAndKey(txt, alg)
		if err == nil {
			return keyType, pub, nil
		}
		lastErr = err
	}
	if len(records) > 1 {
		if keyType, pub, err := parseKeyRecordAndKey(strings.Join(records, ""), alg); err == nil {
			return keyType, pub, nil
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("dkim: no usable key record for %s", query)
	}
	return "", nil, lastErr
}

func parseKeyRecordAndKey(txt, alg string) (string, any, error) {
	tags := parseTagList(txt)
	if v, ok := tags["v"]; ok && !strings.EqualFold(strings.TrimSpace(v), "DKIM1") {
		return "", nil, errors.New("dkim: unsupported key record version")
	}
	keyType := strings.ToLower(strings.TrimSpace(tags["k"]))
	if keyType == "" {
		keyType = "rsa"
	}
	if hTag, ok := tags["h"]; ok {
		allowed := false
		for _, item := range strings.Split(hTag, ":") {
			if strings.EqualFold(strings.TrimSpace(item), "sha256") {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", nil, errors.New("dkim: key record h tag does not allow signature hash")
		}
	}
	if svc, ok := tags["s"]; ok && strings.TrimSpace(svc) != "" {
		okSvc := false
		for _, item := range strings.Split(svc, ":") {
			item = strings.ToLower(strings.TrimSpace(item))
			if item == "*" || item == "email" {
				okSvc = true
				break
			}
		}
		if !okSvc {
			return "", nil, errors.New("dkim: key record service type mismatch")
		}
	}
	p := stripWSP(tags["p"])
	if p == "" {
		return "", nil, errors.New("dkim: key revoked or missing p tag")
	}
	der, err := base64.StdEncoding.DecodeString(p)
	if err != nil {
		return "", nil, fmt.Errorf("dkim: decode key: %w", err)
	}
	switch keyType {
	case "rsa":
		if alg != "rsa-sha256" {
			return keyType, nil, errors.New("dkim: rsa key does not match algorithm")
		}
		if pub, err := x509.ParsePKIXPublicKey(der); err == nil {
			if rpub, ok := pub.(*rsa.PublicKey); ok {
				if rpub.N.BitLen() < 1024 {
					return "", nil, errors.New("dkim: RSA key too small")
				}
				return keyType, rpub, nil
			}
		}
		if rpub, err := x509.ParsePKCS1PublicKey(der); err == nil {
			if rpub.N.BitLen() < 1024 {
				return "", nil, errors.New("dkim: RSA key too small")
			}
			return keyType, rpub, nil
		}
		return "", nil, errors.New("dkim: parse RSA public key")
	case "ed25519":
		if alg != "ed25519-sha256" {
			return keyType, nil, errors.New("dkim: ed25519 key does not match algorithm")
		}
		if len(der) == ed25519.PublicKeySize {
			return keyType, ed25519.PublicKey(der), nil
		}
		if pub, err := x509.ParsePKIXPublicKey(der); err == nil {
			if epub, ok := pub.(ed25519.PublicKey); ok {
				return keyType, epub, nil
			}
		}
		return "", nil, errors.New("dkim: parse ed25519 public key")
	default:
		return "", nil, fmt.Errorf("dkim: unsupported key type %q", keyType)
	}
}
