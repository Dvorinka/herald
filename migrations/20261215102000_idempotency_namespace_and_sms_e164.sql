-- Partition idempotency_keys explicitly by (transport, mode) so SMTP
-- Message-ID prefixes can never collide with caller-supplied HTTP keys
-- or live/test sends, and canonicalize unambiguous legacy SMS
-- suppressions to E.164 with deduplication.

-- +goose Up
ALTER TABLE idempotency_keys
    ADD COLUMN transport text NOT NULL DEFAULT 'http',
    ADD COLUMN mode      text NOT NULL DEFAULT 'live';

UPDATE idempotency_keys k
SET mode = e.mode
FROM emails e
WHERE e.id = k.email_id;

ALTER TABLE idempotency_keys DROP CONSTRAINT idempotency_keys_pkey;
ALTER TABLE idempotency_keys ADD CONSTRAINT idempotency_keys_pkey PRIMARY KEY (project_id, transport, mode, key);

WITH sms_candidates AS (
    SELECT
        id,
        project_id,
        address,
        created_at,
        CASE
            WHEN regexp_replace(btrim(address), '[[:space:]().-]+', '', 'g') ~ '^00[1-9][0-9]{6,14}$'
                THEN '+' || substr(regexp_replace(btrim(address), '[[:space:]().-]+', '', 'g'), 3)
            WHEN regexp_replace(btrim(address), '[[:space:]().-]+', '', 'g') ~ '^\+[1-9][0-9]{6,14}$'
                THEN regexp_replace(btrim(address), '[[:space:]().-]+', '', 'g')
            ELSE NULL
        END AS norm
    FROM suppressions
    WHERE type = 'sms' AND address IS NOT NULL
),
sms_ranked AS (
    SELECT
        id,
        norm,
        row_number() OVER (
            PARTITION BY project_id, lower(norm)
            ORDER BY (address = norm) DESC, created_at ASC, id ASC
        ) AS rn
    FROM sms_candidates
    WHERE norm IS NOT NULL
)
DELETE FROM suppressions s
USING sms_ranked r
WHERE s.id = r.id
  AND (
      r.rn > 1
      OR EXISTS (
          SELECT 1
          FROM suppressions other
          WHERE other.project_id = s.project_id
            AND other.id <> s.id
            AND other.address IS NOT NULL
            AND lower(other.address) = lower(r.norm)
      )
  );

WITH sms_candidates AS (
    SELECT
        id,
        address,
        CASE
            WHEN regexp_replace(btrim(address), '[[:space:]().-]+', '', 'g') ~ '^00[1-9][0-9]{6,14}$'
                THEN '+' || substr(regexp_replace(btrim(address), '[[:space:]().-]+', '', 'g'), 3)
            WHEN regexp_replace(btrim(address), '[[:space:]().-]+', '', 'g') ~ '^\+[1-9][0-9]{6,14}$'
                THEN regexp_replace(btrim(address), '[[:space:]().-]+', '', 'g')
            ELSE NULL
        END AS norm
    FROM suppressions
    WHERE type = 'sms' AND address IS NOT NULL
)
UPDATE suppressions s
SET address = c.norm
FROM sms_candidates c
WHERE s.id = c.id
  AND c.norm IS NOT NULL
  AND s.address <> c.norm;

-- +goose Down
DELETE FROM idempotency_keys a
USING (
    SELECT
        project_id,
        transport,
        mode,
        key,
        row_number() OVER (PARTITION BY project_id, key ORDER BY created_at DESC, email_id DESC) AS rn
    FROM idempotency_keys
) d
WHERE a.project_id = d.project_id
  AND a.transport = d.transport
  AND a.mode = d.mode
  AND a.key = d.key
  AND d.rn > 1;

ALTER TABLE idempotency_keys DROP CONSTRAINT idempotency_keys_pkey;
ALTER TABLE idempotency_keys ADD CONSTRAINT idempotency_keys_pkey PRIMARY KEY (project_id, key);
ALTER TABLE idempotency_keys
    DROP COLUMN mode,
    DROP COLUMN transport;
