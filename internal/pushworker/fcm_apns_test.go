package pushworker

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/pushprovider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func devRSAKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func devECKeyPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}))
}

func sealPushCreds(t *testing.T, c store.PushCredentials) []byte {
	t.Helper()
	plain, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secret.Seal(secret.Key{}, plain)
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func makeDeviceSub(t *testing.T, st *store.Store, projID, token string, senderID *string) store.PushSubscription {
	t.Helper()
	ctx := context.Background()
	sealed, err := secret.Seal(secret.Key{}, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	sub, _, err := st.UpsertPushSubscription(ctx, store.PushSubscription{
		ProjectID: projID, Endpoint: token, KeysEncrypted: sealed, SenderID: senderID,
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

func TestPushWorkerRoutesFCM(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var gotToken, gotTitle string
	unregistered := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"ya29.mock","expires_in":3600}`))
		case "/send":
			body, _ := io.ReadAll(r.Body)
			var payload struct {
				Message struct {
					Token        string `json:"token"`
					Notification struct {
						Title string `json:"title"`
					} `json:"notification"`
				} `json:"message"`
			}
			_ = json.Unmarshal(body, &payload)
			gotToken, gotTitle = payload.Message.Token, payload.Message.Notification.Title
			if unregistered {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":{"code":404,"status":"UNREGISTERED","message":"gone"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"name":"projects/p/messages/1"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	snd, err := st.CreatePushSender(ctx, store.PushSender{
		ProjectID: proj.ID, Kind: "fcm", Name: "Android", Enabled: true,
		CredentialsEncrypted: sealPushCreds(t, store.PushCredentials{
			ServiceAccountEmail: "svc@p.iam.gserviceaccount.com", PrivateKey: devRSAKeyPEM(t),
		}),
		ConfigJSON: json.RawMessage(`{"project_id":"p"}`),
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	sub := makeDeviceSub(t, st, proj.ID, "fcm-reg-token-1", &snd.ID)
	m, _, err := st.CreatePushMessage(ctx, store.CreatePushInput{
		ProjectID: proj.ID, SubscriptionID: sub.ID, Title: "Shipped", Body: "On its way",
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.SenderID == nil || *m.SenderID != snd.ID {
		t.Fatalf("message sender not derived: %v", m.SenderID)
	}
	w := New(st, secret.Key{}, pushprovider.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithFCMEndpoints(srv.URL+"/send", srv.URL+"/token"))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetPushMessage(ctx, proj.ID, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.ProviderMessageID == nil || *got.ProviderMessageID != "projects/p/messages/1" {
		t.Fatalf("after FCM send: status=%s provider=%v err=%v", got.Status, got.ProviderMessageID, got.LastError)
	}
	if gotToken != "fcm-reg-token-1" || gotTitle != "Shipped" {
		t.Fatalf("fcm payload token=%q title=%q", gotToken, gotTitle)
	}

	// UNREGISTERED marks the subscription gone and fails the message.
	unregistered = true
	m2, _, err := st.CreatePushMessage(ctx, store.CreatePushInput{
		ProjectID: proj.ID, SubscriptionID: sub.ID, Title: "Again", Body: "Second",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got2, _ := st.GetPushMessage(ctx, proj.ID, m2.ID)
	if got2.Status != "failed" {
		t.Fatalf("unregistered message status=%s want failed", got2.Status)
	}
	subAfter, err := st.GetPushSubscription(ctx, proj.ID, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if subAfter.Status != "gone" {
		t.Fatalf("subscription status=%s want gone after UNREGISTERED", subAfter.Status)
	}
}

func TestPushWorkerRoutesAPNS(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t))
	proj, _, _, err := st.CreateProject(ctx, "acme", "Acme", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	var gotPath, gotTopic string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotTopic = r.Header.Get("apns-topic")
		w.Header().Set("apns-id", "apns-xyz")
		w.WriteHeader(200)
	}))
	defer srv.Close()

	snd, err := st.CreatePushSender(ctx, store.PushSender{
		ProjectID: proj.ID, Kind: "apns", Name: "iOS", Enabled: true,
		CredentialsEncrypted: sealPushCreds(t, store.PushCredentials{PrivateKey: devECKeyPEM(t)}),
		ConfigJSON:           json.RawMessage(`{"team_id":"T1","key_id":"K1","bundle_id":"com.example.app"}`),
	}, store.EventActor{})
	if err != nil {
		t.Fatal(err)
	}
	sub := makeDeviceSub(t, st, proj.ID, "apns-device-token", &snd.ID)
	m, _, err := st.CreatePushMessage(ctx, store.CreatePushInput{
		ProjectID: proj.ID, SubscriptionID: sub.ID, Title: "Hi", Body: "There",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := New(st, secret.Key{}, pushprovider.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithAPNSEndpoint(srv.URL))
	if _, err := w.ProcessOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetPushMessage(ctx, proj.ID, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "sent" || got.ProviderMessageID == nil || *got.ProviderMessageID != "apns-xyz" {
		t.Fatalf("after APNs send: status=%s provider=%v err=%v", got.Status, got.ProviderMessageID, got.LastError)
	}
	if gotPath != "/3/device/apns-device-token" || gotTopic != "com.example.app" {
		t.Fatalf("apns path=%q topic=%q", gotPath, gotTopic)
	}
	if !strings.Contains(got.Title, "Hi") {
		t.Fatalf("title sanity: %q", got.Title)
	}
}
