package inbound

import "testing"

func TestVerdicts(t *testing.T) {
	cases := []struct {
		name      string
		headers   string
		wantSpam  string
		wantVirus string
	}{
		{"ses pass fail", "X-SES-Spam-Verdict: PASS\r\nX-SES-Virus-Verdict: FAIL\r\n", "pass", "fail"},
		{"ses fail pass", "X-SES-Spam-Verdict: FAIL\r\nX-SES-Virus-Verdict: PASS\r\n", "fail", "pass"},
		{"spam status yes", "X-Spam-Status: Yes, score=9.1 required=5.0\r\n", "fail", "none"},
		{"spam status no", "X-Spam-Status: No, score=0.2 required=5.0\r\n", "pass", "none"},
		{"ses wins over spam status", "X-SES-Spam-Verdict: PASS\r\nX-Spam-Status: Yes, score=9.1\r\n", "pass", "none"},
		{"absent", "", "none", "none"},
		{"unrecognized", "X-SES-Spam-Verdict: MAYBE\r\n", "none", "none"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte("From: sender@example.com\r\nTo: rcpt@example.com\r\n" + tc.headers + "\r\nbody")
			spam, virus := Verdicts(raw)
			if spam != tc.wantSpam || virus != tc.wantVirus {
				t.Fatalf("Verdicts = (%q, %q), want (%q, %q)", spam, virus, tc.wantSpam, tc.wantVirus)
			}
		})
	}
}
