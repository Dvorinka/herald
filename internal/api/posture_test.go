package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

type postureBody struct {
	Summary struct {
		SelfHosted     int `json:"self_hosted"`
		External       int `json:"external"`
		Hybrid         int `json:"hybrid"`
		Disabled       int `json:"disabled"`
		TotalActive    int `json:"total_active"`
		SovereigntyPct int `json:"sovereignty_pct"`
	} `json:"summary"`
	Subsystems []struct {
		ID               string   `json:"id"`
		Name             string   `json:"name"`
		Status           string   `json:"status"`
		Active           []string `json:"active"`
		ExternalServices []string `json:"external_services"`
		SelfHostedOption string   `json:"self_hosted_option"`
		ManagePath       string   `json:"manage_path"`
	} `json:"subsystems"`
}

func findSubsystem(t *testing.T, body postureBody, id string) struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Status           string   `json:"status"`
	Active           []string `json:"active"`
	ExternalServices []string `json:"external_services"`
	SelfHostedOption string   `json:"self_hosted_option"`
	ManagePath       string   `json:"manage_path"`
} {
	t.Helper()
	for _, s := range body.Subsystems {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("missing subsystem %q in posture response", id)
	return body.Subsystems[0]
}

func TestInstancePostureClassifiesSelfHostedHybridAndExternal(t *testing.T) {
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	d.Posture = PostureConfig{
		StorageBackend:   "postgres",
		MXEnabled:        true,
		DNSBLDomainZones: []string{},
		DNSBLIPZones:     []string{},
	}
	d.OutboundProvider = "direct"

	p, _, readKey, err := d.Store.CreateProject(ctx, "sov", "Sovereign", []apikey.Scope{apikey.Read})
	if err != nil {
		t.Fatal(err)
	}
	_, _, sendKey, err := d.Store.CreateProject(ctx, "sendonly", "SendOnly", []apikey.Scope{apikey.Send})
	if err != nil {
		t.Fatal(err)
	}
	r := New(d)

	if rec := jsonRequest(t, r, "GET", "/v1/instance/posture", "", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no key status = %d, want 401", rec.Code)
	}
	if rec := jsonRequest(t, r, "GET", "/v1/instance/posture", sendKey, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("send key status = %d, want 403", rec.Code)
	}

	// Fresh sovereign deployment with DNSBL disabled: 100% self-hosted on active subsystems.
	rec := jsonRequest(t, r, "GET", "/v1/instance/posture", readKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("posture status = %d: %s", rec.Code, rec.Body.String())
	}
	var body postureBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Summary.SovereigntyPct != 100 || body.Summary.External != 0 || body.Summary.Hybrid != 0 {
		t.Fatalf("sovereign summary = %+v, want 100%% self_hosted", body.Summary)
	}
	if got := findSubsystem(t, body, "network_helpers"); got.Status != "disabled" {
		t.Fatalf("disabled DNSBL status = %q, want disabled", got.Status)
	}

	// Add Cloudflare outbound (mixes with direct -> hybrid), Twilio SMS (external),
	// and FCM push (external), ensuring zero secret material leaks in the response.
	const secretMarker = "super-secret-token-value-never-leak"
	if _, err := d.Store.CreateProvider(ctx, store.Provider{
		ProjectID: p.ID, Name: "CF", Type: "cloudflare", CredentialsEncrypted: []byte(secretMarker),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.CreateSMSSender(ctx, store.SMSSender{
		ProjectID: p.ID, Kind: "twilio", Name: "Twilio", Enabled: true, CredentialsEncrypted: []byte(secretMarker),
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.CreatePushSender(ctx, store.PushSender{
		ProjectID: p.ID, Kind: "fcm", Name: "FCM", Enabled: true, CredentialsEncrypted: []byte(secretMarker),
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.CreateVoiceSender(ctx, store.VoiceSender{
		ProjectID: p.ID, Kind: "twilio", Name: "Twilio Voice", Enabled: true, FromNumber: "+14155550100", CredentialsEncrypted: []byte(secretMarker),
	}, store.EventActor{}); err != nil {
		t.Fatal(err)
	}

	rec = jsonRequest(t, r, "GET", "/v1/instance/posture", readKey, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("posture after additions = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretMarker) {
		t.Fatal("posture response leaked encrypted credential bytes")
	}
	body = postureBody{}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if got := findSubsystem(t, body, "outbound_mail"); got.Status != "hybrid" {
		t.Fatalf("outbound_mail status = %q, want hybrid (%+v)", got.Status, got)
	}
	if got := findSubsystem(t, body, "sms"); got.Status != "external" {
		t.Fatalf("sms status = %q, want external", got.Status)
	}
	if got := findSubsystem(t, body, "push"); got.Status != "external" {
		t.Fatalf("push status = %q, want external", got.Status)
	}
	if got := findSubsystem(t, body, "voice"); got.Status != "external" || got.ManagePath != "voice/senders" {
		t.Fatalf("voice posture = %+v, want external with manage_path voice/senders", got)
	}
	if body.Summary.SovereigntyPct >= 100 || body.Summary.SovereigntyPct <= 0 {
		t.Fatalf("mixed sovereignty_pct = %d, want between 1 and 99", body.Summary.SovereigntyPct)
	}
}
