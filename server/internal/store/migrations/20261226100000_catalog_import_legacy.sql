-- +goose Up
WITH legacy AS (
    SELECT 'alert-rules' AS category, name AS entry_key,
           jsonb_build_object('name', name, 'expr', expr, 'severity', severity, 'labels', labels, 'enabled', enabled)
           || jsonb_strip_nulls(jsonb_build_object(
               'for', NULLIF(for_duration, ''), 'summary', NULLIF(summary, ''),
               'description', NULLIF(description, '')
           )) AS content, updated_by AS actor, updated_at AS created_at
    FROM alert_rules

    UNION ALL

    -- 前序迁移 20261221210000 已删除主机检查的更新人和更新时间。
    SELECT 'host-checks', rule_id, jsonb_build_object('id', rule_id, 'enabled', enabled),
           NULL::text, now()
    FROM host_security_rules
)
INSERT INTO catalog_versions
    (category, entry_key, version, op, source, layer, file, before_yaml, after_yaml, actor, note, created_at)
SELECT category, entry_key, 1, 'import', 'upgrade', 'ui',
       CASE WHEN octet_length(encoded.name) > 200 THEN '' -- Heal computes the hashed file name.
            ELSE 'ui/' || COALESCE(encoded.name, '') || '.yaml'
       END, NULL, content::text, actor, '从 0.1.7 导入', created_at
FROM legacy AS l
CROSS JOIN LATERAL (
    SELECT string_agg(
        CASE WHEN b BETWEEN 65 AND 90 OR b BETWEEN 97 AND 122 OR b BETWEEN 48 AND 57
                  OR b IN (45, 95) OR (b = 46 AND i > 0)
             THEN chr(b)
             ELSE '%' || upper(lpad(to_hex(b), 2, '0'))
        END, '' ORDER BY i
    ) AS name
    FROM generate_series(0, octet_length(convert_to(l.entry_key, 'UTF8')) - 1) AS bytes(i)
    CROSS JOIN LATERAL (SELECT get_byte(convert_to(l.entry_key, 'UTF8'), i) AS b) AS decoded
) AS encoded
WHERE NOT EXISTS (
    SELECT 1 FROM catalog_versions AS v WHERE v.category = l.category AND v.entry_key = l.entry_key
);

DROP TABLE alert_rules;
DROP TABLE host_security_rules;

-- +goose Down
CREATE TABLE alert_rules (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    expr         TEXT NOT NULL,
    for_duration TEXT NOT NULL DEFAULT '',
    severity     TEXT NOT NULL CHECK (severity IN ('critical', 'error', 'warning', 'info')),
    labels       JSONB NOT NULL DEFAULT '{}',
    summary      TEXT NOT NULL DEFAULT '',
    description  TEXT NOT NULL DEFAULT '',
    enabled      BOOLEAN NOT NULL DEFAULT true,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by   TEXT NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by   TEXT NOT NULL
);

CREATE TABLE host_security_rules (
    rule_id TEXT PRIMARY KEY,
    enabled BOOLEAN NOT NULL
);
