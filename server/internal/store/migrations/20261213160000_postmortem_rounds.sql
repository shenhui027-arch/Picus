-- +goose Up
-- NULL bindings may coexist after an episode is deleted. Creation without an episode
-- is serialized by the incident row lock in the postmortem service.
ALTER TABLE postmortems
    DROP CONSTRAINT postmortems_incident_id_key,
    ADD CONSTRAINT postmortems_incident_id_episode_id_key UNIQUE (incident_id, episode_id);

UPDATE knowledge_documents d
SET path = 'cases/incident-' || p.incident_id || '-postmortem-' || p.id || '.md'
FROM postmortems p
WHERE d.doc_type = 'case' AND d.incident_id = p.incident_id
  AND d.path = 'cases/incident-' || p.incident_id || '.md';

-- +goose Down
-- Refuse rollback if any incident has multiple postmortems. The path constraint
-- also rejects a conflicting case path. Goose rolls back both changes on error.
ALTER TABLE postmortems ADD CONSTRAINT postmortems_incident_id_key UNIQUE (incident_id);

UPDATE knowledge_documents d
SET path = 'cases/incident-' || p.incident_id || '.md'
FROM postmortems p
WHERE d.doc_type = 'case' AND d.incident_id = p.incident_id
  AND d.path = 'cases/incident-' || p.incident_id || '-postmortem-' || p.id || '.md';

ALTER TABLE postmortems DROP CONSTRAINT postmortems_incident_id_episode_id_key;
