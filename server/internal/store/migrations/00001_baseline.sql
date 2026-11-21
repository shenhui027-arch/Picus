-- The schema of v0.1.0: every table, index, constraint, function and trigger, and the rows a new
-- database starts with. Migrations after v0.1.0 follow this one; a database from before it is not
-- upgraded but recreated.
--
-- Generated from a database migrated to 20261231200000 with pg_dump --schema-only --no-owner
-- --no-privileges, trimmed of the dump's session settings, banners and schema prefix. The pgvector
-- extension and its HNSW indexes are not here: the knowledge module creates them at run time.

-- +goose Up
-- +goose StatementBegin
CREATE FUNCTION ai_feedback_withdraw_candidates() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    DELETE FROM site_note_candidates WHERE feedback_id = OLD.id AND status = 'pending';
    RETURN OLD;
END $$;
-- +goose StatementEnd

CREATE TABLE action_requests (
    id bigint NOT NULL,
    action text NOT NULL,
    params jsonb DEFAULT '{}'::jsonb NOT NULL,
    steps jsonb NOT NULL,
    risk text NOT NULL,
    device_id bigint NOT NULL,
    device_name text DEFAULT ''::text NOT NULL,
    reason text NOT NULL,
    source text NOT NULL,
    incident_id bigint,
    requested_by text NOT NULL,
    requested_by_name text DEFAULT ''::text NOT NULL,
    requested_by_id bigint,
    origin_kind text DEFAULT ''::text NOT NULL,
    origin_id bigint,
    status text NOT NULL,
    decided_by text DEFAULT ''::text NOT NULL,
    decided_by_name text DEFAULT ''::text NOT NULL,
    decided_at timestamp with time zone,
    decision_note text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    execute_by timestamp with time zone,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    exit_code integer,
    output text DEFAULT ''::text NOT NULL,
    output_truncated boolean DEFAULT false NOT NULL,
    error_code text DEFAULT ''::text NOT NULL,
    error_text text DEFAULT ''::text NOT NULL,
    origin_author text DEFAULT ''::text NOT NULL,
    origin_author_id bigint,
    decided_by_id bigint,
    terminal_record boolean,
    terminal_max_transfers integer,
    external jsonb,
    external_arguments jsonb,
    reason_full text DEFAULT ''::text NOT NULL,
    terminal_root boolean,
    terminal_upload boolean,
    terminal_download boolean,
    CONSTRAINT action_requests_origin_kind_check CHECK ((origin_kind = ANY (ARRAY[''::text, 'conversation'::text, 'investigation'::text, 'workflow'::text]))),
    CONSTRAINT action_requests_risk_check CHECK ((risk = ANY (ARRAY['low'::text, 'medium'::text, 'high'::text]))),
    CONSTRAINT action_requests_source_check CHECK ((source = ANY (ARRAY['manual'::text, 'incident'::text, 'ai'::text, 'workflow'::text]))),
    CONSTRAINT action_requests_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'approved'::text, 'running'::text, 'succeeded'::text, 'failed'::text, 'unknown'::text, 'rejected'::text, 'expired'::text, 'cancelled'::text])))
);

ALTER TABLE action_requests ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME action_requests_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE agent_runs (
    id bigint NOT NULL,
    kind text NOT NULL,
    user_id bigint,
    username text DEFAULT ''::text NOT NULL,
    model_name text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    stop_reason text DEFAULT ''::text NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    steps integer DEFAULT 0 NOT NULL,
    tool_calls integer DEFAULT 0 NOT NULL,
    input_tokens bigint DEFAULT 0 NOT NULL,
    output_tokens bigint DEFAULT 0 NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    context_tokens bigint DEFAULT 0 NOT NULL,
    context_parts jsonb DEFAULT '{}'::jsonb NOT NULL,
    cache_read_tokens bigint,
    CONSTRAINT agent_runs_kind_check CHECK ((kind = ANY (ARRAY['chat'::text, 'investigation'::text, 'workflow'::text]))),
    CONSTRAINT agent_runs_status_check CHECK ((status = ANY (ARRAY['running'::text, 'completed'::text, 'limit'::text, 'failed'::text, 'cancelled'::text])))
);

ALTER TABLE agent_runs ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME agent_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE agent_steps (
    id bigint NOT NULL,
    run_id bigint NOT NULL,
    seq integer NOT NULL,
    parent_step_id bigint,
    kind text NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    arguments json,
    text text DEFAULT ''::text NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    result text DEFAULT ''::text NOT NULL,
    truncated boolean DEFAULT false NOT NULL,
    status text NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    ref text DEFAULT ''::text NOT NULL,
    started_at timestamp with time zone NOT NULL,
    duration_ms bigint DEFAULT 0 NOT NULL,
    full_result text,
    reasoning_text text,
    reasoning_state bytea,
    stop_reason text,
    stop_reason_raw text,
    input_tokens bigint,
    output_tokens bigint,
    cache_read_tokens bigint,
    cache_write_tokens bigint,
    thinking_tokens bigint,
    retries integer DEFAULT 0 NOT NULL,
    concluded boolean DEFAULT false NOT NULL,
    approval text DEFAULT ''::text NOT NULL,
    redacted integer DEFAULT 0 NOT NULL,
    context_parts jsonb,
    origin text DEFAULT ''::text NOT NULL,
    observation text DEFAULT ''::text NOT NULL,
    span_start timestamp with time zone,
    span_end timestamp with time zone,
    targets jsonb,
    CONSTRAINT agent_steps_kind_check CHECK ((kind = ANY (ARRAY['model'::text, 'tool'::text, 'delegate'::text, 'steer'::text]))),
    CONSTRAINT agent_steps_status_check CHECK ((status = ANY (ARRAY['running'::text, 'ok'::text, 'error'::text, 'denied'::text])))
);

ALTER TABLE agent_steps ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME agent_steps_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE ai_feedback (
    id bigint NOT NULL,
    user_id bigint NOT NULL,
    message_id bigint,
    report_id bigint,
    useful boolean NOT NULL,
    correction text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT ai_feedback_check CHECK (((message_id IS NULL) <> (report_id IS NULL)))
);

ALTER TABLE ai_feedback ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME ai_feedback_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE alertmanager_residual (
    id bigint NOT NULL,
    sealed bytea NOT NULL,
    report jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    created_by text NOT NULL,
    kind text DEFAULT 'import'::text NOT NULL,
    status text DEFAULT 'applied'::text NOT NULL,
    source text DEFAULT 'text'::text NOT NULL,
    channel_ids bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    entries jsonb DEFAULT '[]'::jsonb NOT NULL,
    note text DEFAULT ''::text NOT NULL,
    rollback_of bigint,
    rolled_back_at timestamp with time zone,
    revert_issue jsonb,
    CONSTRAINT alertmanager_residual_kind_check CHECK ((kind = ANY (ARRAY['import'::text, 'rollback'::text]))),
    CONSTRAINT alertmanager_residual_status_check CHECK ((status = ANY (ARRAY['applying'::text, 'applied'::text, 'failed'::text])))
);

CREATE SEQUENCE alertmanager_residual_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE alertmanager_residual_id_seq OWNED BY alertmanager_residual.id;

CREATE TABLE assistant_compactions (
    id bigint NOT NULL,
    conversation_id bigint NOT NULL,
    upto_message_id bigint NOT NULL,
    summary text NOT NULL,
    refs jsonb DEFAULT '{}'::jsonb NOT NULL,
    language text NOT NULL,
    model_name text DEFAULT ''::text NOT NULL,
    input_tokens bigint DEFAULT 0 NOT NULL,
    output_tokens bigint DEFAULT 0 NOT NULL,
    tokens_before bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE assistant_compactions ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME assistant_compactions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE assistant_conversations (
    id bigint NOT NULL,
    user_id bigint NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    model_id bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    retired_input_tokens bigint DEFAULT 0 NOT NULL,
    retired_output_tokens bigint DEFAULT 0 NOT NULL,
    role_cap text DEFAULT ''::text NOT NULL,
    CONSTRAINT assistant_conversations_role_cap_check CHECK ((role_cap = ANY (ARRAY[''::text, 'viewer'::text])))
);

ALTER TABLE assistant_conversations ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME assistant_conversations_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE assistant_messages (
    id bigint NOT NULL,
    conversation_id bigint NOT NULL,
    role text NOT NULL,
    content text DEFAULT ''::text NOT NULL,
    status text DEFAULT 'complete'::text NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    notice text DEFAULT ''::text NOT NULL,
    model_name text DEFAULT ''::text NOT NULL,
    run_id bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    truncated_history boolean DEFAULT false NOT NULL,
    question jsonb,
    notice_code text DEFAULT ''::text NOT NULL,
    error_code text DEFAULT ''::text NOT NULL,
    error_params jsonb,
    reasoning_text text,
    reasoning_state bytea,
    CONSTRAINT assistant_messages_role_check CHECK ((role = ANY (ARRAY['user'::text, 'assistant'::text]))),
    CONSTRAINT assistant_messages_status_check CHECK ((status = ANY (ARRAY['complete'::text, 'streaming'::text, 'stopped'::text, 'failed'::text, 'limit'::text])))
);

ALTER TABLE assistant_messages ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME assistant_messages_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE audit_log (
    id bigint NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL,
    actor text NOT NULL,
    action text NOT NULL,
    target text DEFAULT ''::text NOT NULL,
    detail jsonb DEFAULT '{}'::jsonb NOT NULL,
    source text DEFAULT ''::text NOT NULL
);

ALTER TABLE audit_log ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME audit_log_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE catalog_files (
    category text NOT NULL,
    path text NOT NULL,
    sha256 text NOT NULL,
    content text NOT NULL,
    seen_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE catalog_versions (
    id bigint NOT NULL,
    category text NOT NULL,
    entry_key text NOT NULL,
    version integer NOT NULL,
    op text NOT NULL,
    source text NOT NULL,
    layer text NOT NULL,
    file text DEFAULT ''::text NOT NULL,
    before_yaml text,
    after_yaml text,
    actor text,
    note text DEFAULT ''::text NOT NULL,
    rollback_of bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT catalog_versions_layer_check CHECK ((layer = ANY (ARRAY['ui'::text, 'file'::text]))),
    CONSTRAINT catalog_versions_op_check CHECK ((op = ANY (ARRAY['create'::text, 'update'::text, 'delete'::text, 'restore'::text, 'rollback'::text, 'file_change'::text]))),
    CONSTRAINT catalog_versions_source_check CHECK ((source = ANY (ARRAY['ui'::text, 'file'::text])))
);

CREATE SEQUENCE catalog_versions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE catalog_versions_id_seq OWNED BY catalog_versions.id;

CREATE TABLE code_files (
    repo_id bigint NOT NULL,
    commit text NOT NULL,
    path text NOT NULL,
    blob text NOT NULL,
    lang text DEFAULT ''::text NOT NULL,
    size bigint NOT NULL,
    parse_id bigint,
    status text NOT NULL
);

CREATE TABLE code_parse_calls (
    parse_id bigint NOT NULL,
    line integer NOT NULL,
    col integer NOT NULL,
    caller_ord integer,
    name text NOT NULL,
    qualifier text DEFAULT ''::text NOT NULL
);

CREATE TABLE code_parse_imports (
    parse_id bigint NOT NULL,
    ord integer NOT NULL,
    spec text NOT NULL,
    alias text DEFAULT ''::text NOT NULL,
    names text[] DEFAULT '{}'::text[] NOT NULL,
    line integer NOT NULL
);

CREATE TABLE code_parse_names (
    parse_id bigint NOT NULL,
    name text NOT NULL,
    lines integer[] NOT NULL
);

CREATE TABLE code_parse_symbols (
    parse_id bigint NOT NULL,
    ord integer NOT NULL,
    parent_ord integer,
    name text NOT NULL,
    kind text NOT NULL,
    container text DEFAULT ''::text NOT NULL,
    start_line integer NOT NULL,
    end_line integer NOT NULL
);

CREATE TABLE code_parses (
    id bigint NOT NULL,
    blob text NOT NULL,
    lang text NOT NULL,
    parser_version integer NOT NULL,
    status text NOT NULL,
    package text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT code_parses_status_check CHECK ((status = ANY (ARRAY['ok'::text, 'failed'::text])))
);

ALTER TABLE code_parses ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME code_parses_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE code_snapshots (
    repo_id bigint NOT NULL,
    commit text NOT NULL,
    ref text NOT NULL,
    parser_version integer NOT NULL,
    facts jsonb DEFAULT '{}'::jsonb NOT NULL,
    stats jsonb DEFAULT '{}'::jsonb NOT NULL,
    published_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE datasources (
    kind text NOT NULL,
    url text NOT NULL,
    public_url text DEFAULT ''::text NOT NULL,
    auth_type text DEFAULT 'none'::text NOT NULL,
    username text DEFAULT ''::text NOT NULL,
    secret bytea,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by text DEFAULT ''::text NOT NULL,
    grafana_uid text DEFAULT ''::text NOT NULL,
    grafana_name text DEFAULT ''::text NOT NULL,
    grafana_type text DEFAULT ''::text NOT NULL,
    grafana_org_id bigint DEFAULT 0 NOT NULL,
    CONSTRAINT datasources_auth_type_check CHECK ((auth_type = ANY (ARRAY['none'::text, 'basic'::text, 'bearer'::text])))
);

CREATE TABLE device_events (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL,
    kind text NOT NULL,
    changed text[] DEFAULT '{}'::text[] NOT NULL,
    CONSTRAINT device_events_kind_check CHECK ((kind = ANY (ARRAY['online'::text, 'offline'::text, 'scope'::text])))
);

CREATE SEQUENCE device_events_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE device_events_id_seq OWNED BY device_events.id;

CREATE TABLE devices (
    id bigint NOT NULL,
    name text NOT NULL,
    facts jsonb DEFAULT '{}'::jsonb NOT NULL,
    metrics jsonb,
    edge_version text DEFAULT ''::text NOT NULL,
    enrolled_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone
);

ALTER TABLE devices ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME devices_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE edge_credentials (
    secret_hash bytea NOT NULL,
    device_id bigint NOT NULL
);

CREATE TABLE edge_enrollment_tokens (
    id bigint NOT NULL,
    token_hash bytea NOT NULL,
    created_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    max_uses integer DEFAULT 1 NOT NULL,
    uses integer DEFAULT 0 NOT NULL,
    CONSTRAINT edge_enrollment_tokens_max_uses_check CHECK (((max_uses >= 1) AND (max_uses <= 1000)))
);

ALTER TABLE edge_enrollment_tokens ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME edge_enrollment_tokens_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE edge_revoked_credentials (
    secret_hash bytea NOT NULL,
    device_id bigint NOT NULL,
    revoked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE fault_group_exclusions (
    incident_a bigint NOT NULL,
    incident_b bigint NOT NULL,
    CONSTRAINT fault_group_exclusions_check CHECK ((incident_a < incident_b))
);

CREATE TABLE fault_group_log (
    id bigint NOT NULL,
    group_id bigint NOT NULL,
    at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    kind text NOT NULL,
    incident_id bigint,
    actor text DEFAULT ''::text NOT NULL,
    detail jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT fault_group_log_kind_check CHECK ((kind = ANY (ARRAY['joined'::text, 'left'::text, 'primary'::text])))
);

ALTER TABLE fault_group_log ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME fault_group_log_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE fault_group_members (
    incident_id bigint NOT NULL,
    group_id bigint NOT NULL,
    source text NOT NULL,
    related_to bigint,
    score integer DEFAULT 0 NOT NULL,
    reasons jsonb DEFAULT '[]'::jsonb NOT NULL,
    joined_at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    CONSTRAINT fault_group_members_source_check CHECK ((source = ANY (ARRAY['auto'::text, 'manual'::text, 'investigation'::text])))
);

CREATE TABLE fault_groups (
    id bigint NOT NULL,
    primary_incident_id bigint,
    primary_pinned boolean DEFAULT false NOT NULL,
    started_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    impact jsonb
);

ALTER TABLE fault_groups ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME fault_groups_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE host_security_baseline (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    rule_id text NOT NULL,
    item_key text NOT NULL,
    fingerprint text DEFAULT ''::text NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    source text NOT NULL,
    accepted_by text DEFAULT ''::text NOT NULL,
    note text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT host_security_baseline_source_check CHECK ((source = ANY (ARRAY['auto'::text, 'accepted'::text, 'ignored'::text])))
);

ALTER TABLE host_security_baseline ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME host_security_baseline_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE host_security_checks (
    device_id bigint NOT NULL,
    rule_id text NOT NULL,
    state text NOT NULL,
    detail text DEFAULT ''::text NOT NULL,
    source text DEFAULT ''::text NOT NULL,
    item_count integer DEFAULT 0 NOT NULL,
    truncated boolean DEFAULT false NOT NULL,
    duration_ms bigint DEFAULT 0 NOT NULL,
    baseline_ready boolean DEFAULT false NOT NULL,
    scanned_at timestamp with time zone NOT NULL,
    observed_at timestamp with time zone NOT NULL
);

CREATE TABLE host_security_devices (
    device_id bigint NOT NULL,
    status text NOT NULL,
    detail text DEFAULT ''::text NOT NULL,
    root text DEFAULT ''::text NOT NULL,
    scanned_at timestamp with time zone,
    attempted_at timestamp with time zone NOT NULL,
    CONSTRAINT host_security_devices_status_check CHECK ((status = ANY (ARRAY['ok'::text, 'offline'::text, 'edge_outdated'::text, 'failed'::text])))
);

CREATE TABLE host_security_findings (
    id bigint NOT NULL,
    device_id bigint NOT NULL,
    device_name text NOT NULL,
    rule_id text NOT NULL,
    item_key text NOT NULL,
    fingerprint text DEFAULT ''::text NOT NULL,
    change text NOT NULL,
    level text NOT NULL,
    status text NOT NULL,
    summary text NOT NULL,
    evidence jsonb DEFAULT '[]'::jsonb NOT NULL,
    attrs jsonb DEFAULT '{}'::jsonb NOT NULL,
    first_seen_at timestamp with time zone NOT NULL,
    last_seen_at timestamp with time zone NOT NULL,
    closed_at timestamp with time zone,
    closed_by text DEFAULT ''::text NOT NULL,
    note text DEFAULT ''::text NOT NULL,
    first_run_id bigint,
    incident_id bigint,
    CONSTRAINT host_security_findings_change_check CHECK ((change = ANY (ARRAY['found'::text, 'new'::text, 'changed'::text]))),
    CONSTRAINT host_security_findings_level_check CHECK ((level = ANY (ARRAY['critical'::text, 'high'::text, 'medium'::text, 'low'::text]))),
    CONSTRAINT host_security_findings_status_check CHECK ((status = ANY (ARRAY['open'::text, 'accepted'::text, 'ignored'::text, 'fixed'::text])))
);

ALTER TABLE host_security_findings ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME host_security_findings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE host_security_run_devices (
    run_id bigint NOT NULL,
    device_id bigint NOT NULL,
    device_name text NOT NULL,
    status text NOT NULL,
    detail text DEFAULT ''::text NOT NULL,
    duration_ms bigint DEFAULT 0 NOT NULL,
    new_count integer DEFAULT 0 NOT NULL,
    skipped jsonb DEFAULT '{}'::jsonb NOT NULL,
    finished_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT host_security_run_devices_status_check CHECK ((status = ANY (ARRAY['ok'::text, 'offline'::text, 'edge_outdated'::text, 'failed'::text])))
);

CREATE TABLE host_security_runs (
    id bigint NOT NULL,
    task_id bigint,
    task_name text DEFAULT ''::text NOT NULL,
    trigger text NOT NULL,
    triggered_by text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    device_ids bigint[],
    rule_ids text[],
    auth_window_seconds integer DEFAULT 2400 NOT NULL,
    device_total integer DEFAULT 0 NOT NULL,
    new_count integer DEFAULT 0 NOT NULL,
    open_count integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    CONSTRAINT host_security_runs_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'running'::text, 'done'::text, 'failed'::text]))),
    CONSTRAINT host_security_runs_trigger_check CHECK ((trigger = ANY (ARRAY['schedule'::text, 'manual'::text])))
);

