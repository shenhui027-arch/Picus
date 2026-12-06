-- +goose Up
-- People's corrections of the component map, applied on top of what discovery computed.
CREATE TABLE topology_overrides (
    id            bigserial PRIMARY KEY,
    component_key text NOT NULL,
    action        text NOT NULL CHECK (action IN ('rename', 'hide', 'merge_into', 'set_system')),
    value         text NOT NULL DEFAULT '',
    created_by    text,
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (component_key, action)
);

-- Saved canvas layouts: {"<component key>": {"x": number, "y": number}} per scope.
CREATE TABLE topology_layouts (
    scope      text PRIMARY KEY,
    positions  jsonb NOT NULL,
    updated_by text,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE topology_layouts;
DROP TABLE topology_overrides;
