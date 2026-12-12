package feedback

import "testing"

func TestClassifyEnhanced(t *testing.T) {
	cases := map[string]Class{
		"5.1.1": ClassHard, "5.2.2": ClassHard, "5.4.4": ClassHard,
		"5.7.1": ClassBlock, "5.7.26": ClassBlock,
		"4.2.2": ClassSoft, "4.4.1": ClassSoft, "4.7.1": ClassSoft,
		"2.0.0": ClassUnknown, "X.Y.Z": ClassUnknown, "": ClassUnknown, "5": ClassUnknown,
	}
	for in, want := range cases {
		if got := ClassifyEnhanced(in); got != want {
			t.Errorf("ClassifyEnhanced(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClassifyDiagnostic(t *testing.T) {
	cases := []struct {
		diag string
		want Class
	}{
		{"smtp; 550 5.1.1 user unknown", ClassHard},
		{"smtp; 452 4.2.2 mailbox full", ClassSoft},
		{"550 5.7.1 Service unavailable; client host blocked", ClassBlock},
		{"Connection timed out", ClassUnknown},
		{"", ClassUnknown},
	}
	for _, tc := range cases {
		if got := ClassifyDiagnostic(tc.diag); got != tc.want {
			t.Errorf("ClassifyDiagnostic(%q) = %q, want %q", tc.diag, got, tc.want)
		}
	}
}

func TestClassifySESBounce(t *testing.T) {
	cases := []struct {
		bounceType, subType string
		want                Class
	}{
		{"Permanent", "General", ClassHard},
		{"Permanent", "NoEmail", ClassHard},
		{"Transient", "MailboxFull", ClassSoft},
		{"Transient", "General", ClassSoft},
		{"Undetermined", "General", ClassUnknown},
		{"Permanent", "Suppressed", ClassBlock},
		{"", "OnAccountSuppressionList", ClassBlock},
	}
	for _, tc := range cases {
		if got := ClassifySESBounce(tc.bounceType, tc.subType); got != tc.want {
			t.Errorf("ClassifySESBounce(%q,%q) = %q, want %q", tc.bounceType, tc.subType, got, tc.want)
		}
	}
}
