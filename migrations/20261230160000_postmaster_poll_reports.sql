-- Deduplicate automated Google Postmaster polls: one daily report per
-- project/domain/period/source. Manual imports (any other source) stay
-- unconstrained.

-- +goose Up
CREATE UNIQUE INDEX IF NOT EXISTS deliverability_reports_postmaster_poll_uidx
  ON deliverability_reports (project_id, domain, kind, period_start, period_end, source)
  WHERE kind = 'postmaster' AND source = 'google_postmaster';

-- +goose Down
DROP INDEX IF EXISTS deliverability_reports_postmaster_poll_uidx;
