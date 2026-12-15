package smsprovider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestPlivoSend(t *testing.T) {
	var path, user, pass string
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		var ok bool
		user, pass, ok = r.BasicAuth()
		if !ok {
			t.Error("missing basic auth")
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &payload)
		_, _ = io.WriteString(w, `{"message_uuid":["uuid-1"],"message":"message(s) queued"}`)
	}))
	defer srv.Close()
	p, err := NewPlivo(PlivoConfig{AuthID: "MA123", AuthToken: "tok", BaseURL: srv.URL, From: "+15551230000"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.Send(context.Background(), Message{To: "+15559876543", Body: "hi", MediaURLs: []string{"https://x/a.jpg"}})
	if err != nil {
		t.Fatal(err)
	}
	if id != "uuid-1" || path != "/v1/Account/MA123/Message/" || user != "MA123" || pass != "tok" {
		t.Fatalf("id=%q path=%q user=%q", id, path, user)
	}
	if payload["src"] != "+15551230000" || payload["dst"] != "+15559876543" || payload["text"] != "hi" || payload["type"] != "mms" {
		t.Fatalf("payload=%v", payload)
	}
}

func TestPlivoClassification(t *testing.T) {
	for _, tc := range []struct {
		status    int
		transient bool
	}{
		{429, true}, {500, true}, {400, false}, {401, false}, {422, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, `{"message":"boom"}`)
		}))
		p, err := NewPlivo(PlivoConfig{AuthID: "MA", AuthToken: "t", BaseURL: srv.URL, From: "+1"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Send(context.Background(), Message{To: "+2", Body: "x"})
		srv.Close()
		if err == nil || IsTransient(err) != tc.transient {
			t.Fatalf("status %d err=%v transient=%v", tc.status, err, tc.transient)
		}
	}
}

func plivoSig(token, payload string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(payload))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestVerifyPlivoV2Signature(t *testing.T) {
	token, nonce := "auth-token", "nonce-42"
	fullURL := "https://app.example.com/hooks/plivo"
	sig := plivoSig(token, fullURL+nonce)
	if !VerifyPlivoV2Signature(token, fullURL, nonce, sig) {
		t.Fatal("valid V2 signature rejected")
	}
	// Query and fragment are stripped before signing.
	if !VerifyPlivoV2Signature(token, fullURL+"?b=2&a=1#frag", nonce, sig) {
		t.Fatal("V2 signature with stripped query rejected")
	}
	if VerifyPlivoV2Signature(token, fullURL, nonce, plivoSig(token, fullURL+"other")) {
		t.Fatal("V2 wrong nonce accepted")
	}
	if VerifyPlivoV2Signature("", fullURL, nonce, sig) {
		t.Fatal("V2 empty token accepted")
	}
	if VerifyPlivoV2Signature(token, fullURL, "", sig) {
		t.Fatal("V2 empty nonce accepted")
	}
	if VerifyPlivoV2Signature(token, "://bad", nonce, sig) {
		t.Fatal("V2 invalid URL accepted")
	}
	if VerifyPlivoV2Signature(token, "ftp://app.example.com/hooks/plivo", nonce, sig) {
		t.Fatal("V2 non-http URL accepted")
	}
	if VerifyPlivoV2Signature(token, fullURL, nonce, "") {
		t.Fatal("V2 empty signature accepted")
	}
	if VerifyPlivoV2Signature("wrong", fullURL, nonce, sig) {
		t.Fatal("V2 wrong token accepted")
	}
}

