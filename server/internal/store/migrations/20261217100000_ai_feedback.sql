-- +goose Up
-- What people say of the AI's output: a reply in a conversation or an investigation report was
-- useful or not, with an optional correction. One per person and object; giving it again replaces it.
CREATE TABLE ai_feedback (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    message_id BIGINT REFERENCES assistant_messages (id) ON DELETE CASCADE,
    report_id  BIGINT REFERENCES investigation_reports (id) ON DELETE CASCADE,
    useful     BOOLEAN NOT NULL,
    correction TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((message_id IS NULL) <> (report_id IS NULL)),
    UNIQUE (message_id, user_id),
    UNIQUE (report_id, user_id)
);

-- Corrections of conversation replies proposed for the site notes. Nothing reaches the notes until an
-- administrator merges one; a candidate outlives its feedback once handled.
CREATE TABLE site_note_candidates (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    feedback_id     BIGINT REFERENCES ai_feedback (id) ON DELETE SET NULL,
    content         TEXT NOT NULL,
    created_by      TEXT NOT NULL,
    created_by_name TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    status          TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'merged', 'dismissed')),
    handled_by      TEXT NOT NULL DEFAULT '',
    handled_at      TIMESTAMPTZ
);
CREATE INDEX site_note_candidates_pending ON site_note_candidates (created_at) WHERE status = 'pending';
CREATE INDEX site_note_candidates_feedback ON site_note_candidates (feedback_id);

-- +goose Down
DROP TABLE site_note_candidates;
DROP TABLE ai_feedback;
