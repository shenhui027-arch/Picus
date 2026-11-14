-- +goose Up
-- Declarations in repository files, found by the syntax chunker. Rows go with their document, so a
-- file that changes or leaves the index takes its symbols along.
CREATE TABLE knowledge_symbols (
    document_id BIGINT NOT NULL REFERENCES knowledge_documents (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL,             -- function, method, class, interface, struct, type, enum, const, var
    container   TEXT NOT NULL DEFAULT '',  -- symbol path of the enclosing declaration ("Server", "Outer › Inner")
    start_line  INTEGER NOT NULL,
    end_line    INTEGER NOT NULL
);
CREATE INDEX knowledge_symbols_name_idx ON knowledge_symbols (name);
CREATE INDEX knowledge_symbols_document_idx ON knowledge_symbols (document_id);

-- Names a repository file uses, matched by name only: one row per file and name, with its lines.
CREATE TABLE knowledge_symbol_refs (
    document_id BIGINT NOT NULL REFERENCES knowledge_documents (id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    lines       INTEGER[] NOT NULL,
    PRIMARY KEY (name, document_id)
);
CREATE INDEX knowledge_symbol_refs_document_idx ON knowledge_symbol_refs (document_id);


-- +goose Down
DROP TABLE knowledge_symbol_refs;
DROP TABLE knowledge_symbols;
