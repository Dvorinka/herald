-- Editor blocks round-trip: the blocks a version was authored from, stored
-- with the version (mirroring how html/subject snapshot per version) so a
-- blocks-authored template reopens in Blocks mode. NULL means the version
-- has no stored blocks (pre-existing templates, Code-mode saves). The shape
-- — an array of {type, props} with v1 block types, at most 200 entries and
-- 256 KiB — is validated by the API on write; the column itself is plain
-- JSONB so a newer server's blocks survive a reader that does not know them.

-- +goose Up
ALTER TABLE template_versions
    ADD COLUMN blocks jsonb;

-- +goose Down
ALTER TABLE template_versions
    DROP COLUMN blocks;