ALTER TABLE host_security_runs ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME host_security_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE host_security_tasks (
    id bigint NOT NULL,
    name text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    interval_minutes integer NOT NULL,
    device_ids bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    rule_ids text[] DEFAULT '{}'::text[] NOT NULL,
    next_run_at timestamp with time zone,
    created_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT host_security_tasks_interval_minutes_check CHECK (((interval_minutes = 0) OR ((interval_minutes >= 5) AND (interval_minutes <= 10080))))
);

ALTER TABLE host_security_tasks ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME host_security_tasks_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE imbot_bind_codes (
    code_hash bytea NOT NULL,
    platform text NOT NULL,
    im_user_id text NOT NULL,
    im_name text DEFAULT ''::text NOT NULL,
    expires_at timestamp with time zone NOT NULL
);

CREATE TABLE imbot_bindings (
    id bigint NOT NULL,
    platform text NOT NULL,
    im_user_id text NOT NULL,
    im_name text DEFAULT ''::text NOT NULL,
    user_id bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE imbot_bindings ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME imbot_bindings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE imbot_cards (
    id bigint NOT NULL,
    kind text NOT NULL,
    ref_id bigint NOT NULL,
    platform text NOT NULL,
    chat_id text DEFAULT ''::text NOT NULL,
    im_user_id text DEFAULT ''::text NOT NULL,
    message_ref text NOT NULL,
    aux text DEFAULT ''::text NOT NULL,
    state text NOT NULL,
    final boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    tried_at timestamp with time zone DEFAULT now() NOT NULL,
    cycle_id bigint,
    CONSTRAINT imbot_cards_kind_check CHECK ((kind = ANY (ARRAY['incident'::text, 'approval'::text])))
);

ALTER TABLE imbot_cards ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME imbot_cards_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE imbot_chats (
    platform text NOT NULL,
    chat_id text NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    seen_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE imbot_events (
    platform text NOT NULL,
    event_id text NOT NULL,
    seen_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE imbot_platforms (
    platform text NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    mode text NOT NULL,
    app_id text DEFAULT ''::text NOT NULL,
    settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    credentials bytea NOT NULL,
    CONSTRAINT imbot_platforms_mode_check CHECK ((mode = ANY (ARRAY['stream'::text, 'callback'::text]))),
    CONSTRAINT imbot_platforms_platform_check CHECK ((platform = ANY (ARRAY['feishu'::text, 'dingtalk'::text, 'wecom'::text])))
);

CREATE TABLE imbot_threads (
    binding_id bigint NOT NULL,
    chat_id text NOT NULL,
    conversation_id bigint NOT NULL,
    asked_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE incident_alert_cycles (
    id bigint NOT NULL,
    incident_id bigint NOT NULL,
    status text NOT NULL,
    trigger_count integer DEFAULT 1 NOT NULL,
    opened_at timestamp with time zone NOT NULL,
    last_triggered_at timestamp with time zone NOT NULL,
    resolve_after timestamp with time zone,
    resolved_at timestamp with time zone,
    quiet boolean DEFAULT false NOT NULL,
    CONSTRAINT incident_alert_cycles_status_check CHECK ((status = ANY (ARRAY['firing'::text, 'resolving'::text, 'resolved'::text])))
);

CREATE SEQUENCE incident_alert_cycles_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE incident_alert_cycles_id_seq OWNED BY incident_alert_cycles.id;

CREATE TABLE incident_alert_generations (
    incident_id bigint NOT NULL,
    fingerprint text NOT NULL,
    starts_at timestamp with time zone NOT NULL,
    ends_at timestamp with time zone,
    superseded_at timestamp with time zone,
    episode_id bigint,
    received_at timestamp with time zone DEFAULT now() NOT NULL,
    resolved_received_at timestamp with time zone
);

CREATE TABLE incident_alerts (
    incident_id bigint NOT NULL,
    fingerprint text NOT NULL,
    status text NOT NULL,
    labels jsonb DEFAULT '{}'::jsonb NOT NULL,
    annotations jsonb DEFAULT '{}'::jsonb NOT NULL,
    starts_at timestamp with time zone NOT NULL,
    CONSTRAINT incident_alerts_status_check CHECK ((status = ANY (ARRAY['firing'::text, 'resolved'::text])))
);

CREATE TABLE incident_episodes (
    id bigint NOT NULL,
    incident_id bigint NOT NULL,
    group_key text NOT NULL,
    started_at timestamp with time zone NOT NULL,
    ended_at timestamp with time zone,
    ended_by text,
    CONSTRAINT incident_episodes_ended_by_check CHECK ((ended_by = ANY (ARRAY['alert'::text, 'manual'::text])))
);

ALTER TABLE incident_episodes ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME incident_episodes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE incident_timeline (
    id bigint NOT NULL,
    incident_id bigint NOT NULL,
    at timestamp with time zone DEFAULT clock_timestamp() NOT NULL,
    kind text NOT NULL,
    actor text DEFAULT ''::text NOT NULL,
    text text NOT NULL,
    code text DEFAULT ''::text NOT NULL,
    params jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT incident_timeline_kind_check CHECK ((kind = ANY (ARRAY['alert'::text, 'human'::text, 'system'::text, 'ai'::text])))
);

ALTER TABLE incident_timeline ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME incident_timeline_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE incidents (
    id bigint NOT NULL,
    group_key text NOT NULL,
    title text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    severity text NOT NULL,
    status text NOT NULL,
    service text DEFAULT ''::text NOT NULL,
    assignee text DEFAULT ''::text NOT NULL,
    assignee_name text DEFAULT ''::text NOT NULL,
    labels jsonb DEFAULT '{}'::jsonb NOT NULL,
    alert_count integer DEFAULT 1 NOT NULL,
    started_at timestamp with time zone NOT NULL,
    last_seen_at timestamp with time zone NOT NULL,
    resolved_at timestamp with time zone,
    closed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    rule text DEFAULT ''::text NOT NULL,
    object_kind text DEFAULT ''::text NOT NULL,
    object text DEFAULT ''::text NOT NULL,
    CONSTRAINT incidents_severity_check CHECK ((severity = ANY (ARRAY['P1'::text, 'P2'::text, 'P3'::text, 'P4'::text]))),
    CONSTRAINT incidents_status_check CHECK ((status = ANY (ARRAY['firing'::text, 'acknowledged'::text, 'resolved'::text, 'closed'::text])))
);

ALTER TABLE incidents ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME incidents_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE inspection_results (
    id bigint NOT NULL,
    run_id bigint NOT NULL,
    device_id bigint NOT NULL,
    device_name text DEFAULT ''::text NOT NULL,
    check_id text NOT NULL,
    status text NOT NULL,
    readings jsonb DEFAULT '[]'::jsonb NOT NULL,
    error_code text DEFAULT ''::text NOT NULL,
    error_text text DEFAULT ''::text NOT NULL,
    incident_id bigint,
    CONSTRAINT inspection_results_status_check CHECK ((status = ANY (ARRAY['pass'::text, 'warn'::text, 'fail'::text, 'nodata'::text])))
);

ALTER TABLE inspection_results ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME inspection_results_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE inspection_runs (
    id bigint NOT NULL,
    task_id bigint NOT NULL,
    trigger text NOT NULL,
    triggered_by text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    pass_count integer DEFAULT 0 NOT NULL,
    warn_count integer DEFAULT 0 NOT NULL,
    fail_count integer DEFAULT 0 NOT NULL,
    nodata_count integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    checks jsonb,
    device_total integer DEFAULT 0 NOT NULL,
    CONSTRAINT inspection_runs_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'running'::text, 'done'::text, 'failed'::text]))),
    CONSTRAINT inspection_runs_trigger_check CHECK ((trigger = ANY (ARRAY['schedule'::text, 'manual'::text])))
);

