-- +goose Up
-- The code graph of repository sources: what was read out of each file (declarations, imports,
-- call sites, names used), kept by Git blob so a file that did not change between commits, or
-- appears in two sources, is parsed once; and per source and commit only the list of files. No
-- source code is stored: lines are read from the Git server when they are asked for.

-- One parse of one blob by one parser version. status: ok, or failed (parse error, time or memory
-- limit: the file has no facts and is listed with that status).
CREATE TABLE code_parses (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    blob           TEXT NOT NULL,
    lang           TEXT NOT NULL,
    parser_version INTEGER NOT NULL,
    status         TEXT NOT NULL CHECK (status IN ('ok', 'failed')),
    package        TEXT NOT NULL DEFAULT '', -- the package clause (Go, Java), else ''
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (blob, lang, parser_version)
);

-- Declarations. ord numbers them in source order (depth first) within the parse; parent_ord is the
-- enclosing declaration's, NULL at file level.
CREATE TABLE code_parse_symbols (
    parse_id   BIGINT NOT NULL REFERENCES code_parses (id) ON DELETE CASCADE,
    ord        INTEGER NOT NULL,
    parent_ord INTEGER,
    name       TEXT NOT NULL,
    kind       TEXT NOT NULL, -- function, method, class, interface, struct, type, enum, const, var
    container  TEXT NOT NULL DEFAULT '',
    start_line INTEGER NOT NULL,
    end_line   INTEGER NOT NULL,
    PRIMARY KEY (parse_id, ord)
);
CREATE INDEX code_parse_symbols_name_idx ON code_parse_symbols (name, parse_id);

-- Imports as written: spec is the module, package or file named ("net/http", "./util", "a.b"),
-- alias the local name it is bound to ('' for none, "*" for a wildcard), names the names a
-- "from x import a, b" or "import {a, b}" brings in.
CREATE TABLE code_parse_imports (
    parse_id BIGINT NOT NULL REFERENCES code_parses (id) ON DELETE CASCADE,
    ord      INTEGER NOT NULL,
    spec     TEXT NOT NULL,
    alias    TEXT NOT NULL DEFAULT '',
    names    TEXT[] NOT NULL DEFAULT '{}',
    line     INTEGER NOT NULL,
    PRIMARY KEY (parse_id, ord)
);
CREATE INDEX code_parse_imports_spec_idx ON code_parse_imports (spec);

-- Call sites: name is the called name, qualifier what it is selected from ("http" of http.Get, "s"
-- of s.Start(), '' for a bare call), caller_ord the innermost declaration holding it (NULL: file
-- level).
CREATE TABLE code_parse_calls (
    parse_id   BIGINT NOT NULL REFERENCES code_parses (id) ON DELETE CASCADE,
    line       INTEGER NOT NULL,
    col        INTEGER NOT NULL,
    caller_ord INTEGER,
    name       TEXT NOT NULL,
    qualifier  TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (parse_id, line, col)
);
CREATE INDEX code_parse_calls_name_idx ON code_parse_calls (name, parse_id);

-- Names a file uses (the old by-name references): one row per name, with its lines.
CREATE TABLE code_parse_names (
    parse_id BIGINT NOT NULL REFERENCES code_parses (id) ON DELETE CASCADE,
    name     TEXT NOT NULL,
    lines    INTEGER[] NOT NULL,
    PRIMARY KEY (name, parse_id)
);

-- A source's graph at one commit, written whole (with its files) in the transaction that points
-- knowledge_repos.graph_commit at it; a source keeps its published snapshot only. facts: what resolving needs beyond the files (Go modules by directory).
-- stats: files, symbols, calls, imports, coverage by language, what was skipped and why.
CREATE TABLE code_snapshots (
    repo_id        BIGINT NOT NULL REFERENCES knowledge_repos (id) ON DELETE CASCADE,
    commit         TEXT NOT NULL,
    ref            TEXT NOT NULL,  -- the ref it was built from (refs/tags/…, refs/heads/…)
    parser_version INTEGER NOT NULL,
    facts          JSONB NOT NULL DEFAULT '{}',
    stats          JSONB NOT NULL DEFAULT '{}',
    published_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (repo_id, commit)
);

-- The files of a snapshot. parse_id is NULL for a file listed but not parsed (status says why:
-- parsed, failed, large, binary, long_lines, no_parser).
CREATE TABLE code_files (
    repo_id  BIGINT NOT NULL,
    commit   TEXT NOT NULL,
    path     TEXT NOT NULL,
    blob     TEXT NOT NULL,
    lang     TEXT NOT NULL DEFAULT '',
    size     BIGINT NOT NULL,
    parse_id BIGINT REFERENCES code_parses (id),
    status   TEXT NOT NULL,
    PRIMARY KEY (repo_id, commit, path),
    FOREIGN KEY (repo_id, commit) REFERENCES code_snapshots (repo_id, commit) ON DELETE CASCADE
);
CREATE INDEX code_files_parse_idx ON code_files (parse_id);

ALTER TABLE knowledge_repos ADD COLUMN graph_commit TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE knowledge_repos DROP COLUMN graph_commit;
DROP TABLE code_files;
DROP TABLE code_snapshots;
DROP TABLE code_parse_names;
DROP TABLE code_parse_calls;
DROP TABLE code_parse_imports;
DROP TABLE code_parse_symbols;
DROP TABLE code_parses;
