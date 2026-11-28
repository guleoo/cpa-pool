-- +goose Up

CREATE TABLE IF NOT EXISTS app_settings (
	id INTEGER PRIMARY KEY,
	collector_enabled BOOLEAN NOT NULL DEFAULT 0,
	cliaproxy_url VARCHAR(500) NOT NULL DEFAULT 'http://127.0.0.1:8317',
	management_key VARCHAR(1000) NOT NULL DEFAULT '',
	queue_name VARCHAR(120) NOT NULL DEFAULT 'usage',
	batch_size INTEGER NOT NULL DEFAULT 100,
	poll_interval_seconds REAL NOT NULL DEFAULT 2.0,
	retry_interval_seconds REAL NOT NULL DEFAULT 10.0,
	litellm_proxy_enabled BOOLEAN NOT NULL DEFAULT 0,
	litellm_proxy_url VARCHAR(1000) NOT NULL DEFAULT '',
	model_request_url VARCHAR(1000) NOT NULL DEFAULT 'http://127.0.0.1:8317',
	cpa_entry_url VARCHAR(1000) NOT NULL DEFAULT '',
	usage_retention_days INTEGER NOT NULL DEFAULT 7 CHECK (usage_retention_days IN (7, 14, 30)),
	usage_snapshot_time TEXT NOT NULL DEFAULT '02:00',
	session_secret VARCHAR(200) NOT NULL,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username VARCHAR(120) NOT NULL UNIQUE,
	password_hash VARCHAR(200),
	password_salt VARCHAR(64),
	is_admin BOOLEAN NOT NULL DEFAULT 0,
	nickname VARCHAR(240) NOT NULL DEFAULT '',
	disabled_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS user_api_keys (
	api_key_hash VARCHAR(64) PRIMARY KEY,
	user_id INTEGER NOT NULL,
	api_key VARCHAR(400),
	description VARCHAR(240) NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS collector_state (
	id INTEGER PRIMARY KEY,
	running BOOLEAN NOT NULL DEFAULT 0,
	last_poll_at DATETIME,
	last_success_at DATETIME,
	last_error TEXT,
	remote_enabled BOOLEAN,
	records_collected INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS account_inspection_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	config_json TEXT NOT NULL DEFAULT '{}',
	owners_json TEXT NOT NULL DEFAULT '{}',
	rows_json TEXT NOT NULL DEFAULT '[]',
	events_json TEXT NOT NULL DEFAULT '[]',
	history_json TEXT NOT NULL DEFAULT '[]',
	updated_at DATETIME NOT NULL
);

-- Unified CPA Pool Resource mirror (1 credential or 1 AI provider = 1 PoolResource).
CREATE TABLE IF NOT EXISTS pool_resources (
	resource_key TEXT PRIMARY KEY,
	kind VARCHAR(20) NOT NULL CHECK (kind IN ('credential', 'provider')),
	provider VARCHAR(64) NOT NULL,
	display_name VARCHAR(240) NOT NULL DEFAULT '',
	account VARCHAR(320) NOT NULL DEFAULT '',
	status VARCHAR(20) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'missing')),
	priority INTEGER NOT NULL DEFAULT 0,
	note TEXT NOT NULL DEFAULT '',
	runtime_only BOOLEAN NOT NULL DEFAULT 0,
	route_provider VARCHAR(160) NOT NULL DEFAULT '',
	route_auth_index TEXT NOT NULL DEFAULT '',
	route_credential_id TEXT NOT NULL DEFAULT '',
	route_credential_name TEXT NOT NULL DEFAULT '',
	route_compat_name VARCHAR(160) NOT NULL DEFAULT '',
	capabilities_json TEXT NOT NULL DEFAULT '{}',
	metadata_json TEXT NOT NULL DEFAULT '{}',
	last_synced_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
) WITHOUT ROWID;

