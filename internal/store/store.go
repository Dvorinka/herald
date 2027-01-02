// Package store is herald's Postgres access: handwritten pgx queries, one
// file per entity. Handlers call it; it never calls back up.
package store

import (
	"context"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Dvorinka/herald/internal/blobstore"
	"github.com/Dvorinka/herald/internal/secret"
)

var (
	// ErrNotFound means no row matched.
	ErrNotFound = errors.New("not found")
	// ErrExists means a unique value is already taken.
	ErrExists = errors.New("already exists")
	// ErrInUse means a row cannot be removed while other rows still need it.
	ErrInUse = errors.New("in use")
	// ErrInvalidCursor means a pagination cursor does not belong to this project or list.
	ErrInvalidCursor = errors.New("invalid cursor")
	// ErrIdempotencyConflict means an idempotency key was reused with a different body.
	ErrIdempotencyConflict = errors.New("idempotency conflict")
	// ErrMessageIDExists means a caller-supplied Message-ID is already used in this project.
	ErrMessageIDExists = errors.New("message id already exists")
	// ErrBlobUnavailable means a row points at object storage but this process
	// has no blob store configured to read or write it.
	ErrBlobUnavailable = errors.New("object storage not configured")
	// ErrNotCancellable means the email is not in a cancellable (scheduled) state.
	ErrNotCancellable = errors.New("email is not scheduled")
	// ErrCredConflict means a credential-bearing update lost the
	// optimistic-concurrency race: cred_version moved since the caller
	// read the row (a concurrent edit or an OAuth rotation), so the
	// write was fenced out instead of clobbering newer credentials.
	ErrCredConflict = errors.New("credential version conflict")
)

// queryer is satisfied by both the pool and a transaction, so one query
// helper can run inside either.
type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

type Store struct {
	db                   *pgxpool.Pool
	blobs                blobstore.Store // nil: bodies stay in Postgres bytea columns
	bodyKeyring          *secret.Keyring // nil: body encryption disabled unless a row holds hbenc1:
	encryptBodiesDefault bool

	searchMu      sync.Mutex
	searchSamples map[string]emailSearchSample
}

// Option configures a Store.
type Option func(*Store)

// WithBlobStore puts raw bodies in object storage instead of bytea columns.
// Rows written in the other mode stay readable either way (see GetInboundRaw
// and emailAttachments), so the bytea migration can run incrementally.
func WithBlobStore(blobs blobstore.Store) Option {
	return func(s *Store) { s.blobs = blobs }
}

func New(db *pgxpool.Pool, opts ...Option) *Store {
	s := &Store{db: db}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func isUniqueConstraint(err error, constraint string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == constraint
}
