-- v0.3 audience targeting: subscription topics (per-topic consent on
-- contacts) and segments (saved contact filters).

-- +goose Up
CREATE TABLE topics (
    id         text PRIMARY KEY,          -- top_...
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, name)
);

CREATE TABLE subscriptions (
    contact_id text NOT NULL REFERENCES contacts (id) ON DELETE CASCADE,
    topic_id   text NOT NULL REFERENCES topics (id) ON DELETE CASCADE,
    status     text NOT NULL CHECK (status IN ('subscribed', 'unsubscribed')),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (contact_id, topic_id)
);

CREATE INDEX subscriptions_topic_status ON subscriptions (topic_id, status);

CREATE TABLE segments (
    id         text PRIMARY KEY,          -- sg_...
    project_id text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name       text NOT NULL,
    definition jsonb NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (project_id, name)
);

CREATE INDEX segments_project_page ON segments (project_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE segments;
DROP TABLE subscriptions;
DROP TABLE topics;
