package dnscheck

import (
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/store"
)

func TestCloudflareRecordsUseReturnPathHost(t *testing.T) {
	cf := "cloudflare"
	d := store.Domain{Name: "mail.example.test", Provider: &cf}
	records := Records(d, "smtp")
	if len(records) != 2 {
		t.Fatalf("records=%+v, want SPF and DMARC", records)
	}
	if records[0].Host != "cf-bounce.mail.example.test" || records[0].Value != "v=spf1 include:_spf.mx.cloudflare.net ~all" || !records[0].Required {
		t.Fatalf("SPF record=%+v", records[0])
	}
	if records[1].Host != "_dmarc.mail.example.test" || records[1].Value != "v=DMARC1; p=reject;" || records[1].Required {
		t.Fatalf("DMARC record=%+v", records[1])
	}
}

func TestDefaultRecordsKeepApexSPF(t *testing.T) {
	records := Records(store.Domain{Name: "mail.example.test"}, "smtp")
	if len(records) == 0 || records[0].Host != "mail.example.test" || !strings.HasPrefix(records[0].Value, "v=spf1") {
		t.Fatalf("records=%+v", records)
	}
}
