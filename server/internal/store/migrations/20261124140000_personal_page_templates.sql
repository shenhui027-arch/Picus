-- +goose Up
ALTER TABLE page_versions ADD COLUMN layout_bindings jsonb
    CHECK (jsonb_typeof(layout_bindings) = 'object');

CREATE TABLE page_templates (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    template_key text NOT NULL,
    template_version integer NOT NULL CHECK (template_version > 0),
    bindings jsonb NOT NULL CHECK (jsonb_typeof(bindings) = 'object'),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX page_templates_owner ON page_templates (owner_id, id);

-- +goose Down
DROP TABLE page_templates;
ALTER TABLE page_versions DROP COLUMN layout_bindings;
