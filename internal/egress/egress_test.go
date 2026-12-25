package egress

import (
	"context"
	"testing"
)

func TestScopeIsolationNormalizationAndBounds(t *testing.T) {
	ResetDefaultForTest()
	ctxA := WithScope(context.Background(), "prj_a")
	ctxB := WithScope(context.Background(), "prj_b")
	Record(ctxA, "API.Example.COM.")
	Record(ctxA, "api.example.com:443")
	Record(ctxB, "b.example.com")
	Record(context.Background(), "instance.example.com")
	// Unsafe or non-hostname values are never recorded.
	for _, raw := range []string{
		"https://evil.example/path?q=1", "user:pass@host.example", "127.0.0.1",
		"2001:db8::1", "https://[::1]/x", "localhost", "bad host", "",
	} {
		Record(ctxA, raw)
	}

	a := Snapshot("prj_a")
	if len(a) != 1 || a[0].Host != "api.example.com" || a[0].Requests != 2 {
		t.Fatalf("prj_a snapshot = %+v", a)
	}
	b := Snapshot("prj_b")
	if len(b) != 1 || b[0].Host != "b.example.com" || b[0].Requests != 1 {
		t.Fatalf("prj_b snapshot = %+v", b)
	}
	inst := Snapshot(ScopeInstance)
	if len(inst) != 1 || inst[0].Host != "instance.example.com" {
		t.Fatalf("instance snapshot = %+v", inst)
	}

	postureA := ForPosture("prj_a")
	if len(postureA) != 2 {
		t.Fatalf("ForPosture(prj_a) = %+v", postureA)
	}
	if postureA[0].Host != "api.example.com" || postureA[0].Scope != "project" {
		t.Fatalf("project record = %+v", postureA[0])
	}
	if postureA[1].Host != "instance.example.com" || postureA[1].Scope != "instance" {
		t.Fatalf("instance record = %+v", postureA[1])
	}
	postureB := ForPosture("prj_b")
	for _, r := range postureB {
		if r.Host == "api.example.com" {
			t.Fatalf("prj_b posture leaked prj_a host: %+v", postureB)
		}
	}

	// Bound: at most MaxHostsPerScope records per scope, newest seen kept.
	for i := 0; i < MaxHostsPerScope*2; i++ {
		host := "host" + string(rune('a'+i%26)) + ".example.com"
		Record(WithScope(context.Background(), "prj_cap"), host)
	}
	if got := len(Snapshot("prj_cap")); got > MaxHostsPerScope || got == 0 {
		t.Fatalf("capped scope hosts = %d, want 1..%d", got, MaxHostsPerScope)
	}
	st := SnapshotStats()
	if st.Scopes < 3 || st.Hosts <= 0 || st.Requests < 4 {
		t.Fatalf("stats = %+v", st)
	}
}
