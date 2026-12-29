-- Suppressions are channel-scoped. Email rows group bounce/complaint/manual;
-- SMS and voice each keep their own row so a DNC entry for one channel can
-- coexist with (and never block creation of) the other for the same E.164
-- number.

-- +goose Up
DROP INDEX IF EXISTS suppressions_unique_address;
DROP INDEX IF EXISTS suppressions_unique_domain;
CREATE UNIQUE INDEX suppressions_unique_address ON suppressions
    (project_id, (CASE WHEN type IN ('sms', 'voice') THEN type ELSE 'email' END), lower(address))
    WHERE address IS NOT NULL;
CREATE UNIQUE INDEX suppressions_unique_domain ON suppressions
    (project_id, (CASE WHEN type IN ('sms', 'voice') THEN type ELSE 'email' END), lower(domain))
    WHERE domain IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS suppressions_unique_address;
DROP INDEX IF EXISTS suppressions_unique_domain;
DELETE FROM suppressions a
USING suppressions b
WHERE a.project_id = b.project_id
  AND a.address IS NOT NULL AND b.address IS NOT NULL
  AND lower(a.address) = lower(b.address)
  AND a.id > b.id;
DELETE FROM suppressions a
USING suppressions b
WHERE a.project_id = b.project_id
  AND a.domain IS NOT NULL AND b.domain IS NOT NULL
  AND lower(a.domain) = lower(b.domain)
  AND a.id > b.id;
CREATE UNIQUE INDEX suppressions_unique_address ON suppressions (project_id, lower(address)) WHERE address IS NOT NULL;
CREATE UNIQUE INDEX suppressions_unique_domain ON suppressions (project_id, lower(domain)) WHERE domain IS NOT NULL;
