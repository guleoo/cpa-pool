-- +goose Up

ALTER TABLE plans ADD COLUMN plan_id VARCHAR(80) NOT NULL DEFAULT '';
UPDATE plans SET plan_id = 'plan-' || id WHERE TRIM(plan_id) = '';
CREATE UNIQUE INDEX IF NOT EXISTS uq_plans_plan_id ON plans(plan_id);

ALTER TABLE usage_records ADD COLUMN plan_id TEXT NOT NULL DEFAULT '';
UPDATE usage_records
SET plan_id = COALESCE((
	SELECT p.plan_id
	FROM plan_charges pc
	JOIN plans p ON p.id = pc.plan_id
	WHERE pc.dedupe_key = usage_records.dedupe_key
	ORDER BY pc.id ASC
	LIMIT 1
), '')
WHERE plan_id = '';
CREATE INDEX IF NOT EXISTS ix_usage_records_plan_timestamp ON usage_records(plan_id, timestamp DESC);

CREATE TABLE usage_snapshots_new (
	day TEXT NOT NULL,
	usage_username TEXT NOT NULL,
	api_key_hash TEXT NOT NULL,
	provider TEXT NOT NULL,
	model TEXT NOT NULL,
	endpoint TEXT NOT NULL DEFAULT '',
	failed BOOLEAN NOT NULL DEFAULT 0,
	api_key_description TEXT NOT NULL DEFAULT '',
	plan_id TEXT NOT NULL DEFAULT '',
	requests INTEGER NOT NULL DEFAULT 0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cached_tokens INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_tokens INTEGER NOT NULL DEFAULT 0,
	total_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd REAL NOT NULL DEFAULT 0,
	unpriced_count INTEGER NOT NULL DEFAULT 0,
	ttft_sum REAL NOT NULL DEFAULT 0,
	ttft_count INTEGER NOT NULL DEFAULT 0,
	first_at TEXT NOT NULL DEFAULT '',
	last_at TEXT NOT NULL DEFAULT '',
	charges_json TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description, plan_id)
) WITHOUT ROWID;

INSERT INTO usage_snapshots_new (
	day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description, plan_id,
	requests, input_tokens, output_tokens, cached_tokens, cache_read_tokens, cache_creation_tokens,
	reasoning_tokens, total_tokens, cost_usd, unpriced_count, ttft_sum, ttft_count,
	first_at, last_at, charges_json, updated_at
)
SELECT
	day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description, '',
	requests, input_tokens, output_tokens, cached_tokens, cache_read_tokens, cache_creation_tokens,
	reasoning_tokens, total_tokens, cost_usd, unpriced_count, ttft_sum, ttft_count,
	first_at, last_at, charges_json, updated_at
FROM usage_snapshots;

DROP TABLE usage_snapshots;
ALTER TABLE usage_snapshots_new RENAME TO usage_snapshots;

CREATE INDEX IF NOT EXISTS ix_usage_snapshots_user_day ON usage_snapshots(usage_username, day);
CREATE INDEX IF NOT EXISTS ix_usage_snapshots_api_key_hash ON usage_snapshots(api_key_hash);
CREATE INDEX IF NOT EXISTS ix_usage_snapshots_plan_day ON usage_snapshots(plan_id, day);

-- +goose Down

DROP INDEX IF EXISTS ix_usage_snapshots_plan_day;
DROP INDEX IF EXISTS ix_usage_snapshots_api_key_hash;
DROP INDEX IF EXISTS ix_usage_snapshots_user_day;

CREATE TABLE usage_snapshots_old (
	day TEXT NOT NULL,
	usage_username TEXT NOT NULL,
	api_key_hash TEXT NOT NULL,
	provider TEXT NOT NULL,
	model TEXT NOT NULL,
	endpoint TEXT NOT NULL DEFAULT '',
	failed BOOLEAN NOT NULL DEFAULT 0,
	api_key_description TEXT NOT NULL DEFAULT '',
	requests INTEGER NOT NULL DEFAULT 0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cached_tokens INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_tokens INTEGER NOT NULL DEFAULT 0,
	total_tokens INTEGER NOT NULL DEFAULT 0,
	cost_usd REAL NOT NULL DEFAULT 0,
	unpriced_count INTEGER NOT NULL DEFAULT 0,
	ttft_sum REAL NOT NULL DEFAULT 0,
	ttft_count INTEGER NOT NULL DEFAULT 0,
	first_at TEXT NOT NULL DEFAULT '',
	last_at TEXT NOT NULL DEFAULT '',
	charges_json TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description)
) WITHOUT ROWID;

INSERT INTO usage_snapshots_old (
	day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description,
	requests, input_tokens, output_tokens, cached_tokens, cache_read_tokens, cache_creation_tokens,
	reasoning_tokens, total_tokens, cost_usd, unpriced_count, ttft_sum, ttft_count,
	first_at, last_at, charges_json, updated_at
)
SELECT
	day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description,
	SUM(requests), SUM(input_tokens), SUM(output_tokens), SUM(cached_tokens), SUM(cache_read_tokens), SUM(cache_creation_tokens),
	SUM(reasoning_tokens), SUM(total_tokens), SUM(cost_usd), SUM(unpriced_count), SUM(ttft_sum), SUM(ttft_count),
	MIN(first_at), MAX(last_at), MAX(charges_json), MAX(updated_at)
FROM usage_snapshots
GROUP BY day, usage_username, api_key_hash, provider, model, endpoint, failed, api_key_description;

DROP TABLE usage_snapshots;
ALTER TABLE usage_snapshots_old RENAME TO usage_snapshots;

CREATE INDEX IF NOT EXISTS ix_usage_snapshots_user_day ON usage_snapshots(usage_username, day);
CREATE INDEX IF NOT EXISTS ix_usage_snapshots_api_key_hash ON usage_snapshots(api_key_hash);

DROP INDEX IF EXISTS ix_usage_records_plan_timestamp;
DROP INDEX IF EXISTS uq_plans_plan_id;
