-- +goose Up
-- Leave occupied keys for discovery expiry rather than risk a unique-key conflict.
WITH keys AS (
    SELECT id,
           replace(replace(COALESCE(attrs->>'namespace', ''), '%', '%25'), '/', '%2F') || '/' ||
           replace(replace(COALESCE(attrs->>'environment', ''), '%', '%25'), '/', '%2F') || '/' ||
           replace(replace(name, '%', '%25'), '/', '%2F') AS new_key
    FROM topology_nodes
    WHERE kind = 'service' AND owner_id IS NULL AND NOT manual
      AND (COALESCE(attrs->>'namespace', '') ~ '[/%]'
           OR COALESCE(attrs->>'environment', '') ~ '[/%]'
           OR name ~ '[/%]')
)
UPDATE topology_nodes AS n
SET key = keys.new_key
FROM keys
WHERE n.id = keys.id
  AND keys.new_key <> n.key
  AND NOT EXISTS (
      SELECT 1 FROM topology_nodes AS other
      WHERE other.kind = n.kind AND other.owner_id IS NULL
        AND other.key = keys.new_key AND other.id <> n.id
  );

WITH keys AS (
    SELECT id,
           replace(replace(COALESCE(attrs->>'environment', ''), '%', '%25'), '/', '%2F') || '/' ||
           replace(replace(COALESCE(attrs->>'namespace', ''), '%', '%25'), '/', '%2F') AS new_key
    FROM topology_nodes
    WHERE kind = 'application' AND owner_id IS NULL AND NOT manual
      AND (COALESCE(attrs->>'environment', '') ~ '[/%]'
           OR COALESCE(attrs->>'namespace', '') ~ '[/%]')
)
UPDATE topology_nodes AS n
SET key = keys.new_key
FROM keys
WHERE n.id = keys.id
  AND keys.new_key <> n.key
  AND NOT EXISTS (
      SELECT 1 FROM topology_nodes AS other
      WHERE other.kind = n.kind AND other.owner_id IS NULL
        AND other.key = keys.new_key AND other.id <> n.id
  );

-- Recover the environment from the full suffix because either segment may contain slashes.
WITH keys AS (
    SELECT id,
           replace(replace(left(key, length(key) - length(name) - 1), '%', '%25'), '/', '%2F') || '/' ||
           replace(replace(name, '%', '%25'), '/', '%2F') AS new_key
    FROM topology_nodes
    WHERE kind IN ('middleware', 'external') AND owner_id IS NULL AND NOT manual
      AND right(key, length(name) + 1) = '/' || name
      AND (left(key, length(key) - length(name) - 1) ~ '[/%]' OR name ~ '[/%]')
)
UPDATE topology_nodes AS n
SET key = keys.new_key
FROM keys
WHERE n.id = keys.id
  AND keys.new_key <> n.key
  AND NOT EXISTS (
      SELECT 1 FROM topology_nodes AS other
      WHERE other.kind = n.kind AND other.owner_id IS NULL
        AND other.key = keys.new_key AND other.id <> n.id
  );

-- +goose Down
-- The old format was ambiguous, so the original segments cannot be recovered reliably.
SELECT 1;
