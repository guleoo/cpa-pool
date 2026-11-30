-- +goose Up

-- Billing order among a member's overlapping plans: higher is charged first.
ALTER TABLE plans ADD COLUMN priority INTEGER NOT NULL DEFAULT 0;
-- JSON array of model names the plan may serve; empty allows every model.
ALTER TABLE plans ADD COLUMN allowed_models_json TEXT NOT NULL DEFAULT '[]';

-- +goose Down

ALTER TABLE plans DROP COLUMN allowed_models_json;
ALTER TABLE plans DROP COLUMN priority;
