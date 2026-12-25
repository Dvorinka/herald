package dkim

import (
	"bytes"
	"net"
	"testing"
)

func FuzzVerify(f *testing.F) {
	f.Add([]byte(rfc8463Message))
	f.Add([]byte("DKIM-Signature: v=1; a=rsa-sha256; d=example.com; s=sel; h=from; bh=AA==; b=AA==\r\nFrom: a@example.com\r\n\r\nbody\r\n"))
	f.Add([]byte("From: a@example.com\r\n\r\nbody\r\n"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		opts := &VerifyOptions{LookupTXT: func(string) ([]string, error) {
			return nil, &net.DNSError{IsNotFound: true}
		}}
		_, _ = VerifyWithOptions(bytes.NewReader(raw), opts)
	})
}

func FuzzParseTags(f *testing.F) {
	f.Add("v=1; a=rsa-sha256; b=abc; z=\"a;b\"")
	f.Add("b=abc\r\n def; d=example.com")
	f.Fuzz(func(t *testing.T, value string) {
		tags := parseTagList(value)
		_ = removeBTagValue(value)
		if _, ok := tags["b"]; ok {
			_ = tags["b"]
		}
	})
}
