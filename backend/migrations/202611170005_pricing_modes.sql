-- +goose Up
ALTER TABLE model_prices ADD COLUMN long_context_threshold_tokens INTEGER;
ALTER TABLE model_prices ADD COLUMN fast_enabled BOOLEAN NOT NULL DEFAULT 0;
ALTER TABLE model_prices ADD COLUMN long_context_input_usd_per_million REAL;
ALTER TABLE model_prices ADD COLUMN long_context_output_usd_per_million REAL;
ALTER TABLE model_prices ADD COLUMN long_context_cache_read_usd_per_million REAL;
ALTER TABLE model_prices ADD COLUMN long_context_cache_creation_usd_per_million REAL;
ALTER TABLE model_prices ADD COLUMN fast_input_usd_per_million REAL;
ALTER TABLE model_prices ADD COLUMN fast_output_usd_per_million REAL;
ALTER TABLE model_prices ADD COLUMN fast_cache_read_usd_per_million REAL;
ALTER TABLE model_prices ADD COLUMN fast_cache_creation_usd_per_million REAL;
