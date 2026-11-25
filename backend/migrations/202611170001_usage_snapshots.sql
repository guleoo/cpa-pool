-- +goose Up
ALTER TABLE app_settings ADD COLUMN usage_retention_days INTEGER NOT NULL DEFAULT 7 CHECK (usage_retention_days IN (7, 14, 30));
ALTER TABLE app_settings ADD COLUMN usage_snapshot_time TEXT NOT NULL DEFAULT '02:00';
ALTER TABLE usage_records ADD COLUMN api_key_hash TEXT NOT NULL DEFAULT '';
CREATE TABLE usage_snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    day TEXT NOT NULL,
    usage_username TEXT NOT NULL,
    api_key_hash TEXT NOT NULL,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    aggregates_json TEXT NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE(day, usage_username, api_key_hash, provider, model)
);
CREATE INDEX ix_usage_snapshots_user_day ON usage_snapshots(usage_username, day);
-- Small replay tombstones survive removal of request payloads and billing rows.
CREATE TABLE usage_archive_dedup (dedupe_key TEXT PRIMARY KEY NOT NULL);
CREATE TABLE usage_snapshot_state (id INTEGER PRIMARY KEY CHECK (id = 1), last_run_day TEXT NOT NULL DEFAULT '');
INSERT INTO usage_snapshot_state(id) VALUES (1);

-- +goose Down
DROP TABLE usage_snapshot_state;
DROP TABLE usage_archive_dedup;
DROP TABLE usage_snapshots;
ALTER TABLE usage_records DROP COLUMN api_key_hash;
ALTER TABLE app_settings DROP COLUMN usage_snapshot_time;
ALTER TABLE app_settings DROP COLUMN usage_retention_days;
