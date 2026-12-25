package authres

import "testing"

func FuzzParse(f *testing.F) {
	f.Add("mx.example; spf=pass smtp.mailfrom=example.com; dkim=pass header.d=example.com; dmarc=pass")
	f.Add("mx.example; none")
	f.Add("mx.example; dkim/1=fail (comment) header.d=\"a;b\" reason=\"bad\"")
	f.Fuzz(func(t *testing.T, value string) {
		h, err := Parse(value)
		if err != nil {
			return
		}
		formatted := Format(h.AuthServID)
		for _, r := range h.Results {
			formatted = Format(h.AuthServID, r)
		}
		if _, err := Parse(formatted); err != nil {
			t.Fatalf("formatted value did not reparse: %q: %v", formatted, err)
		}
	})
}
