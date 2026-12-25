package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dvorinka/herald/internal/apikey"
	"github.com/Dvorinka/herald/internal/egress"
	"github.com/Dvorinka/herald/internal/testdb"
)

func TestPostureEgressTelemetryIsTenantIsolatedAndAirgapSurfaced(t *testing.T) {
	egress.ResetDefaultForTest()
	pool := testdb.New(t)
	ctx := context.Background()
	d := deps(pool)
	d.Posture.Airgap = true
	pA, _, keyA, err := d.Store.CreateProject(ctx, "egress-a", "Egress A", []apikey.Scope{apikey.InstanceRead})
	if err != nil {
		t.Fatal(err)
	}
	pB, _, keyB, err := d.Store.CreateProject(ctx, "egress-b", "Egress B", []apikey.Scope{apikey.InstanceRead})
	if err != nil {
		t.Fatal(err)
	}
	egress.Record(egress.WithScope(ctx, pA.ID), "a-only.example.com")
	egress.Record(egress.WithScope(ctx, pA.ID), "a-only.example.com")
	egress.Record(egress.WithScope(ctx, pB.ID), "b-only.example.com")
	egress.Record(ctx, "instance-helper.example.com")
	egress.Record(egress.WithScope(ctx, pA.ID), "https://a-only.example.com/leak?token=secret")
	egress.Record(egress.WithScope(ctx, pA.ID), "10.0.0.1")
	r := New(d)

	type postureResp struct {
		Airgap bool `json:"airgap"`
		Egress []struct {
			Host     string `json:"host"`
			Scope    string `json:"scope"`
			Requests int64  `json:"requests"`
		} `json:"observed_external_hosts"`
		Subsystems []struct {
			ID               string `json:"id"`
			SelfHostedOption string `json:"self_hosted_option"`
		} `json:"subsystems"`
	}
	get := func(token string) postureResp {
		rec := jsonRequest(t, r, "GET", "/v1/instance/posture", token, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("posture status = %d: %s", rec.Code, rec.Body.String())
		}
		var out postureResp
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode posture: %v", err)
		}
		if strings.Contains(rec.Body.String(), "token=secret") || strings.Contains(rec.Body.String(), "10.0.0.1") {
			t.Fatalf("posture leaked URL query or IP literal: %s", rec.Body.String())
		}
		return out
	}
	a := get(keyA)
	b := get(keyB)
	if !a.Airgap || !b.Airgap {
		t.Fatalf("airgap flag missing: a=%v b=%v", a.Airgap, b.Airgap)
	}
	hostsA := map[string]int64{}
	for _, h := range a.Egress {
		hostsA[h.Host+":"+h.Scope] = h.Requests
	}
	if hostsA["a-only.example.com:project"] != 2 {
		t.Fatalf("project A egress = %+v, want a-only project x2", a.Egress)
	}
	if hostsA["instance-helper.example.com:instance"] != 1 {
		t.Fatalf("project A missing instance scope host: %+v", a.Egress)
	}
	if _, leaked := hostsA["b-only.example.com:project"]; leaked {
		t.Fatalf("project A posture leaked project B host: %+v", a.Egress)
	}
	for _, h := range a.Egress {
		if h.Host == "b-only.example.com" {
			t.Fatalf("project A saw B host: %+v", a.Egress)
		}
	}
	for _, h := range b.Egress {
		if h.Host == "a-only.example.com" {
			t.Fatalf("project B saw A host: %+v", b.Egress)
		}
	}
	found := false
	for _, s := range a.Subsystems {
		if s.ID == "network_helpers" {
			found = true
			if !strings.Contains(s.SelfHostedOption, "Air-gap mode is on") {
				t.Fatalf("network_helpers explanation = %q", s.SelfHostedOption)
			}
		}
	}
	if !found {
		t.Fatal("network_helpers subsystem missing")
	}

	// Prometheus metrics expose aggregate egress counters/gauges with no host label.
	rec, _ := do(t, r, http.MethodGet, "/metrics", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"herald_egress_host_requests_total ",
		"herald_egress_observed_hosts ",
		"herald_egress_scopes ",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "a-only.example.com") || strings.Contains(body, pA.ID) {
		t.Fatal("metrics leaked hostname or project id label")
	}
}
