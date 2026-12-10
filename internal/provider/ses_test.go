package provider

import "testing"

func TestSESMTPPasswordMatchesAWSKnownAnswer(t *testing.T) {
	// AWS's own SDK test publishes this vector for the documented derivation.
	const want = "BMPPgbAHoFVbze1Ud0oA5uNdXRwUXUZ+qOwphGJbl/cS"
	if got := sesSMTPPassword("us-east-2", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"); got != want {
		t.Fatalf("derived password %q, want AWS vector %q", got, want)
	}
}

func TestSESMTPPasswordShape(t *testing.T) {
	got := sesSMTPPassword("eu-west-1", "secret")
	if len(got) == 0 || got == "secret" {
		t.Fatalf("bad derived password %q", got)
	}
	if again := sesSMTPPassword("eu-west-1", "secret"); again != got {
		t.Fatal("derived password is not deterministic")
	}
}
