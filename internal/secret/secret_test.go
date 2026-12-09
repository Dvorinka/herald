package secret

import (
	"encoding/base64"
	"testing"
)

func testKey(t *testing.T) Key {
	t.Helper()
	k, err := ParseKey(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	k := testKey(t)
	sealed, err := Seal(k, []byte("webhook secret"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sealed) == "webhook secret" {
		t.Fatal("sealed value contains plaintext")
	}
	opened, err := Open(k, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if string(opened) != "webhook secret" {
		t.Fatalf("opened %q", opened)
	}
}

func TestOpenWrongKey(t *testing.T) {
	sealed, err := Seal(testKey(t), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	var other Key
	other[0] = 1
	if _, err := Open(other, sealed); err == nil {
		t.Fatal("opened with the wrong key")
	}
}
