// Package pqc provides post-quantum cryptographic primitives using the Go
// standard library only: hybrid PQ TLS configuration and telemetry, hybrid
// MLKEM768-X25519 HPKE envelope/stream encryption for backups, and FIPS 204
// ML-DSA-65 signing for webhooks and audit checkpoints.
package pqc

import (
	"crypto/tls"
	"fmt"
	"strings"
	"sync/atomic"
)

// TLSMode controls key-exchange group preferences across TLS edges.
type TLSMode string

const (
	TLSModeHybrid  TLSMode = "hybrid"  // Prefer hybrid PQ groups; fall back to classical curves.
	TLSModeStrict  TLSMode = "strict"  // TLS 1.3 + PQ/hybrid groups only.
	TLSModeClassic TLSMode = "classic" // Classical ECDHE curves only.
)

var defaultTLSMode atomic.Value

func init() {
	defaultTLSMode.Store(TLSModeHybrid)
}

// ParseTLSMode validates a HERALD_TLS_PQ_MODE value. Empty defaults to hybrid.
func ParseTLSMode(raw string) (TLSMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(TLSModeHybrid):
		return TLSModeHybrid, nil
	case string(TLSModeStrict):
		return TLSModeStrict, nil
	case string(TLSModeClassic):
		return TLSModeClassic, nil
	default:
		return "", fmt.Errorf("HERALD_TLS_PQ_MODE %q: use hybrid, strict or classic", raw)
	}
}

// DefaultTLSMode returns the active process-wide PQ TLS mode.
func DefaultTLSMode() TLSMode {
	if v, ok := defaultTLSMode.Load().(TLSMode); ok && v != "" {
		return v
	}
	return TLSModeHybrid
}

// SetDefaultTLSMode updates the process-wide PQ TLS mode (safe for hot reload).
func SetDefaultTLSMode(mode TLSMode) {
	if mode == "" {
		mode = TLSModeHybrid
	}
	defaultTLSMode.Store(mode)
}

var (
	hybridCurves = []tls.CurveID{
		tls.X25519MLKEM768,
		tls.SecP256r1MLKEM768,
		tls.SecP384r1MLKEM1024,
		tls.X25519,
		tls.CurveP256,
		tls.CurveP384,
	}
	strictCurves = []tls.CurveID{
		tls.X25519MLKEM768,
		tls.SecP256r1MLKEM768,
		tls.SecP384r1MLKEM1024,
		tls.MLKEM1024,
	}
	classicCurves = []tls.CurveID{
		tls.X25519,
		tls.CurveP256,
		tls.CurveP384,
	}
)

// CurvePreferences returns the TLS named-group preference list for mode.
func CurvePreferences(mode TLSMode) []tls.CurveID {
	var src []tls.CurveID
	switch mode {
	case TLSModeStrict:
		src = strictCurves
	case TLSModeClassic:
		src = classicCurves
	default:
		src = hybridCurves
	}
	return append([]tls.CurveID(nil), src...)
}

// IsPQCurve reports whether c uses a post-quantum or hybrid PQ KEM.
func IsPQCurve(c tls.CurveID) bool {
	switch c {
	case tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024, tls.MLKEM1024:
		return true
	default:
		return false
	}
}

// CurveLabel returns a bounded label for Prometheus metrics.
func CurveLabel(c tls.CurveID) string {
	switch c {
	case tls.X25519MLKEM768:
		return "X25519MLKEM768"
	case tls.SecP256r1MLKEM768:
		return "SecP256r1MLKEM768"
	case tls.SecP384r1MLKEM1024:
		return "SecP384r1MLKEM1024"
	case tls.MLKEM1024:
		return "MLKEM1024"
	case tls.X25519:
		return "X25519"
	case tls.CurveP256:
		return "P256"
	case tls.CurveP384:
		return "P384"
	case tls.CurveP521:
		return "P521"
	default:
		return "other"
	}
}

func applyTLSMode(mode TLSMode, base *tls.Config) *tls.Config {
	var cfg *tls.Config
	if base != nil {
		cfg = base.Clone()
	} else {
		cfg = &tls.Config{}
	}
	if mode == "" {
		mode = DefaultTLSMode()
	}
	if mode == TLSModeStrict {
		cfg.MinVersion = tls.VersionTLS13
	} else if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	cfg.CurvePreferences = CurvePreferences(mode)
	return cfg
}

// ClientTLSConfig clones base (or creates a new config) with PQ group
// preferences for mode. Existing ServerName, RootCAs and verification rules
// are preserved untouched.
func ClientTLSConfig(mode TLSMode, base *tls.Config) *tls.Config {
	return applyTLSMode(mode, base)
}

// ServerTLSConfig clones base (or creates a new config) with PQ group
// preferences for mode.
func ServerTLSConfig(mode TLSMode, base *tls.Config) *tls.Config {
	return applyTLSMode(mode, base)
}

// Bounded atomic counters for TLS handshake key-exchange groups.
type HandshakeCounter struct {
	PQ    bool
	Group string
	Count int64
}

var (
	hsX25519MLKEM768     atomic.Int64
	hsSecP256r1MLKEM768  atomic.Int64
	hsSecP384r1MLKEM1024 atomic.Int64
	hsMLKEM1024          atomic.Int64
	hsX25519             atomic.Int64
	hsP256               atomic.Int64
	hsP384               atomic.Int64
	hsP521               atomic.Int64
	hsOther              atomic.Int64
)

// RecordHandshake increments the bounded Prometheus counter for state.CurveID.
func RecordHandshake(state tls.ConnectionState) {
	switch state.CurveID {
	case tls.X25519MLKEM768:
		hsX25519MLKEM768.Add(1)
	case tls.SecP256r1MLKEM768:
		hsSecP256r1MLKEM768.Add(1)
	case tls.SecP384r1MLKEM1024:
		hsSecP384r1MLKEM1024.Add(1)
	case tls.MLKEM1024:
		hsMLKEM1024.Add(1)
	case tls.X25519:
		hsX25519.Add(1)
	case tls.CurveP256:
		hsP256.Add(1)
	case tls.CurveP384:
		hsP384.Add(1)
	case tls.CurveP521:
		hsP521.Add(1)
	default:
		hsOther.Add(1)
	}
}

// HandshakeStats returns non-zero bounded handshake counters in fixed order.
func HandshakeStats() []HandshakeCounter {
	all := []HandshakeCounter{
		{PQ: true, Group: "X25519MLKEM768", Count: hsX25519MLKEM768.Load()},
		{PQ: true, Group: "SecP256r1MLKEM768", Count: hsSecP256r1MLKEM768.Load()},
		{PQ: true, Group: "SecP384r1MLKEM1024", Count: hsSecP384r1MLKEM1024.Load()},
		{PQ: true, Group: "MLKEM1024", Count: hsMLKEM1024.Load()},
		{PQ: false, Group: "X25519", Count: hsX25519.Load()},
		{PQ: false, Group: "P256", Count: hsP256.Load()},
		{PQ: false, Group: "P384", Count: hsP384.Load()},
		{PQ: false, Group: "P521", Count: hsP521.Load()},
		{PQ: false, Group: "other", Count: hsOther.Load()},
	}
	out := make([]HandshakeCounter, 0, len(all))
	for _, c := range all {
		if c.Count > 0 {
			out = append(out, c)
		}
	}
	return out
}

// HandshakeTotals returns total PQ and classical handshakes observed in-process.
func HandshakeTotals() (pq, classical int64) {
	for _, c := range HandshakeStats() {
		if c.PQ {
			pq += c.Count
		} else {
			classical += c.Count
		}
	}
	return pq, classical
}
