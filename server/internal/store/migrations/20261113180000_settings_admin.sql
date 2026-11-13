-- +goose Up
ALTER TABLE audit_log ADD COLUMN source TEXT NOT NULL DEFAULT '';
-- Login events used to keep "address:port" in target: move the address (without port) to source.
UPDATE audit_log SET source = regexp_replace(target, ':\d+$', ''), target = ''
 WHERE action IN ('login', 'login.failed', 'logout', 'password.change.failed');

-- so "Admin" cannot be created next to "admin"
CREATE UNIQUE INDEX users_username_lower ON users (lower(username));
-- the audit page filters by prefix
CREATE INDEX audit_log_action ON audit_log (action text_pattern_ops, at DESC);
CREATE INDEX audit_log_actor ON audit_log (actor text_pattern_ops, at DESC);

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
DROP INDEX audit_log_actor;
DROP INDEX audit_log_action;
DROP INDEX users_username_lower;
ALTER TABLE audit_log DROP COLUMN source;
