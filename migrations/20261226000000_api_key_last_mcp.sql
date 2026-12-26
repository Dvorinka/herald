-- Last time an MCP/agent client used this API key, shown on the Connect page.
-- +goose Up
ALTER TABLE api_keys ADD COLUMN last_mcp_at timestamptz;

-- +goose Down
ALTER TABLE api_keys DROP COLUMN last_mcp_at;