ALTER TABLE inspection_runs ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME inspection_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE inspection_tasks (
    id bigint NOT NULL,
    name text NOT NULL,
    checks jsonb NOT NULL,
    device_ids bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    interval_minutes integer NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    next_run_at timestamp with time zone,
    created_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT inspection_tasks_interval_minutes_check CHECK ((interval_minutes >= 5))
);

ALTER TABLE inspection_tasks ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME inspection_tasks_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE investigation_related (
    report_id bigint NOT NULL,
    incident_id bigint NOT NULL,
    group_id bigint DEFAULT 0 NOT NULL,
    in_group boolean NOT NULL,
    relation text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    refs jsonb DEFAULT '[]'::jsonb NOT NULL,
    effect text DEFAULT ''::text NOT NULL,
    decision text DEFAULT ''::text NOT NULL,
    decided_by_name text DEFAULT ''::text NOT NULL,
    decided_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    source_group bigint DEFAULT 0 NOT NULL,
    reason_code text DEFAULT ''::text NOT NULL,
    CONSTRAINT investigation_related_decision_check CHECK ((decision = ANY (ARRAY[''::text, 'accepted'::text, 'dismissed'::text, 'reverted'::text]))),
    CONSTRAINT investigation_related_effect_check CHECK ((effect = ANY (ARRAY[''::text, 'attached'::text, 'suggest_remove'::text, 'suggest_attach'::text]))),
    CONSTRAINT investigation_related_relation_check CHECK ((relation = ANY (ARRAY['symptom'::text, 'cause'::text, 'unrelated'::text, 'unknown'::text])))
);

CREATE TABLE investigation_reports (
    id bigint NOT NULL,
    incident_id bigint NOT NULL,
    trigger text NOT NULL,
    requested_by text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    reason_code text DEFAULT ''::text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    model_name text DEFAULT ''::text NOT NULL,
    run_id bigint,
    root_cause text DEFAULT ''::text NOT NULL,
    object text DEFAULT ''::text NOT NULL,
    window_start timestamp with time zone,
    window_end timestamp with time zone,
    evidence jsonb DEFAULT '[]'::jsonb NOT NULL,
    gaps jsonb DEFAULT '[]'::jsonb NOT NULL,
    actions jsonb DEFAULT '[]'::jsonb NOT NULL,
    tool_calls integer DEFAULT 0 NOT NULL,
    duration_ms bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    reviewed_by_name text DEFAULT ''::text NOT NULL,
    reviewed_at timestamp with time zone,
    review_note text DEFAULT ''::text NOT NULL,
    candidate text DEFAULT ''::text NOT NULL,
    refutation text DEFAULT ''::text NOT NULL,
    ruled_out jsonb DEFAULT '[]'::jsonb NOT NULL,
    trace_resume jsonb DEFAULT '[]'::jsonb NOT NULL,
    language text DEFAULT ''::text NOT NULL,
    truncated_fields jsonb DEFAULT '[]'::jsonb NOT NULL,
    reason_params jsonb DEFAULT '{}'::jsonb NOT NULL,
    process_purged_at timestamp with time zone,
    model_retries integer DEFAULT 0 NOT NULL,
    retry_at timestamp with time zone,
    group_id bigint DEFAULT 0 NOT NULL,
    earlier_runs bigint[] DEFAULT '{}'::bigint[] NOT NULL,
    steer_notes jsonb DEFAULT '[]'::jsonb NOT NULL,
    rca_agreement text DEFAULT ''::text NOT NULL,
    rca_top_object text DEFAULT ''::text NOT NULL,
    no_fault text DEFAULT ''::text NOT NULL,
    system_gaps jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT investigation_reports_rca_agreement_check CHECK ((rca_agreement = ANY (ARRAY[''::text, 'top'::text, 'lower'::text, 'outside'::text, 'no_candidates'::text]))),
    CONSTRAINT investigation_reports_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'investigating'::text, 'awaiting_review'::text, 'confirmed'::text, 'rejected'::text, 'inconclusive'::text, 'failed'::text, 'skipped'::text]))),
    CONSTRAINT investigation_reports_trigger_check CHECK ((trigger = ANY (ARRAY['auto'::text, 'manual'::text, 'followup'::text])))
);

ALTER TABLE investigation_reports ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME investigation_reports_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE investigation_settings (
    id smallint DEFAULT 1 NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    severities text[] DEFAULT '{P1,P2}'::text[] NOT NULL,
    max_concurrent integer DEFAULT 2 NOT NULL,
    use_mcp boolean DEFAULT false NOT NULL,
    max_per_hour integer DEFAULT 10 NOT NULL,
    allow_propose boolean DEFAULT false NOT NULL,
    CONSTRAINT investigation_settings_id_check CHECK ((id = 1)),
    CONSTRAINT investigation_settings_max_concurrent_check CHECK (((max_concurrent >= 1) AND (max_concurrent <= 8))),
    CONSTRAINT investigation_settings_max_per_hour_check CHECK (((max_per_hour >= 1) AND (max_per_hour <= 100)))
);

CREATE TABLE jobs (
    id bigint NOT NULL,
    kind text NOT NULL,
    args jsonb NOT NULL,
    attempt integer DEFAULT 0 NOT NULL,
    max_attempts integer NOT NULL,
    run_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE jobs ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME jobs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE knowledge_chunks (
    id bigint NOT NULL,
    document_id bigint NOT NULL,
    ordinal integer NOT NULL,
    heading text DEFAULT ''::text NOT NULL,
    section integer DEFAULT '-1'::integer NOT NULL,
    content text NOT NULL,
    tsv tsvector NOT NULL,
    start_line integer,
    end_line integer,
    heading_path text DEFAULT ''::text NOT NULL,
    embed_key bytea
);
ALTER TABLE ONLY knowledge_chunks ALTER COLUMN tsv SET STORAGE MAIN;

ALTER TABLE knowledge_chunks ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME knowledge_chunks_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE knowledge_documents (
    id bigint NOT NULL,
    title text NOT NULL,
    doc_type text NOT NULL,
    format text NOT NULL,
    source text DEFAULT ''::text NOT NULL,
    owner text DEFAULT ''::text NOT NULL,
    path text NOT NULL,
    body text NOT NULL,
    original bytea NOT NULL,
    size_bytes integer NOT NULL,
    sha256 text NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    imported_at timestamp with time zone DEFAULT now() NOT NULL,
    imported_by text NOT NULL,
    incident_id bigint,
    case_version bigint,
    repo_id bigint,
    chunker_version integer DEFAULT 0 NOT NULL,
    service text DEFAULT ''::text NOT NULL,
    environment text DEFAULT ''::text NOT NULL,
    verified_at date,
    attrs_edited text[] DEFAULT '{}'::text[] NOT NULL,
    imported_from text DEFAULT ''::text NOT NULL,
    CONSTRAINT knowledge_documents_doc_type_check CHECK ((doc_type = ANY (ARRAY['sop'::text, 'runbook'::text, 'case'::text, 'manual'::text]))),
    CONSTRAINT knowledge_documents_format_check CHECK ((format = ANY (ARRAY['markdown'::text, 'text'::text, 'docx'::text, 'pdf'::text])))
);

ALTER TABLE knowledge_documents ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME knowledge_documents_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE knowledge_embedding_failures (
    space_id bigint NOT NULL,
    embed_key bytea NOT NULL,
    attempts integer NOT NULL,
    last_error text NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL,
    gave_up boolean DEFAULT false NOT NULL,
    too_long boolean DEFAULT false NOT NULL,
    slow boolean DEFAULT false NOT NULL,
    content_attempts integer DEFAULT 0 NOT NULL
);

CREATE TABLE knowledge_embedding_spaces (
    id bigint NOT NULL,
    model_id bigint,
    provider_host text NOT NULL,
    model text NOT NULL,
    dimensions integer NOT NULL,
    request_dimensions integer DEFAULT 0 NOT NULL,
    max_input_tokens integer NOT NULL,
    query_prefix text DEFAULT ''::text NOT NULL,
    document_prefix text DEFAULT ''::text NOT NULL,
    input_version integer NOT NULL,
    fingerprint real[] NOT NULL,
    state text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    indexed_at timestamp with time zone,
    activated_at timestamp with time zone,
    retired_at timestamp with time zone,
    checked_at timestamp with time zone,
    fingerprint_mismatch_at timestamp with time zone,
    fingerprint_min_cosine real,
    paused_until timestamp with time zone,
    unreachable_since timestamp with time zone,
    embedded_tokens bigint DEFAULT 0 NOT NULL,
    requests bigint DEFAULT 0 NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    last_error_at timestamp with time zone,
    last_check jsonb,
    batch_checked_at timestamp with time zone,
    input_limit_source text DEFAULT ''::text NOT NULL,
    abandoned_at timestamp with time zone,
    CONSTRAINT knowledge_embedding_spaces_dimensions_check CHECK (((dimensions >= 1) AND (dimensions <= 4000))),
    CONSTRAINT knowledge_embedding_spaces_state_check CHECK ((state = ANY (ARRAY['building'::text, 'active'::text, 'retired'::text])))
);

ALTER TABLE knowledge_embedding_spaces ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME knowledge_embedding_spaces_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE knowledge_embeddings (
    space_id bigint NOT NULL,
    embed_key bytea NOT NULL,
    embedding real[] NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    via_batch boolean DEFAULT false NOT NULL
);

CREATE TABLE knowledge_import_jobs (
    id bigint NOT NULL,
    state text NOT NULL,
    file text DEFAULT ''::text NOT NULL,
    pack_id text DEFAULT ''::text NOT NULL,
    origin text DEFAULT ''::text NOT NULL,
    plan jsonb DEFAULT '{}'::jsonb NOT NULL,
    progress jsonb DEFAULT '{}'::jsonb NOT NULL,
    result jsonb DEFAULT '{}'::jsonb NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    mirror boolean DEFAULT false NOT NULL,
    created_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    CONSTRAINT knowledge_import_jobs_state_check CHECK ((state = ANY (ARRAY['checked'::text, 'running'::text, 'done'::text, 'failed'::text, 'cancelled'::text, 'interrupted'::text])))
);

ALTER TABLE knowledge_import_jobs ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME knowledge_import_jobs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE knowledge_links (
    document_id bigint NOT NULL,
    ordinal integer NOT NULL,
    section integer NOT NULL,
    label text NOT NULL,
    target text NOT NULL,
    target_path text DEFAULT ''::text NOT NULL,
    target_anchor text DEFAULT ''::text NOT NULL,
    target_id bigint,
    external boolean DEFAULT false NOT NULL
);

CREATE TABLE knowledge_origin (
    singleton boolean DEFAULT true NOT NULL,
    id text NOT NULL,
    CONSTRAINT knowledge_origin_singleton_check CHECK (singleton)
);

CREATE TABLE knowledge_repos (
    id bigint NOT NULL,
    name text NOT NULL,
    url text NOT NULL,
    branch text NOT NULL,
    token_sealed bytea,
    include_paths text[] DEFAULT '{}'::text[] NOT NULL,
    exclude_paths text[] DEFAULT '{}'::text[] NOT NULL,
    extensions text[] DEFAULT '{}'::text[] NOT NULL,
    interval_minutes integer DEFAULT 60 NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    sync_requested boolean DEFAULT true NOT NULL,
    sync_started_at timestamp with time zone,
    failures integer DEFAULT 0 NOT NULL,
    next_sync_at timestamp with time zone,
    last_attempt_at timestamp with time zone,
    last_synced_at timestamp with time zone,
    last_commit text DEFAULT ''::text NOT NULL,
    error_code text DEFAULT ''::text NOT NULL,
    error_detail text DEFAULT ''::text NOT NULL,
    stats jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    version text DEFAULT ''::text NOT NULL,
    notes_paths text[] DEFAULT '{CHANGELOG*,CHANGES*,RELEASE*NOTES*,release_notes,release-notes,releases,docs/release_notes,docs/release-notes,docs/releases,docs/*/release_notes,docs/*/release-notes}'::text[] NOT NULL,
    indexed_version text DEFAULT ''::text NOT NULL,
    notes_commit text DEFAULT ''::text NOT NULL,
    force_compare boolean DEFAULT false NOT NULL,
    history_status text DEFAULT ''::text NOT NULL,
    history_detail text DEFAULT ''::text NOT NULL,
    history_checked_at timestamp with time zone,
    graph_commit text DEFAULT ''::text NOT NULL,
    CONSTRAINT knowledge_repos_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'ok'::text, 'partial'::text, 'failed'::text])))
);

ALTER TABLE knowledge_repos ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME knowledge_repos_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE kube_clusters (
    id bigint NOT NULL,
    name text NOT NULL,
    mode text NOT NULL,
    api_url text DEFAULT ''::text NOT NULL,
    device_id bigint,
    auth_type text DEFAULT ''::text NOT NULL,
    credentials bytea,
    has_ca boolean DEFAULT false NOT NULL,
    tls_verify boolean DEFAULT true NOT NULL,
    status text DEFAULT ''::text NOT NULL,
    status_params jsonb DEFAULT '{}'::jsonb NOT NULL,
    version text DEFAULT ''::text NOT NULL,
    checked_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by text DEFAULT ''::text NOT NULL,
    CONSTRAINT kube_clusters_auth_type_check CHECK ((auth_type = ANY (ARRAY[''::text, 'kubeconfig'::text, 'token'::text]))),
    CONSTRAINT kube_clusters_check CHECK ((((mode = 'direct'::text) AND (api_url <> ''::text) AND (credentials IS NOT NULL) AND (auth_type <> ''::text)) OR ((mode = 'edge'::text) AND (device_id IS NOT NULL)))),
    CONSTRAINT kube_clusters_mode_check CHECK ((mode = ANY (ARRAY['direct'::text, 'edge'::text])))
);

ALTER TABLE kube_clusters ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME kube_clusters_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE llm_defaults (
    purpose text NOT NULL,
    model_id bigint NOT NULL,
    confirmed_host text DEFAULT ''::text NOT NULL,
    batch_model_id bigint,
    batch_confirmed_host text DEFAULT ''::text NOT NULL,
    CONSTRAINT llm_defaults_purpose_check CHECK ((purpose = ANY (ARRAY['chat'::text, 'investigation'::text, 'embedding'::text, 'rerank'::text])))
);

