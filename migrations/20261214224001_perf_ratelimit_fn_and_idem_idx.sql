-- Perf: collapse AllowRate's per-bucket round trips into one PL/pgSQL call
-- and let the retention sweeper (plus the single-key expiry check on the
-- send path) find expired idempotency keys through an expires_at index
-- instead of a project-wide delete on every keyed send.

-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION herald_allow_rate(p_subjects text[], p_per_mins double precision[])
    RETURNS TABLE (allowed boolean, wait_micros bigint)
    LANGUAGE plpgsql
AS $$
DECLARE
    i          int;
    n          int := coalesce(array_length(p_subjects, 1), 0);
    toks       double precision;
    upd        timestamptz;
    db_now     timestamptz;
    elapsed    double precision;
    refilled   double precision[] := ARRAY[]::double precision[];
    all_allowed boolean := true;
    max_wait_us double precision := 0;
    w          double precision;
BEGIN
    -- Create any missing bucket and lock it immediately, in the fixed
    -- caller order (key, then project), so FOR UPDATE locks are always
    -- taken in that same order and concurrent replicas — including
    -- pre-upgrade ones using the old interleaved insert/lock order —
    -- cannot deadlock.
    FOR i IN 1 .. n LOOP
        INSERT INTO rate_limit_buckets (subject, tokens, updated_at)
        VALUES (p_subjects[i], p_per_mins[i], clock_timestamp())
        ON CONFLICT (subject) DO NOTHING;

        SELECT b.tokens, b.updated_at, clock_timestamp()
          INTO toks, upd, db_now
          FROM rate_limit_buckets b
         WHERE b.subject = p_subjects[i]
           FOR UPDATE;
        elapsed := GREATEST(extract(epoch FROM (db_now - upd)) / 60.0, 0);
        toks := LEAST(toks + p_per_mins[i] * elapsed, p_per_mins[i]);
        refilled[i] := toks;
        IF toks < 1 THEN
            all_allowed := false;
            w := (1 - toks) / p_per_mins[i] * 60000000.0;
            IF w > max_wait_us THEN
                max_wait_us := w;
            END IF;
        END IF;
    END LOOP;

    -- Write refilled balances back; debit one token from every bucket
    -- only when all of them could pay. A rejection debits nothing.
    FOR i IN 1 .. n LOOP
        UPDATE rate_limit_buckets
           SET tokens = refilled[i] - CASE WHEN all_allowed THEN 1 ELSE 0 END,
               updated_at = clock_timestamp()
         WHERE subject = p_subjects[i];
    END LOOP;

    RETURN QUERY SELECT all_allowed, max_wait_us::bigint;
END;
$$;
-- +goose StatementEnd

CREATE INDEX idempotency_keys_expires_at ON idempotency_keys (expires_at);

-- +goose Down
DROP INDEX idempotency_keys_expires_at;
DROP FUNCTION IF EXISTS herald_allow_rate(text[], double precision[]);
