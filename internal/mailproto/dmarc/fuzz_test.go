package dmarc

import "testing"

func FuzzParse(f *testing.F) {
	f.Add("v=DMARC1; p=none")
	f.Add("v=DMARC1; p=reject; sp=quarantine; pct=50; aspf=s; adkim=s; rua=mailto:a@example.com")
	f.Add("v=DMARC1; p=quarantine; aspf=x")
	f.Fuzz(func(t *testing.T, txt string) {
		rec, err := Parse(txt)
		if err != nil || rec == nil {
			return
		}
		if rec.Percent < 0 || rec.Percent > 100 {
			t.Fatalf("invalid percent %d", rec.Percent)
		}
	})
}
