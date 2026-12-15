package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Dvorinka/herald/internal/id"
)

// PendingEvent is one event a claimed email accumulated before its
// outcome was known: a failover hop or the pre-handoff suppression check.
// The batch outcome transaction inserts these in order, ahead of the
// terminal event, exactly where the per-send writes used to land.
type PendingEvent struct {
	Type string
	Data map[string]any
}

// SuppressedRecipientWrite marks one recipient suppressed (the
// SuppressRecipients part of a send whose suppression recheck hit after
// the row was queued).
type SuppressedRecipientWrite struct {
	Address string
	Reason  string
}

// ProviderHealthWrite mirrors one handoff outcome onto the provider row
// (see RecordProviderFailure/RecordProviderSuccess). Success clears the
// streak; failure carries the worker tracker's streak/cooldown snapshot.
type ProviderHealthWrite struct {
	ProjectID           string
	ProviderID          string
	Success             bool
	ConsecutiveFailures int
	CooldownUntil       *time.Time
}

// OutcomeSuppression is a suppression row to create with the outcome
// (the hard-bounce auto-suppression a rejected recipient earns). An
// already-existing suppression is not an error, matching CreateSuppression
// callers that treat ErrExists as success.
type OutcomeSuppression struct {
	ProjectID string
	Type      string
	Address   *string
	Domain    *string
	Reason    string
	Notes     *string
}

// SendOutcome is everything one claimed email's delivery decided, to be
// committed with its batch-mates in one transaction: the terminal
// transition (status/detail/response/provider exactly as the MarkEmail*
// family writes them), the events accumulated along the way, recipient
// suppressions, provider-health mirrors, and bounce suppressions.
type SendOutcome struct {
	EmailID   string
	ProjectID string

	// Terminal transition. Status is sent, failed, suppressed, or
	// queued (a retry, with NextAttempt set). HasTerminal is false for
	// an outcome the caller discarded and for a RequeueForDirect
	// outcome, which CommitSendOutcomes handles before this check.
	HasTerminal       bool
	Status            string
	Detail            string
	Response          string
	Provider          *string
	ProviderMessageID *string
	NextAttempt       *time.Time

	SuppressedRecipients []SuppressedRecipientWrite
	Events               []PendingEvent
	Health               []ProviderHealthWrite
	Suppressions         []OutcomeSuppression

	// RequeueForDirect hands a fast-path-claimed email that now
	// resolves to a direct provider back to 'queued' without a
	// terminal transition, an error, or a consumed attempt (the
	// claim's attempts increment is undone), so the next
	// direct-aware claim enforces the per-destination caps. It
	// carries no HasTerminal/status and writes no event. When
	// ExpectedAttempts > 0, it only resets the claim that matches
	// that attempts generation so a stale worker cannot reset a
	// newer replica's reclaim.
	RequeueForDirect bool
	ExpectedAttempts int
}

// CommitSendOutcomes applies a whole delivery batch's outcomes in one
// transaction: terminal transitions, accumulated events (with webhook
// fan-out), recipient suppressions, provider-health mirrors and bounce
// suppressions commit together or not at all.
//
// Durability: a claimed email stays 'sending' until this commit lands,
// so a crash (or a failed commit) before it leaves every email of the
// batch reclaimable through the normal two-minute lease — a provider
// handoff that already succeeded may then be sent again, which the
// worker's at-least-once semantics already allow. What never happens is
// the inverse: a committed outcome is never lost, because status,
// events and mirrors move atomically. The terminal update carries a
// status='sending' guard the single-email transitions do not need: an
// outcome whose row already left 'sending' (a lease reclaim beat this
// batch to it, or a commit acknowledgement was lost and the batch is
// being retried) is skipped whole instead of duplicating its events.
// The best-effort mirrors keep their old tolerance inside the batch: a
// health write for a vanished provider row and a bounce suppression
// that already exists are no-ops, not batch failures.
func (s *Store) CommitSendOutcomes(ctx context.Context, outcomes []SendOutcome) error {
	if len(outcomes) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, oc := range outcomes {
		if oc.RequeueForDirect {
			if oc.ExpectedAttempts > 0 {
				if _, err := tx.Exec(ctx, `
					UPDATE emails SET status = 'queued', next_attempt_at = now(), attempts = GREATEST(attempts - 1, 0), updated_at = now()
					WHERE id = $1 AND status = 'sending' AND attempts = $2`, oc.EmailID, oc.ExpectedAttempts); err != nil {
					return fmt.Errorf("requeue email for direct claim: %w", err)
				}
			} else {
				if _, err := tx.Exec(ctx, `
					UPDATE emails SET status = 'queued', next_attempt_at = now(), attempts = GREATEST(attempts - 1, 0), updated_at = now()
					WHERE id = $1 AND status = 'sending'`, oc.EmailID); err != nil {
					return fmt.Errorf("requeue email for direct claim: %w", err)
				}
			}
			continue
		}
		if !oc.HasTerminal {
			continue
		}
		if err := commitOutcomeTx(ctx, tx, oc); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("commit send outcomes: %w", err)
	}
	return nil
}

