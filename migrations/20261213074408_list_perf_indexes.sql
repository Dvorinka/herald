-- Index support for the dashboard list paths measured by the §7.4 load
-- harness (docs/load-testing.md): the per-status facet count and the `q`
-- substring search on emails and inbound messages.
--
-- The facet count reads the covering (project_id, mode, status) /
-- (project_id, status) indexes; the `q` search reads pg_trgm GIN indexes
-- on the substring-matched columns. Plain CREATE INDEX follows the
-- existing precedent: CREATE INDEX CONCURRENTLY cannot run inside the
-- goose transaction. On a multi-million-row table these builds hold a
-- write-blocking lock for their duration; schedule the deploy
-- accordingly.

-- +goose Up
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- The array-to-text cast is only STABLE (array_out), so it cannot appear
-- in an index expression; this IMMUTABLE wrapper returns exactly
-- col::text and exists
-- so the trigram indexes below (and the queries matching them) can use
-- the same cast the legacy q predicate has always used.
-- +goose StatementBegin
CREATE FUNCTION inbound_array_text(text[]) RETURNS text
    LANGUAGE sql IMMUTABLE
AS $$ SELECT $1::text $$;
-- +goose StatementEnd

CREATE INDEX emails_project_mode_status ON emails (project_id, mode, status);
CREATE INDEX emails_sender_trgm ON emails USING gin (sender gin_trgm_ops);
CREATE INDEX emails_subject_trgm ON emails USING gin (subject gin_trgm_ops);
CREATE INDEX emails_provider_message_trgm ON emails USING gin (provider_message_id gin_trgm_ops);
CREATE INDEX emails_id_trgm ON emails USING gin (id gin_trgm_ops);
CREATE INDEX emails_tags_trgm ON emails USING gin ((tags::text) gin_trgm_ops);
CREATE INDEX email_recipients_address_trgm ON email_recipients USING gin (address gin_trgm_ops);

CREATE INDEX inbound_project_status ON inbound_messages (project_id, status);
CREATE INDEX inbound_mail_from_trgm ON inbound_messages USING gin (mail_from gin_trgm_ops);
CREATE INDEX inbound_subject_trgm ON inbound_messages USING gin (subject gin_trgm_ops);
CREATE INDEX inbound_message_id_trgm ON inbound_messages USING gin (message_id gin_trgm_ops);
CREATE INDEX inbound_id_trgm ON inbound_messages USING gin (id gin_trgm_ops);
CREATE INDEX inbound_envelope_recipients_trgm ON inbound_messages USING gin ((inbound_array_text(envelope_recipients)) gin_trgm_ops);
CREATE INDEX inbound_mail_to_trgm ON inbound_messages USING gin ((inbound_array_text(mail_to)) gin_trgm_ops);
CREATE INDEX inbound_mail_cc_trgm ON inbound_messages USING gin ((inbound_array_text(mail_cc)) gin_trgm_ops);

-- +goose Down
DROP INDEX inbound_mail_cc_trgm;
DROP INDEX inbound_mail_to_trgm;
DROP INDEX inbound_envelope_recipients_trgm;
DROP INDEX inbound_id_trgm;
DROP INDEX inbound_message_id_trgm;
DROP INDEX inbound_subject_trgm;
DROP INDEX inbound_mail_from_trgm;
DROP INDEX inbound_project_status;
DROP INDEX email_recipients_address_trgm;
DROP INDEX emails_tags_trgm;
DROP INDEX emails_id_trgm;
DROP INDEX emails_provider_message_trgm;
DROP INDEX emails_subject_trgm;
DROP INDEX emails_sender_trgm;
DROP INDEX emails_project_mode_status;
DROP FUNCTION IF EXISTS inbound_array_text(text[]);
DROP EXTENSION IF EXISTS pg_trgm;
