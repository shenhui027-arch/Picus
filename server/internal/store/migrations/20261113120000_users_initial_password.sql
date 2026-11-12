-- +goose Up
-- True while the account still uses the factory password, so the console can ask for a change.
ALTER TABLE users ADD COLUMN initial_password BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE users DROP COLUMN initial_password;
