-- +goose Up
ALTER TABLE page_templates
    ADD COLUMN scope text NOT NULL DEFAULT 'personal' CHECK (scope IN ('personal', 'platform')),
    ADD COLUMN description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 400),
    ADD COLUMN category text NOT NULL DEFAULT 'analysis' CHECK (category IN ('incident', 'analysis', 'periodic', 'chart')),
    ADD COLUMN theme text NOT NULL DEFAULT 'auto' CHECK (char_length(theme) BETWEEN 1 AND 32),
    ADD COLUMN layout_spec jsonb CHECK (layout_spec IS NULL OR jsonb_typeof(layout_spec) = 'object'),
    ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();

CREATE INDEX page_templates_scope_updated ON page_templates (scope, updated_at DESC);

-- +goose Down
DROP INDEX IF EXISTS page_templates_scope_updated;

ALTER TABLE page_templates
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS layout_spec,
    DROP COLUMN IF EXISTS theme,
    DROP COLUMN IF EXISTS category,
    DROP COLUMN IF EXISTS description,
    DROP COLUMN IF EXISTS scope;
