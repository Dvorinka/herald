package webhook

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func FuzzSignAndVerify(f *testing.F) {
	f.Add([]byte("0123456789abcdef0123456789abcdef"), "msg_1", int64(1700000000), []byte("hello"))
	f.Add([]byte{}, "", int64(0), []byte{})
	f.Fuzz(func(t *testing.T, keyMaterial []byte, id string, ts int64, body []byte) {
		key := make([]byte, 32)
		copy(key, keyMaterial)
		secret := "whsec_" + base64.StdEncoding.EncodeToString(key)
		sig, err := signature(secret, id, ts, body)
		if err != nil {
			t.Fatalf("signature: %v", err)
		}
		encoded, ok := strings.CutPrefix(sig, "v1,")
		if !ok {
			t.Fatalf("signature %q missing v1, prefix", sig)
		}
		got, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatalf("signature not base64: %v", err)
		}
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write([]byte(fmt.Sprintf("%s.%d.", id, ts)))
		_, _ = mac.Write(body)
		if !hmac.Equal(got, mac.Sum(nil)) {
			t.Fatal("signature does not verify against recomputed HMAC")
		}
		// A tampered body must not verify (unless body was empty-alt
		// collision impossible: any change alters the HMAC input).
		tampered := append([]byte(nil), body...)
		tampered = append(tampered, 0)
		if bytes.Equal(tampered, body) {
			return
		}
		mac2 := hmac.New(sha256.New, key)
		_, _ = mac2.Write([]byte(fmt.Sprintf("%s.%d.", id, ts)))
		_, _ = mac2.Write(tampered)
		if hmac.Equal(got, mac2.Sum(nil)) {
			t.Fatal("tampered body verified")
		}
	})
}
