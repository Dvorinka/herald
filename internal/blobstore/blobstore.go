// Package blobstore is herald's object-storage seam for oversized bodies:
// raw inbound MIME and outbound attachment bytes. Postgres keeps the pointer
// (bucket key) and hash; the bytes live in any S3-compatible store (AWS S3,
// Cloudflare R2, MinIO) reached with a small stdlib SigV4 client, so the
// binary stays dependency-light.
package blobstore

import (
	"context"
	"errors"
)

// ErrNotFound means no object exists at the key.
var ErrNotFound = errors.New("blob not found")

// Store is one bucket of immutable objects addressed by key.
type Store interface {
	Put(ctx context.Context, key string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, error)
	Delete(ctx context.Context, key string) error
}
