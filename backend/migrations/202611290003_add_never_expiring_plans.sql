-- +goose Up

-- Rebuild the parent and its dependents with foreign keys enabled.
ALTER TABLE plan_charges RENAME TO plan_charges_old;
ALTER TABLE plan_members RENAME TO plan_members_old;
ALTER TABLE plans RENAME TO plans_old;

CREATE TABLE plans (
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
	cycle_mode VARCHAR(30) NOT NULL DEFAULT 'fixed_cycle' CHECK (cycle_mode IN ('one_time', 'fixed_cycle', 'follow_resource', 'never_expires')),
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
	updated_at DATETIME NOT NULL,
	plan_id VARCHAR(80) NOT NULL DEFAULT ''
);

CREATE TABLE plan_members (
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

CREATE TABLE plan_charges (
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

INSERT INTO plans SELECT * FROM plans_old;
INSERT INTO plan_members SELECT * FROM plan_members_old;
INSERT INTO plan_charges SELECT * FROM plan_charges_old;

-- Existing monthly plans used calendar months regardless of their stored duration.
UPDATE plans SET cycle_duration_seconds = 0 WHERE cycle_mode = 'fixed_cycle' AND window_key = 'monthly';

INSERT INTO sqlite_sequence (name, seq)
SELECT REPLACE(name, '_old', ''), seq FROM sqlite_sequence AS old
WHERE name IN ('plans_old', 'plan_members_old', 'plan_charges_old')
AND NOT EXISTS (SELECT 1 FROM sqlite_sequence AS current WHERE current.name = REPLACE(old.name, '_old', ''));

UPDATE sqlite_sequence SET seq = MAX(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'plans_old'), 0)) WHERE name = 'plans';
UPDATE sqlite_sequence SET seq = MAX(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'plan_members_old'), 0)) WHERE name = 'plan_members';
UPDATE sqlite_sequence SET seq = MAX(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'plan_charges_old'), 0)) WHERE name = 'plan_charges';

DROP TABLE plan_charges_old;
DROP TABLE plan_members_old;
DROP TABLE plans_old;

CREATE UNIQUE INDEX uq_plans_plan_id ON plans(plan_id);
CREATE INDEX IF NOT EXISTS idx_plans_enabled_resource_key ON plans(enabled, resource_key);
CREATE INDEX IF NOT EXISTS idx_plan_members_user ON plan_members(user_id, plan_id);
CREATE INDEX IF NOT EXISTS idx_plan_charges_member_cycle ON plan_charges(plan_member_id, cycle_key);
CREATE INDEX IF NOT EXISTS idx_plan_charges_record ON plan_charges(usage_record_id);
