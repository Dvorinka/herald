-- Who performed the action an event records (ui.md timeline and event-log
-- actor). Snapshotted at insert time from the authenticated request: an
-- acceptance event taken from the subject's sending key would misattribute
-- worker-written events (the worker claim writes email.queued too) to that
-- key. System events and rows stored before this migration carry NULL.
-- Names resolve by join at read time, the emails.api_key_id pattern; SET
-- NULL only guards a genuine key/user row removal.

-- +goose Up
ALTER TABLE events ADD COLUMN actor_api_key_id text REFERENCES api_keys (id) ON DELETE SET NULL;
ALTER TABLE events ADD COLUMN actor_user_id text REFERENCES users (id) ON DELETE SET NULL;

-- +goose Down
-- +goose StatementBegin
ALTER TABLE events DROP COLUMN IF EXISTS actor_user_id;
ALTER TABLE events DROP COLUMN IF EXISTS actor_api_key_id;
-- +goose StatementEnd
