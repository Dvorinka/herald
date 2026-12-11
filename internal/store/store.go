// Package store is herald's Postgres access: handwritten pgx queries, one
// file per entity. Handlers call it; it never calls back up.
package store

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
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
	// ErrNotCancellable means the email is not in a cancellable (scheduled) state.
	ErrNotCancellable = errors.New("email is not scheduled")
)

type Store struct{ db *pgxpool.Pool }

func New(db *pgxpool.Pool) *Store { return &Store{db: db} }

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}
