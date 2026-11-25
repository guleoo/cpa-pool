-- +goose Up
CREATE TABLE usage_snapshots_with_endpoint (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    day TEXT NOT NULL,
    usage_username TEXT NOT NULL,
    api_key_hash TEXT NOT NULL,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    endpoint TEXT NOT NULL DEFAULT '',
    aggregates_json TEXT NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE(day, usage_username, api_key_hash, provider, model, endpoint)
);
-- Previously archived details cannot be split by their lost endpoint. Preserve
-- their complete totals under an unknown endpoint rather than assigning one.
INSERT INTO usage_snapshots_with_endpoint(id,day,usage_username,api_key_hash,provider,model,endpoint,aggregates_json,updated_at)
SELECT id,day,usage_username,api_key_hash,provider,model,'',aggregates_json,updated_at FROM usage_snapshots;
DROP TABLE usage_snapshots;
ALTER TABLE usage_snapshots_with_endpoint RENAME TO usage_snapshots;
CREATE INDEX ix_usage_snapshots_user_day ON usage_snapshots(usage_username,day);
