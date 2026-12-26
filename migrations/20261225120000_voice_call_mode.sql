-- Voice call mode isolation: test-mode keys must never dial a provider.
-- Test-mode calls carry mode='test' (and status 'test') and are never
-- claimed by the voice worker; live calls default to mode='live'.

-- +goose Up
ALTER TABLE voice_calls
    ADD COLUMN mode text NOT NULL DEFAULT 'live' CHECK (mode IN ('live', 'test'));

ALTER TABLE voice_calls DROP CONSTRAINT IF EXISTS voice_calls_status_check;
ALTER TABLE voice_calls ADD CONSTRAINT voice_calls_status_check
    CHECK (status IN ('queued', 'scheduled', 'dialing', 'ringing', 'in_progress', 'completed', 'busy', 'no_answer', 'failed', 'suppressed', 'canceled', 'test'));

DROP INDEX IF EXISTS voice_calls_idempotency;
CREATE UNIQUE INDEX voice_calls_idempotency
    ON voice_calls (project_id, mode, idempotency_key) WHERE idempotency_key IS NOT NULL;

DROP INDEX IF EXISTS voice_calls_project_page;
CREATE INDEX voice_calls_project_page
    ON voice_calls (project_id, mode, created_at DESC, id DESC);

DROP INDEX IF EXISTS voice_calls_queue;
CREATE INDEX voice_calls_queue
    ON voice_calls (mode, status, next_attempt_at, created_at);

-- +goose Down
DELETE FROM voice_calls WHERE mode = 'test';
DELETE FROM voice_calls WHERE status = 'test';
DROP INDEX IF EXISTS voice_calls_queue;
CREATE INDEX voice_calls_queue ON voice_calls (status, next_attempt_at, created_at);
DROP INDEX IF EXISTS voice_calls_project_page;
CREATE INDEX voice_calls_project_page ON voice_calls (project_id, created_at DESC, id DESC);
DROP INDEX IF EXISTS voice_calls_idempotency;
CREATE UNIQUE INDEX voice_calls_idempotency
    ON voice_calls (project_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
ALTER TABLE voice_calls DROP CONSTRAINT IF EXISTS voice_calls_status_check;
ALTER TABLE voice_calls ADD CONSTRAINT voice_calls_status_check
    CHECK (status IN ('queued', 'scheduled', 'dialing', 'ringing', 'in_progress', 'completed', 'busy', 'no_answer', 'failed', 'suppressed', 'canceled'));
ALTER TABLE voice_calls DROP COLUMN mode;
