-- Outbox claiming leads with rows that are not broadcast sends, so a
-- large broadcast draining through the same queue cannot head-of-line
-- block transactional mail (v0.3 exit criterion). The index matches the
-- claim order in ClaimEmail exactly: (is-broadcast, next_attempt_at,
-- created_at) over the claimable live rows, so claiming stays an index
-- walk to the first due row instead of a scan+sort of every live email.

-- +goose Up
CREATE INDEX emails_outbox_priority ON emails ((tags ? 'broadcast'), next_attempt_at, created_at)
    WHERE mode = 'live' AND status IN ('queued', 'scheduled', 'sending');

-- +goose Down
DROP INDEX emails_outbox_priority;