CREATE TABLE llm_models (
    id bigint NOT NULL,
    name text NOT NULL,
    model text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    provider_id bigint NOT NULL,
    context_window integer DEFAULT 0 NOT NULL,
    reasoning boolean DEFAULT false NOT NULL,
    capability text DEFAULT 'chat'::text NOT NULL,
    dimensions integer DEFAULT 0 NOT NULL,
    max_input_tokens integer DEFAULT 0 NOT NULL,
    query_prefix text DEFAULT ''::text NOT NULL,
    document_prefix text DEFAULT ''::text NOT NULL,
    input_limit_source text DEFAULT ''::text NOT NULL,
    max_output integer DEFAULT 0 NOT NULL,
    prefix_check boolean,
    CONSTRAINT llm_models_capability_check CHECK ((capability = ANY (ARRAY['chat'::text, 'embedding'::text, 'rerank'::text]))),
    CONSTRAINT llm_models_dimensions_check CHECK ((dimensions >= 0)),
    CONSTRAINT llm_models_max_input_tokens_check CHECK ((max_input_tokens >= 0))
);

ALTER TABLE llm_models ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME llm_models_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE llm_providers (
    id bigint NOT NULL,
    kind text NOT NULL,
    name text NOT NULL,
    base_url text DEFAULT ''::text NOT NULL,
    api_key bytea,
    enabled boolean DEFAULT true NOT NULL,
    tested_at timestamp with time zone,
    test_ok boolean DEFAULT false NOT NULL,
    test_detail text DEFAULT ''::text NOT NULL,
    test_reason jsonb,
    CONSTRAINT llm_providers_kind_check CHECK ((kind = ANY (ARRAY['anthropic'::text, 'openai'::text])))
);

ALTER TABLE llm_providers ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME llm_providers_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE local_alerts (
    id bigint NOT NULL,
    incident_id bigint NOT NULL,
    fingerprint text NOT NULL,
    labels jsonb NOT NULL,
    annotations jsonb NOT NULL,
    starts_at timestamp with time zone NOT NULL,
    ends_at timestamp with time zone,
    quiet boolean DEFAULT false NOT NULL,
    route_state text DEFAULT 'pending'::text NOT NULL,
    route_reason text DEFAULT ''::text NOT NULL,
    suppressed_by jsonb DEFAULT '[]'::jsonb NOT NULL,
    state_at timestamp with time zone DEFAULT now() NOT NULL,
    routed_at timestamp with time zone,
    accepted_at timestamp with time zone,
    push_error text DEFAULT ''::text NOT NULL,
    done boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT local_alerts_route_state_check CHECK ((route_state = ANY (ARRAY['pending'::text, 'routed'::text, 'direct'::text, 'suppressed'::text, 'muted'::text, 'dropped'::text])))
);

CREATE SEQUENCE local_alerts_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE local_alerts_id_seq OWNED BY local_alerts.id;

CREATE TABLE managed_deliveries (
    id bigint NOT NULL,
    target_id bigint NOT NULL,
    sha256 text NOT NULL,
    size integer NOT NULL,
    sealed bytea,
    status text NOT NULL,
    trigger text NOT NULL,
    requested_by text NOT NULL,
    requested_at timestamp with time zone DEFAULT now() NOT NULL,
    decided_by text DEFAULT ''::text NOT NULL,
    decided_at timestamp with time zone,
    decision_note text DEFAULT ''::text NOT NULL,
    auto_approved boolean DEFAULT false NOT NULL,
    self_approval boolean DEFAULT false NOT NULL,
    result_code text DEFAULT ''::text NOT NULL,
    result_message text DEFAULT ''::text NOT NULL,
    previous_sha256 text DEFAULT ''::text NOT NULL,
    finished_at timestamp with time zone,
    started_before_disable boolean DEFAULT false NOT NULL,
    CONSTRAINT managed_deliveries_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'approved'::text, 'running'::text, 'applied'::text, 'failed'::text, 'rejected'::text, 'superseded'::text, 'cancelled'::text]))),
    CONSTRAINT managed_deliveries_trigger_check CHECK ((trigger = ANY (ARRAY['change'::text, 'manual'::text])))
);

CREATE SEQUENCE managed_deliveries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE managed_deliveries_id_seq OWNED BY managed_deliveries.id;

CREATE TABLE managed_targets (
    id bigint NOT NULL,
    kind text NOT NULL,
    device_id bigint NOT NULL,
    auto_approve boolean DEFAULT false NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    created_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT managed_targets_kind_check CHECK ((kind = ANY (ARRAY['prometheus_rules'::text, 'alertmanager'::text])))
);

CREATE SEQUENCE managed_targets_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE managed_targets_id_seq OWNED BY managed_targets.id;

CREATE TABLE mcp_servers (
    id bigint NOT NULL,
    name text NOT NULL,
    transport text NOT NULL,
    url text DEFAULT ''::text NOT NULL,
    command text DEFAULT ''::text NOT NULL,
    args jsonb DEFAULT '[]'::jsonb NOT NULL,
    credentials bytea,
    has_credentials boolean DEFAULT false NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    status text DEFAULT 'unknown'::text NOT NULL,
    last_error text DEFAULT ''::text NOT NULL,
    last_checked_at timestamp with time zone,
    last_called_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT mcp_servers_status_check CHECK ((status = ANY (ARRAY['unknown'::text, 'connected'::text, 'failed'::text]))),
    CONSTRAINT mcp_servers_transport_check CHECK ((transport = ANY (ARRAY['http'::text, 'stdio'::text])))
);

ALTER TABLE mcp_servers ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME mcp_servers_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE mcp_tokens (
    id bigint NOT NULL,
    name text NOT NULL,
    token_hash bytea NOT NULL,
    created_by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_used_at timestamp with time zone
);

ALTER TABLE mcp_tokens ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME mcp_tokens_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE mcp_tools (
    id bigint NOT NULL,
    server_id bigint NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    input_schema jsonb DEFAULT '{"type": "object"}'::jsonb NOT NULL,
    kind text DEFAULT 'read'::text NOT NULL,
    kind_source text DEFAULT 'default'::text NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    last_called_at timestamp with time zone,
    reconfirm text DEFAULT ''::text NOT NULL,
    CONSTRAINT mcp_tools_kind_check CHECK ((kind = ANY (ARRAY['read'::text, 'write'::text]))),
    CONSTRAINT mcp_tools_kind_source_check CHECK ((kind_source = ANY (ARRAY['default'::text, 'annotation'::text, 'manual'::text]))),
    CONSTRAINT mcp_tools_reconfirm_check CHECK ((reconfirm = ANY (ARRAY[''::text, 'kind'::text, 'server'::text])))
);

ALTER TABLE mcp_tools ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME mcp_tools_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE notify_channels (
    id bigint NOT NULL,
    name text NOT NULL,
    kind text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    target_hint text NOT NULL,
    has_secret boolean DEFAULT false NOT NULL,
    credentials bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT notify_channels_kind_check CHECK ((kind = ANY (ARRAY['dingtalk'::text, 'feishu'::text, 'wecom'::text, 'webhook'::text, 'imbot'::text, 'email'::text])))
);

ALTER TABLE notify_channels ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME notify_channels_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE notify_deliveries (
    id bigint NOT NULL,
    channel_id bigint NOT NULL,
    event text NOT NULL,
    incident_id bigint,
    title text NOT NULL,
    message jsonb NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    sent_at timestamp with time zone,
    error_info jsonb,
    recipient text DEFAULT ''::text NOT NULL,
    thread_key text DEFAULT ''::text NOT NULL,
    cycle_id bigint,
    policy text DEFAULT ''::text NOT NULL,
    CONSTRAINT notify_deliveries_event_check CHECK ((event = ANY (ARRAY['created'::text, 'reopened'::text, 'resolved'::text, 'test'::text, 'workflow'::text, 'conclusion'::text, 'updated'::text, 'digest'::text]))),
    CONSTRAINT notify_deliveries_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'retrying'::text, 'sent'::text, 'failed'::text, 'held'::text, 'digested'::text, 'muted'::text])))
);

ALTER TABLE notify_deliveries ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME notify_deliveries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE notify_email_threads (
    channel_id bigint NOT NULL,
    recipient text NOT NULL,
    thread_key text NOT NULL,
    message_id text NOT NULL,
    subject text NOT NULL,
    sent integer DEFAULT 0 NOT NULL,
    last_sent_at timestamp with time zone,
    pending_since timestamp with time zone,
    incident_id bigint,
    cycle_id bigint
);

CREATE TABLE postmortems (
    id bigint NOT NULL,
    incident_id bigint NOT NULL,
    version bigint DEFAULT 1 NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    summary text DEFAULT ''::text NOT NULL,
    services text[] DEFAULT '{}'::text[] NOT NULL,
    timeline jsonb DEFAULT '[]'::jsonb NOT NULL,
    root_cause text DEFAULT ''::text NOT NULL,
    lessons text DEFAULT ''::text NOT NULL,
    action_items jsonb DEFAULT '[]'::jsonb NOT NULL,
    ai_fields text[] DEFAULT '{}'::text[] NOT NULL,
    created_by_name text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_by_name text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    confirmed_by_name text DEFAULT ''::text NOT NULL,
    confirmed_at timestamp with time zone,
    CONSTRAINT postmortems_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'confirmed'::text])))
);

ALTER TABLE postmortems ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME postmortems_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE restart_cursors (
    scope text NOT NULL,
    state jsonb NOT NULL,
    pulled_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE restart_gaps (
    host text NOT NULL,
    form text NOT NULL,
    from_at timestamp with time zone NOT NULL,
    to_at timestamp with time zone NOT NULL,
    reason text NOT NULL
);

CREATE TABLE restart_observers (
    host text NOT NULL,
    form text NOT NULL,
    observable boolean NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    detail text DEFAULT ''::text NOT NULL,
    hooks boolean DEFAULT false NOT NULL,
    first_observed_at timestamp with time zone,
    checked_at timestamp with time zone DEFAULT now() NOT NULL,
    mode text DEFAULT ''::text NOT NULL
);

CREATE TABLE restart_records (
    id bigint NOT NULL,
    object_key text NOT NULL,
    form text NOT NULL,
    device_id bigint,
    cluster_id bigint,
    name text NOT NULL,
    node_id bigint,
    attrs jsonb DEFAULT '{}'::jsonb NOT NULL,
    down_at timestamp with time zone,
    up_at timestamp with time zone,
    exit_code integer,
    signal text DEFAULT ''::text NOT NULL,
    reason text NOT NULL,
    trigger text NOT NULL,
    restarts integer,
    missed integer DEFAULT 0 NOT NULL,
    gave_up boolean DEFAULT false NOT NULL,
    source text NOT NULL,
    "precision" text NOT NULL,
    abnormal boolean NOT NULL,
    incident_id bigint,
    incident_kind text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT restart_records_check CHECK (((down_at IS NOT NULL) OR (up_at IS NOT NULL))),
    CONSTRAINT restart_records_form_check CHECK ((form = ANY (ARRAY['systemd'::text, 'container'::text, 'process'::text, 'pod'::text]))),
    CONSTRAINT restart_records_incident_kind_check CHECK ((incident_kind = ANY (ARRAY[''::text, 'single'::text, 'loop'::text]))),
    CONSTRAINT restart_records_precision_check CHECK (("precision" = ANY (ARRAY['exact'::text, 'down_upper_bound'::text, 'count_only'::text]))),
    CONSTRAINT restart_records_source_check CHECK ((source = ANY (ARRAY['passive'::text, 'hook'::text, 'backfill'::text, 'kube'::text]))),
    CONSTRAINT restart_records_trigger_check CHECK ((trigger = ANY (ARRAY['auto'::text, 'manual'::text, 'unknown'::text])))
);

ALTER TABLE restart_records ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME restart_records_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE sessions (
    token_hash bytea NOT NULL,
    user_id bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL
);

CREATE TABLE site_note_candidates (
    id bigint NOT NULL,
    feedback_id bigint,
    content text NOT NULL,
    created_by text NOT NULL,
    created_by_name text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    CONSTRAINT site_note_candidates_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'merged'::text, 'dismissed'::text])))
);

ALTER TABLE site_note_candidates ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME site_note_candidates_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE site_notes (
    id smallint DEFAULT 1 NOT NULL,
    content text DEFAULT ''::text NOT NULL,
    updated_by text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone,
    CONSTRAINT site_notes_id_check CHECK ((id = 1))
);

CREATE TABLE skill_state (
    name text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    uses bigint DEFAULT 0 NOT NULL,
    last_used_at timestamp with time zone
);

