-- +goose Up
-- What administrators write down about the site for the agent: known noisy alerts, common
-- misjudgements, conventions. One row, always present; the empty text means none.
CREATE TABLE site_notes (
    id         SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    content    TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ
);
INSERT INTO site_notes (id) VALUES (1);

-- +goose Down
DROP TABLE site_notes;