func commitOutcomeTx(ctx context.Context, tx pgx.Tx, oc SendOutcome) error {
	// Terminal transition first, under the sending guard: no rows means
	// this outcome is already resolved elsewhere, so none of its events
	// or side writes may land again.
	var projectID string
	var upErr error
	switch {
	case oc.NextAttempt != nil:
		upErr = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, last_error = $3, next_attempt_at = $4, updated_at = now()
			WHERE id = $1 AND status = 'sending' RETURNING project_id`, oc.EmailID, oc.Status, oc.Response, *oc.NextAttempt,
		).Scan(&projectID)
	case oc.Status == "sent":
		upErr = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, provider = $3, provider_message_id = $4, sent_at = now(), updated_at = now(), last_error = NULL
			WHERE id = $1 AND status = 'sending' RETURNING project_id`, oc.EmailID, oc.Status, oc.Provider, oc.ProviderMessageID,
		).Scan(&projectID)
	default:
		upErr = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, last_error = $3, updated_at = now()
			WHERE id = $1 AND status = 'sending' RETURNING project_id`, oc.EmailID, oc.Status, oc.Response,
		).Scan(&projectID)
	}
	if errors.Is(upErr, pgx.ErrNoRows) {
		return nil
	}
	if upErr != nil {
		return fmt.Errorf("transition email: %w", upErr)
	}
	// Recipient suppressions next, so a sent flip below cannot resurrect
	// them (it only moves still-queued recipients).
	affected := make([]SuppressedRecipientWrite, 0, len(oc.SuppressedRecipients))
	for _, sr := range oc.SuppressedRecipients {
		tag, err := tx.Exec(ctx, `
			UPDATE email_recipients SET status = 'suppressed'
			WHERE email_id = $1 AND lower(address) = lower($2) AND status = 'queued'`, oc.EmailID, sr.Address)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			affected = append(affected, sr)
		}
	}
	for _, sr := range affected {
		if _, err := insertEventTx(ctx, tx, projectID, "email.suppressed", "email", oc.EmailID, map[string]any{
			"detail":    sr.Address + " is on the suppression list and was dropped before provider handoff",
			"recipient": sr.Address,
			"reason":    sr.Reason,
		}); err != nil {
			return err
		}
	}
	for _, ev := range oc.Events {
		if _, err := insertEventTx(ctx, tx, projectID, ev.Type, "email", oc.EmailID, ev.Data); err != nil {
			return err
		}
	}
	term, err := insertEventTx(ctx, tx, projectID, "email."+oc.Status, "email", oc.EmailID, map[string]any{
		"detail": oc.Detail, "response": oc.Response, "provider": oc.Provider,
	})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, oc.EmailID, term.CreatedAt); err != nil {
		return err
	}
	if oc.Status == "sent" {
		if _, err := tx.Exec(ctx, `UPDATE email_recipients SET status = 'sent' WHERE email_id = $1 AND status = 'queued'`, oc.EmailID); err != nil {
			return err
		}
	}
	// Health mirrors and bounce suppressions are best-effort, exactly as
	// when the worker wrote them one by one and only logged failures:
	// a savepoint keeps a failed mirror from aborting the batch (and
	// with it the terminal outcome it rode along with).
	for _, h := range oc.Health {
		bestEffort(ctx, tx, func() error {
			var herr error
			if h.Success {
				_, herr = tx.Exec(ctx, `
					UPDATE providers SET consecutive_failures = 0, cooldown_until = NULL, last_success_at = now()
					WHERE project_id = $1 AND id = $2`, h.ProjectID, h.ProviderID)
			} else {
				_, herr = tx.Exec(ctx, `
					UPDATE providers SET consecutive_failures = $3, cooldown_until = $4, last_failure_at = now()
					WHERE project_id = $1 AND id = $2`, h.ProjectID, h.ProviderID, h.ConsecutiveFailures, h.CooldownUntil)
			}
			return herr
		})
	}
	for _, sup := range oc.Suppressions {
		bestEffort(ctx, tx, func() error {
			_, err := tx.Exec(ctx, `
				INSERT INTO suppressions (id, project_id, type, address, domain, reason, notes)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
				ON CONFLICT DO NOTHING`, id.New("sup"), sup.ProjectID, sup.Type, sup.Address, sup.Domain, sup.Reason, sup.Notes)
			return err
		})
	}
	return nil
}

// bestEffort runs one mirror write under a savepoint and drops its
// failure, rolling back to the savepoint so the surrounding transaction
// stays usable. A rollback-to failure is returned through the next
// statement's error path instead: the savepoint release after a failed
// rollback surfaces as an error on the following write, which is
// acceptable for mirrors that must never gate an outcome.
func bestEffort(ctx context.Context, tx pgx.Tx, fn func() error) {
	if _, err := tx.Exec(ctx, `SAVEPOINT outcome_mirror`); err != nil {
		return
	}
	if err := fn(); err != nil {
		_, _ = tx.Exec(ctx, `ROLLBACK TO SAVEPOINT outcome_mirror`)
	}
	_, _ = tx.Exec(ctx, `RELEASE SAVEPOINT outcome_mirror`)
}
