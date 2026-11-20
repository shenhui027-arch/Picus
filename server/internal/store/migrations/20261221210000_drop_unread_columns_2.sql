-- +goose Up
-- Columns written but never read. Who did what stays in audit_log (and fault_group_log for groups);
-- the people shown in the console come from the *_name columns, which stay.
ALTER TABLE investigation_reports DROP COLUMN IF EXISTS reviewed_by;

ALTER TABLE investigation_related DROP COLUMN IF EXISTS decided_by;

ALTER TABLE site_note_candidates
    DROP COLUMN IF EXISTS handled_by,
    DROP COLUMN IF EXISTS handled_at;

ALTER TABLE fault_group_exclusions
    DROP COLUMN IF EXISTS actor,
    DROP COLUMN IF EXISTS at;

ALTER TABLE topology_removals
    DROP COLUMN IF EXISTS name,
    DROP COLUMN IF EXISTS removed_by;

ALTER TABLE host_security_rules
    DROP COLUMN IF EXISTS updated_by,
    DROP COLUMN IF EXISTS updated_at;

ALTER TABLE edge_credentials DROP COLUMN IF EXISTS created_at;

ALTER TABLE llm_providers
    DROP COLUMN IF EXISTS created_at,
    DROP COLUMN IF EXISTS updated_at;

ALTER TABLE llm_models
    DROP COLUMN IF EXISTS created_at,
    DROP COLUMN IF EXISTS updated_at;

ALTER TABLE topology_snmp_profiles
    DROP COLUMN IF EXISTS created_at,
    DROP COLUMN IF EXISTS updated_at;

ALTER TABLE topology_nodes DROP COLUMN IF EXISTS updated_at;

ALTER TABLE kube_clusters DROP COLUMN IF EXISTS created_at;

ALTER TABLE investigation_settings DROP COLUMN IF EXISTS updated_at;

ALTER TABLE inspection_tasks DROP COLUMN IF EXISTS updated_at;

ALTER TABLE imbot_platforms DROP COLUMN IF EXISTS updated_at;

ALTER TABLE restart_cursors DROP COLUMN IF EXISTS updated_at;

-- +goose Down
ALTER TABLE investigation_reports ADD COLUMN reviewed_by TEXT NOT NULL DEFAULT '';

ALTER TABLE investigation_related ADD COLUMN decided_by TEXT NOT NULL DEFAULT '';

ALTER TABLE site_note_candidates
    ADD COLUMN handled_by TEXT NOT NULL DEFAULT '',
    ADD COLUMN handled_at TIMESTAMPTZ;

ALTER TABLE fault_group_exclusions
    ADD COLUMN actor TEXT NOT NULL DEFAULT '',
    ADD COLUMN at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE fault_group_exclusions ALTER COLUMN actor DROP DEFAULT;

ALTER TABLE topology_removals
    ADD COLUMN name TEXT NOT NULL DEFAULT '',
    ADD COLUMN removed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE topology_removals
    ALTER COLUMN name DROP DEFAULT,
    ALTER COLUMN removed_by DROP DEFAULT;

ALTER TABLE host_security_rules
    ADD COLUMN updated_by TEXT NOT NULL DEFAULT '',
    ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE host_security_rules ALTER COLUMN updated_by DROP DEFAULT;

ALTER TABLE edge_credentials ADD COLUMN created_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE llm_providers
    ADD COLUMN created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE llm_models
    ADD COLUMN created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE topology_snmp_profiles
    ADD COLUMN created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE topology_nodes ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE kube_clusters ADD COLUMN created_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE investigation_settings ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE inspection_tasks ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE imbot_platforms ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE restart_cursors ADD COLUMN updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
