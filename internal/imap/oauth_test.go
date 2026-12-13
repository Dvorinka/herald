package imap

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestXOAUTH2PayloadShape(t *testing.T) {
	encoded, err := XOAUTH2Payload("support@example.com", "token123")
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	want := "user=support@example.com\x01auth=Bearer token123\x01\x01"
	if string(decoded) != want {
		t.Fatalf("payload = %q, want %q", decoded, want)
	}
	if _, err := XOAUTH2Payload("bad\x01user", "token"); err == nil {
		t.Fatalf("separator in username must be refused")
	}
	if _, err := XOAUTH2Payload("user@example.com", "bad\r\ntoken"); err == nil {
		t.Fatalf("line break in token must be refused")
	}
}

func TestInferOAuthProvider(t *testing.T) {
	cases := map[string]OAuthProvider{
		"imap.gmail.com":        OAuthGoogle,
		"imap.googleapis.com":   OAuthGoogle,
		"outlook.office365.com": OAuthMicrosoft,
		"imap-mail.outlook.com": OAuthMicrosoft,
		"imap.example.com":      "",
		"":                      "",
	}
	for host, want := range cases {
		if got := InferOAuthProvider(host); got != want {
			t.Errorf("InferOAuthProvider(%q) = %q, want %q", host, got, want)
		}
	}
	if got := ResolveOAuthProvider("microsoft", "imap.gmail.com"); got != OAuthMicrosoft {
		t.Errorf("explicit provider must win over host inference, got %q", got)
	}
	if got := ResolveOAuthProvider("yahoo", "imap.gmail.com"); got != "" {
		t.Errorf("unknown stored provider must not resolve, got %q", got)
	}
	if GoogleTokenURL != "https://oauth2.googleapis.com/token" {
		t.Errorf("google token endpoint = %q", GoogleTokenURL)
	}
	if MicrosoftTokenURL != "https://login.microsoftonline.com/common/oauth2/v2.0/token" {
		t.Errorf("microsoft token endpoint = %q", MicrosoftTokenURL)
	}
}

func TestExchangeRefreshTokenShapes(t *testing.T) {
	var forms []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		forms = append(forms, r.Form)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"at-1","refresh_token":"rt-2","expires_in":3600}`))
	}))
	t.Cleanup(srv.Close)

	google, err := ExchangeRefreshToken(context.Background(), srv.Client(), srv.URL, OAuthGoogle, "cid", "sec", "rt-1")
	if err != nil {
		t.Fatal(err)
	}
	if google.AccessToken != "at-1" || google.RefreshToken != "rt-2" {
		t.Fatalf("google result = %+v", google)
	}
	if got := forms[0].Get("scope"); got != "" {
		t.Fatalf("google refresh must not send scope, got %q", got)
	}

	microsoft, err := ExchangeRefreshToken(context.Background(), srv.Client(), srv.URL, OAuthMicrosoft, "cid", "sec", "rt-1")
	if err != nil {
		t.Fatal(err)
	}
	if microsoft.AccessToken != "at-1" {
		t.Fatalf("microsoft result = %+v", microsoft)
	}
	scope := forms[1].Get("scope")
	if !strings.Contains(scope, "IMAP.AccessAsUser.All") {
		t.Fatalf("microsoft refresh scope = %q, want the IMAP scope", scope)
	}
	for i, form := range forms {
		if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "rt-1" ||
			form.Get("client_id") != "cid" || form.Get("client_secret") != "sec" {
			t.Fatalf("form %d = %v", i, form)
		}
	}
}

func TestExchangeRefreshTokenError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"temporarily_unavailable"}`))
	}))
	t.Cleanup(srv.Close)
	_, err := ExchangeRefreshToken(context.Background(), srv.Client(), srv.URL, OAuthGoogle, "cid", "sec", "rt-1")
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("5xx must surface as an exchange error, got %v", err)
	}
	if _, err := ExchangeRefreshToken(context.Background(), srv.Client(), srv.URL, OAuthGoogle, "", "sec", "rt-1"); err == nil {
		t.Fatalf("missing client id must fail before any request")
	}
}
