-- +goose Up
ALTER TABLE assistant_messages ADD COLUMN page_receipts jsonb NOT NULL DEFAULT '[]'
    CHECK (jsonb_typeof(page_receipts) = 'array');

CREATE TABLE assistant_message_refs (
    message_id bigint NOT NULL REFERENCES assistant_messages(id) ON DELETE CASCADE,
    ref text NOT NULL CHECK (ref ~ '^E[1-9][0-9]*$'),
    -- Deliberately no foreign key: a known ref can outlive the stored result.
    step_id bigint NOT NULL,
    PRIMARY KEY (message_id, ref)
);

INSERT INTO assistant_message_refs (message_id, ref, step_id)
SELECT m.id, s.ref, s.id
FROM assistant_messages m
JOIN agent_steps s ON s.run_id = m.run_id
WHERE m.role = 'assistant' AND m.status <> 'streaming'
  AND s.kind = 'tool' AND s.status = 'ok' AND s.ref ~ '^E[1-9][0-9]*$'
  AND s.name NOT IN ('publish_page', 'ask_user', 'load_tools', 'load_skill', 'propose_action')
ON CONFLICT DO NOTHING;

-- +goose Down
DROP TABLE assistant_message_refs;
ALTER TABLE assistant_messages DROP COLUMN page_receipts;
