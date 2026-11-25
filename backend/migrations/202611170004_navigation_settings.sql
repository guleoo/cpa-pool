-- +goose Up
ALTER TABLE app_settings ADD COLUMN card_shops_hidden BOOLEAN NOT NULL DEFAULT 0;
ALTER TABLE app_settings ADD COLUMN cpa_entry_url VARCHAR(1000) NOT NULL DEFAULT '';