CREATE TABLE skill_tool_runs (
    id bigint NOT NULL,
    skill text NOT NULL,
    tool text NOT NULL,
    device_id bigint,
    host text NOT NULL,
    container text DEFAULT ''::text NOT NULL,
    connection text DEFAULT ''::text NOT NULL,
    actor text DEFAULT ''::text NOT NULL,
    agent_run_id bigint,
    args jsonb DEFAULT '{}'::jsonb NOT NULL,
    status text NOT NULL,
    detail text DEFAULT ''::text NOT NULL,
    exit_code integer DEFAULT 0 NOT NULL,
    duration_ms bigint DEFAULT 0 NOT NULL,
    output_bytes integer DEFAULT 0 NOT NULL,
    truncated boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE SEQUENCE skill_tool_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE skill_tool_runs_id_seq OWNED BY skill_tool_runs.id;

CREATE TABLE skill_tool_state (
    source text NOT NULL,
    skill text NOT NULL,
    tool text NOT NULL,
    enabled boolean NOT NULL,
    hash text NOT NULL,
    updated_by text DEFAULT ''::text NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT skill_tool_state_source_check CHECK ((source = ANY (ARRAY['builtin'::text, 'user'::text])))
);

CREATE TABLE skills (
    id bigint NOT NULL,
    name text NOT NULL,
    description text NOT NULL,
    category text DEFAULT ''::text NOT NULL,
    instructions text NOT NULL,
    tools text[] DEFAULT '{}'::text[] NOT NULL,
    builtin boolean DEFAULT false NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    uses bigint DEFAULT 0 NOT NULL,
    last_used_at timestamp with time zone,
    owner text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE skills ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME skills_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE terminal_recording_chunks (
    session_id bigint NOT NULL,
    seq integer NOT NULL,
    data bytea NOT NULL
);

CREATE TABLE terminal_sessions (
    id bigint NOT NULL,
    request_id bigint NOT NULL,
    device_id bigint NOT NULL,
    device_name text DEFAULT ''::text NOT NULL,
    username text NOT NULL,
    user_id bigint NOT NULL,
    user_display_name text DEFAULT ''::text NOT NULL,
    approved_by text DEFAULT ''::text NOT NULL,
    approved_by_id bigint,
    reason text DEFAULT ''::text NOT NULL,
    login_user text DEFAULT ''::text NOT NULL,
    shell text DEFAULT ''::text NOT NULL,
    cols integer NOT NULL,
    rows integer NOT NULL,
    max_seconds integer NOT NULL,
    status text NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    end_reason text DEFAULT ''::text NOT NULL,
    end_detail text DEFAULT ''::text NOT NULL,
    ended_by text DEFAULT ''::text NOT NULL,
    recording_bytes bigint DEFAULT 0 NOT NULL,
    recording_purged_at timestamp with time zone,
    CONSTRAINT terminal_sessions_status_check CHECK ((status = ANY (ARRAY['opening'::text, 'active'::text, 'ended'::text])))
);

ALTER TABLE terminal_sessions ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME terminal_sessions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE terminal_transfers (
    id bigint NOT NULL,
    request_id bigint NOT NULL,
    device_id bigint NOT NULL,
    device_name text DEFAULT ''::text NOT NULL,
    username text NOT NULL,
    user_id bigint NOT NULL,
    direction text NOT NULL,
    path text NOT NULL,
    bytes bigint DEFAULT 0 NOT NULL,
    sha256 text DEFAULT ''::text NOT NULL,
    result text NOT NULL,
    overwrite boolean DEFAULT false NOT NULL,
    started_at timestamp with time zone NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT terminal_transfers_direction_check CHECK ((direction = ANY (ARRAY['upload'::text, 'download'::text])))
);

ALTER TABLE terminal_transfers ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME terminal_transfers_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE terminal_windows (
    request_id bigint NOT NULL,
    device_id bigint NOT NULL,
    device_name text DEFAULT ''::text NOT NULL,
    username text NOT NULL,
    user_id bigint NOT NULL,
    user_display_name text DEFAULT ''::text NOT NULL,
    approved_by text DEFAULT ''::text NOT NULL,
    approved_by_id bigint,
    reason text DEFAULT ''::text NOT NULL,
    login_user text DEFAULT ''::text NOT NULL,
    shell text DEFAULT ''::text NOT NULL,
    privileged boolean DEFAULT false NOT NULL,
    allow_upload boolean DEFAULT false NOT NULL,
    allow_download boolean DEFAULT false NOT NULL,
    recorded boolean DEFAULT true NOT NULL,
    max_transfers integer,
    starts_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    ended_at timestamp with time zone,
    end_reason text DEFAULT ''::text NOT NULL,
    ended_by text DEFAULT ''::text NOT NULL,
    root boolean DEFAULT false NOT NULL,
    CONSTRAINT terminal_windows_max_transfers_check CHECK ((max_transfers > 0))
);

CREATE TABLE topology_aliases (
    type text NOT NULL,
    value text NOT NULL,
    node_id bigint NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT topology_aliases_type_check CHECK ((type = ANY (ARRAY['mac'::text, 'ip'::text, 'hostname'::text])))
);

CREATE TABLE topology_edges (
    id bigint NOT NULL,
    from_id bigint NOT NULL,
    to_id bigint NOT NULL,
    relation text NOT NULL,
    source text NOT NULL,
    detail jsonb DEFAULT '{}'::jsonb NOT NULL,
    first_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    last_traffic_at timestamp with time zone,
    CONSTRAINT topology_edges_check CHECK ((from_id <> to_id)),
    CONSTRAINT topology_edges_relation_check CHECK ((relation = ANY (ARRAY['runs_on'::text, 'belongs_to'::text, 'connects'::text, 'calls'::text, 'depends_on'::text, 'talks_to'::text, 'monitors'::text])))
);

COMMENT ON COLUMN topology_edges.last_traffic_at IS '流量最后一次出现的时刻（数据本身的时间），只有承载流量的关系有。';

ALTER TABLE topology_edges ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME topology_edges_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE topology_node_sources (
    node_id bigint NOT NULL,
    source text NOT NULL,
    weak boolean NOT NULL,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE topology_nodes (
    id bigint NOT NULL,
    kind text NOT NULL,
    key text NOT NULL,
    owner_id bigint,
    name text NOT NULL,
    attrs jsonb DEFAULT '{}'::jsonb NOT NULL,
    manual boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT topology_nodes_kind_check CHECK ((kind = ANY (ARRAY['application'::text, 'service'::text, 'middleware'::text, 'external'::text, 'host'::text, 'container'::text, 'network_device'::text, 'interface'::text, 'cluster'::text, 'workload'::text, 'process'::text])))
);

ALTER TABLE topology_nodes ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME topology_nodes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE topology_offline_acks (
    object text NOT NULL,
    node_id bigint,
    from_id bigint,
    to_id bigint,
    relation text,
    last_seen_at timestamp with time zone
);

CREATE TABLE topology_presence (
    object text NOT NULL,
    node_id bigint,
    from_id bigint,
    to_id bigint,
    relation text,
    state text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    since timestamp with time zone NOT NULL,
    last_seen_at timestamp with time zone,
    CONSTRAINT topology_presence_check CHECK (((node_id IS NOT NULL) <> ((from_id IS NOT NULL) AND (to_id IS NOT NULL) AND (relation IS NOT NULL)))),
    CONSTRAINT topology_presence_state_check CHECK ((state = ANY (ARRAY['online'::text, 'disconnected'::text, 'unknown'::text, 'known_offline'::text, 'pending'::text, 'dormant'::text])))
);

CREATE TABLE topology_presence_changes (
    id bigint NOT NULL,
    object text NOT NULL,
    node_id bigint,
    from_id bigint,
    to_id bigint,
    relation text,
    name text NOT NULL,
    from_state text DEFAULT ''::text NOT NULL,
    to_state text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    actor text DEFAULT ''::text NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE topology_presence_changes ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME topology_presence_changes_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE topology_removals (
    id bigint NOT NULL,
    kind text NOT NULL,
    key text NOT NULL,
    removed_at timestamp with time zone DEFAULT now() NOT NULL
);

ALTER TABLE topology_removals ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME topology_removals_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE topology_runs (
    source text NOT NULL,
    scope text DEFAULT ''::text NOT NULL,
    label text DEFAULT ''::text NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    ok boolean DEFAULT false NOT NULL,
    error_code text DEFAULT ''::text NOT NULL,
    error_detail text DEFAULT ''::text NOT NULL,
    notes jsonb DEFAULT '[]'::jsonb NOT NULL,
    nodes integer DEFAULT 0 NOT NULL,
    edges integer DEFAULT 0 NOT NULL,
    error_params jsonb DEFAULT '{}'::jsonb NOT NULL
);

CREATE TABLE topology_snmp_profiles (
    id bigint NOT NULL,
    name text NOT NULL,
    edge_device_id bigint NOT NULL,
    targets text[] NOT NULL,
    responders text[] DEFAULT '{}'::text[] NOT NULL,
    probed_at timestamp with time zone,
    version text NOT NULL,
    username text DEFAULT ''::text NOT NULL,
    auth_protocol text DEFAULT ''::text NOT NULL,
    priv_protocol text DEFAULT ''::text NOT NULL,
    has_secret boolean DEFAULT false NOT NULL,
    secret bytea NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    CONSTRAINT topology_snmp_profiles_version_check CHECK ((version = ANY (ARRAY['2c'::text, '3'::text])))
);

ALTER TABLE topology_snmp_profiles ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME topology_snmp_profiles_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE users (
    id bigint NOT NULL,
    username text NOT NULL,
    display_name text DEFAULT ''::text NOT NULL,
    password_hash text NOT NULL,
    role text NOT NULL,
    disabled boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    initial_password boolean DEFAULT false NOT NULL,
    must_change_password boolean DEFAULT false NOT NULL,
    CONSTRAINT users_role_check CHECK ((role = ANY (ARRAY['admin'::text, 'operator'::text, 'viewer'::text])))
);

ALTER TABLE users ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME users_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE workflow_run_steps (
    run_id bigint NOT NULL,
    step_id text NOT NULL,
    seq integer NOT NULL,
    type text NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    input jsonb,
    output jsonb,
    reason_code text DEFAULT ''::text NOT NULL,
    reason_params jsonb DEFAULT '{}'::jsonb NOT NULL,
    wait jsonb,
    deadline_at timestamp with time zone,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    output_cut jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT workflow_run_steps_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'running'::text, 'succeeded'::text, 'failed'::text, 'skipped'::text, 'waiting_approval'::text, 'unknown'::text])))
);

CREATE TABLE workflow_runs (
    id bigint NOT NULL,
    workflow_id bigint NOT NULL,
    version integer NOT NULL,
    trigger_kind text NOT NULL,
    trigger jsonb DEFAULT '{}'::jsonb NOT NULL,
    dedupe_key text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    reason_code text DEFAULT ''::text NOT NULL,
    reason_params jsonb DEFAULT '{}'::jsonb NOT NULL,
    triggered_by text DEFAULT ''::text NOT NULL,
    on_behalf_of text DEFAULT ''::text NOT NULL,
    on_behalf_of_id bigint,
    author text DEFAULT ''::text NOT NULL,
    author_id bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    CONSTRAINT workflow_runs_status_check CHECK ((status = ANY (ARRAY['queued'::text, 'running'::text, 'waiting'::text, 'succeeded'::text, 'failed'::text, 'interrupted'::text, 'skipped'::text, 'cancelled'::text]))),
    CONSTRAINT workflow_runs_trigger_kind_check CHECK ((trigger_kind = ANY (ARRAY['manual'::text, 'incident'::text, 'schedule'::text])))
);

ALTER TABLE workflow_runs ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME workflow_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

CREATE TABLE workflow_versions (
    workflow_id bigint NOT NULL,
    version integer NOT NULL,
    definition jsonb NOT NULL,
    created_by text DEFAULT ''::text NOT NULL,
    created_by_id bigint,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);

CREATE TABLE workflows (
    id bigint NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    enabled_by text DEFAULT ''::text NOT NULL,
    enabled_by_id bigint,
    version integer DEFAULT 1 NOT NULL,
    trigger_type text NOT NULL,
    next_run_at timestamp with time zone,
    created_by text DEFAULT ''::text NOT NULL,
    updated_by text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT workflows_trigger_type_check CHECK ((trigger_type = ANY (ARRAY['manual'::text, 'incident'::text, 'schedule'::text])))
);

ALTER TABLE workflows ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME workflows_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);

ALTER TABLE ONLY alertmanager_residual ALTER COLUMN id SET DEFAULT nextval('alertmanager_residual_id_seq'::regclass);

ALTER TABLE ONLY catalog_versions ALTER COLUMN id SET DEFAULT nextval('catalog_versions_id_seq'::regclass);

ALTER TABLE ONLY device_events ALTER COLUMN id SET DEFAULT nextval('device_events_id_seq'::regclass);

ALTER TABLE ONLY incident_alert_cycles ALTER COLUMN id SET DEFAULT nextval('incident_alert_cycles_id_seq'::regclass);

ALTER TABLE ONLY local_alerts ALTER COLUMN id SET DEFAULT nextval('local_alerts_id_seq'::regclass);

ALTER TABLE ONLY managed_deliveries ALTER COLUMN id SET DEFAULT nextval('managed_deliveries_id_seq'::regclass);

ALTER TABLE ONLY managed_targets ALTER COLUMN id SET DEFAULT nextval('managed_targets_id_seq'::regclass);

ALTER TABLE ONLY skill_tool_runs ALTER COLUMN id SET DEFAULT nextval('skill_tool_runs_id_seq'::regclass);

ALTER TABLE ONLY action_requests
    ADD CONSTRAINT action_requests_pkey PRIMARY KEY (id);

ALTER TABLE ONLY agent_runs
    ADD CONSTRAINT agent_runs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY agent_steps
    ADD CONSTRAINT agent_steps_pkey PRIMARY KEY (id);

ALTER TABLE ONLY agent_steps
    ADD CONSTRAINT agent_steps_run_id_seq_key UNIQUE (run_id, seq);

ALTER TABLE ONLY ai_feedback
    ADD CONSTRAINT ai_feedback_message_id_user_id_key UNIQUE (message_id, user_id);

ALTER TABLE ONLY ai_feedback
    ADD CONSTRAINT ai_feedback_pkey PRIMARY KEY (id);

ALTER TABLE ONLY ai_feedback
    ADD CONSTRAINT ai_feedback_report_id_user_id_key UNIQUE (report_id, user_id);

ALTER TABLE ONLY alertmanager_residual
    ADD CONSTRAINT alertmanager_residual_pkey PRIMARY KEY (id);

ALTER TABLE ONLY assistant_compactions
    ADD CONSTRAINT assistant_compactions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY assistant_conversations
    ADD CONSTRAINT assistant_conversations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY assistant_messages
    ADD CONSTRAINT assistant_messages_pkey PRIMARY KEY (id);

ALTER TABLE ONLY audit_log
    ADD CONSTRAINT audit_log_pkey PRIMARY KEY (id);

ALTER TABLE ONLY catalog_files
    ADD CONSTRAINT catalog_files_pkey PRIMARY KEY (category, path);

ALTER TABLE ONLY catalog_versions
    ADD CONSTRAINT catalog_versions_category_entry_key_version_key UNIQUE (category, entry_key, version);

