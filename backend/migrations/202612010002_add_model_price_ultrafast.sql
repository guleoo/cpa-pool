-- +goose Up
ALTER TABLE model_prices ADD COLUMN ultrafast_multiplier REAL CHECK (ultrafast_multiplier IS NULL OR ultrafast_multiplier > 0);

-- +goose Down
-- SQLite keeps added columns on down migration.
SELECT 1;
