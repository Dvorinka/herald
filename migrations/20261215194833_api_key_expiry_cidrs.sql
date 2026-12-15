-- API key expiry + per-key CIDR allowlists (v1.2 roadmap item).
-- expires_at NULL means the key never expires (all existing keys).
-- allowed_cidrs empty means any client IP (all existing keys);
-- entries are canonical prefix strings (a bare IP is stored as its
-- /32 or /128 host prefix).

-- +goose Up
ALTER TABLE api_keys ADD COLUMN expires_at timestamptz;
ALTER TABLE api_keys ADD COLUMN allowed_cidrs text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE api_keys DROP COLUMN allowed_cidrs;
ALTER TABLE api_keys DROP COLUMN expires_at;
