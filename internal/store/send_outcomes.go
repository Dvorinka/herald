package store

import (
	"context"
	"encoding/json"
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
	// RequeueAt, when non-nil, requeues the claimed email to 'queued' with
	// next_attempt_at set to this instant (and the claim's attempt undone)
	// instead of writing an error. Direct warm-up caps use it with the next
	// UTC midnight so capped mail waits for the next window without failing.
	RequeueAt *time.Time
	// ExpectedAttempts fences the terminal transition on the claim
	// generation: 0 keeps the plain status='sending' guard, >0 also
	// requires attempts = ExpectedAttempts (the value ClaimEmails stamped
	// on this worker's claim). A stale worker whose lease was reclaimed
	// and re-claimed (attempts advanced) then writes zero state changes,
	// zero events and zero bounce suppressions instead of overwriting
	// the newer claim's outcome.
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
	// Phase 1: terminal transitions (and recipient suppressions) per
	// outcome. A fenced-out outcome contributes nothing further.
	applied := make([]appliedOutcome, 0, len(outcomes))
	for _, oc := range outcomes {
		if oc.RequeueForDirect || oc.RequeueAt != nil {
			requeueAt := time.Now()
			if oc.RequeueAt != nil {
				requeueAt = *oc.RequeueAt
			}
			if oc.ExpectedAttempts > 0 {
				if _, err := tx.Exec(ctx, `
					UPDATE emails SET status = 'queued', next_attempt_at = $3, attempts = GREATEST(attempts - 1, 0), updated_at = now()
					WHERE id = $1 AND status = 'sending' AND attempts = $2`, oc.EmailID, oc.ExpectedAttempts, requeueAt); err != nil {
					return fmt.Errorf("requeue email for direct claim: %w", err)
				}
			} else {
				if _, err := tx.Exec(ctx, `
					UPDATE emails SET status = 'queued', next_attempt_at = $2, attempts = GREATEST(attempts - 1, 0), updated_at = now()
					WHERE id = $1 AND status = 'sending'`, oc.EmailID, requeueAt); err != nil {
					return fmt.Errorf("requeue email for direct claim: %w", err)
				}
			}
			continue
		}
		if !oc.HasTerminal {
			continue
		}
		ap, err := applyOutcomeTx(ctx, tx, oc)
		if err != nil {
			return err
		}
		if ap != nil {
			applied = append(applied, *ap)
		}
	}
	// Phase 2: every applied outcome's events (suppressed-recipient,
	// pending, then terminal, per outcome, in batch order) in one batch
	// insert with one endpoint read per project.
	items := make([]batchEventItem, 0, len(applied))
	for i := range applied {
		ap := &applied[i]
		for _, sr := range ap.affected {
			data := map[string]any{
				"detail":     sr.Address + " is on the suppression list and was dropped before provider handoff",
				"recipient":  sr.Address,
				"reason":     sr.Reason,
				"message_id": ap.messageID,
			}
			if len(ap.tags) > 0 {
				data["tags"] = ap.tags
			}
			items = append(items, batchEventItem{
				ProjectID: ap.projectID, Type: "email.suppressed", SubjectType: "email", SubjectID: ap.oc.EmailID,
				Data: data,
			})
			ap.eventCount++
		}
		for _, ev := range ap.oc.Events {
			items = append(items, batchEventItem{
				ProjectID: ap.projectID, Type: ev.Type, SubjectType: "email", SubjectID: ap.oc.EmailID, Data: ev.Data,
			})
			ap.eventCount++
		}
		termData := map[string]any{"detail": ap.oc.Detail, "response": ap.oc.Response, "provider": ap.oc.Provider, "message_id": ap.messageID}
		if len(ap.tags) > 0 {
			termData["tags"] = ap.tags
		}
		items = append(items, batchEventItem{
			ProjectID: ap.projectID, Type: "email." + ap.oc.Status, SubjectType: "email", SubjectID: ap.oc.EmailID,
			Data: termData,
		})
		ap.eventCount++
		ap.terminalIndex = len(items) - 1
	}
	inserted, err := insertEventsBatchTx(ctx, tx, items)
	if err != nil {
		return err
	}
	// Phase 3: last_event_at stamps, sent-recipient flips and the
	// best-effort mirrors, per applied outcome.
	for _, ap := range applied {
		term := inserted[ap.terminalIndex]
		if _, err := tx.Exec(ctx, `UPDATE emails SET last_event_at = $2 WHERE id = $1`, ap.oc.EmailID, term.CreatedAt); err != nil {
			return err
		}
		if ap.oc.Status == "sent" {
			if _, err := tx.Exec(ctx, `UPDATE email_recipients SET status = 'sent' WHERE email_id = $1 AND status = 'queued'`, ap.oc.EmailID); err != nil {
				return err
			}
		}
		for _, h := range ap.oc.Health {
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
		for _, sup := range ap.oc.Suppressions {
			bestEffort(ctx, tx, func() error {
				_, err := tx.Exec(ctx, `
					INSERT INTO suppressions (id, project_id, type, address, domain, reason, notes)
					VALUES ($1, $2, $3, $4, $5, $6, $7)
					ON CONFLICT DO NOTHING`, id.New("sup"), sup.ProjectID, sup.Type, sup.Address, sup.Domain, sup.Reason, sup.Notes)
				return err
			})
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

// appliedOutcome is one outcome whose terminal transition landed in
// phase 1, carrying the recipient suppressions whose events phase 2
// inserts ahead of its pending and terminal events.
type appliedOutcome struct {
	oc            SendOutcome
	projectID     string
	messageID     string
	tags          map[string]string
	affected      []SuppressedRecipientWrite
	eventCount    int
	terminalIndex int
}

// applyOutcomeTx runs the terminal transition under the sending guard
// (plus the attempts fence when ExpectedAttempts > 0) and the recipient
// suppressions. Nil with nil error means the outcome was fenced out:
// already resolved elsewhere, or a stale claim generation.
func applyOutcomeTx(ctx context.Context, tx pgx.Tx, oc SendOutcome) (*appliedOutcome, error) {
	var projectID, messageID string
	var tagsRaw []byte
	var upErr error
	// fence builds "AND attempts = $N" for the trailing attempts argument.
	fence := func(n int) string {
		if oc.ExpectedAttempts <= 0 {
			return ""
		}
		return fmt.Sprintf(" AND attempts = $%d", n)
	}
	fenceArgs := func(args ...any) []any {
		if oc.ExpectedAttempts > 0 {
			return append(args, oc.ExpectedAttempts)
		}
		return args
	}
	switch {
	case oc.NextAttempt != nil:
		upErr = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, last_error = $3, next_attempt_at = $4, updated_at = now()
			WHERE id = $1 AND status = 'sending'`+fence(5)+` RETURNING project_id, tags, message_id`, fenceArgs(oc.EmailID, oc.Status, oc.Response, *oc.NextAttempt)...,
		).Scan(&projectID, &tagsRaw, &messageID)
	case oc.Status == "sent":
		upErr = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, provider = $3, provider_message_id = $4, sent_at = now(), updated_at = now(), last_error = NULL
			WHERE id = $1 AND status = 'sending'`+fence(5)+` RETURNING project_id, tags, message_id`, fenceArgs(oc.EmailID, oc.Status, oc.Provider, oc.ProviderMessageID)...,
		).Scan(&projectID, &tagsRaw, &messageID)
	default:
		upErr = tx.QueryRow(ctx, `
			UPDATE emails SET status = $2, last_error = $3, updated_at = now()
			WHERE id = $1 AND status = 'sending'`+fence(4)+` RETURNING project_id, tags, message_id`, fenceArgs(oc.EmailID, oc.Status, oc.Response)...,
		).Scan(&projectID, &tagsRaw, &messageID)
	}
	if errors.Is(upErr, pgx.ErrNoRows) {
		return nil, nil
	}
	if upErr != nil {
		return nil, fmt.Errorf("transition email: %w", upErr)
	}
	var tags map[string]string
	if len(tagsRaw) > 0 {
		_ = json.Unmarshal(tagsRaw, &tags)
	}
	// Recipient suppressions next, so a sent flip in phase 3 cannot resurrect
	// them (it only moves still-queued recipients).
	affected := make([]SuppressedRecipientWrite, 0, len(oc.SuppressedRecipients))
	for _, sr := range oc.SuppressedRecipients {
		tag, err := tx.Exec(ctx, `
			UPDATE email_recipients SET status = 'suppressed'
			WHERE email_id = $1 AND lower(address) = lower($2) AND status = 'queued'`, oc.EmailID, sr.Address)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() > 0 {
			affected = append(affected, sr)
		}
	}
	return &appliedOutcome{oc: oc, projectID: projectID, messageID: messageID, tags: tags, affected: affected}, nil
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
