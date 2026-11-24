package workflows

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/edgeproto"
)

const briefActivity = "brief_activity"
const briefSecurity = "brief_security"
const briefHostDisk = "brief_host_disk"

func (m *Module) queryTools() []agent.Tool {
	return append(slices.Clone(m.deps.Tools), BriefReadTools(m.pool, m.deps.Timezone)...)
}

// BriefReadTools serves the same fixed, viewer-visible projections for workflows and
// conversations, so a saved layout can bind fresh data in either context.
func BriefReadTools(pool *pgxpool.Pool, zone string) []agent.Tool {
	read := func(name, description, query string, args ...any) agent.Tool {
		return agent.Tool{
			Name: name, Brief: description, Description: description, MinRole: "viewer", ReadOnly: true, Source: "builtin",
			Schema: json.RawMessage(`{"type":"object","additionalProperties":false}`),
			Run: func(ctx context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
				if decodeConfig(raw, &struct{}{}) != nil {
					return agent.ToolResult{}, &agent.UserError{Message: "此简报查询不需要参数"}
				}
				var result string
				err := pool.QueryRow(ctx, query, args...).Scan(&result)
				return agent.ToolResult{Content: result, Summary: description}, err
			},
		}
	}
	if zone == "" {
		zone = "UTC"
	}
	return []agent.Tool{
		read(briefActivity, "告警、事件和待审批汇总", activitySQL, zone),
		read(briefSecurity, "主机安全高危发现与处置进度", securitySQL),
		read(briefHostDisk, "在线 Edge 主机磁盘使用率前 10 名", hostDiskSQL, edgeproto.OfflineAfter.Seconds()),
	}
}

// The heartbeat reports the fullest mount of each device and retains the last snapshot after it goes offline.
const hostDiskSQL = `
WITH ranked AS (
	SELECT id, concat_ws(' · ', name, NULLIF(metrics->>'disk_mountpoint', '')) AS label,
		(metrics->'disk_percent')::numeric AS value
	FROM devices
	WHERE last_seen_at > now() - make_interval(secs => $1)
	  AND jsonb_typeof(metrics->'disk_percent') = 'number'
	ORDER BY value DESC, id
	LIMIT 10
)
SELECT jsonb_build_object('categories', COALESCE(jsonb_agg(jsonb_build_object(
	'label', CASE WHEN copies > 1 THEN label || ' (#' || id || ')' ELSE label END,
	'value', value, 'unit', '%') ORDER BY value DESC, id), '[]'::jsonb))
FROM (SELECT *, count(*) OVER (PARTITION BY label) AS copies FROM ranked) labeled`

// Count ongoing alert cycles independently from the state of their parent incidents, as the
// incident overview does. Event buckets count episode starts so reopened events are included.
const activitySQL = `
WITH days AS (
	SELECT ((now() AT TIME ZONE $1)::date - n) AS day FROM generate_series(0, 6) n
), counts AS (
	SELECT day, (SELECT count(*) FROM incident_episodes e
		WHERE e.started_at >= day::timestamp AT TIME ZONE $1
		  AND e.started_at < (day + 1)::timestamp AT TIME ZONE $1) AS count
	FROM days
)
SELECT jsonb_build_object(
	'alerts', (SELECT count(*) FROM incident_alert_cycles WHERE status = 'firing'),
	'active_incidents', (SELECT count(*) FROM incidents WHERE status IN ('firing', 'acknowledged')),
	'approvals', (SELECT count(*) FROM action_requests WHERE status = 'pending' AND expires_at > now()),
	'categories', (SELECT jsonb_agg(jsonb_build_object('label', to_char(day, 'MM-DD'), 'value', count, 'unit', 'count') ORDER BY day) FROM counts)
)`

const securitySQL = `
WITH coverage AS (
	SELECT EXISTS (SELECT FROM host_security_devices WHERE scanned_at IS NOT NULL) AS observed,
		count(*) FILTER (WHERE status = 'ok' AND scanned_at >= now() - interval '7 days') AS scanned
	FROM host_security_devices
), findings AS (
	SELECT id, device_name AS host, rule_id AS rule, level AS severity, status, left(summary, 160) AS title, last_seen_at
	FROM host_security_findings WHERE level IN ('critical', 'high')
	  AND (status = 'open' OR closed_at >= now() - interval '7 days')
), states AS (
	SELECT status, (SELECT count(*) FROM findings f WHERE f.status = s.status) AS count
	FROM (VALUES ('open'), ('fixed'), ('accepted'), ('ignored')) s(status)
)
SELECT jsonb_build_object(
	'critical', CASE WHEN observed THEN (SELECT count(*) FROM findings WHERE status = 'open' AND severity = 'critical') END,
	'high', CASE WHEN observed THEN (SELECT count(*) FROM findings WHERE status = 'open' AND severity = 'high') END,
	'fixed', CASE WHEN observed THEN (SELECT count FROM states WHERE status = 'fixed') END,
	'scanned', scanned,
	'categories', CASE WHEN observed THEN (SELECT jsonb_agg(jsonb_build_object('label', status, 'value', count, 'unit', 'count') ORDER BY status) FROM states) END,
	'rows', (SELECT COALESCE(jsonb_agg(to_jsonb(f) - 'id' - 'last_seen_at' ORDER BY (status <> 'open'), severity, last_seen_at DESC, id DESC), '[]'::jsonb)
		FROM (SELECT * FROM findings ORDER BY (status <> 'open'), severity, last_seen_at DESC, id DESC LIMIT 21) f)
) FROM coverage`
