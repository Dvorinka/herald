package oidc

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestParseGroupRoleMap(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want map[string]string
	}{
		{"empty disables", "", map[string]string{}},
		{"json object", `{"eng":"developer","ops":"admin"}`, map[string]string{"eng": "developer", "ops": "admin"}},
		{"pairs", "eng=developer, ops=admin", map[string]string{"eng": "developer", "ops": "admin"}},
		{"all roles", "a=owner,b=admin,c=developer,d=viewer", map[string]string{"a": "owner", "b": "admin", "c": "developer", "d": "viewer"}},
	} {
		got, err := ParseGroupRoleMap(tc.raw)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
	for _, raw := range []string{"eng=superuser", "eng", `{"eng":"root"}`, "=admin", `{"":"admin"}`, `not json {`} {
		if _, err := ParseGroupRoleMap(raw); err == nil {
			t.Fatalf("ParseGroupRoleMap(%q): want error", raw)
		}
	}
}

func TestParseGroupsClaimIgnoresNonStrings(t *testing.T) {
	got := parseGroupsClaim(json.RawMessage(`["eng", 42, true, null, " ops ", "eng", ""]`))
	want := []string{"eng", "ops"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("array claim: got %q want %q", got, want)
	}
	if got := parseGroupsClaim(json.RawMessage(`"eng"`)); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("bare string claim: got %q", got)
	}
	for _, raw := range []string{`42`, `{"g":"eng"}`, ``, `null`} {
		if got := parseGroupsClaim(json.RawMessage(raw)); got != nil {
			t.Fatalf("claim %q: got %q want nil", raw, got)
		}
	}
}

func TestHighestRoleForGroups(t *testing.T) {
	cfg := Config{GroupRoleMap: map[string]string{"eng": "developer", "ops": "admin", "root": "owner", "all": "viewer"}}
	for _, tc := range []struct {
		groups []string
		want   string
		ok     bool
	}{
		{nil, "", false},
		{[]string{"unknown"}, "", false},
		{[]string{"eng"}, "developer", true},
		{[]string{"eng", "ops"}, "admin", true},
		{[]string{"all", "eng"}, "developer", true},
		{[]string{"ops", "root", "eng"}, "owner", true},
	} {
		got, ok := cfg.RoleForGroups(tc.groups)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("RoleForGroups(%v) = %q,%v want %q,%v", tc.groups, got, ok, tc.want, tc.ok)
		}
	}
	// No mapping configured: never matches (sync stays disabled).
	if _, ok := (Config{}).RoleForGroups([]string{"eng"}); ok {
		t.Fatal("empty GroupRoleMap must never match")
	}
}
