-- +goose Up
-- Daily materialized counts over the immutable events log (ROADMAP v0.5:
-- "Events table partitioning + aggregate rollups for fast dashboards").
-- Partitioning events itself is blocked by webhook_deliveries' FK to
-- events(id): a partitioned PK must include the partition key, so the FK
-- target cannot stay unique on id alone. Rollups give dashboards the fast
-- read path now; rows are recomputed from events for the trailing window.
CREATE TABLE event_daily_rollups (
    project_id     text NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    day            date NOT NULL,
    type           text NOT NULL,
    subject_count  integer NOT NULL,
    PRIMARY KEY (project_id, day, type)
);
CREATE INDEX event_daily_rollups_day ON event_daily_rollups (project_id, day);

-- +goose Down
DROP TABLE event_daily_rollups;
