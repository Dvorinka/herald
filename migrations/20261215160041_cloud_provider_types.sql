-- Widen the providers type check for the Gmail API, Microsoft Graph,
-- Azure Communication Services and MailerSend adapters, whose send
-- adapters shipped in #339 without API/worker wiring. The wiring PR
-- adds the types to the spec enum, credential validation and the
-- outbox worker; this migration admits the rows.

-- +goose Up
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway', 'cloudflare', 'sesv2', 'mailjet', 'sparkpost', 'gmail', 'msgraph', 'acs', 'mailersend'));

-- +goose Down
DELETE FROM providers WHERE type IN ('gmail', 'msgraph', 'acs', 'mailersend');
ALTER TABLE providers DROP CONSTRAINT providers_type_check;
ALTER TABLE providers ADD CONSTRAINT providers_type_check
    CHECK (type IN ('ses', 'smtp', 'postmark', 'mailgun', 'sendgrid', 'brevo', 'resend', 'direct', 'scaleway', 'cloudflare', 'sesv2', 'mailjet', 'sparkpost'));
