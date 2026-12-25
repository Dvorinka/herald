package sasl

import (
	"bytes"
	"errors"
	"testing"
)

func TestPlainRoundTrip(t *testing.T) {
	c := NewPlainClient("", "user", "pass")
	mech, ir, err := c.Start()
	if err != nil || mech != Plain {
		t.Fatalf("start: %q %v", mech, err)
	}
	if !bytes.Equal(ir, []byte("\x00user\x00pass")) {
		t.Fatalf("ir = %q", ir)
	}
	var gotUser, gotPass string
	s := NewPlainServer(func(_, user, pass string) error {
		gotUser, gotPass = user, pass
		if pass != "pass" {
			return ErrAuthFailed
		}
		return nil
	})
	if challenge, done, err := s.Next(nil); err != nil || done || len(challenge) != 0 {
		t.Fatalf("prompt: %q %v %v", challenge, done, err)
	}
	challenge, done, err := s.Next(ir)
	if err != nil || !done || challenge != nil {
		t.Fatalf("next: %q %v %v", challenge, done, err)
	}
	if gotUser != "user" || gotPass != "pass" {
		t.Fatalf("callback got %q/%q", gotUser, gotPass)
	}
}

func TestLoginPromptAndInitialResponse(t *testing.T) {
	for _, initial := range []bool{false, true} {
		s := NewLoginServer(func(user, pass string) error {
			if user != "app" || pass != "secret" {
				return ErrAuthFailed
			}
			return nil
		})
		var challenge []byte
		var done bool
		var err error
		if initial {
			challenge, done, err = s.Next([]byte("app"))
		} else {
			challenge, done, err = s.Next(nil)
			if string(challenge) != "Username:" {
				t.Fatalf("initial prompt = %q", challenge)
			}
			challenge, done, err = s.Next([]byte("app"))
		}
		if err != nil || done || string(challenge) != "Password:" {
			t.Fatalf("initial=%v challenge=%q done=%v err=%v", initial, challenge, done, err)
		}
		if _, done, err = s.Next([]byte("secret")); err != nil || !done {
			t.Fatalf("password: done=%v err=%v", done, err)
		}
	}
}

func TestLoginClient(t *testing.T) {
	c := NewLoginClient("app", "secret")
	mech, ir, err := c.Start()
	if err != nil || mech != Login || ir != nil {
		t.Fatalf("start = %q %q %v", mech, ir, err)
	}
	r, _ := c.Next([]byte("Username:"))
	if string(r) != "app" {
		t.Fatalf("user = %q", r)
	}
	r, _ = c.Next([]byte("Password:"))
	if string(r) != "secret" {
		t.Fatalf("pass = %q", r)
	}
	if _, err := c.Next(nil); err == nil {
		t.Fatal("expected extra challenge error")
	}
}

func TestCramMD5RoundTrip(t *testing.T) {
	s := NewCramMD5Server(func(user string) ([]byte, error) {
		if user != "user" {
			return nil, errors.New("unknown user")
		}
		return []byte("pass"), nil
	})
	challenge, done, err := s.Next(nil)
	if err != nil || done || len(challenge) == 0 {
		t.Fatalf("challenge = %q done=%v err=%v", challenge, done, err)
	}
	c := NewCramMD5Client("user", "pass")
	mech, ir, err := c.Start()
	if err != nil || mech != CramMD5 || ir != nil {
		t.Fatalf("start = %q %v", mech, err)
	}
	resp, err := c.Next(challenge)
	if err != nil {
		t.Fatal(err)
	}
	if _, done, err := s.Next(resp); err != nil || !done {
		t.Fatalf("cram verify done=%v err=%v", done, err)
	}
	bad := NewCramMD5Client("user", "wrong")
	resp, _ = bad.Next(challenge)
	s2 := NewCramMD5Server(func(string) ([]byte, error) { return []byte("pass"), nil })
	_, _, _ = s2.Next(nil)
	if _, _, err := s2.Next(resp); err == nil {
		t.Fatal("bad password accepted")
	}
}

func TestAnonymousRoundTrip(t *testing.T) {
	c := NewAnonymousClient("trace@example")
	mech, ir, err := c.Start()
	if err != nil || mech != Anonymous || string(ir) != "trace@example" {
		t.Fatalf("start = %q %q %v", mech, ir, err)
	}
	var got string
	s := NewAnonymousServer(func(trace string) error { got = trace; return nil })
	if ch, done, err := s.Next(nil); err != nil || done || ch == nil {
		t.Fatalf("prompt = %q %v %v", ch, done, err)
	}
	if _, done, err := s.Next(ir); err != nil || !done || got != "trace@example" {
		t.Fatalf("verify done=%v err=%v got=%q", done, err, got)
	}
}
