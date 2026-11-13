-- +goose Up
-- Group conversations keep a viewer cap wherever they are continued.
ALTER TABLE assistant_conversations ADD COLUMN role_cap TEXT NOT NULL DEFAULT '' CHECK (role_cap IN ('', 'viewer'));

-- +goose Down
ALTER TABLE assistant_conversations DROP COLUMN role_cap;
