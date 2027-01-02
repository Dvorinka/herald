package pqc

import (
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const (
	MLDSA65PublicPrefix    = "hmldsa65pk_"
	MLDSA65PrivatePrefix   = "hmldsa65sk_"
	MLDSA65Algorithm       = "ML-DSA-65"
	WebhookSignatureCtx    = "herald-webhook-v1"
	AuditCheckpointSignCtx = "herald-audit-checkpoint-v1"
)

// MLDSAKeypair wraps a FIPS 204 ML-DSA-65 private key and its stable key ID.
type MLDSAKeypair struct {
	Private   *mldsa.PrivateKey
	Public    *mldsa.PublicKey
	KeyID     string
	PublicB64 string
}

// GenerateMLDSA65 creates a new FIPS 204 ML-DSA-65 signing keypair.
func GenerateMLDSA65() (pubEncoded, privEncoded, keyID string, err error) {
	priv, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		return "", "", "", fmt.Errorf("generate mldsa65 key: %w", err)
	}
	pubBytes := priv.PublicKey().Bytes()
	sum := sha256.Sum256(pubBytes)
	keyID = hex.EncodeToString(sum[:8])
	return MLDSA65PublicPrefix + base64.RawURLEncoding.EncodeToString(pubBytes),
		MLDSA65PrivatePrefix + base64.RawURLEncoding.EncodeToString(priv.Bytes()),
		keyID, nil
}

// ParseMLDSA65PrivateKey parses an hmldsa65sk_ encoded seed into a signing keypair.
func ParseMLDSA65PrivateKey(encoded string) (*MLDSAKeypair, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(encoded), MLDSA65PrivatePrefix)
	if !ok || raw == "" {
		return nil, fmt.Errorf("ML-DSA-65 private key must start with %s", MLDSA65PrivatePrefix)
	}
	seed, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("decode ML-DSA-65 private key: %w", err)
	}
	priv, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
	if err != nil {
		return nil, fmt.Errorf("invalid ML-DSA-65 private key: %w", err)
	}
	pub := priv.PublicKey()
	pubBytes := pub.Bytes()
	sum := sha256.Sum256(pubBytes)
	return &MLDSAKeypair{
		Private:   priv,
		Public:    pub,
		KeyID:     hex.EncodeToString(sum[:8]),
		PublicB64: MLDSA65PublicPrefix + base64.RawURLEncoding.EncodeToString(pubBytes),
	}, nil
}

// ParseMLDSA65PublicKey parses an hmldsa65pk_ encoded public key.
func ParseMLDSA65PublicKey(encoded string) (*mldsa.PublicKey, string, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(encoded), MLDSA65PublicPrefix)
	if !ok || raw == "" {
		return nil, "", fmt.Errorf("ML-DSA-65 public key must start with %s", MLDSA65PublicPrefix)
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, "", fmt.Errorf("decode ML-DSA-65 public key: %w", err)
	}
	pub, err := mldsa.NewPublicKey(mldsa.MLDSA65(), b)
	if err != nil {
		return nil, "", fmt.Errorf("invalid ML-DSA-65 public key: %w", err)
	}
	sum := sha256.Sum256(b)
	return pub, hex.EncodeToString(sum[:8]), nil
}

// Sign computes a deterministic FIPS 204 ML-DSA-65 signature bound to domainCtx.
func Sign(priv *mldsa.PrivateKey, domainCtx string, msg []byte) ([]byte, error) {
	if priv == nil {
		return nil, errors.New("ML-DSA-65 private key is required")
	}
	return priv.SignDeterministic(msg, &mldsa.Options{Context: domainCtx})
}

// Verify checks a FIPS 204 ML-DSA-65 signature bound to domainCtx.
func Verify(pub *mldsa.PublicKey, domainCtx string, msg, sig []byte) error {
	if pub == nil {
		return errors.New("ML-DSA-65 public key is required")
	}
	return mldsa.Verify(pub, msg, sig, &mldsa.Options{Context: domainCtx})
}
