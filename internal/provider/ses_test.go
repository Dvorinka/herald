package provider

import "testing"

func TestSESMTPPasswordShape(t *testing.T) {
	got := sesSMTPPassword("eu-west-1", "secret")
	if len(got) == 0 || got == "secret" {
		t.Fatalf("bad derived password %q", got)
	}
	if again := sesSMTPPassword("eu-west-1", "secret"); again != got {
		t.Fatal("derived password is not deterministic")
	}
}
