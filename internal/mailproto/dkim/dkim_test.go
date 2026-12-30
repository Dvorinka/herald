package dkim

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net"
	"strings"
	"testing"
)

func pubTXT(t *testing.T, k string, pub crypto.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return "v=DKIM1; k=" + k + "; p=" + base64.StdEncoding.EncodeToString(der)
}

func lookupFor(records map[string]string) func(string) ([]string, error) {
	return func(domain string) ([]string, error) {
		if txt, ok := records[domain]; ok {
			return []string{txt}, nil
		}
		return nil, &net.DNSError{IsNotFound: true, Name: domain}
	}
}

func TestSignVerifyRSAAndEd25519(t *testing.T) {
	raw := []byte("From: Sender <sender@example.com>\r\n" +
		"To: Anyone <anyone@in.example>\r\n" +
		"Subject: signed\r\n" +
		"Date: Thu, 01 Jan 2026 00:00:00 +0000\r\n" +
		"Message-ID: <m1@example.com>\r\n" +
		"\r\nHello.\r\n.leading dot\r\n")

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		signer crypto.Signer
		k      string
		pub    crypto.PublicKey
		alg    string
		hc, bc Canonicalization
	}{
		{"rsa relaxed", rsaKey, "rsa", &rsaKey.PublicKey, "rsa-sha256", CanonicalizationRelaxed, CanonicalizationRelaxed},
		{"rsa simple", rsaKey, "rsa", &rsaKey.PublicKey, "rsa-sha256", CanonicalizationSimple, CanonicalizationSimple},
		{"rsa mixed", rsaKey, "rsa", &rsaKey.PublicKey, "rsa-sha256", CanonicalizationRelaxed, CanonicalizationSimple},
		{"ed25519 relaxed", edPriv, "ed25519", edPub, "ed25519-sha256", CanonicalizationRelaxed, CanonicalizationRelaxed},
		{"ed25519 simple", edPriv, "ed25519", edPub, "ed25519-sha256", CanonicalizationSimple, CanonicalizationSimple},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var signed bytes.Buffer
			if err := Sign(&signed, bytes.NewReader(raw), &SignOptions{
				Domain: "example.com", Selector: "sel1", Signer: tc.signer,
				HeaderCanonicalization: tc.hc, BodyCanonicalization: tc.bc,
			}); err != nil {
				t.Fatal(err)
			}
			signedRaw := signed.Bytes()
			if !bytes.HasPrefix(signedRaw, []byte("DKIM-Signature: ")) || !bytes.HasSuffix(signedRaw, raw) {
				t.Fatalf("signed message shape wrong: %q", signedRaw[:80])
			}
			rec := map[string]string{"sel1._domainkey.example.com": pubTXT(t, tc.k, tc.pub)}
			vers, err := VerifyWithOptions(bytes.NewReader(signedRaw), &VerifyOptions{LookupTXT: lookupFor(rec)})
			if err != nil || len(vers) != 1 || vers[0].Err != nil {
				t.Fatalf("verify: %+v err=%v", vers, err)
			}
			if vers[0].Domain != "example.com" || vers[0].Selector != "sel1" {
				t.Fatalf("verification fields: %+v", vers[0])
			}
			// Tampering with the body must fail.
			tampered := bytes.Replace(signedRaw, []byte("Hello."), []byte("Forge."), 1)
			vers, err = VerifyWithOptions(bytes.NewReader(tampered), &VerifyOptions{LookupTXT: lookupFor(rec)})
			if err != nil || len(vers) != 1 || vers[0].Err == nil {
				t.Fatalf("tampered body accepted: %+v err=%v", vers, err)
			}
			// Tampering with a signed header must fail.
			tampered = bytes.Replace(signedRaw, []byte("Subject: signed"), []byte("Subject: forged"), 1)
			vers, err = VerifyWithOptions(bytes.NewReader(tampered), &VerifyOptions{LookupTXT: lookupFor(rec)})
			if err != nil || len(vers) != 1 || vers[0].Err == nil {
				t.Fatalf("tampered header accepted: %+v err=%v", vers, err)
			}
		})
	}
}

