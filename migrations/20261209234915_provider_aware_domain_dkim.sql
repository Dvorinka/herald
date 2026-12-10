-- Provider-managed DKIM domains do not have herald-generated key material.
-- Existing rows keep their keys; this only permits new rows to omit them.

-- +goose Up
ALTER TABLE domains
    ALTER COLUMN dkim_private_encrypted DROP NOT NULL,
    ALTER COLUMN dkim_public_key DROP NOT NULL;

-- +goose Down
-- +goose StatementBegin
DO $$
DECLARE
    missing integer;
    examples text;
BEGIN
    SELECT count(*) INTO missing
      FROM domains
     WHERE dkim_private_encrypted IS NULL OR dkim_public_key IS NULL;
    IF missing > 0 THEN
        SELECT string_agg(name, ', ')
          INTO examples
          FROM (
              SELECT name
                FROM domains
               WHERE dkim_private_encrypted IS NULL OR dkim_public_key IS NULL
               ORDER BY created_at, id
               LIMIT 5
          ) AS offending;
        RAISE EXCEPTION 'cannot roll back provider-aware DKIM: % domain(s) without herald key material exist: %', missing, examples;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE domains
    ALTER COLUMN dkim_private_encrypted SET NOT NULL,
    ALTER COLUMN dkim_public_key SET NOT NULL;
