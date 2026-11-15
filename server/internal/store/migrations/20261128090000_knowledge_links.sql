-- +goose Up
-- Links between documents, taken from Markdown at import. A link whose target is not (yet) a
-- document keeps target_id NULL; saving a document with that path fills it in, and deleting the
-- target turns it back into an unresolved one.
CREATE TABLE knowledge_links (
    document_id   BIGINT NOT NULL REFERENCES knowledge_documents (id) ON DELETE CASCADE,
    ordinal       INTEGER NOT NULL,          -- order inside the document, from 0
    section       INTEGER NOT NULL,          -- the section the link is in, as knowledge_chunks.section; -1 before the first heading
    label         TEXT NOT NULL,             -- the link's text
    target        TEXT NOT NULL,             -- as written
    target_path   TEXT NOT NULL DEFAULT '',  -- normalized path inside the knowledge base; '' for an external link
    target_anchor TEXT NOT NULL DEFAULT '',
    target_id     BIGINT REFERENCES knowledge_documents (id) ON DELETE SET NULL,
    external      BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (document_id, ordinal)
);
CREATE INDEX knowledge_links_target ON knowledge_links (target_id) WHERE target_id IS NOT NULL;
CREATE INDEX knowledge_links_pending ON knowledge_links (target_path) WHERE target_id IS NULL AND NOT external;

-- +goose Down
DROP TABLE knowledge_links;
