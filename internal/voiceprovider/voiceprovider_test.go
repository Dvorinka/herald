package voiceprovider

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Matches Twilio HMAC-SHA1 verification test.
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func TestBuildTwimlEscapesContent(t *testing.T) {
	twiml := BuildTwiml(DialRequest{
		TTSText:     `Your code is <1234> & "56"`,
		TTSVoice:    `alice"`,
		TTSLanguage: "en-US",
	})
	if strings.Contains(twiml, "<1234>") {
		t.Fatalf("unescaped TTS text: %s", twiml)
	}
	if !strings.Contains(twiml, `&lt;1234&gt; &amp; &#34;56&#34;`) {
		t.Fatalf("missing escaped text: %s", twiml)
	}
	play := BuildTwiml(DialRequest{AudioURL: "https://example.com/a.mp3?x=1&y=2"})
	if !strings.Contains(play, "<Play>https://example.com/a.mp3?x=1&amp;y=2</Play>") {
		t.Fatalf("bad Play TwiML: %s", play)
	}
}

func TestAdaptersDialAndFetchRecording(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/Calls.json"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"sid":"CA123","status":"queued"}`))
		case r.URL.Path == "/v2/calls":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"call_control_id":"v3:abc"}}`))
		case strings.Contains(r.URL.Path, "/Call/"):
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"request_uuid":"plv-99"}`))
		case r.URL.Path == "/bridge/dial":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"provider_call_id":"sip-42","status":"ringing"}`))
		case r.URL.Path == "/rec.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("MP3BYTES"))
		case r.URL.Path == "/fail":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("busy"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	cases := []struct {
		name   string
		kind   string
		creds  Credentials
		cfg    Config
		wantID string
	}{
		{"twilio", "twilio", Credentials{AccountSID: "AC1", AuthToken: "tok"}, Config{BaseURL: srv.URL}, "CA123"},
		{"telnyx", "telnyx", Credentials{APIKey: "key", ConnectionID: "conn"}, Config{BaseURL: srv.URL}, "v3:abc"},
		{"plivo", "plivo", Credentials{AuthID: "MA1", AuthToken: "tok"}, Config{BaseURL: srv.URL, AnswerURL: "https://example.com/ans"}, "plv-99"},
		{"http", "http", Credentials{APIKey: "tok"}, Config{Endpoint: srv.URL + "/bridge/dial", AuthStyle: "bearer"}, "sip-42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snd, err := New(tc.kind, tc.creds, tc.cfg, "+14155550100", srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			res, err := snd.Dial(ctx, DialRequest{ID: "vc_1", To: "+14155550199", TTSText: "Hello"})
			if err != nil {
				t.Fatal(err)
			}
			if res.ProviderCallID != tc.wantID {
				t.Fatalf("ProviderCallID = %q, want %q", res.ProviderCallID, tc.wantID)
			}
			data, ct, err := snd.FetchRecording(ctx, srv.URL+"/rec.mp3")
			if err != nil || string(data) != "MP3BYTES" || ct != "audio/mpeg" {
				t.Fatalf("FetchRecording = (%q, %q, %v)", data, ct, err)
			}
		})
	}

	failSender, _ := New("http", Credentials{}, Config{Endpoint: srv.URL + "/fail"}, "+14155550100", srv.Client())
	if _, err := failSender.Dial(ctx, DialRequest{ID: "vc_2", To: "+14155550199", TTSText: "Hello"}); !IsTransient(err) {
		t.Fatalf("expected transient error on 503, got %v", err)
	}
}

func TestRecordingFetchDoesNotLeakCredentialsToForeignHost(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("MP3BYTES"))
	}))
	defer srv.Close()
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls["foreign"] = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("FOREIGN"))
	}))
	defer foreign.Close()

	ctx := context.Background()
	cases := []struct {
		name  string
		kind  string
		creds Credentials
		cfg   Config
	}{
		{"twilio", "twilio", Credentials{AccountSID: "AC1", AuthToken: "tok"}, Config{BaseURL: srv.URL}},
		{"telnyx", "telnyx", Credentials{APIKey: "key", ConnectionID: "conn"}, Config{BaseURL: srv.URL}},
		{"plivo", "plivo", Credentials{AuthID: "MA1", AuthToken: "tok"}, Config{BaseURL: srv.URL}},
		{"http", "http", Credentials{APIKey: "gateway-token"}, Config{Endpoint: srv.URL + "/bridge/dial", AuthStyle: "bearer"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snd, err := New(tc.kind, tc.creds, tc.cfg, "+14155550100", srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := snd.FetchRecording(ctx, foreign.URL+"/rec.mp3"); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			foreignAuth := calls["foreign"]
			mu.Unlock()
			if foreignAuth != "" {
				t.Fatalf("provider credentials sent to foreign recording host: Authorization=%q", foreignAuth)
			}
			if _, _, err := snd.FetchRecording(ctx, srv.URL+"/trusted.mp3"); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			trustedAuth := calls["/trusted.mp3"]
			mu.Unlock()
			if trustedAuth == "" {
				t.Fatal("configured provider origin did not receive credentials")
			}
		})
	}
}

func TestWebhookSignatureVerifiers(t *testing.T) {
	// Twilio HMAC-SHA1.
	params := url.Values{"CallStatus": {"completed"}, "CallSid": {"CA1"}}
	fullURL := "https://herald.test/feedback/voice/twilio/vcs_1"
	mac := hmac.New(sha1.New, []byte("secret"))
	mac.Write([]byte(fullURL + "CallSidCA1CallStatuscompleted"))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !VerifyTwilioSignature("secret", fullURL, params, sig) {
		t.Fatal("expected valid Twilio signature")
	}
	if VerifyTwilioSignature("secret", fullURL, params, "bad") {
		t.Fatal("rejected invalid Twilio signature expected")
	}

	// Generic HTTP HMAC-SHA256.
	body := []byte(`{"call_id":"sip-1","status":"completed"}`)
	h := hmac.New(sha256.New, []byte("cbsec"))
	h.Write(body)
	hsig := "sha256=" + hex.EncodeToString(h.Sum(nil))
	if !VerifyHTTPSignature("cbsec", body, hsig) {
		t.Fatal("expected valid HTTP signature")
	}
	if VerifyHTTPSignature("cbsec", body, "sha256=deadbeef") {
		t.Fatal("rejected invalid HTTP signature expected")
	}
}