ALTER TABLE ONLY catalog_versions
    ADD CONSTRAINT catalog_versions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY code_files
    ADD CONSTRAINT code_files_pkey PRIMARY KEY (repo_id, commit, path);

ALTER TABLE ONLY code_parse_calls
    ADD CONSTRAINT code_parse_calls_pkey PRIMARY KEY (parse_id, line, col);

ALTER TABLE ONLY code_parse_imports
    ADD CONSTRAINT code_parse_imports_pkey PRIMARY KEY (parse_id, ord);

ALTER TABLE ONLY code_parse_names
    ADD CONSTRAINT code_parse_names_pkey PRIMARY KEY (name, parse_id);

ALTER TABLE ONLY code_parse_symbols
    ADD CONSTRAINT code_parse_symbols_pkey PRIMARY KEY (parse_id, ord);

ALTER TABLE ONLY code_parses
    ADD CONSTRAINT code_parses_blob_lang_parser_version_key UNIQUE (blob, lang, parser_version);

ALTER TABLE ONLY code_parses
    ADD CONSTRAINT code_parses_pkey PRIMARY KEY (id);

ALTER TABLE ONLY code_snapshots
    ADD CONSTRAINT code_snapshots_pkey PRIMARY KEY (repo_id, commit);

ALTER TABLE ONLY datasources
    ADD CONSTRAINT datasources_pkey PRIMARY KEY (kind);

ALTER TABLE ONLY device_events
    ADD CONSTRAINT device_events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY devices
    ADD CONSTRAINT devices_pkey PRIMARY KEY (id);

ALTER TABLE ONLY edge_credentials
    ADD CONSTRAINT edge_credentials_device_id_key UNIQUE (device_id);

ALTER TABLE ONLY edge_credentials
    ADD CONSTRAINT edge_credentials_pkey PRIMARY KEY (secret_hash);

ALTER TABLE ONLY edge_enrollment_tokens
    ADD CONSTRAINT edge_enrollment_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY edge_enrollment_tokens
    ADD CONSTRAINT edge_enrollment_tokens_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY edge_revoked_credentials
    ADD CONSTRAINT edge_revoked_credentials_pkey PRIMARY KEY (secret_hash);

ALTER TABLE ONLY fault_group_exclusions
    ADD CONSTRAINT fault_group_exclusions_pkey PRIMARY KEY (incident_a, incident_b);

ALTER TABLE ONLY fault_group_log
    ADD CONSTRAINT fault_group_log_pkey PRIMARY KEY (id);

ALTER TABLE ONLY fault_group_members
    ADD CONSTRAINT fault_group_members_pkey PRIMARY KEY (incident_id);

ALTER TABLE ONLY fault_groups
    ADD CONSTRAINT fault_groups_pkey PRIMARY KEY (id);

ALTER TABLE ONLY host_security_baseline
    ADD CONSTRAINT host_security_baseline_device_id_rule_id_item_key_key UNIQUE (device_id, rule_id, item_key);

ALTER TABLE ONLY host_security_baseline
    ADD CONSTRAINT host_security_baseline_pkey PRIMARY KEY (id);

ALTER TABLE ONLY host_security_checks
    ADD CONSTRAINT host_security_checks_pkey PRIMARY KEY (device_id, rule_id);

ALTER TABLE ONLY host_security_devices
    ADD CONSTRAINT host_security_devices_pkey PRIMARY KEY (device_id);

ALTER TABLE ONLY host_security_findings
    ADD CONSTRAINT host_security_findings_pkey PRIMARY KEY (id);

ALTER TABLE ONLY host_security_run_devices
    ADD CONSTRAINT host_security_run_devices_pkey PRIMARY KEY (run_id, device_id);

ALTER TABLE ONLY host_security_runs
    ADD CONSTRAINT host_security_runs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY host_security_tasks
    ADD CONSTRAINT host_security_tasks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY imbot_bind_codes
    ADD CONSTRAINT imbot_bind_codes_pkey PRIMARY KEY (code_hash);

ALTER TABLE ONLY imbot_bind_codes
    ADD CONSTRAINT imbot_bind_codes_platform_im_user_id_key UNIQUE (platform, im_user_id);

ALTER TABLE ONLY imbot_bindings
    ADD CONSTRAINT imbot_bindings_pkey PRIMARY KEY (id);

ALTER TABLE ONLY imbot_bindings
    ADD CONSTRAINT imbot_bindings_platform_im_user_id_key UNIQUE (platform, im_user_id);

ALTER TABLE ONLY imbot_bindings
    ADD CONSTRAINT imbot_bindings_platform_user_id_key UNIQUE (platform, user_id);

ALTER TABLE ONLY imbot_cards
    ADD CONSTRAINT imbot_cards_pkey PRIMARY KEY (id);

ALTER TABLE ONLY imbot_chats
    ADD CONSTRAINT imbot_chats_pkey PRIMARY KEY (platform, chat_id);

ALTER TABLE ONLY imbot_events
    ADD CONSTRAINT imbot_events_pkey PRIMARY KEY (platform, event_id);

ALTER TABLE ONLY imbot_platforms
    ADD CONSTRAINT imbot_platforms_pkey PRIMARY KEY (platform);

ALTER TABLE ONLY imbot_threads
    ADD CONSTRAINT imbot_threads_pkey PRIMARY KEY (binding_id, chat_id);

ALTER TABLE ONLY incident_alert_cycles
    ADD CONSTRAINT incident_alert_cycles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY incident_alert_generations
    ADD CONSTRAINT incident_alert_generations_pkey PRIMARY KEY (incident_id, fingerprint, starts_at);

ALTER TABLE ONLY incident_alerts
    ADD CONSTRAINT incident_alerts_pkey PRIMARY KEY (incident_id, fingerprint);

ALTER TABLE ONLY incident_episodes
    ADD CONSTRAINT incident_episodes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY incident_timeline
    ADD CONSTRAINT incident_timeline_pkey PRIMARY KEY (id);

ALTER TABLE ONLY incidents
    ADD CONSTRAINT incidents_pkey PRIMARY KEY (id);

ALTER TABLE ONLY inspection_results
    ADD CONSTRAINT inspection_results_pkey PRIMARY KEY (id);

ALTER TABLE ONLY inspection_runs
    ADD CONSTRAINT inspection_runs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY inspection_tasks
    ADD CONSTRAINT inspection_tasks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY investigation_related
    ADD CONSTRAINT investigation_related_pkey PRIMARY KEY (report_id, incident_id);

ALTER TABLE ONLY investigation_reports
    ADD CONSTRAINT investigation_reports_pkey PRIMARY KEY (id);

ALTER TABLE ONLY investigation_settings
    ADD CONSTRAINT investigation_settings_pkey PRIMARY KEY (id);

ALTER TABLE ONLY jobs
    ADD CONSTRAINT jobs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY knowledge_chunks
    ADD CONSTRAINT knowledge_chunks_document_id_ordinal_key UNIQUE (document_id, ordinal);

ALTER TABLE ONLY knowledge_chunks
    ADD CONSTRAINT knowledge_chunks_pkey PRIMARY KEY (id);

ALTER TABLE ONLY knowledge_documents
    ADD CONSTRAINT knowledge_documents_path_key UNIQUE (path);

ALTER TABLE ONLY knowledge_documents
    ADD CONSTRAINT knowledge_documents_pkey PRIMARY KEY (id);

ALTER TABLE ONLY knowledge_embedding_failures
    ADD CONSTRAINT knowledge_embedding_failures_pkey PRIMARY KEY (space_id, embed_key);

ALTER TABLE ONLY knowledge_embedding_spaces
    ADD CONSTRAINT knowledge_embedding_spaces_pkey PRIMARY KEY (id);

ALTER TABLE ONLY knowledge_embeddings
    ADD CONSTRAINT knowledge_embeddings_pkey PRIMARY KEY (space_id, embed_key);

ALTER TABLE ONLY knowledge_import_jobs
    ADD CONSTRAINT knowledge_import_jobs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY knowledge_links
    ADD CONSTRAINT knowledge_links_pkey PRIMARY KEY (document_id, ordinal);

ALTER TABLE ONLY knowledge_origin
    ADD CONSTRAINT knowledge_origin_pkey PRIMARY KEY (singleton);

ALTER TABLE ONLY knowledge_repos
    ADD CONSTRAINT knowledge_repos_name_key UNIQUE (name);

ALTER TABLE ONLY knowledge_repos
    ADD CONSTRAINT knowledge_repos_pkey PRIMARY KEY (id);

ALTER TABLE ONLY kube_clusters
    ADD CONSTRAINT kube_clusters_name_key UNIQUE (name);

ALTER TABLE ONLY kube_clusters
    ADD CONSTRAINT kube_clusters_pkey PRIMARY KEY (id);

ALTER TABLE ONLY llm_defaults
    ADD CONSTRAINT llm_defaults_pkey PRIMARY KEY (purpose);

ALTER TABLE ONLY llm_models
    ADD CONSTRAINT llm_models_pkey PRIMARY KEY (id);

ALTER TABLE ONLY llm_models
    ADD CONSTRAINT llm_models_provider_model_key UNIQUE (provider_id, model);

ALTER TABLE ONLY llm_providers
    ADD CONSTRAINT llm_providers_name_key UNIQUE (name);

ALTER TABLE ONLY llm_providers
    ADD CONSTRAINT llm_providers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY local_alerts
    ADD CONSTRAINT local_alerts_fingerprint_key UNIQUE (fingerprint);

ALTER TABLE ONLY local_alerts
    ADD CONSTRAINT local_alerts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY managed_deliveries
    ADD CONSTRAINT managed_deliveries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY managed_targets
    ADD CONSTRAINT managed_targets_kind_device_id_key UNIQUE (kind, device_id);

ALTER TABLE ONLY managed_targets
    ADD CONSTRAINT managed_targets_pkey PRIMARY KEY (id);

ALTER TABLE ONLY mcp_servers
    ADD CONSTRAINT mcp_servers_name_key UNIQUE (name);

ALTER TABLE ONLY mcp_servers
    ADD CONSTRAINT mcp_servers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY mcp_tokens
    ADD CONSTRAINT mcp_tokens_name_key UNIQUE (name);

ALTER TABLE ONLY mcp_tokens
    ADD CONSTRAINT mcp_tokens_pkey PRIMARY KEY (id);

ALTER TABLE ONLY mcp_tokens
    ADD CONSTRAINT mcp_tokens_token_hash_key UNIQUE (token_hash);

ALTER TABLE ONLY mcp_tools
    ADD CONSTRAINT mcp_tools_pkey PRIMARY KEY (id);

ALTER TABLE ONLY mcp_tools
    ADD CONSTRAINT mcp_tools_server_id_name_key UNIQUE (server_id, name);

ALTER TABLE ONLY notify_channels
    ADD CONSTRAINT notify_channels_name_key UNIQUE (name);

ALTER TABLE ONLY notify_channels
    ADD CONSTRAINT notify_channels_pkey PRIMARY KEY (id);

ALTER TABLE ONLY notify_deliveries
    ADD CONSTRAINT notify_deliveries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY notify_email_threads
    ADD CONSTRAINT notify_email_threads_pkey PRIMARY KEY (channel_id, recipient, thread_key);

ALTER TABLE ONLY postmortems
    ADD CONSTRAINT postmortems_incident_id_key UNIQUE (incident_id);

ALTER TABLE ONLY postmortems
    ADD CONSTRAINT postmortems_pkey PRIMARY KEY (id);

ALTER TABLE ONLY restart_cursors
    ADD CONSTRAINT restart_cursors_pkey PRIMARY KEY (scope);

ALTER TABLE ONLY restart_gaps
    ADD CONSTRAINT restart_gaps_pkey PRIMARY KEY (host, form, from_at);

ALTER TABLE ONLY restart_observers
    ADD CONSTRAINT restart_observers_pkey PRIMARY KEY (host, form);

ALTER TABLE ONLY restart_records
    ADD CONSTRAINT restart_records_pkey PRIMARY KEY (id);

ALTER TABLE ONLY sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (token_hash);

ALTER TABLE ONLY site_note_candidates
    ADD CONSTRAINT site_note_candidates_pkey PRIMARY KEY (id);

ALTER TABLE ONLY site_notes
    ADD CONSTRAINT site_notes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY skill_state
    ADD CONSTRAINT skill_state_pkey PRIMARY KEY (name);

ALTER TABLE ONLY skill_tool_runs
    ADD CONSTRAINT skill_tool_runs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY skill_tool_state
    ADD CONSTRAINT skill_tool_state_pkey PRIMARY KEY (source, skill, tool);

ALTER TABLE ONLY skills
    ADD CONSTRAINT skills_name_key UNIQUE (name);

ALTER TABLE ONLY skills
    ADD CONSTRAINT skills_pkey PRIMARY KEY (id);

ALTER TABLE ONLY terminal_recording_chunks
    ADD CONSTRAINT terminal_recording_chunks_pkey PRIMARY KEY (session_id, seq);

ALTER TABLE ONLY terminal_sessions
    ADD CONSTRAINT terminal_sessions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY terminal_transfers
    ADD CONSTRAINT terminal_transfers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY terminal_windows
    ADD CONSTRAINT terminal_windows_pkey PRIMARY KEY (request_id);

ALTER TABLE ONLY topology_aliases
    ADD CONSTRAINT topology_aliases_pkey PRIMARY KEY (type, value);

ALTER TABLE ONLY topology_edges
    ADD CONSTRAINT topology_edges_from_id_to_id_relation_source_key UNIQUE (from_id, to_id, relation, source);

ALTER TABLE ONLY topology_edges
    ADD CONSTRAINT topology_edges_pkey PRIMARY KEY (id);

ALTER TABLE ONLY topology_node_sources
    ADD CONSTRAINT topology_node_sources_pkey PRIMARY KEY (node_id, source);

ALTER TABLE ONLY topology_nodes
    ADD CONSTRAINT topology_nodes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY topology_offline_acks
    ADD CONSTRAINT topology_offline_acks_pkey PRIMARY KEY (object);

