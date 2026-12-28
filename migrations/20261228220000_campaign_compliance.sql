-- Campaign compliance: sender identity, sending protection and pacing.

-- +goose Up
ALTER TABLE projects
    ADD COLUMN campaign_legal_name     text    NOT NULL DEFAULT '' CHECK (char_length(campaign_legal_name) <= 200),
    ADD COLUMN campaign_postal_address text    NOT NULL DEFAULT '' CHECK (char_length(campaign_postal_address) <= 500),
    ADD COLUMN campaign_privacy_url    text    NOT NULL DEFAULT '' CHECK (char_length(campaign_privacy_url) <= 2048),
    ADD COLUMN campaign_locale         text    NOT NULL DEFAULT 'en' CHECK (campaign_locale IN ('en', 'cs')),
    ADD COLUMN campaign_frequency_cap  integer NOT NULL DEFAULT 0 CHECK (campaign_frequency_cap BETWEEN 0 AND 1000),
    ADD COLUMN campaign_frequency_days integer NOT NULL DEFAULT 7 CHECK (campaign_frequency_days BETWEEN 1 AND 365),
    ADD COLUMN campaign_auto_footer    boolean NOT NULL DEFAULT false,
    ADD COLUMN campaign_guard          boolean NOT NULL DEFAULT false,
    ADD COLUMN campaign_require_checks boolean NOT NULL DEFAULT false;
-- Projects that exist now keep the output they already have; new projects
-- start with the footer and the reputation guard on.
ALTER TABLE projects
    ALTER COLUMN campaign_auto_footer SET DEFAULT true,
    ALTER COLUMN campaign_guard SET DEFAULT true;

ALTER TABLE broadcasts
    ADD COLUMN utm               jsonb,
    ADD COLUMN throttle_per_hour integer CHECK (throttle_per_hour > 0),
    ADD COLUMN next_batch_at     timestamptz,
    ADD COLUMN pause_reason      text,
    ADD COLUMN guard_checked_at  timestamptz,
    ADD COLUMN guard_overridden  boolean NOT NULL DEFAULT false;

-- Frequency caps count what a contact recently received.
CREATE INDEX broadcast_sends_contact_recent ON broadcast_sends (contact_id, created_at) WHERE status = 'queued';

-- Until now "unsubscribe from everything" only wrote per-topic rows, which a
-- segment-only broadcast ignored. Contacts who left every topic get the
-- project-wide opt-out they asked for.
UPDATE contacts c SET properties = c.properties || '{"unsubscribed": true}'::jsonb
WHERE EXISTS (SELECT 1 FROM topics t WHERE t.project_id = c.project_id)
  AND NOT EXISTS (
      SELECT 1 FROM topics t
      WHERE t.project_id = c.project_id
        AND NOT EXISTS (
            SELECT 1 FROM subscriptions s
            WHERE s.contact_id = c.id AND s.topic_id = t.id AND s.status = 'unsubscribed'));

-- +goose Down
DROP INDEX broadcast_sends_contact_recent;
ALTER TABLE broadcasts
    DROP COLUMN utm, DROP COLUMN throttle_per_hour, DROP COLUMN next_batch_at,
    DROP COLUMN pause_reason, DROP COLUMN guard_checked_at, DROP COLUMN guard_overridden;
ALTER TABLE projects
    DROP COLUMN campaign_legal_name, DROP COLUMN campaign_postal_address, DROP COLUMN campaign_privacy_url,
    DROP COLUMN campaign_locale, DROP COLUMN campaign_frequency_cap, DROP COLUMN campaign_frequency_days,
    DROP COLUMN campaign_auto_footer, DROP COLUMN campaign_guard, DROP COLUMN campaign_require_checks;