func TestVerifyMissingKeyAndTempFail(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("From: a@example.com\r\nSubject: x\r\n\r\nbody\r\n")
	var signed bytes.Buffer
	if err := Sign(&signed, bytes.NewReader(raw), &SignOptions{Domain: "example.com", Selector: "s", Signer: rsaKey}); err != nil {
		t.Fatal(err)
	}
	// Missing key is a permanent failure on the verification, not a global error.
	vers, err := VerifyWithOptions(bytes.NewReader(signed.Bytes()), &VerifyOptions{LookupTXT: lookupFor(map[string]string{})})
	if err != nil || len(vers) != 1 || vers[0].Err == nil || IsTempFail(vers[0].Err) {
		t.Fatalf("missing key: %+v err=%v", vers, err)
	}
	// DNS temporary error is per-signature (like go-msgauth), not a global error.
	tempLookup := func(string) ([]string, error) {
		return nil, &net.DNSError{IsTemporary: true}
	}
	vers, err = VerifyWithOptions(bytes.NewReader(signed.Bytes()), &VerifyOptions{LookupTXT: tempLookup})
	if err != nil || len(vers) != 1 || vers[0].Err == nil || !IsTempFail(vers[0].Err) {
		t.Fatalf("temp lookup: vers=%+v err=%v", vers, err)
	}
}

func TestVerifyRequiresFromIdentifierAndKeyHash(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte("From: a@example.com\r\nSubject: x\r\n\r\nbody\r\n")
	// Signing without From must not verify.
	var noFrom bytes.Buffer
	if err := Sign(&noFrom, bytes.NewReader(raw), &SignOptions{
		Domain: "example.com", Selector: "s", Signer: rsaKey, HeaderKeys: []string{"Subject"},
	}); err != nil {
		t.Fatal(err)
	}
	recFor := map[string]string{"s._domainkey.example.com": pubTXT(t, "rsa", &rsaKey.PublicKey)}
	vers, err := VerifyWithOptions(bytes.NewReader(noFrom.Bytes()), &VerifyOptions{LookupTXT: lookupFor(recFor)})
	if err != nil || len(vers) != 1 || vers[0].Err == nil {
		t.Fatalf("signature without From accepted: %+v err=%v", vers, err)
	}
	// Identifier domain must align with d=.
	var badID bytes.Buffer
	if err := Sign(&badID, bytes.NewReader(raw), &SignOptions{
		Domain: "example.com", Selector: "s", Signer: rsaKey, Identifier: "@other.example",
	}); err != nil {
		t.Fatal(err)
	}
	vers, err = VerifyWithOptions(bytes.NewReader(badID.Bytes()), &VerifyOptions{LookupTXT: lookupFor(recFor)})
	if err != nil || len(vers) != 1 || vers[0].Err == nil {
		t.Fatalf("misaligned identifier accepted: %+v err=%v", vers, err)
	}
	var goodID bytes.Buffer
	if err := Sign(&goodID, bytes.NewReader(raw), &SignOptions{
		Domain: "example.com", Selector: "s", Signer: rsaKey, Identifier: "@mail.example.com",
	}); err != nil {
		t.Fatal(err)
	}
	vers, err = VerifyWithOptions(bytes.NewReader(goodID.Bytes()), &VerifyOptions{LookupTXT: lookupFor(recFor)})
	if err != nil || len(vers) != 1 || vers[0].Err != nil {
		t.Fatalf("aligned subdomain identifier rejected: %+v err=%v", vers, err)
	}
	// Key record h= must allow the signature hash.
	der, _ := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	p := base64.StdEncoding.EncodeToString(der)
	sha1Only := map[string]string{"s._domainkey.example.com": "v=DKIM1; k=rsa; h=sha1; p=" + p}
	vers, err = VerifyWithOptions(bytes.NewReader(goodID.Bytes()), &VerifyOptions{LookupTXT: lookupFor(sha1Only)})
	if err != nil || len(vers) != 1 || vers[0].Err == nil {
		t.Fatalf("h=sha1 key accepted rsa-sha256: %+v err=%v", vers, err)
	}
}

func TestVerifyOneTempOneValidSignature(t *testing.T) {
	records := map[string]string{
		"brisbane._domainkey.football.example.com": "v=DKIM1; k=ed25519; p=11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=",
		"test._domainkey.football.example.com":     rfc8463RSA,
	}
	// Make the first signature's DNS lookup temporary and keep the second valid.
	lookup := func(domain string) ([]string, error) {
		if strings.HasPrefix(domain, "brisbane.") {
			return nil, &net.DNSError{IsTemporary: true}
		}
		return []string{records[domain]}, nil
	}
	vers, err := VerifyWithOptions(strings.NewReader(rfc8463Message), &VerifyOptions{LookupTXT: lookup})
	if err != nil || len(vers) != 2 {
		t.Fatalf("mixed temp/valid: vers=%+v err=%v", vers, err)
	}
	if !IsTempFail(vers[0].Err) || vers[1].Err != nil {
		t.Fatalf("mixed results = %+v", vers)
	}
}

