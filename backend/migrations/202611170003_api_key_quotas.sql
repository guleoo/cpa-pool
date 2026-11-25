-- +goose Up
CREATE TABLE api_key_quotas (
    id TEXT PRIMARY KEY,
    limit_usd REAL NULL CHECK(limit_usd IS NULL OR limit_usd >= 0),
    used_usd REAL NOT NULL DEFAULT 0,
    started_at DATETIME NULL,
    unpriced_records INTEGER NOT NULL DEFAULT 0,
    remote_paused BOOLEAN NOT NULL DEFAULT 0,
    sync_error TEXT NULL
);
CREATE TABLE api_key_quota_hashes (
    api_key_hash TEXT PRIMARY KEY,
    quota_id TEXT NOT NULL REFERENCES api_key_quotas(id)
);
CREATE INDEX ix_api_key_quota_hashes_quota ON api_key_quota_hashes(quota_id);
CREATE TABLE api_key_quota_charges (
    dedupe_key TEXT PRIMARY KEY,
    quota_id TEXT NOT NULL REFERENCES api_key_quotas(id),
    amount_usd REAL NOT NULL,
    unpriced BOOLEAN NOT NULL,
    created_at DATETIME NOT NULL
);
CREATE INDEX ix_api_key_quota_charges_quota ON api_key_quota_charges(quota_id);
INSERT INTO api_key_quotas(id) SELECT api_key_hash FROM user_api_keys;
INSERT INTO api_key_quota_hashes(api_key_hash,quota_id) SELECT api_key_hash,api_key_hash FROM user_api_keys;
