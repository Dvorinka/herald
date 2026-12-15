package herald

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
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