func TestVerifyNoSignature(t *testing.T) {
	_, err := Verify(strings.NewReader("From: a@example.com\r\n\r\nbody\r\n"))
	if !errors.Is(err, ErrNoSignature) {
		t.Fatalf("err = %v", err)
	}
}

// RFC 8463 Appendix A signed message, public records and verification.
const rfc8463Message = "DKIM-Signature: v=1; a=ed25519-sha256; c=relaxed/relaxed;\r\n" +
	" d=football.example.com; i=@football.example.com;\r\n" +
	" q=dns/txt; s=brisbane; t=1528637909; h=from : to :\r\n" +
	" subject : date : message-id : from : subject : date;\r\n" +
	" bh=2jUSOH9NhtVGCQWNr9BrIAPreKQjO6Sn7XIkfJVOzv8=;\r\n" +
	" b=/gCrinpcQOoIfuHNQIbq4pgh9kyIK3AQUdt9OdqQehSwhEIug4D11Bus\r\n" +
	" Fa3bT3FY5OsU7ZbnKELq+eXdp1Q1Dw==\r\n" +
	"DKIM-Signature: v=1; a=rsa-sha256; c=relaxed/relaxed;\r\n" +
	" d=football.example.com; i=@football.example.com;\r\n" +
	" q=dns/txt; s=test; t=1528637909; h=from : to : subject :\r\n" +
	" date : message-id : from : subject : date;\r\n" +
	" bh=2jUSOH9NhtVGCQWNr9BrIAPreKQjO6Sn7XIkfJVOzv8=;\r\n" +
	" b=F45dVWDfMbQDGHJFlXUNB2HKfbCeLRyhDXgFpEL8GwpsRe0IeIixNTe3\r\n" +
	" DhCVlUrSjV4BwcVcOF6+FF3Zo9Rpo1tFOeS9mPYQTnGdaSGsgeefOsk2Jz\r\n" +
	" dA+L10TeYt9BgDfQNZtKdN1WO//KgIqXP7OdEFE4LjFYNcUxZQ4FADY+8=\r\n" +
	"From: Joe SixPack <joe@football.example.com>\r\n" +
	"To: Suzie Q <suzie@shopping.example.net>\r\n" +
	"Subject: Is dinner ready?\r\n" +
	"Date: Fri, 11 Jul 2003 21:00:37 -0700 (PDT)\r\n" +
	"Message-ID: <20030712040037.46341.5F8J@football.example.com>\r\n" +
	"\r\n" +
	"Hi.\r\n\r\nWe lost the game.  Are you hungry yet?\r\n\r\nJoe.\r\n"

const rfc8463RSA = "v=DKIM1; k=rsa; p=MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDkHlOQoBTzWR" +
	"iGs5V6NpP3idY6Wk08a5qhdR6wy5bdOKb2jLQiY/J16JYi0Qvx/byYzCNb3W91y3FutAC" +
	"DfzwQ/BC/e/8uBsCR+yz1Lxj+PL6lHvqMKrM3rG4hstT5QjvHO9PzoxZyVYLzBfO2EeC3" +
	"Ip3G+2kryOTIKT+l/K4w3QIDAQAB"

func TestRFC8463AppendixAVector(t *testing.T) {
	records := map[string]string{
		"brisbane._domainkey.football.example.com": "v=DKIM1; k=ed25519; p=11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=",
		"test._domainkey.football.example.com":     rfc8463RSA,
	}
	vers, err := VerifyWithOptions(strings.NewReader(rfc8463Message), &VerifyOptions{LookupTXT: lookupFor(records)})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if len(vers) != 2 {
		t.Fatalf("verifications = %d", len(vers))
	}
	for _, v := range vers {
		if v.Err != nil {
			t.Errorf("signature %s/%s failed: %v", v.Domain, v.Selector, v.Err)
		}
	}
}

