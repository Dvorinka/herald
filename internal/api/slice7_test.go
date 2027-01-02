package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestSlice7SmartConnections(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	g, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	cfCreated := 0
	cfUpdated := 0
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cf-onetime-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"message":"bad token"}]}`))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/zones":
			if r.URL.Query().Get("name") == "acme.test" {
				_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"zone_1","name":"acme.test"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/zones/zone_1/dns_records":
			if r.URL.Query().Get("type") == "TXT" && r.URL.Query().Get("name") == "mail.acme.test" {
				_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"rec_existing","content":"old"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/zones/zone_1/dns_records/"):
			cfUpdated++
			_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/zones/zone_1/dns_records":
			cfCreated++
			_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cfSrv.Close()

	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.test-access","refresh_token":"1//test-refresh"}`))
	}))
	defer oauthSrv.Close()

	t.Setenv("HERALD_GMAIL_OAUTH_CLIENT_ID", "gmail-client-id")
	t.Setenv("HERALD_GMAIL_OAUTH_CLIENT_SECRET", "gmail-secret")

	d := deps(pool)
	d.SecretKey = secret.Key{1, 2, 3, 4}
	d.WebhookGuard = g
	d.PublicURL = "https://herald.example.test"
	d.CloudflareAPIBase = cfSrv.URL
	d.MailboxOAuthAuthURL = "https://accounts.google.example/auth"
	d.MailboxOAuthTokenURL = oauthSrv.URL
	r := New(d)

	ctx := context.Background()
	proj, _, rawKey, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	u1, err := st.BootstrapUser(ctx, "Owner", "owner@acme.test", dummyPasswordHash, proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	otherProj, _, _, err := st.CreateProject(ctx, "other", "Other", []apikey.Scope{apikey.Admin}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	u2, err := st.CreateOIDCUser(ctx, "Other User", "other@acme.test", dummyPasswordHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddMembership(ctx, otherProj.ID, u2.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	sess1, sh1, _ := newToken()
	csrf1, ch1, _ := newToken()
	if _, err := st.CreateSession(ctx, u1.ID, sh1, ch1, time.Now().UTC().Add(sessionTTL), "127.0.0.1", "test"); err != nil {
		t.Fatal(err)
	}
	sess2, sh2, _ := newToken()
	csrf2, ch2, _ := newToken()
	if _, err := st.CreateSession(ctx, u2.ID, sh2, ch2, time.Now().UTC().Add(sessionTTL), "127.0.0.1", "test"); err != nil {
		t.Fatal(err)
	}

	authHdr := map[string]string{"Authorization": "Bearer " + rawKey, "Herald-Project": "acme"}

	// 1. Create domain and sync DNS via Cloudflare one-shot token.
	domRec, _, _ := doJSON(t, r, http.MethodPost, "/v1/domains", `{"name":"mail.acme.test"}`, authHdr)
	if domRec.Code != http.StatusCreated {
		t.Fatalf("create domain: %d %s", domRec.Code, domRec.Body)
	}
	var dom struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(domRec.Body.Bytes(), &dom)
	cfRec, _, _ := doJSON(t, r, http.MethodPost, "/v1/domains/"+dom.ID+"/dns-sync/cloudflare", `{"api_token":"cf-onetime-token"}`, authHdr)
	if cfRec.Code != http.StatusOK {
		t.Fatalf("cf sync: %d %s", cfRec.Code, cfRec.Body)
	}
	if cfCreated+cfUpdated == 0 {
		t.Fatalf("expected DNS records created or updated, got created=%d updated=%d body=%s", cfCreated, cfUpdated, cfRec.Body)
	}

	// 2. Copy credentials from existing SMS sender (same kind OK, mismatch rejected).
	s1, _, _ := doJSON(t, r, http.MethodPost, "/v1/sms/senders", `{"name":"Primary Twilio","kind":"twilio","from_number":"+15551234567","credentials":{"account_sid":"AC123","auth_token":"tok123"}}`, authHdr)
	if s1.Code != http.StatusCreated {
		t.Fatalf("create sms sender 1: %d %s", s1.Code, s1.Body)
	}
	var sms1 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(s1.Body.Bytes(), &sms1)
	s2, _, _ := doJSON(t, r, http.MethodPost, "/v1/sms/senders", `{"name":"Secondary Twilio","kind":"twilio","from_number":"+15551234568","copy_credentials_from_sender_id":"`+sms1.ID+`"}`, authHdr)
	if s2.Code != http.StatusCreated {
		t.Fatalf("create sms sender 2 with copied creds: %d %s", s2.Code, s2.Body)
	}
	badCopy, _, _ := doJSON(t, r, http.MethodPost, "/v1/sms/senders", `{"name":"Bad Plivo","kind":"plivo","from_number":"+15551234569","copy_credentials_from_sender_id":"`+sms1.ID+`"}`, authHdr)
	if badCopy.Code != http.StatusBadRequest {
		t.Fatalf("cross-kind sms copy: %d %s", badCopy.Code, badCopy.Body)
	}

	// 3. Copy credentials from existing Voice sender.
	v1, _, _ := doJSON(t, r, http.MethodPost, "/v1/voice/senders", `{"name":"Voice 1","kind":"twilio","from_number":"+15551234570","credentials":{"account_sid":"AC999","auth_token":"vtok999"}}`, authHdr)
	if v1.Code != http.StatusCreated {
		t.Fatalf("create voice sender 1: %d %s", v1.Code, v1.Body)
	}
	var vs1 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(v1.Body.Bytes(), &vs1)
	v2, _, _ := doJSON(t, r, http.MethodPost, "/v1/voice/senders", `{"name":"Voice 2","kind":"twilio","from_number":"+15551234571","copy_credentials_from_sender_id":"`+vs1.ID+`"}`, authHdr)
	if v2.Code != http.StatusCreated {
		t.Fatalf("create voice sender 2 with copied creds: %d %s", v2.Code, v2.Body)
	}

	// 4. Mailbox OAuth start + callback (cookie-only browser redirect, cross-user rejected).
	srcRec, _, _ := doJSON(t, r, http.MethodPost, "/v1/inbound-sources", `{"name":"Support Gmail","type":"gmail","credentials":{"access_token":"seed"}}`, authHdr)
	if srcRec.Code != http.StatusCreated {
		t.Fatalf("create gmail source: %d %s", srcRec.Code, srcRec.Body)
	}
	var src struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(srcRec.Body.Bytes(), &src)

	startReq := httptest.NewRequest(http.MethodGet, "/v1/inbound-sources/oauth/start?provider=gmail&source_id="+url.QueryEscape(src.ID)+"&project=acme", nil)
	startReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess1})
	startRec := httptest.NewRecorder()
	r.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusFound {
		t.Fatalf("oauth start: %d %s", startRec.Code, startRec.Body)
	}
	loc, _ := url.Parse(startRec.Header().Get("Location"))
	stateVal := loc.Query().Get("state")
	var oauthCookie *http.Cookie
	for _, ck := range startRec.Result().Cookies() {
		if ck.Name == mailboxOAuthCookie {
			oauthCookie = ck
		}
	}
	if oauthCookie == nil || stateVal == "" {
		t.Fatalf("missing oauth cookie or state")
	}

	// Cross-user callback rejected with 403.
	crossReq := httptest.NewRequest(http.MethodGet, "/v1/inbound-sources/oauth/callback?code=abc&state="+url.QueryEscape(stateVal), nil)
	crossReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess2})
	crossReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf2})
	crossReq.AddCookie(oauthCookie)
	crossRec := httptest.NewRecorder()
	r.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("cross-user oauth callback: %d %s", crossRec.Code, crossRec.Body)
	}

	// Valid callback seals refresh token and redirects to Providers.
	cbReq := httptest.NewRequest(http.MethodGet, "/v1/inbound-sources/oauth/callback?code=abc&state="+url.QueryEscape(stateVal), nil)
	cbReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess1})
	cbReq.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrf1})
	cbReq.AddCookie(oauthCookie)
	cbRec := httptest.NewRecorder()
	r.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound || !strings.Contains(cbRec.Header().Get("Location"), "/p/acme/providers?oauth=connected") {
		t.Fatalf("oauth callback: %d loc=%q body=%s", cbRec.Code, cbRec.Header().Get("Location"), cbRec.Body)
	}
	updatedSrc, err := st.GetInboundSource(ctx, proj.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := secret.OpenWith(nil, d.SecretKey, updatedSrc.CredentialsEncrypted)
	if err != nil || !bytes.Contains(plain, []byte("1//test-refresh")) {
		t.Fatalf("expected sealed refresh token on inbound source, err=%v plain=%s", err, plain)
	}
}