-- Standardized 1:N window observations per PoolResource (5h / daily / weekly / custom buckets).
CREATE TABLE IF NOT EXISTS pool_resource_windows (
	resource_key TEXT NOT NULL,
	window_key VARCHAR(64) NOT NULL,
	window_label VARCHAR(120) NOT NULL DEFAULT '',
	remaining_percent REAL NOT NULL DEFAULT 0,
	used_percent REAL NOT NULL DEFAULT 0,
	period_seconds INTEGER NOT NULL DEFAULT 0,
	cycle_start_ms INTEGER NOT NULL DEFAULT 0,
	cycle_end_ms INTEGER NOT NULL DEFAULT 0,
	reset_at_ms INTEGER NOT NULL DEFAULT 0,
	current_cost_usd REAL NOT NULL DEFAULT 0,
	previous_cost_usd REAL NOT NULL DEFAULT 0,
	forecast_total_usd REAL NOT NULL DEFAULT 0,
	forecast_remaining_usd REAL NOT NULL DEFAULT 0,
	forecast_basis TEXT NOT NULL DEFAULT '',
	observed_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (resource_key, window_key),
	FOREIGN KEY(resource_key) REFERENCES pool_resources(resource_key) ON DELETE CASCADE
) WITHOUT ROWID;

-- Unified Plan Mode: 1 plan binds strictly 1 PoolResource (any credential or AI provider).
CREATE TABLE IF NOT EXISTS plans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name VARCHAR(160) NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT 1,
	resource_key TEXT NOT NULL,
	resource_kind VARCHAR(20) NOT NULL DEFAULT 'credential' CHECK (resource_kind IN ('credential', 'provider')),
	resource_provider VARCHAR(64) NOT NULL DEFAULT '',
	resource_label VARCHAR(240) NOT NULL DEFAULT '',
	resource_share_percent REAL NOT NULL DEFAULT 100 CHECK (resource_share_percent > 0 AND resource_share_percent <= 100),
	budget_mode VARCHAR(20) NOT NULL DEFAULT 'fixed' CHECK (budget_mode IN ('window_forecast', 'fixed')),
	window_key VARCHAR(64) NOT NULL DEFAULT 'none',
	baseline_usd REAL NOT NULL DEFAULT 0 CHECK (baseline_usd >= 0),
	cycle_mode VARCHAR(30) NOT NULL DEFAULT 'fixed_cycle' CHECK (cycle_mode IN ('one_time', 'fixed_cycle', 'follow_resource')),
	cycle_duration_seconds INTEGER NOT NULL DEFAULT 0 CHECK (cycle_duration_seconds >= 0),
	starts_at DATETIME,
	ends_at DATETIME,
	current_cycle_key TEXT NOT NULL DEFAULT '',
	current_cycle_start_at DATETIME,
	current_cycle_end_at DATETIME,
	allocation_mode VARCHAR(20) NOT NULL DEFAULT 'percent' CHECK (allocation_mode IN ('percent', 'fixed')),
	recalc_interval_minutes INTEGER NOT NULL DEFAULT 5 CHECK (recalc_interval_minutes >= 1),
	tolerance_usd REAL NOT NULL DEFAULT 1.0 CHECK (tolerance_usd >= 0),
	last_recalc_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS plan_members (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	plan_id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	share_percent REAL NOT NULL DEFAULT 0 CHECK (share_percent >= 0 AND share_percent <= 100),
	fixed_balance_usd REAL NOT NULL DEFAULT 0 CHECK (fixed_balance_usd >= 0),
	allocated_usd REAL NOT NULL DEFAULT 0 CHECK (allocated_usd >= 0),
	used_usd REAL NOT NULL DEFAULT 0 CHECK (used_usd >= 0),
	cycle_key TEXT NOT NULL DEFAULT '',
	exhausted BOOLEAN NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL,
	FOREIGN KEY(plan_id) REFERENCES plans(id) ON DELETE CASCADE,
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE,
	CONSTRAINT uq_plan_members_plan_user UNIQUE (plan_id, user_id)
);