func TestRFC6376BodyHashVectors(t *testing.T) {
	simple := sha256.Sum256(canonicalizeBody(nil, CanonicalizationSimple))
	if got := base64.StdEncoding.EncodeToString(simple[:]); got != "frcCV1k9oG9oKj3dpUqdJg1PxRT2RSN/XKdLCPjaYaY=" {
		t.Fatalf("simple empty body hash = %s", got)
	}
	relaxed := sha256.Sum256(canonicalizeBody(nil, CanonicalizationRelaxed))
	if got := base64.StdEncoding.EncodeToString(relaxed[:]); got != "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=" {
		t.Fatalf("relaxed empty body hash = %s", got)
	}
	// RFC 6376 3.4.5 relaxed body example.
	body := []byte(" C \r\nD \t\t E \r\n\r\n\r\n")
	want := " C\r\nD E\r\n"
	if got := string(canonicalizeBody(body, CanonicalizationRelaxed)); got != want {
		t.Fatalf("relaxed body = %q, want %q", got, want)
	}
	// Only CRLF delimits lines; bare LF/CR bytes stay in the line.
	if got := string(canonicalizeBody([]byte("a\nb"), CanonicalizationSimple)); got != "a\nb\r\n" {
		t.Fatalf("bare LF simple body = %q", got)
	}
	if got := string(canonicalizeBody([]byte("a\rb"), CanonicalizationSimple)); got != "a\rb\r\n" {
		t.Fatalf("bare CR simple body = %q", got)
	}
}

func TestVerifyHardeningRejectsSHA1ZeroLAndMalformedTags(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubTXT := "v=DKIM1; k=rsa; p=" + base64.StdEncoding.EncodeToString(pubDER)
	queries := 0
	lookup := func(string) ([]string, error) {
		queries++
		return []string{pubTXT}, nil
	}
	makeMsg := func(sig string) string {
		return "DKIM-Signature: " + sig + "\r\nFrom: a@example.com\r\nSubject: hi\r\n\r\nbody\r\n"
	}

	// rsa-sha1 must be rejected without even querying DNS.
	vs, err := VerifyWithOptions(strings.NewReader(makeMsg("v=1; a=rsa-sha1; d=example.com; s=sel; h=from; bh=AAAA; b=BBBB")), &VerifyOptions{LookupTXT: lookup})
	if err != nil || len(vs) != 1 || vs[0].Err == nil || !strings.Contains(vs[0].Err.Error(), "unsupported algorithm") {
		t.Fatalf("rsa-sha1 result = %+v err=%v", vs, err)
	}
	if queries != 0 {
		t.Fatalf("rsa-sha1 triggered %d DNS lookups", queries)
	}

	// l=0 must be rejected.
	vs, err = VerifyWithOptions(strings.NewReader(makeMsg("v=1; a=rsa-sha256; d=example.com; s=sel; h=from; l=0; bh=AAAA; b=BBBB")), &VerifyOptions{LookupTXT: lookup})
	if err != nil || len(vs) != 1 || vs[0].Err == nil || !strings.Contains(vs[0].Err.Error(), "invalid l tag") {
		t.Fatalf("l=0 result = %+v err=%v", vs, err)
	}

	// Malformed trailing garbage in x= and l= must be rejected.
	vs, err = VerifyWithOptions(strings.NewReader(makeMsg("v=1; a=rsa-sha256; d=example.com; s=sel; h=from; x=123abc; bh=AAAA; b=BBBB")), &VerifyOptions{LookupTXT: lookup})
	if err != nil || len(vs) != 1 || vs[0].Err == nil || !strings.Contains(vs[0].Err.Error(), "invalid x tag") {
		t.Fatalf("malformed x result = %+v err=%v", vs, err)
	}
	vs, err = VerifyWithOptions(strings.NewReader(makeMsg("v=1; a=rsa-sha256; d=example.com; s=sel; h=from; l=4xyz; bh=AAAA; b=BBBB")), &VerifyOptions{LookupTXT: lookup})
	if err != nil || len(vs) != 1 || vs[0].Err == nil || !strings.Contains(vs[0].Err.Error(), "invalid l tag") {
		t.Fatalf("malformed l result = %+v err=%v", vs, err)
	}

	// More than maxSignatures headers are capped at maxSignatures.
	var many strings.Builder
	for i := 0; i < maxSignatures+5; i++ {
		many.WriteString("DKIM-Signature: v=1; a=rsa-sha256; d=example.com; s=sel; h=from; bh=AAAA; b=BBBB\r\n")
	}
	many.WriteString("From: a@example.com\r\nSubject: hi\r\n\r\nbody\r\n")
	vs, err = VerifyWithOptions(strings.NewReader(many.String()), &VerifyOptions{LookupTXT: lookup})
	if err != nil || len(vs) != maxSignatures {
		t.Fatalf("len(vs) = %d, want %d (err=%v)", len(vs), maxSignatures, err)
	}
}