ALTER TABLE ONLY topology_presence_changes
    ADD CONSTRAINT topology_presence_changes_pkey PRIMARY KEY (id);

ALTER TABLE ONLY topology_presence
    ADD CONSTRAINT topology_presence_pkey PRIMARY KEY (object);

ALTER TABLE ONLY topology_removals
    ADD CONSTRAINT topology_removals_pkey PRIMARY KEY (id);

ALTER TABLE ONLY topology_runs
    ADD CONSTRAINT topology_runs_pkey PRIMARY KEY (source, scope);

ALTER TABLE ONLY topology_snmp_profiles
    ADD CONSTRAINT topology_snmp_profiles_name_key UNIQUE (name);

ALTER TABLE ONLY topology_snmp_profiles
    ADD CONSTRAINT topology_snmp_profiles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);

ALTER TABLE ONLY users
    ADD CONSTRAINT users_username_key UNIQUE (username);

ALTER TABLE ONLY workflow_run_steps
    ADD CONSTRAINT workflow_run_steps_pkey PRIMARY KEY (run_id, step_id);

ALTER TABLE ONLY workflow_runs
    ADD CONSTRAINT workflow_runs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY workflow_versions
    ADD CONSTRAINT workflow_versions_pkey PRIMARY KEY (workflow_id, version);

ALTER TABLE ONLY workflows
    ADD CONSTRAINT workflows_pkey PRIMARY KEY (id);

CREATE INDEX action_requests_created ON action_requests USING btree (created_at DESC, id DESC);

CREATE INDEX action_requests_finished ON action_requests USING btree (finished_at DESC, id DESC) WHERE (finished_at IS NOT NULL);

CREATE INDEX action_requests_incident_id_idx ON action_requests USING btree (incident_id) WHERE (incident_id IS NOT NULL);

CREATE INDEX action_requests_pending ON action_requests USING btree (expires_at) WHERE (status = 'pending'::text);

CREATE INDEX action_requests_pending_device ON action_requests USING btree (device_id, action) WHERE (status = 'pending'::text);

CREATE INDEX action_requests_requested_by ON action_requests USING btree (requested_by);

CREATE INDEX action_requests_requested_by_id ON action_requests USING btree (requested_by_id);

CREATE INDEX agent_steps_parent ON agent_steps USING btree (parent_step_id);

CREATE INDEX assistant_compactions_conversation_id_id_idx ON assistant_compactions USING btree (conversation_id, id);

CREATE INDEX assistant_conversations_user ON assistant_conversations USING btree (user_id, updated_at DESC);

CREATE INDEX assistant_messages_conversation ON assistant_messages USING btree (conversation_id, id);

CREATE INDEX audit_log_action ON audit_log USING btree (action text_pattern_ops, at DESC);

CREATE INDEX audit_log_actor ON audit_log USING btree (actor text_pattern_ops, at DESC);

CREATE INDEX audit_log_at ON audit_log USING btree (at DESC);

CREATE INDEX catalog_versions_recent ON catalog_versions USING btree (category, created_at DESC);

CREATE INDEX code_files_parse_idx ON code_files USING btree (parse_id);

CREATE INDEX code_parse_calls_name_idx ON code_parse_calls USING btree (name, parse_id);

CREATE INDEX code_parse_imports_spec_idx ON code_parse_imports USING btree (spec);

CREATE INDEX code_parse_names_parse_idx ON code_parse_names USING btree (parse_id);

CREATE INDEX code_parse_symbols_name_idx ON code_parse_symbols USING btree (name, parse_id);

CREATE INDEX device_events_at ON device_events USING btree (at);

CREATE INDEX device_events_device_at ON device_events USING btree (device_id, at DESC);

CREATE INDEX fault_group_exclusions_b ON fault_group_exclusions USING btree (incident_b);

CREATE INDEX fault_group_log_group ON fault_group_log USING btree (group_id, id DESC);

CREATE INDEX fault_group_members_group ON fault_group_members USING btree (group_id);

CREATE INDEX host_security_findings_closed ON host_security_findings USING btree (closed_at) WHERE (status <> 'open'::text);

CREATE INDEX host_security_findings_list ON host_security_findings USING btree (status, last_seen_at DESC);

CREATE UNIQUE INDEX host_security_findings_open ON host_security_findings USING btree (device_id, rule_id, item_key) WHERE (status = 'open'::text);

CREATE UNIQUE INDEX host_security_runs_active ON host_security_runs USING btree (task_id) WHERE (status = ANY (ARRAY['queued'::text, 'running'::text]));

CREATE INDEX host_security_runs_task ON host_security_runs USING btree (task_id, created_at DESC);

CREATE UNIQUE INDEX imbot_cards_approval ON imbot_cards USING btree (ref_id, platform, im_user_id) WHERE (kind = 'approval'::text);

CREATE UNIQUE INDEX imbot_cards_message ON imbot_cards USING btree (platform, message_ref);

CREATE INDEX imbot_cards_open ON imbot_cards USING btree (id) WHERE (NOT final);

CREATE INDEX imbot_cards_ref ON imbot_cards USING btree (kind, ref_id);

CREATE INDEX imbot_events_seen ON imbot_events USING btree (seen_at);

CREATE UNIQUE INDEX incident_alert_cycles_open ON incident_alert_cycles USING btree (incident_id) WHERE (status <> 'resolved'::text);

CREATE INDEX incident_alert_generations_episode ON incident_alert_generations USING btree (episode_id);

CREATE INDEX incident_alerts_fingerprint ON incident_alerts USING btree (fingerprint, starts_at);

CREATE INDEX incident_episodes_incident ON incident_episodes USING btree (incident_id, id DESC);

CREATE INDEX incident_episodes_key ON incident_episodes USING btree (group_key, started_at DESC);

CREATE INDEX incident_timeline_incident ON incident_timeline USING btree (incident_id, id DESC);

CREATE INDEX incidents_active ON incidents USING btree (started_at DESC) WHERE (status = ANY (ARRAY['firing'::text, 'acknowledged'::text]));

CREATE UNIQUE INDEX incidents_open_group_key ON incidents USING btree (group_key) WHERE (status <> 'closed'::text);

CREATE INDEX incidents_recently_resolved ON incidents USING btree (resolved_at DESC) WHERE (status = 'resolved'::text);

CREATE INDEX incidents_started_at ON incidents USING btree (started_at DESC, id DESC);

CREATE INDEX inspection_results_run ON inspection_results USING btree (run_id);

CREATE INDEX inspection_runs_finished ON inspection_runs USING btree (finished_at) WHERE (finished_at IS NOT NULL);

CREATE UNIQUE INDEX inspection_runs_one_unfinished ON inspection_runs USING btree (task_id) WHERE (status = ANY (ARRAY['queued'::text, 'running'::text]));

CREATE INDEX inspection_runs_task ON inspection_runs USING btree (task_id, id DESC);

CREATE INDEX inspection_tasks_due ON inspection_tasks USING btree (next_run_at) WHERE enabled;

CREATE INDEX investigation_related_created ON investigation_related USING btree (created_at);

CREATE UNIQUE INDEX investigation_reports_active ON investigation_reports USING btree (incident_id) WHERE (status = ANY (ARRAY['queued'::text, 'investigating'::text]));

CREATE INDEX investigation_reports_group ON investigation_reports USING btree (group_id) WHERE (group_id <> 0);

CREATE INDEX investigation_reports_incident ON investigation_reports USING btree (incident_id, id DESC);

CREATE INDEX jobs_run_at ON jobs USING btree (run_at);

CREATE INDEX knowledge_chunks_embed_key ON knowledge_chunks USING btree (embed_key) WHERE (embed_key IS NOT NULL);

CREATE INDEX knowledge_chunks_tsv ON knowledge_chunks USING gin (tsv);

CREATE INDEX knowledge_documents_environment ON knowledge_documents USING btree (environment) WHERE (environment <> ''::text);

CREATE INDEX knowledge_documents_imported_from ON knowledge_documents USING btree (imported_from) WHERE (imported_from <> ''::text);

CREATE INDEX knowledge_documents_incident_idx ON knowledge_documents USING btree (incident_id) WHERE (incident_id IS NOT NULL);

CREATE INDEX knowledge_documents_repo_idx ON knowledge_documents USING btree (repo_id) WHERE (repo_id IS NOT NULL);

CREATE INDEX knowledge_documents_service ON knowledge_documents USING btree (service) WHERE (service <> ''::text);

CREATE INDEX knowledge_embedding_failures_embed_key ON knowledge_embedding_failures USING btree (embed_key);

CREATE UNIQUE INDEX knowledge_embedding_spaces_one_active ON knowledge_embedding_spaces USING btree ((true)) WHERE (state = 'active'::text);

CREATE INDEX knowledge_embeddings_embed_key ON knowledge_embeddings USING btree (embed_key);

CREATE INDEX knowledge_import_jobs_checked ON knowledge_import_jobs USING btree (created_at) WHERE (state = 'checked'::text);

CREATE INDEX knowledge_links_pending ON knowledge_links USING btree (target_path) WHERE ((target_id IS NULL) AND (NOT external));

CREATE INDEX knowledge_links_target ON knowledge_links USING btree (target_id) WHERE (target_id IS NOT NULL);

CREATE INDEX local_alerts_incident ON local_alerts USING btree (incident_id);

CREATE INDEX local_alerts_open ON local_alerts USING btree (id) WHERE (NOT done);

CREATE INDEX managed_deliveries_open ON managed_deliveries USING btree (target_id) WHERE (status = ANY (ARRAY['pending'::text, 'approved'::text, 'running'::text]));

CREATE INDEX managed_deliveries_target ON managed_deliveries USING btree (target_id, id DESC);

CREATE INDEX notify_deliveries_channel ON notify_deliveries USING btree (channel_id, id DESC);

CREATE INDEX notify_deliveries_cycle_channel ON notify_deliveries USING btree (cycle_id, channel_id);

CREATE INDEX notify_email_threads_pending ON notify_email_threads USING btree (pending_since) WHERE (pending_since IS NOT NULL);

CREATE INDEX restart_records_at ON restart_records USING btree (COALESCE(up_at, down_at));

CREATE INDEX restart_records_device ON restart_records USING btree (device_id, COALESCE(up_at, down_at)) WHERE (device_id IS NOT NULL);

CREATE UNIQUE INDEX restart_records_down ON restart_records USING btree (object_key, down_at) WHERE (up_at IS NULL);

CREATE INDEX restart_records_node ON restart_records USING btree (node_id) WHERE (node_id IS NOT NULL);

CREATE UNIQUE INDEX restart_records_up ON restart_records USING btree (object_key, up_at) WHERE (up_at IS NOT NULL);

CREATE INDEX sessions_expires_at ON sessions USING btree (expires_at);

CREATE INDEX site_note_candidates_feedback ON site_note_candidates USING btree (feedback_id);

CREATE INDEX site_note_candidates_pending ON site_note_candidates USING btree (created_at) WHERE (status = 'pending'::text);

CREATE INDEX skill_tool_runs_tool ON skill_tool_runs USING btree (skill, tool, id DESC);

CREATE INDEX skills_usage ON skills USING btree (uses DESC, name);

CREATE INDEX terminal_sessions_active ON terminal_sessions USING btree (id) WHERE (status = 'active'::text);

CREATE INDEX terminal_sessions_request ON terminal_sessions USING btree (request_id, id);

CREATE INDEX terminal_sessions_started ON terminal_sessions USING btree (started_at DESC, id DESC);

CREATE INDEX terminal_transfers_request ON terminal_transfers USING btree (request_id, id);

CREATE INDEX terminal_windows_open ON terminal_windows USING btree (expires_at) WHERE (ended_at IS NULL);

CREATE INDEX terminal_windows_starts ON terminal_windows USING btree (starts_at DESC, request_id DESC);

CREATE INDEX topology_aliases_node ON topology_aliases USING btree (node_id);

CREATE INDEX topology_edges_to ON topology_edges USING btree (to_id);

CREATE UNIQUE INDEX topology_nodes_key ON topology_nodes USING btree (kind, key) WHERE (owner_id IS NULL);

CREATE INDEX topology_nodes_machine_key ON topology_nodes USING btree (key) WHERE ((kind = ANY (ARRAY['host'::text, 'network_device'::text])) AND (owner_id IS NULL));

CREATE UNIQUE INDEX topology_nodes_owned_key ON topology_nodes USING btree (owner_id, kind, key) WHERE (owner_id IS NOT NULL);

CREATE INDEX topology_presence_changes_at ON topology_presence_changes USING btree (at);

CREATE INDEX topology_presence_changes_object ON topology_presence_changes USING btree (object, at);

CREATE INDEX topology_removals_key ON topology_removals USING btree (kind, key, removed_at);

CREATE UNIQUE INDEX users_username_lower ON users USING btree (lower(username));

CREATE INDEX workflow_runs_dedupe ON workflow_runs USING btree (workflow_id, dedupe_key, created_at DESC) WHERE (dedupe_key <> ''::text);

CREATE INDEX workflow_runs_open ON workflow_runs USING btree (status) WHERE (status = ANY (ARRAY['queued'::text, 'running'::text, 'waiting'::text]));

CREATE INDEX workflow_runs_started ON workflow_runs USING btree (COALESCE(started_at, created_at) DESC, id DESC);

CREATE INDEX workflow_runs_trigger_incident_idx ON workflow_runs USING btree ((((trigger -> 'incident'::text) ->> 'id'::text)));

CREATE INDEX workflow_runs_workflow ON workflow_runs USING btree (workflow_id, id DESC);

CREATE TRIGGER ai_feedback_withdraw_candidates BEFORE DELETE ON ai_feedback FOR EACH ROW EXECUTE FUNCTION ai_feedback_withdraw_candidates();

ALTER TABLE ONLY agent_steps
    ADD CONSTRAINT agent_steps_parent_step_id_fkey FOREIGN KEY (parent_step_id) REFERENCES agent_steps(id) ON DELETE CASCADE;

