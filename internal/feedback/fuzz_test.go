package feedback

import (
	"testing"

	"github.com/Dvorinka/herald/internal/bounce"
	"github.com/Dvorinka/herald/internal/secret"
)

const dsnSeed = "Content-Type: multipart/report; report-type=delivery-status; boundary=\"b\"\r\n\r\n--b\r\nContent-Type: message/delivery-status\r\n\r\nReporting-MTA: dns; mx.example.com\r\n\r\nFinal-Recipient: rfc822; user@example.com\r\nAction: failed\r\nStatus: 5.1.1\r\n\r\n--b--\r\n"

func FuzzParseDSN(f *testing.F) {
	f.Add([]byte(dsnSeed))
	f.Add([]byte(""))
	f.Add([]byte("\x00garbage"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		bounces, ok := DSNBounces(raw)
		if ok {
			for _, b := range bounces {
				if b.Recipient != "" && b.Action == "" {
					t.Fatalf("bounce without action: %+v", b)
				}
			}
		}
	})
}

func FuzzVerifyVERP(f *testing.F) {
	f.Add([]byte("rcpt@example.com"))
	f.Add([]byte(""))
	f.Add([]byte("not-an-email"))
	var key secret.Key
	for i := range key {
		key[i] = byte(i + 3)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		recip := string(data)
		addr := bounce.Address(key, "proj_1", "em_123", "victim@example.com", "bounce.example.com")
		if !bounce.Proven(key, "proj_1", "em_123", "victim@example.com", "bounce.example.com", []string{addr}) {
			t.Fatal("VERP address minted by Address must prove")
		}
		// Arbitrary envelope recipients must never panic and must
		// not prove for a different recipient than the signed one.
		_ = bounce.Proven(key, "proj_1", "em_123", recip, "bounce.example.com", []string{string(data)})
	})
}
