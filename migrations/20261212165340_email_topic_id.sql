-- The subscription topic a send belongs to, when it carries one
-- (POST /v1/emails topic_id, and the Resend layer's topic_id). No FK by
-- design: like template_id's snapshot semantics, the row records where
-- the send belonged at acceptance, and history survives topic deletion.

-- +goose Up
ALTER TABLE emails ADD COLUMN topic_id text;

-- +goose Down
ALTER TABLE emails DROP COLUMN topic_id;
