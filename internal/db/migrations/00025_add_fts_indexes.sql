-- +goose Up
-- Full-text GIN indexes for hybrid dense+lexical retrieval and fast lexical fallback.
CREATE INDEX IF NOT EXISTS facts_content_fts_gin_idx
    ON facts USING gin (to_tsvector('english', content))
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS episodes_content_fts_gin_idx
    ON episodes USING gin (to_tsvector('english', content))
    WHERE deleted_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS episodes_content_fts_gin_idx;
DROP INDEX IF EXISTS facts_content_fts_gin_idx;
