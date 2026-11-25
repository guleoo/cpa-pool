-- +goose Up
ALTER TABLE usage_records ADD COLUMN snapshot_covered BOOLEAN NOT NULL DEFAULT 0;
CREATE INDEX ix_usage_records_snapshot_pending
ON usage_records(snapshot_covered, timestamp, id);
CREATE TABLE usage_snapshot_days (
    day TEXT PRIMARY KEY NOT NULL,
    details_complete BOOLEAN NOT NULL DEFAULT 1,
    updated_at DATETIME NOT NULL
);
-- Existing snapshots were created by deleting their source details. They can
-- only be extended with new uncovered records, never replaced from survivors.
INSERT INTO usage_snapshot_days(day, details_complete, updated_at)
SELECT day, 0, MAX(updated_at) FROM usage_snapshots GROUP BY day;
-- The old runner's completed date described retention-based archiving rather
-- than daily materialization. Run the new catch-up independently of that state.
UPDATE usage_snapshot_state SET last_run_day='' WHERE id=1;

-- +goose Down
DROP TABLE usage_snapshot_days;
DROP INDEX ix_usage_records_snapshot_pending;
ALTER TABLE usage_records DROP COLUMN snapshot_covered;
