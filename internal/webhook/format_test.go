package webhook

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/netguard"
	"github.com/Dvorinka/herald/internal/pqc"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestFormatPayloadConnectors(t *testing.T) {
	raw := `{"id":"ev_1","type":"email.failed","data":{"subject_id":"em_1","reason":"hard bounce"}}`

	if got := FormatPayload("", "ev_1", "email.failed", raw); got != raw {
		t.Fatalf("empty format modified body: %s", got)
	}
	if got := FormatPayload("herald", "ev_1", "email.failed", raw); got != raw {
		t.Fatalf("herald format modified body: %s", got)
	}
	if got := FormatPayload("slack", "ev_1", "email.failed", "not-json"); got != "not-json" {
		t.Fatalf("non-json fallback failed: %s", got)
	}

	slack := FormatPayload("slack", "ev_1", "email.failed", raw)
	var sm map[string]any
	if err := json.Unmarshal([]byte(slack), &sm); err != nil {
		t.Fatalf("slack JSON invalid: %v", err)
	}
	if text, _ := sm["text"].(string); !strings.Contains(text, "email.failed") {
		t.Fatalf("slack text missing event type: %q", text)
	}
	if blocks, ok := sm["blocks"].([]any); !ok || len(blocks) != 2 {
		t.Fatalf("slack blocks=%v want 2", sm["blocks"])
	}

	discord := FormatPayload("discord", "ev_1", "email.failed", raw)
	var dm map[string]any
	if err := json.Unmarshal([]byte(discord), &dm); err != nil {
		t.Fatalf("discord JSON invalid: %v", err)
	}
	if embeds, ok := dm["embeds"].([]any); !ok || len(embeds) != 1 {
		t.Fatalf("discord embeds=%v want 1", dm["embeds"])
	}

	teams := FormatPayload("teams", "ev_1", "email.failed", raw)
	var tm map[string]any
	if err := json.Unmarshal([]byte(teams), &tm); err != nil {
		t.Fatalf("teams JSON invalid: %v", err)
	}
	if tm["@type"] != "MessageCard" {
		t.Fatalf("teams @type=%v want MessageCard", tm["@type"])
	}

	pd := FormatPayload("pagerduty", "ev_1", "email.failed", raw)
	var pm map[string]any
	if err := json.Unmarshal([]byte(pd), &pm); err != nil {
		t.Fatalf("pagerduty JSON invalid: %v", err)
	}
	if pm["event_action"] != "trigger" || pm["dedup_key"] != "ev_1" {
		t.Fatalf("pagerduty envelope=%v", pm)
	}
	payload, _ := pm["payload"].(map[string]any)
	if payload["severity"] != "error" {
		t.Fatalf("pagerduty severity=%v want error", payload["severity"])
	}

	pdWarn := FormatPayload("pagerduty", "ev_2", "email.delayed", raw)
	var pmw map[string]any
	_ = json.Unmarshal([]byte(pdWarn), &pmw)
	if pmw["payload"].(map[string]any)["severity"] != "warning" {
		t.Fatalf("pagerduty delayed severity=%v want warning", pmw["payload"])
	}
}

func TestReservedCustomHeaderAndHeaderNames(t *testing.T) {
	for _, reserved := range []string{
		"", "  ", "Host", "content-length", "Content-Type", "transfer-encoding",
		"connection", "Webhook-ID", "webhook-timestamp", "webhook-signature",
		"webhook-signature-pq", "webhook-signature-pq-key-id", "Upgrade",
	} {
		if !ReservedCustomHeader(reserved) {
			t.Errorf("expected %q to be reserved", reserved)
		}
	}
	for _, allowed := range []string{"Authorization", "X-Custom-Token", "X-Tenant-ID"} {
		if ReservedCustomHeader(allowed) {
			t.Errorf("expected %q to be allowed", allowed)
		}
	}
	names := HeaderNames(map[string]string{"X-Beta": "2", "Authorization": "Bearer x", "X-Alpha": "1"})
	want := []string{"Authorization", "X-Alpha", "X-Beta"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("HeaderNames=%v want %v", names, want)
	}
	if empty := HeaderNames(nil); len(empty) != 0 || empty == nil {
		t.Fatalf("HeaderNames(nil)=%#v want non-nil empty slice", empty)
	}
}

