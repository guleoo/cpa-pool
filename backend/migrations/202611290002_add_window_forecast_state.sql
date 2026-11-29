-- +goose Up

-- O(1) capacity estimator state per window (see internal/pool/forecast.go).
ALTER TABLE pool_resource_windows ADD COLUMN forecast_state_json TEXT NOT NULL DEFAULT '';
-- Model scope of the window, so per-request spend is only charged to windows it counts toward.
ALTER TABLE pool_resource_windows ADD COLUMN model_scope_json TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE pool_resource_windows DROP COLUMN model_scope_json;
ALTER TABLE pool_resource_windows DROP COLUMN forecast_state_json;
