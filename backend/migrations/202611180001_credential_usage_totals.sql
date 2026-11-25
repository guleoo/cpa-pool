-- +goose Up
-- Observed upstream identity is kept independently of user/key/day snapshots.
-- Only details moved by the same archive transaction contribute to this table.
CREATE TABLE credential_usage_totals (
    provider TEXT NOT NULL,
    auth_index TEXT NOT NULL DEFAULT '',
    source_account TEXT NOT NULL DEFAULT '',
    auth_label TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT '',
    requests INTEGER NOT NULL DEFAULT 0 CHECK (requests >= 0),
    failed INTEGER NOT NULL DEFAULT 0 CHECK (failed >= 0 AND failed <= requests),
    input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
    output_tokens INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
    cached_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cached_tokens >= 0),
    total_tokens INTEGER NOT NULL DEFAULT 0 CHECK (total_tokens >= 0),
    cost_usd REAL NOT NULL DEFAULT 0 CHECK (cost_usd >= 0),
    unpriced INTEGER NOT NULL DEFAULT 0 CHECK (unpriced >= 0 AND unpriced <= requests),
    first_at TEXT NOT NULL,
    last_at TEXT NOT NULL,
    PRIMARY KEY (provider, auth_index, source_account, auth_label, source)
) WITHOUT ROWID;
-- Earlier six-dimensional snapshots contain no upstream credential identity.
-- Their existence must be disclosed rather than guessed or distributed.
ALTER TABLE usage_archive_dedup ADD COLUMN credential_accounted BOOLEAN NOT NULL DEFAULT 0;
ALTER TABLE usage_archive_dedup ADD COLUMN credential_legacy BOOLEAN NOT NULL DEFAULT 0;
UPDATE usage_archive_dedup SET credential_legacy = 1;
CREATE INDEX ix_usage_archive_credential_coverage
ON usage_archive_dedup(credential_accounted, credential_legacy);
CREATE TABLE credential_usage_coverage (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    legacy_requests INTEGER NOT NULL CHECK (legacy_requests >= 0)
);
INSERT INTO credential_usage_coverage(id, legacy_requests)
SELECT 1, COALESCE(SUM(COALESCE(json_extract(bucket.value, '$.Requests'), 0)), 0)
FROM usage_snapshots snapshot, json_each(snapshot.aggregates_json) bucket;

-- +goose Down
DROP TABLE credential_usage_coverage;
DROP TABLE credential_usage_totals;
DROP INDEX ix_usage_archive_credential_coverage;
ALTER TABLE usage_archive_dedup DROP COLUMN credential_legacy;
ALTER TABLE usage_archive_dedup DROP COLUMN credential_accounted;
