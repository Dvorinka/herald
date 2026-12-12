-- v0.3 broadcasts: a template send fanned out to a segment/topic audience.
-- broadcast_sends is the fan-out ledger; email_id is a plain reference (no
-- FK) so history survives contact/template deletion, like emails.template_id.

-- +goose Up
CREATE TABLE broadcasts (
    id            text PRIMARY KEY,        -- bc_...
    project_id    text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name          text NOT NULL,
    template_id   text NOT NULL,
    from_address  text NOT NULL,
    segment_id    text,
    topic_id      text,
    status        text NOT NULL CHECK (status IN ('draft', 'scheduled', 'sending', 'paused', 'completed', 'canceled')),
    scheduled_at  timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX broadcasts_project_page ON broadcasts (project_id, created_at DESC, id DESC);
CREATE INDEX broadcasts_due ON broadcasts (scheduled_at) WHERE status IN ('scheduled', 'sending');

CREATE TABLE broadcast_sends (
    broadcast_id text NOT NULL REFERENCES broadcasts (id) ON DELETE CASCADE,
    contact_id   text NOT NULL,
    email_id     text,
    status       text NOT NULL CHECK (status IN ('queued', 'suppressed', 'failed')),
    detail       text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (broadcast_id, contact_id)
);

CREATE INDEX broadcast_sends_email ON broadcast_sends (email_id) WHERE email_id IS NOT NULL;

-- +goose Down
DROP TABLE broadcast_sends;
DROP TABLE broadcasts;