ALTER TABLE ONLY agent_steps
    ADD CONSTRAINT agent_steps_run_id_fkey FOREIGN KEY (run_id) REFERENCES agent_runs(id) ON DELETE CASCADE;

ALTER TABLE ONLY ai_feedback
    ADD CONSTRAINT ai_feedback_message_id_fkey FOREIGN KEY (message_id) REFERENCES assistant_messages(id) ON DELETE CASCADE;

ALTER TABLE ONLY ai_feedback
    ADD CONSTRAINT ai_feedback_report_id_fkey FOREIGN KEY (report_id) REFERENCES investigation_reports(id) ON DELETE CASCADE;

ALTER TABLE ONLY ai_feedback
    ADD CONSTRAINT ai_feedback_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY alertmanager_residual
    ADD CONSTRAINT alertmanager_residual_rollback_of_fkey FOREIGN KEY (rollback_of) REFERENCES alertmanager_residual(id);

ALTER TABLE ONLY assistant_compactions
    ADD CONSTRAINT assistant_compactions_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES assistant_conversations(id) ON DELETE CASCADE;

ALTER TABLE ONLY assistant_messages
    ADD CONSTRAINT assistant_messages_conversation_id_fkey FOREIGN KEY (conversation_id) REFERENCES assistant_conversations(id) ON DELETE CASCADE;

ALTER TABLE ONLY catalog_versions
    ADD CONSTRAINT catalog_versions_rollback_of_fkey FOREIGN KEY (rollback_of) REFERENCES catalog_versions(id);

ALTER TABLE ONLY code_files
    ADD CONSTRAINT code_files_parse_id_fkey FOREIGN KEY (parse_id) REFERENCES code_parses(id);

ALTER TABLE ONLY code_files
    ADD CONSTRAINT code_files_repo_id_commit_fkey FOREIGN KEY (repo_id, commit) REFERENCES code_snapshots(repo_id, commit) ON DELETE CASCADE;

ALTER TABLE ONLY code_parse_calls
    ADD CONSTRAINT code_parse_calls_parse_id_fkey FOREIGN KEY (parse_id) REFERENCES code_parses(id) ON DELETE CASCADE;

ALTER TABLE ONLY code_parse_imports
    ADD CONSTRAINT code_parse_imports_parse_id_fkey FOREIGN KEY (parse_id) REFERENCES code_parses(id) ON DELETE CASCADE;

ALTER TABLE ONLY code_parse_names
    ADD CONSTRAINT code_parse_names_parse_id_fkey FOREIGN KEY (parse_id) REFERENCES code_parses(id) ON DELETE CASCADE;

ALTER TABLE ONLY code_parse_symbols
    ADD CONSTRAINT code_parse_symbols_parse_id_fkey FOREIGN KEY (parse_id) REFERENCES code_parses(id) ON DELETE CASCADE;

ALTER TABLE ONLY code_snapshots
    ADD CONSTRAINT code_snapshots_repo_id_fkey FOREIGN KEY (repo_id) REFERENCES knowledge_repos(id) ON DELETE CASCADE;

ALTER TABLE ONLY device_events
    ADD CONSTRAINT device_events_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY edge_credentials
    ADD CONSTRAINT edge_credentials_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY fault_group_exclusions
    ADD CONSTRAINT fault_group_exclusions_incident_a_fkey FOREIGN KEY (incident_a) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY fault_group_exclusions
    ADD CONSTRAINT fault_group_exclusions_incident_b_fkey FOREIGN KEY (incident_b) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY fault_group_log
    ADD CONSTRAINT fault_group_log_group_id_fkey FOREIGN KEY (group_id) REFERENCES fault_groups(id) ON DELETE CASCADE;

ALTER TABLE ONLY fault_group_log
    ADD CONSTRAINT fault_group_log_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE SET NULL;

ALTER TABLE ONLY fault_group_members
    ADD CONSTRAINT fault_group_members_group_id_fkey FOREIGN KEY (group_id) REFERENCES fault_groups(id) ON DELETE CASCADE;

ALTER TABLE ONLY fault_group_members
    ADD CONSTRAINT fault_group_members_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY fault_group_members
    ADD CONSTRAINT fault_group_members_related_to_fkey FOREIGN KEY (related_to) REFERENCES incidents(id) ON DELETE SET NULL;

ALTER TABLE ONLY fault_groups
    ADD CONSTRAINT fault_groups_primary_incident_id_fkey FOREIGN KEY (primary_incident_id) REFERENCES incidents(id) ON DELETE SET NULL;

ALTER TABLE ONLY host_security_baseline
    ADD CONSTRAINT host_security_baseline_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_security_checks
    ADD CONSTRAINT host_security_checks_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_security_devices
    ADD CONSTRAINT host_security_devices_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_security_findings
    ADD CONSTRAINT host_security_findings_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_security_findings
    ADD CONSTRAINT host_security_findings_first_run_id_fkey FOREIGN KEY (first_run_id) REFERENCES host_security_runs(id) ON DELETE SET NULL;

ALTER TABLE ONLY host_security_findings
    ADD CONSTRAINT host_security_findings_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE SET NULL;

ALTER TABLE ONLY host_security_run_devices
    ADD CONSTRAINT host_security_run_devices_run_id_fkey FOREIGN KEY (run_id) REFERENCES host_security_runs(id) ON DELETE CASCADE;

ALTER TABLE ONLY host_security_runs
    ADD CONSTRAINT host_security_runs_task_id_fkey FOREIGN KEY (task_id) REFERENCES host_security_tasks(id) ON DELETE SET NULL;

ALTER TABLE ONLY imbot_bindings
    ADD CONSTRAINT imbot_bindings_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY imbot_cards
    ADD CONSTRAINT imbot_cards_cycle_id_fkey FOREIGN KEY (cycle_id) REFERENCES incident_alert_cycles(id) ON DELETE CASCADE;

ALTER TABLE ONLY imbot_threads
    ADD CONSTRAINT imbot_threads_binding_id_fkey FOREIGN KEY (binding_id) REFERENCES imbot_bindings(id) ON DELETE CASCADE;

ALTER TABLE ONLY incident_alert_cycles
    ADD CONSTRAINT incident_alert_cycles_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY incident_alert_generations
    ADD CONSTRAINT incident_alert_generations_episode_id_fkey FOREIGN KEY (episode_id) REFERENCES incident_episodes(id) ON DELETE SET NULL;

ALTER TABLE ONLY incident_alert_generations
    ADD CONSTRAINT incident_alert_generations_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY incident_alerts
    ADD CONSTRAINT incident_alerts_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY incident_episodes
    ADD CONSTRAINT incident_episodes_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY incident_timeline
    ADD CONSTRAINT incident_timeline_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY inspection_results
    ADD CONSTRAINT inspection_results_run_id_fkey FOREIGN KEY (run_id) REFERENCES inspection_runs(id) ON DELETE CASCADE;

ALTER TABLE ONLY inspection_runs
    ADD CONSTRAINT inspection_runs_task_id_fkey FOREIGN KEY (task_id) REFERENCES inspection_tasks(id) ON DELETE CASCADE;

ALTER TABLE ONLY investigation_related
    ADD CONSTRAINT investigation_related_report_id_fkey FOREIGN KEY (report_id) REFERENCES investigation_reports(id) ON DELETE CASCADE;

ALTER TABLE ONLY knowledge_chunks
    ADD CONSTRAINT knowledge_chunks_document_id_fkey FOREIGN KEY (document_id) REFERENCES knowledge_documents(id) ON DELETE CASCADE;

ALTER TABLE ONLY knowledge_documents
    ADD CONSTRAINT knowledge_documents_repo_id_fkey FOREIGN KEY (repo_id) REFERENCES knowledge_repos(id) ON DELETE CASCADE;

ALTER TABLE ONLY knowledge_embedding_failures
    ADD CONSTRAINT knowledge_embedding_failures_space_id_fkey FOREIGN KEY (space_id) REFERENCES knowledge_embedding_spaces(id) ON DELETE CASCADE;

ALTER TABLE ONLY knowledge_embeddings
    ADD CONSTRAINT knowledge_embeddings_space_id_fkey FOREIGN KEY (space_id) REFERENCES knowledge_embedding_spaces(id) ON DELETE CASCADE;

ALTER TABLE ONLY knowledge_links
    ADD CONSTRAINT knowledge_links_document_id_fkey FOREIGN KEY (document_id) REFERENCES knowledge_documents(id) ON DELETE CASCADE;

ALTER TABLE ONLY knowledge_links
    ADD CONSTRAINT knowledge_links_target_id_fkey FOREIGN KEY (target_id) REFERENCES knowledge_documents(id) ON DELETE SET NULL;

ALTER TABLE ONLY llm_defaults
    ADD CONSTRAINT llm_defaults_batch_model_id_fkey FOREIGN KEY (batch_model_id) REFERENCES llm_models(id) ON DELETE SET NULL;

ALTER TABLE ONLY llm_defaults
    ADD CONSTRAINT llm_defaults_model_id_fkey FOREIGN KEY (model_id) REFERENCES llm_models(id) ON DELETE CASCADE;

ALTER TABLE ONLY llm_models
    ADD CONSTRAINT llm_models_provider_id_fkey FOREIGN KEY (provider_id) REFERENCES llm_providers(id) ON DELETE CASCADE;

ALTER TABLE ONLY local_alerts
    ADD CONSTRAINT local_alerts_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE CASCADE;

ALTER TABLE ONLY managed_deliveries
    ADD CONSTRAINT managed_deliveries_target_id_fkey FOREIGN KEY (target_id) REFERENCES managed_targets(id) ON DELETE CASCADE;

ALTER TABLE ONLY managed_targets
    ADD CONSTRAINT managed_targets_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY mcp_tools
    ADD CONSTRAINT mcp_tools_server_id_fkey FOREIGN KEY (server_id) REFERENCES mcp_servers(id) ON DELETE CASCADE;

ALTER TABLE ONLY notify_deliveries
    ADD CONSTRAINT notify_deliveries_channel_id_fkey FOREIGN KEY (channel_id) REFERENCES notify_channels(id) ON DELETE CASCADE;

ALTER TABLE ONLY notify_email_threads
    ADD CONSTRAINT notify_email_threads_channel_id_fkey FOREIGN KEY (channel_id) REFERENCES notify_channels(id) ON DELETE CASCADE;

ALTER TABLE ONLY restart_records
    ADD CONSTRAINT restart_records_cluster_id_fkey FOREIGN KEY (cluster_id) REFERENCES kube_clusters(id) ON DELETE CASCADE;

ALTER TABLE ONLY restart_records
    ADD CONSTRAINT restart_records_device_id_fkey FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE;

ALTER TABLE ONLY restart_records
    ADD CONSTRAINT restart_records_incident_id_fkey FOREIGN KEY (incident_id) REFERENCES incidents(id) ON DELETE SET NULL;

ALTER TABLE ONLY sessions
    ADD CONSTRAINT sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY site_note_candidates
    ADD CONSTRAINT site_note_candidates_feedback_id_fkey FOREIGN KEY (feedback_id) REFERENCES ai_feedback(id) ON DELETE SET NULL;

ALTER TABLE ONLY terminal_recording_chunks
    ADD CONSTRAINT terminal_recording_chunks_session_id_fkey FOREIGN KEY (session_id) REFERENCES terminal_sessions(id) ON DELETE CASCADE;

ALTER TABLE ONLY topology_aliases
    ADD CONSTRAINT topology_aliases_node_id_fkey FOREIGN KEY (node_id) REFERENCES topology_nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY topology_edges
    ADD CONSTRAINT topology_edges_from_id_fkey FOREIGN KEY (from_id) REFERENCES topology_nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY topology_edges
    ADD CONSTRAINT topology_edges_to_id_fkey FOREIGN KEY (to_id) REFERENCES topology_nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY topology_node_sources
    ADD CONSTRAINT topology_node_sources_node_id_fkey FOREIGN KEY (node_id) REFERENCES topology_nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY topology_nodes
    ADD CONSTRAINT topology_nodes_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES topology_nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY topology_offline_acks
    ADD CONSTRAINT topology_offline_acks_from_id_fkey FOREIGN KEY (from_id) REFERENCES topology_nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY topology_offline_acks
    ADD CONSTRAINT topology_offline_acks_node_id_fkey FOREIGN KEY (node_id) REFERENCES topology_nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY topology_offline_acks
    ADD CONSTRAINT topology_offline_acks_to_id_fkey FOREIGN KEY (to_id) REFERENCES topology_nodes(id) ON DELETE CASCADE;

ALTER TABLE ONLY workflow_run_steps
    ADD CONSTRAINT workflow_run_steps_run_id_fkey FOREIGN KEY (run_id) REFERENCES workflow_runs(id) ON DELETE CASCADE;

ALTER TABLE ONLY workflow_runs
    ADD CONSTRAINT workflow_runs_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES workflows(id) ON DELETE CASCADE;

ALTER TABLE ONLY workflow_versions
    ADD CONSTRAINT workflow_versions_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES workflows(id) ON DELETE CASCADE;


-- The lineage of this database: the v0.1.0 baseline and the migrations after it. Picus refuses a
-- database that has migrations but not this row (one left by a development build before v0.1.0).
CREATE TABLE schema_lineage (
    id smallint DEFAULT 1 NOT NULL,
    lineage text NOT NULL,
    CONSTRAINT schema_lineage_pkey PRIMARY KEY (id),
    CONSTRAINT schema_lineage_id_check CHECK ((id = 1))
);

INSERT INTO schema_lineage (lineage) VALUES ('picus-v0.1.0');
INSERT INTO investigation_settings (id) VALUES (1);
INSERT INTO site_notes (id) VALUES (1);
INSERT INTO host_security_tasks (name, interval_minutes, next_run_at, created_by)
VALUES ('全部主机 · 全部规则', 30, now(), 'system');

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    RAISE EXCEPTION 'the v0.1.0 baseline cannot be rolled back: restore a database backup instead';
END $$;
-- +goose StatementEnd