func TestDispatcherFormatsPayloadSignsFormattedBytesAndInjectsCustomHeaders(t *testing.T) {
	pool := testdb.New(t)
	st := store.New(pool)
	ctx := context.Background()

	var key secret.Key
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	_, privEnc, _, err := pqc.GenerateMLDSA65()
	if err != nil {
		t.Fatal(err)
	}
	kp, err := pqc.ParseMLDSA65PrivateKey(privEnc)
	if err != nil {
		t.Fatal(err)
	}

	var gotID, gotTS, gotHMAC, gotPQ, gotCT, gotCustom, gotTenant string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotID = r.Header.Get("webhook-id")
		gotTS = r.Header.Get("webhook-timestamp")
		gotHMAC = r.Header.Get("webhook-signature")
		gotPQ = r.Header.Get("webhook-signature-pq")
		gotCT = r.Header.Get("content-type")
		gotCustom = r.Header.Get("X-Connector-Token")
		gotTenant = r.Header.Get("X-Tenant-Name")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	proj, _, _, err := st.CreateProject(ctx, "conn-wh", "Connector Webhooks", []apikey.Scope{apikey.Admin})
	if err != nil {
		t.Fatal(err)
	}
	secRaw := make([]byte, 32)
	_, _ = rand.Read(secRaw)
	whSecret := "whsec_" + base64.StdEncoding.EncodeToString(secRaw)
	sealedSec, err := secret.Seal(key, []byte(whSecret))
	if err != nil {
		t.Fatal(err)
	}
	// Include a reserved header directly in the DB payload to prove the dispatcher defends in depth.
	hdrBytes, _ := json.Marshal(map[string]string{
		"X-Connector-Token": "secret-val",
		"X-Tenant-Name":     "acme",
		"Content-Type":      "text/plain",
		"Webhook-Signature": "forged",
	})
	sealedHdrs, err := secret.Seal(key, hdrBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateWebhookEndpointWithOptions(ctx, proj.ID, srv.URL, "slack-hook", []string{"email.*"}, nil, sealedSec, store.WebhookEndpointOptions{
		PayloadFormat:          "slack",
		CustomHeadersEncrypted: sealedHdrs,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordEvent(ctx, proj.ID, "email.bounced", "email", "em_slack", map[string]any{"detail": "hard bounce"}); err != nil {
		t.Fatal(err)
	}

	guard, err := netguard.New("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(st, slog.New(slog.NewTextHandler(io.Discard, nil)), key, guard, WithPQSigningKey(kp))
	processed, err := d.ProcessOnce(ctx)
	if err != nil || !processed {
		t.Fatalf("ProcessOnce processed=%v err=%v", processed, err)
	}

	var parsed map[string]any
	if err := json.Unmarshal(gotBody, &parsed); err != nil {
		t.Fatalf("posted Slack body invalid JSON: %v", err)
	}
	if text, _ := parsed["text"].(string); !strings.Contains(text, "email.bounced") {
		t.Fatalf("expected Slack formatted text, got %q", text)
	}
	if gotCT != "application/json" {
		t.Fatalf("reserved Content-Type was overridden: %q", gotCT)
	}
	if gotCustom != "secret-val" || gotTenant != "acme" {
		t.Fatalf("custom headers missing: token=%q tenant=%q", gotCustom, gotTenant)
	}
	if !strings.HasPrefix(gotHMAC, "v1,") {
		t.Fatalf("reserved Webhook-Signature was overridden: %q", gotHMAC)
	}
	ts, err := strconv.ParseInt(gotTS, 10, 64)
	if err != nil || time.Since(time.Unix(ts, 0)) > time.Minute {
		t.Fatalf("unexpected webhook-timestamp: %q", gotTS)
	}
	wantHMAC, err := signature(whSecret, gotID, ts, gotBody)
	if err != nil {
		t.Fatal(err)
	}
	if gotHMAC != wantHMAC {
		t.Fatalf("HMAC mismatch over formatted body: got=%q want=%q", gotHMAC, wantHMAC)
	}
	pqB64, ok := strings.CutPrefix(gotPQ, "mldsa65,")
	if !ok {
		t.Fatalf("missing PQ signature header: %q", gotPQ)
	}
	pqSig, err := base64.StdEncoding.DecodeString(pqB64)
	if err != nil {
		t.Fatal(err)
	}
	signed := append([]byte(gotID+"."+gotTS+"."), gotBody...)
	if err := pqc.Verify(kp.Public, pqc.WebhookSignatureCtx, signed, pqSig); err != nil {
		t.Fatalf("ML-DSA-65 verification over formatted body failed: %v", err)
	}
}
