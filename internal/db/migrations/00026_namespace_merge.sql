-- +goose Up
ALTER TABLE namespaces
    ADD COLUMN merged_into BIGINT NULL REFERENCES namespaces(id);

CREATE INDEX ON namespaces (merged_into) WHERE merged_into IS NOT NULL;

CREATE TABLE namespace_merge_log (
    id                  BIGSERIAL       PRIMARY KEY,
    from_namespace_id   BIGINT          NOT NULL REFERENCES namespaces(id),
    into_namespace_id   BIGINT          NOT NULL REFERENCES namespaces(id),
    merged_at           TIMESTAMPTZ     NOT NULL DEFAULT now(),
    dry_run             BOOLEAN         NOT NULL DEFAULT false,
    moved_episode_ids   BIGINT[]        NOT NULL DEFAULT '{}',
    moved_fact_ids      BIGINT[]        NOT NULL DEFAULT '{}',
    moved_relationship_ids BIGINT[]     NOT NULL DEFAULT '{}',
    moved_causal_link_ids BIGINT[]       NOT NULL DEFAULT '{}',
    moved_context_ids   BIGINT[]        NOT NULL DEFAULT '{}',
    moved_goal_ids      BIGINT[]        NOT NULL DEFAULT '{}'
);

-- +goose Down
DROP TABLE IF EXISTS namespace_merge_log;
ALTER TABLE namespaces DROP COLUMN IF EXISTS merged_into;
