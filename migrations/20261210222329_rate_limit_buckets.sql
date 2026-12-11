-- Token buckets for per-API-key and per-project rate limits (ROADMAP v0.2).
-- One row per subject: `key:<api_key_id>` or `project:<project_id>`. The
-- store refills by elapsed time on each request and consumes atomically
-- under a row lock, so every replica shares one bucket per subject.

-- +goose Up
CREATE TABLE rate_limit_buckets (
    subject    text PRIMARY KEY,
    tokens     double precision NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE rate_limit_buckets;