func TestVerifyPlivoV3Signature(t *testing.T) {
	token, nonce := "auth-token", "nonce-42"

	// GET with unsorted query params: keys sorted, only the first
	// value per key signed (a=1, the first a seen), so a=1&b=2.
	getURL := "https://app.example.com/hooks/plivo?b=2&a=1&a=0"
	getBase := "https://app.example.com/hooks/plivo?a=1&b=2"
	getSig := plivoSig(token, getBase+"."+nonce)
	if !VerifyPlivoV3Signature(token, "GET", getURL, nonce, nil, getSig) {
		t.Fatal("valid V3 GET signature rejected")
	}
	// GET without query.
	plainURL := "https://app.example.com/hooks/plivo"
	plainSig := plivoSig(token, plainURL+"."+nonce)
	if !VerifyPlivoV3Signature(token, "GET", plainURL, nonce, nil, plainSig) {
		t.Fatal("valid V3 GET (no query) signature rejected")
	}
	// POST with query + sorted POST params (k+v concatenation).
	postURL := "https://app.example.com/hooks/plivo?z=9&y=1"
	postParams := url.Values{"b": {"2", "1"}, "a": {"x"}}
	postBase := "https://app.example.com/hooks/plivo?y=1&z=9.axb1b2"
	postSig := plivoSig(token, postBase+"."+nonce)
	if !VerifyPlivoV3Signature(token, "POST", postURL, nonce, postParams, postSig) {
		t.Fatalf("valid V3 POST signature rejected (base %s)", postBase)
	}
	// POST without query: the sorted POST params hang off a "?", not ".".
	postBase2 := "https://app.example.com/hooks/plivo?axb1b2"
	postSig2 := plivoSig(token, postBase2+"."+nonce)
	if !VerifyPlivoV3Signature(token, "POST", plainURL, nonce, postParams, postSig2) {
		t.Fatal("valid V3 POST (no query) signature rejected")
	}
	// POST with neither query nor params: base is bare URL.
	if !VerifyPlivoV3Signature(token, "POST", plainURL, nonce, nil, plainSig) {
		t.Fatal("valid V3 POST (bare) signature rejected")
	}
	// Comma-separated multi-signature header: any candidate may match.
	if !VerifyPlivoV3Signature(token, "GET", getURL, nonce, nil, "bogus, "+getSig+", other") {
		t.Fatal("V3 comma-separated signature rejected")
	}
	// Rejections.
	if VerifyPlivoV3Signature(token, "DELETE", getURL, nonce, nil, getSig) {
		t.Fatal("V3 invalid method accepted")
	}
	tampered := url.Values{"b": {"2", "1"}, "a": {"y"}}
	if VerifyPlivoV3Signature(token, "POST", postURL, nonce, tampered, postSig) {
		t.Fatal("V3 tampered POST param accepted")
	}
	if VerifyPlivoV3Signature(token, "GET", "https://app.example.com/hooks/plivo?b=3&a=1&a=0", nonce, nil, getSig) {
		t.Fatal("V3 tampered query accepted")
	}
	if VerifyPlivoV3Signature("wrong", "GET", getURL, nonce, nil, getSig) {
		t.Fatal("V3 wrong token accepted")
	}
	if VerifyPlivoV3Signature(token, "GET", getURL, "", nil, getSig) {
		t.Fatal("V3 empty nonce accepted")
	}
	if VerifyPlivoV3Signature(token, "GET", getURL, nonce, nil, "") {
		t.Fatal("V3 empty signature accepted")
	}
	if VerifyPlivoV3Signature("", "GET", getURL, nonce, nil, getSig) {
		t.Fatal("V3 empty token accepted")
	}
	if VerifyPlivoV3Signature(token, "GET", "://bad", nonce, nil, getSig) {
		t.Fatal("V3 invalid URL accepted")
	}
}

func TestVerifyPlivoV3SignaturePostSeparatorsAndRepeatedKeys(t *testing.T) {
	token, nonce := "auth-token", "nonce-42"
	plainURL := "https://app.example.com/hooks/plivo"
	postParams := url.Values{"b": {"2"}, "a": {"x"}}

	// No-query POST with form params: base is URL + "?" + sortedPost
	// (sortedPost is the k+v concatenation "ax" + "b2").
	noQuerySig := plivoSig(token, plainURL+"?axb2"+"."+nonce)
	if !VerifyPlivoV3Signature(token, "POST", plainURL, nonce, postParams, noQuerySig) {
		t.Fatal("V3 no-query POST with ? separator rejected")
	}
	oldStyleSig := plivoSig(token, plainURL+".axb2"+"."+nonce)
	if VerifyPlivoV3Signature(token, "POST", plainURL, nonce, postParams, oldStyleSig) {
		t.Fatal("V3 no-query POST with old . separator accepted")
	}

	// Query + POST: base is URL + "?" + sortedQuery + "." + sortedPost.
	queryURL := "https://app.example.com/hooks/plivo?z=9&y=1"
	queryPostSig := plivoSig(token, "https://app.example.com/hooks/plivo?y=1&z=9.axb2"+"."+nonce)
	if !VerifyPlivoV3Signature(token, "POST", queryURL, nonce, postParams, queryPostSig) {
		t.Fatal("V3 query+POST signature rejected")
	}

	// Repeated query keys: only the first value per key is signed.
	repeatedURL := "https://app.example.com/hooks/plivo?a=first&a=second&b=1"
	repeatedSig := plivoSig(token, "https://app.example.com/hooks/plivo?a=first&b=1"+"."+nonce)
	if !VerifyPlivoV3Signature(token, "GET", repeatedURL, nonce, nil, repeatedSig) {
		t.Fatal("V3 repeated-key GET (first value only) rejected")
	}
	allValuesSig := plivoSig(token, "https://app.example.com/hooks/plivo?a=first&a=second&b=1"+"."+nonce)
	if VerifyPlivoV3Signature(token, "GET", repeatedURL, nonce, nil, allValuesSig) {
		t.Fatal("V3 repeated-key GET signing every value accepted")
	}
}
