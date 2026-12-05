-- A tag pattern per policy level: a regular expression with a version
-- group, for tags the usual version rules can't follow.

-- +goose Up
ALTER TABLE policies ADD COLUMN tag_pattern TEXT;

-- +goose Down
ALTER TABLE policies DROP COLUMN tag_pattern;
