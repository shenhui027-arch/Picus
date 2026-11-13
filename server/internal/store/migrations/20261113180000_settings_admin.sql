-- +goose Up
ALTER TABLE audit_log ADD COLUMN source TEXT NOT NULL DEFAULT '';
-- Login events used to keep "address:port" in target: move the address (without port) to source.
UPDATE audit_log SET source = regexp_replace(target, ':\d+$', ''), target = ''
 WHERE action IN ('login', 'login.failed', 'logout', 'password.change.failed');

-- What an administrator saved for a data source; a source with no row uses the environment setting.
CREATE TABLE datasources (
    kind       TEXT PRIMARY KEY,
    url        TEXT NOT NULL,
    public_url TEXT NOT NULL DEFAULT '',
    auth_type  TEXT NOT NULL DEFAULT 'none' CHECK (auth_type IN ('none', 'basic', 'bearer')),
    username   TEXT NOT NULL DEFAULT '',
    secret     BYTEA, -- sealed with secrets.Box
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by TEXT NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE datasources;
ALTER TABLE audit_log DROP COLUMN source;
