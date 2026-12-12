-- Per-project dashboard alert thresholds for GET /v1/stats (ROADMAP v0.5
-- alerts: complaint rate > 0.1 %, bounce rate > 2 %). Defaults preserve the
-- previously hardcoded constants; the overview gauges compare against these.

-- +goose Up
ALTER TABLE projects ADD COLUMN alert_bounce_rate double precision NOT NULL DEFAULT 0.02 CHECK (alert_bounce_rate > 0 AND alert_bounce_rate <= 1);
ALTER TABLE projects ADD COLUMN alert_complaint_rate double precision NOT NULL DEFAULT 0.001 CHECK (alert_complaint_rate > 0 AND alert_complaint_rate <= 1);

-- +goose Down
ALTER TABLE projects DROP COLUMN alert_complaint_rate;
ALTER TABLE projects DROP COLUMN alert_bounce_rate;
