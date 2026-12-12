-- v0.3 triggered sends: one ingested app event fires matching rules.

-- +goose Up
CREATE TABLE triggers (
    id            text PRIMARY KEY,        -- trg_...
    project_id    text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name          text NOT NULL,
    event_name    text NOT NULL,
    filter        jsonb NOT NULL DEFAULT '{}',
    template_id   text NOT NULL,
    from_address  text NOT NULL,
    topic_id      text,
    delay_seconds integer NOT NULL DEFAULT 0 CHECK (delay_seconds >= 0 AND delay_seconds <= 2592000),
    enabled       boolean NOT NULL DEFAULT true,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, name)
);

CREATE INDEX triggers_project_event ON triggers (project_id, event_name) WHERE enabled;

-- +goose Down
DROP TABLE triggers;
