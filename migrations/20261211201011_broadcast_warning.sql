-- v0.3 guardrail: creation-time warning when a segment grew sharply
-- since the previous broadcast to it.

-- +goose Up
ALTER TABLE broadcasts ADD COLUMN warning text;

-- +goose Down
ALTER TABLE broadcasts DROP COLUMN warning;
