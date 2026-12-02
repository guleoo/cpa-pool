-- +goose Up
CREATE TABLE IF NOT EXISTS credential_auto_reset_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	config_json TEXT NOT NULL DEFAULT '{}',
	events_json TEXT NOT NULL DEFAULT '[]',
	updated_at DATETIME NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS credential_auto_reset_state;
