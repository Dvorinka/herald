package herald

import (
	"crypto/hmac"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	// WebhookPQPublicKeyPrefix identifies encoded ML-DSA-65 public keys
	// returned by /.well-known/herald-webhook-keys.json.
	WebhookPQPublicKeyPrefix = "hmldsa65pk_"
	// WebhookPQContext is the FIPS 204 domain separation context used for
	// dual-signed webhook deliveries.
	WebhookPQContext = "herald-webhook-v1"
)

// VerifyWebhookSignature verifies a Standard Webhooks delivery:
// signed content is "{msgID}.{timestamp}.{body}", signature header holds
// one or more "v1,<base64 HMAC-SHA256>" entries separated by spaces
// (multiple entries appear during secret rotation; any match passes).
// secret is the endpoint's whsec_ base64 secret (a raw secret without the
// prefix is used as-is). tolerance bounds |now-timestamp|; zero means 5m.
func VerifyWebhookSignature(secret, msgID, timestamp string, body []byte, signatureHeader string, tolerance time.Duration) error {
	key, err := webhookKey(secret)
	if err != nil {
		return err
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return fmt.Errorf("herald: invalid webhook timestamp %q", timestamp)
	}
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}
	now := time.Now().Unix()
	if diff := now - ts; diff > int64(tolerance.Seconds()) || diff < -int64(tolerance.Seconds()) {
		return errors.New("herald: webhook timestamp outside tolerance")
	}
	signed := msgID + "." + timestamp + "."
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(signed))
	mac.Write(body)
	expected := mac.Sum(nil)
	for _, part := range strings.Fields(signatureHeader) {
		sigB64, ok := strings.CutPrefix(part, "v1,")
		if !ok {
			continue
		}
		got, derr := base64.StdEncoding.DecodeString(sigB64)
		if derr != nil {
			if got2, derr2 := base64.RawStdEncoding.DecodeString(sigB64); derr2 == nil {
				got = got2
			} else {
				continue
			}
		}
		if hmac.Equal(got, expected) {
			return nil
		}
	}
	return errors.New("herald: webhook signature mismatch")
}

func webhookKey(secret string) ([]byte, error) {
	encoded, hasPrefix := strings.CutPrefix(secret, "whsec_")
	if !hasPrefix {
		if secret == "" {
			return nil, errors.New("herald: empty webhook secret")
		}
		return []byte(secret), nil
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil || len(key) == 0 {
		return nil, errors.New("herald: webhook secret is not valid base64 after whsec_ prefix")
	}
	return key, nil
}

// VerifyWebhookPQSignature verifies the FIPS 204 ML-DSA-65 webhook signature
// carried in `webhook-signature-pq` (`mldsa65,<base64>`). Signed bytes match
// Standard Webhooks (`{msgID}.{timestamp}.{body}`) with context
// "herald-webhook-v1".
func VerifyWebhookPQSignature(pubKeyEncoded, msgID, timestamp string, body []byte, pqSigHeader string, tolerance time.Duration) error {
	raw, ok := strings.CutPrefix(strings.TrimSpace(pubKeyEncoded), WebhookPQPublicKeyPrefix)
	if !ok || raw == "" {
		return errors.New("herald: ML-DSA-65 public key must start with hmldsa65pk_")
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return fmt.Errorf("herald: invalid ML-DSA-65 public key encoding: %w", err)
	}
	pub, err := mldsa.NewPublicKey(mldsa.MLDSA65(), pubBytes)
	if err != nil {
		return fmt.Errorf("herald: invalid ML-DSA-65 public key: %w", err)
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return fmt.Errorf("herald: invalid webhook timestamp %q", timestamp)
	}
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}
	now := time.Now().Unix()
	if diff := now - ts; diff > int64(tolerance.Seconds()) || diff < -int64(tolerance.Seconds()) {
		return errors.New("herald: webhook timestamp outside tolerance")
	}
	signed := make([]byte, 0, len(msgID)+len(timestamp)+2+len(body))
	signed = append(signed, msgID+"."+timestamp+"."...)
	signed = append(signed, body...)
	for _, part := range strings.Fields(pqSigHeader) {
		sigB64, ok := strings.CutPrefix(part, "mldsa65,")
		if !ok {
			continue
		}
		sig, derr := base64.StdEncoding.DecodeString(sigB64)
		if derr != nil {
			sig, derr = base64.RawStdEncoding.DecodeString(sigB64)
			if derr != nil {
				continue
			}
		}
		if mldsa.Verify(pub, signed, sig, &mldsa.Options{Context: WebhookPQContext}) == nil {
			return nil
		}
	}
	return errors.New("herald: webhook PQ signature mismatch")
}

// VerifyWebhookDualSignature verifies both the Standard Webhooks HMAC-SHA256
// signature and the FIPS 204 ML-DSA-65 signature.
func VerifyWebhookDualSignature(secret, pubKeyEncoded, msgID, timestamp string, body []byte, signatureHeader, pqSigHeader string, tolerance time.Duration) error {
	if err := VerifyWebhookSignature(secret, msgID, timestamp, body, signatureHeader, tolerance); err != nil {
		return err
	}
	return VerifyWebhookPQSignature(pubKeyEncoded, msgID, timestamp, body, pqSigHeader, tolerance)
}
