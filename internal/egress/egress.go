// Package egress records bounded, tenant-scoped external hostnames that
// herald contacted through its guarded HTTP clients. It stores hostnames,
// last-seen times and request counts only — never URLs, queries, paths,
// credentials or IP literals.
package egress

import (
	"context"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ScopeInstance is the fallback scope for traffic with no project context
// (for example instance-level SSO or alert helpers).
const ScopeInstance = "_instance"

// MaxHostsPerScope bounds the host record count kept per tenant/scope.
const MaxHostsPerScope = 64

type contextKey struct{}

// WithScope attaches a tenant scope (project id, or ScopeInstance) to ctx.
func WithScope(ctx context.Context, scope string) context.Context {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = ScopeInstance
	}
	return context.WithValue(ctx, contextKey{}, scope)
}

// ScopeFromContext returns the scope attached to ctx, or ScopeInstance.
func ScopeFromContext(ctx context.Context) string {
	if ctx != nil {
		if s, ok := ctx.Value(contextKey{}).(string); ok && s != "" {
			return s
		}
	}
	return ScopeInstance
}

// HostRecord is one observed external hostname in a scope.
type HostRecord struct {
	Host     string    `json:"host"`
	Scope    string    `json:"scope,omitempty"` // "project" or "instance" in posture reads
	LastSeen time.Time `json:"last_seen"`
	Requests int64     `json:"requests"`
}

type hostEntry struct {
	host     string
	lastSeen time.Time
	requests int64
}

// Recorder keeps bounded host sets per scope with a mutex. The zero value
// is not usable; use NewRecorder.
type Recorder struct {
	mu       sync.Mutex
	scopes   map[string]map[string]*hostEntry
	maxHosts int
	now      func() time.Time
}

func NewRecorder(maxHosts int) *Recorder {
	if maxHosts <= 0 {
		maxHosts = MaxHostsPerScope
	}
	return &Recorder{scopes: map[string]map[string]*hostEntry{}, maxHosts: maxHosts, now: time.Now}
}

var defaultRecorder atomic.Pointer[Recorder]

func init() {
	defaultRecorder.Store(NewRecorder(MaxHostsPerScope))
}

// ResetDefaultForTest clears the process-wide recorder. Tests only.
func ResetDefaultForTest() {
	defaultRecorder.Store(NewRecorder(MaxHostsPerScope))
}

func currentRecorder() *Recorder {
	if r := defaultRecorder.Load(); r != nil {
		return r
	}
	r := NewRecorder(MaxHostsPerScope)
	defaultRecorder.Store(r)
	return r
}

func normalizeHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// Never accept a URL, path, credentials or query as a hostname.
	if strings.ContainsAny(raw, "/\\@?#") {
		return ""
	}
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "" // never record IP literals
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_' {
			continue
		}
		return ""
	}
	return host
}

func (r *Recorder) record(scope, host string) {
	if r == nil {
		return
	}
	if scope == "" {
		scope = ScopeInstance
	}
	host = normalizeHost(host)
	if host == "" {
		return
	}
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.scopes == nil {
		r.scopes = map[string]map[string]*hostEntry{}
	}
	m := r.scopes[scope]
	if m == nil {
		m = map[string]*hostEntry{}
		r.scopes[scope] = m
	}
	if e, ok := m[host]; ok {
		e.requests++
		e.lastSeen = now
		return
	}
	if len(m) >= r.maxHosts {
		var victim string
		var victimTime time.Time
		for h, e := range m {
			if victim == "" || e.lastSeen.Before(victimTime) || (e.lastSeen.Equal(victimTime) && h < victim) {
				victim, victimTime = h, e.lastSeen
			}
		}
		if victim != "" {
			delete(m, victim)
		}
	}
	m[host] = &hostEntry{host: host, lastSeen: now, requests: 1}
}

// Record observes one hostname contacted by the caller in ctx's scope.
func Record(ctx context.Context, host string) {
	currentRecorder().record(ScopeFromContext(ctx), host)
}

func (r *Recorder) snapshot(scope string) []HostRecord {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.scopes[scope]
	out := make([]HostRecord, 0, len(m))
	for _, e := range m {
		out = append(out, HostRecord{Host: e.host, LastSeen: e.lastSeen, Requests: e.requests})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

// Snapshot returns a scope's records sorted by host.
func Snapshot(scope string) []HostRecord {
	if strings.TrimSpace(scope) == "" {
		scope = ScopeInstance
	}
	return currentRecorder().snapshot(scope)
}

// ForPosture returns the project's observed hosts followed by the shared
// instance-scope helper hosts, each tagged with its source scope. No other
// tenant's records are ever included.
func ForPosture(projectID string) []HostRecord {
	r := currentRecorder()
	project := r.snapshot(projectID)
	for i := range project {
		project[i].Scope = "project"
	}
	instance := r.snapshot(ScopeInstance)
	for i := range instance {
		instance[i].Scope = "instance"
	}
	return append(project, instance...)
}

// Stats is the bounded aggregate exposed to Prometheus (no host labels).
type Stats struct {
	Scopes   int
	Hosts    int
	Requests uint64
}

func (r *Recorder) stats() Stats {
	if r == nil {
		return Stats{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var st Stats
	st.Scopes = len(r.scopes)
	for _, m := range r.scopes {
		st.Hosts += len(m)
		for _, e := range m {
			st.Requests += uint64(e.requests)
		}
	}
	return st
}

// SnapshotStats returns aggregate recorder counts for /metrics.
func SnapshotStats() Stats { return currentRecorder().stats() }
