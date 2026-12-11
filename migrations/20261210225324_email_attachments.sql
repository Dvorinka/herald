-- +goose Up
CREATE TABLE email_attachments (
    email_id     text NOT NULL REFERENCES emails(id) ON DELETE CASCADE,
    position     int  NOT NULL,
    filename     text NOT NULL,
    content_type text NOT NULL,
    size_bytes   bigint NOT NULL,
    content      bytea NOT NULL,
    PRIMARY KEY (email_id, position)
);

-- +goose Down
DROP TABLE email_attachments;
