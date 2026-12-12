-- Session provenance for the account sessions list (ui.md section 3.17
-- Security): where each live session signed in from. Both columns nullable:
-- rows created before this migration, and sign-ins with an unparseable peer
-- address or no User-Agent header, carry no provenance fact. The IP is the
-- TCP peer herald accepted the sign-in from (a proxy's address when herald
-- sits behind one), never a forwarded header.

-- +goose Up
ALTER TABLE sessions ADD COLUMN ip_address text;
ALTER TABLE sessions ADD COLUMN user_agent text;

-- +goose Down
-- +goose StatementBegin
ALTER TABLE sessions DROP COLUMN IF EXISTS user_agent;
ALTER TABLE sessions DROP COLUMN IF EXISTS ip_address;
-- +goose StatementEnd