CREATE TABLE IF NOT EXISTS plan_charges (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	usage_record_id INTEGER NOT NULL DEFAULT 0,
	dedupe_key VARCHAR(80) NOT NULL,
	plan_id INTEGER NOT NULL,
	plan_member_id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	cycle_key TEXT NOT NULL DEFAULT '',
	amount_usd REAL NOT NULL DEFAULT 0,
	unpriced BOOLEAN NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	FOREIGN KEY(plan_id) REFERENCES plans(id) ON DELETE CASCADE,
	FOREIGN KEY(plan_member_id) REFERENCES plan_members(id) ON DELETE CASCADE,
	CONSTRAINT uq_plan_charges_dedupe_member UNIQUE (dedupe_key, plan_member_id)
);

CREATE TABLE IF NOT EXISTS plan_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	plan_id INTEGER NOT NULL,
	plan_name VARCHAR(160) NOT NULL DEFAULT '',
	user_id INTEGER NOT NULL DEFAULT 0,
	username VARCHAR(120) NOT NULL DEFAULT '',
	action VARCHAR(40) NOT NULL,
	previous_balance_usd REAL,
	target_balance_usd REAL,
	new_balance_usd REAL,
	delta_usd REAL NOT NULL DEFAULT 0,
	share_percent REAL NOT NULL DEFAULT 0,
	consumed_usd REAL NOT NULL DEFAULT 0,
	plan_pool_usd REAL NOT NULL DEFAULT 0,
	cycle_key TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS router_sync_settings (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	sync_token VARCHAR(200) NOT NULL DEFAULT '',
	plugin_push_url VARCHAR(500) NOT NULL DEFAULT '',
	default_allow_unbound BOOLEAN NOT NULL DEFAULT 0,
	rules_version INTEGER NOT NULL DEFAULT 1,
	last_push_at DATETIME,
	last_push_error TEXT,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS model_prices (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	provider VARCHAR(120) NOT NULL,
	model VARCHAR(180) NOT NULL,
	input_usd_per_million REAL NOT NULL DEFAULT 0,
	output_usd_per_million REAL NOT NULL DEFAULT 0,
	cache_read_usd_per_million REAL NOT NULL DEFAULT 0,
	cache_creation_usd_per_million REAL NOT NULL DEFAULT 0,
	request_usd REAL,
	source VARCHAR(40) NOT NULL DEFAULT 'manual',
	source_model VARCHAR(180),
	auto_synced BOOLEAN NOT NULL DEFAULT 0,
	last_synced_at DATETIME,
	long_context_threshold_tokens INTEGER,
	fast_enabled BOOLEAN NOT NULL DEFAULT 0,
	long_context_input_usd_per_million REAL,
	long_context_output_usd_per_million REAL,
	long_context_cache_read_usd_per_million REAL,
	long_context_cache_creation_usd_per_million REAL,
	fast_input_usd_per_million REAL,
	fast_output_usd_per_million REAL,
	fast_cache_read_usd_per_million REAL,
	fast_cache_creation_usd_per_million REAL,
	updated_at DATETIME NOT NULL,
	CONSTRAINT uq_model_prices_provider_model UNIQUE (provider, model)
);

CREATE TABLE IF NOT EXISTS usage_records (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at DATETIME NOT NULL,
	timestamp DATETIME NOT NULL,
	usage_username VARCHAR(120),
	api_key_description VARCHAR(240),
	provider VARCHAR(120),
	model VARCHAR(180),
	reasoning_effort VARCHAR(80),
	endpoint VARCHAR(240),
	source VARCHAR(120),
	source_account VARCHAR(320),
	request_id VARCHAR(240),
	auth VARCHAR(120),
	auth_index VARCHAR(500),
	latency_ms REAL,
	ttft_ms REAL,
	failed BOOLEAN NOT NULL DEFAULT 0,
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	cached_tokens INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_tokens INTEGER NOT NULL DEFAULT 0,
	total_tokens INTEGER NOT NULL DEFAULT 0,
	dedupe_key VARCHAR(80) NOT NULL UNIQUE,
	api_key_hash TEXT NOT NULL DEFAULT '',
	snapshot_covered BOOLEAN NOT NULL DEFAULT 0,
	quota_settled BOOLEAN NOT NULL DEFAULT 0,
	service_tier TEXT NOT NULL DEFAULT '',
	auth_type TEXT NOT NULL DEFAULT '',
	requested_model TEXT,
	resolved_model TEXT,
	response_model TEXT,
	fail_status_code INTEGER,
	fail_summary TEXT
);

CREATE TABLE IF NOT EXISTS usage_record_payloads (
	usage_record_id INTEGER PRIMARY KEY,
	raw_json TEXT NOT NULL,
	FOREIGN KEY(usage_record_id) REFERENCES usage_records(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS usage_snapshots (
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

CREATE TABLE IF NOT EXISTS usage_snapshot_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	last_run_day TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS usage_snapshot_days (
	day TEXT PRIMARY KEY NOT NULL,
	details_complete BOOLEAN NOT NULL DEFAULT 1,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS usage_archive_dedup (
	dedupe_key TEXT PRIMARY KEY NOT NULL,
	credential_accounted BOOLEAN NOT NULL DEFAULT 0,
	credential_legacy BOOLEAN NOT NULL DEFAULT 0
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS api_key_quotas (
	id TEXT PRIMARY KEY,
	limit_usd REAL NULL CHECK (limit_usd IS NULL OR limit_usd >= 0),
	used_usd REAL NOT NULL DEFAULT 0,
	started_at DATETIME NULL,
	unpriced_records INTEGER NOT NULL DEFAULT 0,
	remote_paused BOOLEAN NOT NULL DEFAULT 0,
	sync_error TEXT NULL
);

CREATE TABLE IF NOT EXISTS api_key_quota_hashes (
	api_key_hash TEXT PRIMARY KEY,
	quota_id TEXT NOT NULL REFERENCES api_key_quotas(id)
);

CREATE TABLE IF NOT EXISTS api_key_quota_charges (
	dedupe_key TEXT PRIMARY KEY,
	quota_id TEXT NOT NULL REFERENCES api_key_quotas(id),
	amount_usd REAL NOT NULL,
	unpriced BOOLEAN NOT NULL,
	created_at DATETIME NOT NULL
) WITHOUT ROWID;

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

CREATE TABLE IF NOT EXISTS credential_usage_coverage (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	legacy_requests INTEGER NOT NULL CHECK (legacy_requests >= 0)
);

-- Indexes
CREATE INDEX IF NOT EXISTS ix_user_api_keys_user_id ON user_api_keys(user_id);
CREATE INDEX IF NOT EXISTS ix_users_disabled_at ON users(disabled_at);
CREATE INDEX IF NOT EXISTS idx_pool_resources_kind_provider ON pool_resources(kind, provider, status);
CREATE INDEX IF NOT EXISTS idx_pool_resources_route_auth ON pool_resources(route_provider, route_auth_index);
CREATE INDEX IF NOT EXISTS idx_plans_enabled_resource_key ON plans(enabled, resource_key);
CREATE INDEX IF NOT EXISTS idx_plan_members_user ON plan_members(user_id, plan_id);
CREATE INDEX IF NOT EXISTS idx_plan_charges_member_cycle ON plan_charges(plan_member_id, cycle_key);
CREATE INDEX IF NOT EXISTS idx_plan_charges_record ON plan_charges(usage_record_id);
CREATE INDEX IF NOT EXISTS idx_plan_logs_created_at ON plan_logs(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_plan_logs_plan_created ON plan_logs(plan_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS ix_api_key_quota_hashes_quota ON api_key_quota_hashes(quota_id);
CREATE INDEX IF NOT EXISTS ix_api_key_quota_charges_quota ON api_key_quota_charges(quota_id);
CREATE INDEX IF NOT EXISTS ix_usage_records_timestamp_id ON usage_records(timestamp DESC, id DESC);
CREATE INDEX IF NOT EXISTS ix_usage_records_user_timestamp_id ON usage_records(usage_username, timestamp DESC, id DESC);
CREATE INDEX IF NOT EXISTS ix_usage_records_api_key_hash_timestamp ON usage_records(api_key_hash, timestamp DESC);
CREATE INDEX IF NOT EXISTS ix_usage_records_source_account_timestamp ON usage_records(source_account, timestamp);
CREATE INDEX IF NOT EXISTS ix_usage_records_auth_index_timestamp ON usage_records(auth_index, timestamp);
CREATE INDEX IF NOT EXISTS ix_usage_records_snapshot_pending ON usage_records(timestamp, id) WHERE snapshot_covered = 0;
CREATE INDEX IF NOT EXISTS ix_usage_records_quota_pending ON usage_records(id) WHERE quota_settled = 0;
CREATE INDEX IF NOT EXISTS ix_usage_snapshots_user_day ON usage_snapshots(usage_username, day);
CREATE INDEX IF NOT EXISTS ix_usage_snapshots_api_key_hash ON usage_snapshots(api_key_hash);
CREATE INDEX IF NOT EXISTS ix_usage_archive_credential_coverage
	ON usage_archive_dedup(credential_accounted, credential_legacy)
	WHERE credential_accounted = 0 OR credential_legacy = 1;

-- Seed singleton rows
INSERT INTO app_settings (
	id, collector_enabled, cliaproxy_url, management_key, queue_name, batch_size,
	poll_interval_seconds, retry_interval_seconds, litellm_proxy_enabled, litellm_proxy_url,
	model_request_url, cpa_entry_url, usage_retention_days, usage_snapshot_time,
	session_secret, created_at, updated_at
)
SELECT
	1, 0, 'http://127.0.0.1:8317', '', 'usage', 100,
	2.0, 10.0, 0, '',
	'http://127.0.0.1:8317', '', 7, '02:00',
	lower(hex(randomblob(48))),
	strftime('%Y-%m-%dT%H:%M:%f+08:00', 'now', '+8 hours'),
	strftime('%Y-%m-%dT%H:%M:%f+08:00', 'now', '+8 hours')
WHERE NOT EXISTS (SELECT 1 FROM app_settings WHERE id = 1);

INSERT OR IGNORE INTO account_inspection_state (id, config_json, owners_json, rows_json, events_json, history_json, updated_at)
VALUES (1, '{}', '{}', '[]', '[]', '[]', strftime('%Y-%m-%dT%H:%M:%f+08:00', 'now', '+8 hours'));

INSERT OR IGNORE INTO router_sync_settings (id, sync_token, plugin_push_url, default_allow_unbound, rules_version, updated_at)
VALUES (1, '', '', 0, 1, strftime('%Y-%m-%dT%H:%M:%f+08:00', 'now', '+8 hours'));

INSERT OR IGNORE INTO usage_snapshot_state (id, last_run_day) VALUES (1, '');
INSERT OR IGNORE INTO credential_usage_coverage (id, legacy_requests) VALUES (1, 0);

-- +goose Down
DROP TABLE IF EXISTS credential_usage_coverage;
DROP TABLE IF EXISTS credential_usage_totals;
DROP TABLE IF EXISTS api_key_quota_charges;
DROP TABLE IF EXISTS api_key_quota_hashes;
DROP TABLE IF EXISTS api_key_quotas;
DROP TABLE IF EXISTS usage_archive_dedup;
DROP TABLE IF EXISTS usage_snapshot_days;
DROP TABLE IF EXISTS usage_snapshot_state;
DROP TABLE IF EXISTS usage_snapshots;
DROP TABLE IF EXISTS usage_record_payloads;
DROP TABLE IF EXISTS usage_records;
DROP TABLE IF EXISTS model_prices;
DROP TABLE IF EXISTS router_sync_settings;
DROP TABLE IF EXISTS plan_logs;
DROP TABLE IF EXISTS plan_charges;
DROP TABLE IF EXISTS plan_members;
DROP TABLE IF EXISTS plans;
DROP TABLE IF EXISTS pool_resource_windows;
DROP TABLE IF EXISTS pool_resources;
DROP TABLE IF EXISTS account_inspection_state;
DROP TABLE IF EXISTS collector_state;
DROP TABLE IF EXISTS user_api_keys;
DROP TABLE IF EXISTS users;
DROP TABLE IF EXISTS app_settings;
