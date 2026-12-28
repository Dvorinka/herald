package outbox

import (
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"sync"

	"github.com/Dvorinka/herald/internal/provider"
	"github.com/Dvorinka/herald/internal/secret"
	"github.com/Dvorinka/herald/internal/store"
)

// Bounded caches memoizing the expensive per-email setup the worker used
// to repeat for every single send: decrypting DB provider credentials and
// constructing a fresh adapter (which for SMTP threw away the pooled
// connections from the previous send and leaked their sockets), and
// decrypting + PEM-decoding + ASN.1-parsing the domain DKIM RSA key.
// Both caches are FIFO-bounded (insertion order, not true LRU: entries are
// few and hot entries are reinserted constantly by rotation of the queue,
// and simplicity wins here) and safe for concurrent use by the delivery
// pool. Neither holds its mutex while building a value — build work
// (decryption, parsing, adapter construction) happens outside the lock,
// and a racing duplicate build is closed and discarded in favour of the
// entry that landed first.

const (
	maxCachedProviders   = 128
	maxCachedDKIMSigners = 256
)

// providerCacheKey identifies one built adapter. UpdatedAt is part of the
// key, so a credential/config update to the provider row (which bumps
// updated_at) naturally misses and builds with the new values; the stale
// entry is evicted eventually (FIFO) and closed then.
type providerCacheKey struct {
	projectID  string
	providerID string
	updatedAt  int64 // UnixNano
}

func providerCacheKeyFor(row store.Provider) providerCacheKey {
	return providerCacheKey{projectID: row.ProjectID, providerID: row.ID, updatedAt: row.UpdatedAt.UnixNano()}
}

type providerCache struct {
	mu      sync.Mutex
	max     int
	entries map[providerCacheKey]provider.Provider
	order   []providerCacheKey // insertion order, oldest first
}

func newProviderCache(max int) *providerCache {
	if max < 1 {
		max = maxCachedProviders
	}
	return &providerCache{max: max, entries: make(map[providerCacheKey]provider.Provider)}
}

func (c *providerCache) getOrBuild(key providerCacheKey, build func() (provider.Provider, error)) (provider.Provider, error) {
	c.mu.Lock()
	if p, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return p, nil
	}
	c.mu.Unlock()

	built, err := build()
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if existing, ok := c.entries[key]; ok {
		c.mu.Unlock()
		closeProvider(built)
		return existing, nil
	}
	var evicted provider.Provider
	if len(c.entries) >= c.max {
		oldest := c.order[0]
		copy(c.order, c.order[1:])
		c.order = c.order[:len(c.order)-1]
		evicted = c.entries[oldest]
		delete(c.entries, oldest)
	}
	c.entries[key] = built
	c.order = append(c.order, key)
	c.mu.Unlock()

	closeProvider(evicted)
	return built, nil
}

// close drains the cache, closing every adapter that supports it.
func (c *providerCache) close() {
	c.mu.Lock()
	evicted := make([]provider.Provider, 0, len(c.entries))
	for _, k := range c.order {
		evicted = append(evicted, c.entries[k])
	}
	c.entries = make(map[providerCacheKey]provider.Provider)
	c.order = nil
	c.mu.Unlock()
	for _, p := range evicted {
		closeProvider(p)
	}
}

func (c *providerCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// closeProvider closes p when it implements Close(), releasing pooled
// connections (SMTP idle sockets) instead of leaking them on eviction.
func closeProvider(p provider.Provider) {
	if p == nil {
		return
	}
	if cl, ok := p.(interface{ Close() }); ok {
		cl.Close()
		return
	}
	if cl, ok := p.(interface{ Close() error }); ok {
		_ = cl.Close()
	}
}

// dkimCacheKey identifies one parsed DKIM signer. encHash is the SHA-256 of
// the encrypted private-key bytes, so a key rotation (or a re-encryption of
// the same key under a fresh nonce) produces a different key and misses,
// while every replica holding the same sealed blob shares the parse.
type dkimCacheKey struct {
	domainID string
	selector string
	encHash  [32]byte
}

func dkimCacheKeyFor(domainID, selector string, encrypted []byte) dkimCacheKey {
	return dkimCacheKey{domainID: domainID, selector: selector, encHash: sha256.Sum256(encrypted)}
}

type dkimSignerCache struct {
	mu      sync.Mutex
	max     int
	entries map[dkimCacheKey]crypto.Signer
	order   []dkimCacheKey
}

func newDKIMSignerCache(max int) *dkimSignerCache {
	if max < 1 {
		max = maxCachedDKIMSigners
	}
	return &dkimSignerCache{max: max, entries: make(map[dkimCacheKey]crypto.Signer)}
}

func (c *dkimSignerCache) getOrParse(key dkimCacheKey, parse func() (crypto.Signer, error)) (crypto.Signer, error) {
	c.mu.Lock()
	if s, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return s, nil
	}
	c.mu.Unlock()

	parsed, err := parse()
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if existing, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return existing, nil
	}
	if len(c.entries) >= c.max {
		oldest := c.order[0]
		copy(c.order, c.order[1:])
		c.order = c.order[:len(c.order)-1]
		delete(c.entries, oldest)
	}
	c.entries[key] = parsed
	c.order = append(c.order, key)
	c.mu.Unlock()
	return parsed, nil
}

func (c *dkimSignerCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// parseDKIMSigner decrypts and parses a sealed DKIM private key exactly as
// the worker's signing path always has; the cache exists so this runs once
// per sealed blob instead of once per email.
func parseDKIMSigner(key secret.Key, encrypted []byte) (crypto.Signer, error) {
	return parseDKIMSignerWith(nil, key, encrypted)
}

func parseDKIMSignerWith(kr *secret.Keyring, key secret.Key, encrypted []byte) (crypto.Signer, error) {
	keyPEM, err := secret.OpenWith(kr, key, encrypted)
	if err != nil {
		return nil, fmt.Errorf("open dkim key: %w", err)
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, fmt.Errorf("dkim key is not PEM")
	}
	parsed, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse dkim key: %w", err)
	}
	return parsed, nil
}
