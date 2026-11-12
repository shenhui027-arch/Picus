-- +goose Up
-- A skill is a written method for one kind of problem. Built-in skills come from files shipped
-- with the server and are refreshed on start; the rest are created by people. owner is shown as is
-- (the built-in label or the display name of the creator at the time), so there is no foreign key.
CREATE TABLE skills (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    description  TEXT NOT NULL,
    category     TEXT NOT NULL DEFAULT '',
    instructions TEXT NOT NULL,
    tools        TEXT[] NOT NULL DEFAULT '{}',
    builtin      BOOLEAN NOT NULL DEFAULT false,
    enabled      BOOLEAN NOT NULL DEFAULT true,
    uses         BIGINT NOT NULL DEFAULT 0,
    last_used_at TIMESTAMPTZ,
    owner        TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX skills_usage ON skills (uses DESC, name);

-- +goose Down
DROP TABLE skills;
