-- +goose Up
CREATE TABLE oauth_clients (
  id text PRIMARY KEY,
  client_name text NOT NULL,
  redirect_uris text[] NOT NULL,
  grant_types text[] NOT NULL DEFAULT ARRAY['authorization_code', 'refresh_token'],
  token_endpoint_auth_method text NOT NULL DEFAULT 'none',
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE oauth_auth_codes (
  id text PRIMARY KEY,
  code_hash bytea NOT NULL UNIQUE,
  client_id text NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
  user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  redirect_uri text NOT NULL,
  scopes text[] NOT NULL,
  code_challenge text NOT NULL,
  code_challenge_method text NOT NULL DEFAULT 'S256',
  expires_at timestamptz NOT NULL,
  consumed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE oauth_tokens (
  id text PRIMARY KEY,
  auth_code_id text REFERENCES oauth_auth_codes(id) ON DELETE SET NULL,
  client_id text NOT NULL REFERENCES oauth_clients(id) ON DELETE CASCADE,
  user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  project_id text NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  scopes text[] NOT NULL,
  access_token_hash bytea NOT NULL UNIQUE,
  refresh_token_hash bytea UNIQUE,
  expires_at timestamptz NOT NULL,
  refresh_expires_at timestamptz,
  last_used_at timestamptz,
  revoked_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX oauth_tokens_user_active_idx ON oauth_tokens (user_id, revoked_at);
CREATE INDEX oauth_tokens_auth_code_idx ON oauth_tokens (auth_code_id);

-- +goose Down
DROP TABLE oauth_tokens;
DROP TABLE oauth_auth_codes;
DROP TABLE oauth_clients;
