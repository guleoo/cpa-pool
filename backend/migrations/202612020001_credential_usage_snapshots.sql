-- +goose Up

CREATE TABLE IF NOT EXISTS credential_usage_snapshots (
	day TEXT NOT NULL,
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
	recent_json TEXT NOT NULL DEFAULT '[]',
	updated_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (day, provider, auth_index, source_account, auth_label, source)
) WITHOUT ROWID;

INSERT INTO credential_usage_snapshots (
	day, provider, auth_index, source_account, auth_label, source,
	requests, failed, input_tokens, output_tokens, cached_tokens, total_tokens,
	cost_usd, unpriced, first_at, last_at, recent_json, updated_at
)
SELECT
	'', provider, auth_index, source_account, auth_label, source,
	requests, failed, input_tokens, output_tokens, cached_tokens, total_tokens,
	cost_usd, unpriced, first_at, last_at, '[]', ''
FROM credential_usage_totals;

DROP TABLE IF EXISTS credential_usage_totals;

ALTER TABLE usage_snapshot_days ADD COLUMN credential_covered BOOLEAN NOT NULL DEFAULT 1;

UPDATE usage_snapshot_days
SET credential_covered = 0
WHERE EXISTS (
	SELECT 1 FROM usage_records
	WHERE snapshot_covered = 1
	  AND timestamp >= usage_snapshot_days.day
	  AND timestamp < date(usage_snapshot_days.day, '+1 day')
);

-- +goose Down

CREATE TABLE IF NOT EXISTS credential_usage_totals (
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

INSERT INTO credential_usage_totals (
	provider, auth_index, source_account, auth_label, source,
	requests, failed, input_tokens, output_tokens, cached_tokens, total_tokens,
	cost_usd, unpriced, first_at, last_at
)
SELECT
	provider, auth_index, source_account, auth_label, source,
	SUM(requests), SUM(failed), SUM(input_tokens), SUM(output_tokens), SUM(cached_tokens), SUM(total_tokens),
	ROUND(SUM(cost_usd), 8), SUM(unpriced), MIN(first_at), MAX(last_at)
FROM credential_usage_snapshots
WHERE day = '' OR EXISTS (
	SELECT 1 FROM usage_snapshot_days d
	WHERE d.day = credential_usage_snapshots.day AND d.details_complete = 0
)
GROUP BY provider, auth_index, source_account, auth_label, source;

DROP TABLE IF EXISTS credential_usage_snapshots;

ALTER TABLE usage_snapshot_days DROP COLUMN credential_covered;
