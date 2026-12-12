-- Test-mode keys (hk_test_...): the key and every email it sent carry the
-- mode. Test email is accepted and evented but never handed to a provider,
-- so its terminal status is 'test' and workers only ever claim live rows.

-- +goose Up
ALTER TABLE api_keys ADD COLUMN mode text NOT NULL DEFAULT 'live' CHECK (mode IN ('live', 'test'));
ALTER TABLE emails ADD COLUMN mode text NOT NULL DEFAULT 'live' CHECK (mode IN ('live', 'test'));
ALTER TABLE emails DROP CONSTRAINT IF EXISTS emails_status_check;
ALTER TABLE emails ADD CONSTRAINT emails_status_check CHECK (status IN ('scheduled', 'queued', 'sending', 'sent', 'delayed', 'delivered', 'bounced', 'complained', 'failed', 'suppressed', 'canceled', 'test'));
CREATE INDEX emails_project_mode ON emails (project_id, mode);

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    test_keys integer;
    test_emails integer;
BEGIN
    SELECT count(*) INTO test_keys FROM api_keys WHERE mode = 'test';
    SELECT count(*) INTO test_emails FROM emails WHERE mode = 'test' OR status = 'test';
    IF test_keys > 0 OR test_emails > 0 THEN
        RAISE EXCEPTION 'cannot roll back test-mode keys: % test-mode API keys and % test-mode emails exist; removing them first (or keep this migration) is required', test_keys, test_emails;
    END IF;
END $$;
-- +goose StatementEnd
DROP INDEX emails_project_mode;
ALTER TABLE emails DROP COLUMN mode;
ALTER TABLE emails DROP CONSTRAINT IF EXISTS emails_status_check;
ALTER TABLE emails ADD CONSTRAINT emails_status_check CHECK (status IN ('scheduled', 'queued', 'sending', 'sent', 'delayed', 'delivered', 'bounced', 'complained', 'failed', 'suppressed', 'canceled'));
ALTER TABLE api_keys DROP COLUMN mode;
