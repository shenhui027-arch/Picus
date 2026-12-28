package workflows

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/devices"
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
			Run: func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
				if decodeConfig(raw, &struct{}{}) != nil {
					return agent.ToolResult{}, &agent.UserError{Message: "此简报查询不需要参数"}
				}
				var result string
				queryArgs := args
				if name == briefActivity {
					queryArgs = append(slices.Clone(args), user.Can("admin"))
				}
				err := pool.QueryRow(ctx, query, queryArgs...).Scan(&result)
				return agent.ToolResult{Content: result, Summary: description}, err
			},
		}
	}
	if zone == "" {
		zone = "UTC"
	}
	tools := []agent.Tool{
		read(briefActivity, "告警、事件和待审批汇总", activitySQL, zone),
		read(briefSecurity, "主机安全高危发现与处置进度", securitySQL),
		read(briefHostDisk, "在线 Edge 主机磁盘使用率前 10 名", hostDiskSQL, edgeproto.OfflineAfter.Seconds()),
		read(briefMonth, "近 30 天事件数、发现与恢复用时、AI 定位采纳率、告警压缩率与重大事件", monthSQL, zone),
		read(briefMonthServices, "近 30 天按服务的事件数", monthServicesSQL, zone),
		read(briefMonthRules, "近 30 天重复触发最多的告警规则", monthRulesSQL, zone),
		read(briefMonthActions, "复盘改进措施跟踪", monthActionsSQL, zone),
	}
	return tools
}

// 运行月报（报告体系重设计 §5.13, PR-H）的取数器。
//
// 口径：周期是「滚动 30 天」：period_end = 站点时区今天 00:00，period_start = period_end − 30 天，
// 上期 = [period_start − 30 天, period_start)。工作流间隔最多 30 天（definition.go maxInterval），
// 每 30 天跑一次正好首尾相接、不重不漏；自然月做不到这一点，所以不按自然月。
// 每个结果都带 'window': {'start','end'}（RFC 3339），pages 用它得出报告周期（report_meta.go rangeWindow）。
// 事件按 incident_episodes 计（与 activitySQL 的「近 7 日事件」同口径，重开算新的一起）。
// 没有样本的均值返回 JSON null，不返回 0——0 分钟和「没有数据」不是一回事。
const (
	briefMonth         = "brief_month"
	briefMonthServices = "brief_month_services"
	briefMonthRules    = "brief_month_rules"
	briefMonthActions  = "brief_month_actions"
)

// All four queries use local calendar days, including across daylight saving changes.
const monthWindowSQL = `
WITH local_day AS (
	SELECT (now() AT TIME ZONE $1)::date AS end_day
), period AS (
	SELECT end_day, end_day - 30 AS start_day,
		end_day::timestamp AT TIME ZONE $1 AS period_end,
		(end_day - 30)::timestamp AT TIME ZONE $1 AS period_start,
		(end_day - 60)::timestamp AT TIME ZONE $1 AS previous_start
	FROM local_day
)`

// Look up the successor in the full episode history so a reopen outside the reporting period
// still bounds the association. The report belongs to the episode whose interval contains its start.
const monthEpisodeReportsSQL = monthWindowSQL + `, episodes AS (
	SELECT e.id, e.incident_id, e.started_at, e.ended_at, e.started_at >= p.period_start AS current_period
	FROM incident_episodes e CROSS JOIN period p
	WHERE e.started_at >= p.previous_start AND e.started_at < p.period_end
), episode_reports AS (
	SELECT e.id AS episode_id, e.current_period, r.id, r.incident_id, r.finished_at, r.headline, r.root_cause
	FROM episodes e
	LEFT JOIN LATERAL (
		SELECT n.started_at FROM incident_episodes n
		WHERE n.incident_id = e.incident_id AND (n.started_at, n.id) > (e.started_at, e.id)
		ORDER BY n.started_at, n.id LIMIT 1
	) next_episode ON true
	JOIN investigation_reports r ON r.incident_id = e.incident_id
		AND r.started_at >= e.started_at
		AND (next_episode.started_at IS NULL OR r.started_at < next_episode.started_at)
	WHERE r.finished_at IS NOT NULL
)`

// monthSQL returns both periods' KPIs, the current daily trend, and the current P1/P2 table.
// Reports store an investigation window but no verified fault onset, so detection is unavailable
// in both periods. Adoption measures only investigations with a human verdict.
const monthSQL = monthEpisodeReportsSQL + `, episode_metrics AS (
	SELECT
		count(*) FILTER (WHERE e.current_period) AS incidents,
		count(*) FILTER (WHERE NOT e.current_period) AS previous_incidents,
		round(avg(extract(epoch FROM e.ended_at - e.started_at) / 60)
			FILTER (WHERE e.current_period), 1) AS recover_minutes,
		round(avg(extract(epoch FROM e.ended_at - e.started_at) / 60)
			FILTER (WHERE NOT e.current_period), 1) AS previous_recover_minutes,
		NULL::numeric AS detect_minutes,
		NULL::numeric AS previous_detect_minutes
	FROM episodes e
), reviews AS (
	SELECT r.status, r.finished_at >= p.period_start AS current_period
	FROM investigation_reports r CROSS JOIN period p
	WHERE r.finished_at >= p.previous_start AND r.finished_at < p.period_end
	  AND r.status IN ('confirmed', 'rejected') AND r.manual_review IS NULL
), adoption AS (
	SELECT
		round(100.0 * count(*) FILTER (WHERE current_period AND status = 'confirmed') /
			NULLIF(count(*) FILTER (WHERE current_period), 0), 1) AS adoption_pct,
		round(100.0 * count(*) FILTER (WHERE NOT current_period AND status = 'confirmed') /
			NULLIF(count(*) FILTER (WHERE NOT current_period), 0), 1) AS previous_adoption_pct
	FROM reviews
), period_firings AS (
	-- Each period's firings and the fault groups they belong to now, groups opened earlier included;
	-- an incident outside any group counts as a group of its own.
	SELECT g.starts_at >= p.period_start AS current_period,
		COALESCE('g' || m.group_id, 'i' || g.incident_id) AS fault_group
	FROM incident_alert_generations g CROSS JOIN period p
	LEFT JOIN fault_group_members m ON m.incident_id = g.incident_id
	WHERE g.starts_at >= p.previous_start AND g.starts_at < p.period_end
), firing_counts AS (
	SELECT count(*) FILTER (WHERE current_period) AS raw_firings,
		count(*) FILTER (WHERE NOT current_period) AS previous_raw_firings,
		count(DISTINCT fault_group) FILTER (WHERE current_period) AS fault_groups,
		count(DISTINCT fault_group) FILTER (WHERE NOT current_period) AS previous_fault_groups
	FROM period_firings
), compression AS (
	SELECT f.*,
		round(f.raw_firings::numeric / NULLIF(f.fault_groups, 0), 1) AS compression_ratio,
		round(f.previous_raw_firings::numeric / NULLIF(f.previous_fault_groups, 0), 1) AS previous_compression_ratio
	FROM firing_counts f
), days AS (
	SELECT p.start_day + n AS day FROM period p CROSS JOIN generate_series(0, 29) AS days(n)
), daily_counts AS (
	SELECT (e.started_at AT TIME ZONE $1)::date AS day, i.severity, count(*) AS value
	FROM episodes e JOIN incidents i ON i.id = e.incident_id
	WHERE e.current_period
	GROUP BY 1, 2
), buckets AS (
	SELECT d.day, s.severity, COALESCE(c.value, 0) AS value
	FROM days d CROSS JOIN (VALUES ('P1'), ('P2'), ('P3'), ('P4')) AS s(severity)
	LEFT JOIN daily_counts c ON c.day = d.day AND c.severity = s.severity
), major_durations AS (
	SELECT e.incident_id, max(e.id) AS episode_id,
		round(sum(extract(epoch FROM COALESCE(e.ended_at, p.period_end) - e.started_at)) / 60) AS duration_minutes
	FROM episodes e JOIN incidents i ON i.id = e.incident_id CROSS JOIN period p
	WHERE e.current_period AND i.severity IN ('P1', 'P2')
	GROUP BY e.incident_id
), major_rows AS (
	SELECT m.id, m.started_at, left(m.title, 160) AS title, m.severity,
		COALESCE(NULLIF(m.object, ''), m.service) AS service, m.duration_minutes,
		left(r.summary, 160) AS root_cause, pm.status AS postmortem, m.status
	FROM (
		SELECT i.id, i.started_at, i.title, i.severity, i.object, i.service, d.episode_id, d.duration_minutes, i.status
		FROM major_durations d JOIN incidents i ON i.id = d.incident_id
		ORDER BY i.severity, i.started_at, i.id LIMIT 20
	) m
	LEFT JOIN LATERAL (
		SELECT COALESCE(NULLIF(r.headline, ''), r.root_cause) AS summary
		FROM episode_reports r
		WHERE r.incident_id = m.id AND r.current_period
		ORDER BY r.finished_at DESC, r.id DESC LIMIT 1
	) r ON true
	LEFT JOIN postmortems pm ON pm.incident_id = m.id AND pm.episode_id = m.episode_id
)
SELECT (to_jsonb(episode_metrics) || to_jsonb(adoption) || to_jsonb(compression) || jsonb_build_object(
	'window', jsonb_build_object('start', p.period_start, 'end', p.period_end),
	'categories', (SELECT jsonb_agg(jsonb_build_object(
		'label', to_char(day, 'MM-DD'), 'series', severity, 'value', value, 'unit', 'count') ORDER BY day, severity) FROM buckets),
	'rows', (SELECT COALESCE(jsonb_agg(to_jsonb(r) - 'id' - 'started_at' ORDER BY severity, started_at, id), '[]'::jsonb) FROM major_rows r),
	'total', (SELECT count(*) FROM major_durations)
))::text
FROM period p CROSS JOIN episode_metrics CROSS JOIN adoption CROSS JOIN compression`

// monthServicesSQL ranks service or incident object labels by the number of episode starts.
const monthServicesSQL = monthWindowSQL + `, counts AS (
	SELECT COALESCE(NULLIF(i.object, ''), NULLIF(i.service, '')) AS label, count(*) AS value
	FROM incident_episodes e JOIN incidents i ON i.id = e.incident_id CROSS JOIN period p
	WHERE e.started_at >= p.period_start AND e.started_at < p.period_end
	  AND (i.object <> '' OR i.service <> '')
	GROUP BY 1
	ORDER BY value DESC, label LIMIT 10
)
SELECT jsonb_build_object(
	'window', jsonb_build_object('start', p.period_start, 'end', p.period_end),
	'categories', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
		'label', label, 'value', value, 'unit', 'count') ORDER BY value DESC, label), '[]'::jsonb) FROM counts)
)::text FROM period p`

// monthRulesSQL ranks rules by the number of triggers in cycles opened in the period.
const monthRulesSQL = monthWindowSQL + `, counts AS (
	SELECT i.rule AS label, sum(c.trigger_count) AS value
	FROM incident_alert_cycles c JOIN incidents i ON i.id = c.incident_id CROSS JOIN period p
	WHERE c.opened_at >= p.period_start AND c.opened_at < p.period_end AND i.rule <> ''
	GROUP BY i.rule
	ORDER BY value DESC, label LIMIT 10
)
SELECT jsonb_build_object(
	'window', jsonb_build_object('start', p.period_start, 'end', p.period_end),
	'categories', (SELECT COALESCE(jsonb_agg(jsonb_build_object(
		'label', label, 'value', value, 'unit', 'count') ORDER BY value DESC, label), '[]'::jsonb) FROM counts)
)::text FROM period p`

// monthActionsSQL includes all actions of this period's episodes and unfinished actions
// from earlier episodes or older unbound postmortems. Open items precede completed ones.
const monthActionsSQL = monthWindowSQL + `, actions AS (
	SELECT pm.id, pm.updated_at, a.position, left(a.item->>'text', 200) AS text,
		COALESCE(a.item->>'owner', '') AS owner, a.item->>'status' AS status, left(i.title, 80) AS incident
	FROM postmortems pm JOIN incidents i ON i.id = pm.incident_id CROSS JOIN period p
	LEFT JOIN incident_episodes e ON e.id = pm.episode_id AND e.incident_id = i.id
	CROSS JOIN LATERAL jsonb_array_elements(pm.action_items) WITH ORDINALITY AS a(item, position)
	WHERE (e.started_at >= p.period_start AND e.started_at < p.period_end)
	   OR (COALESCE(e.started_at, pm.created_at) < p.period_start AND a.item->>'status' = 'open')
), action_rows AS (
	SELECT * FROM actions ORDER BY (status <> 'open'), updated_at DESC, id DESC, position LIMIT 20
)
SELECT jsonb_build_object(
	'window', jsonb_build_object('start', p.period_start, 'end', p.period_end),
	'rows', (SELECT COALESCE(jsonb_agg(to_jsonb(a) - 'id' - 'updated_at' - 'position'
		ORDER BY (status <> 'open'), updated_at DESC, id DESC, position), '[]'::jsonb) FROM action_rows a),
	'total', (SELECT count(*) FROM actions)
)::text FROM period p`

// A live tunnel can outlast its last disk sample.
const hostDiskSQL = `
WITH ranked AS (
	SELECT id, concat_ws(' · ', name, NULLIF(metrics->>'disk_mountpoint', '')) AS label,
		(metrics->'disk_percent')::numeric AS value
	FROM devices
	WHERE last_seen_at > now() - make_interval(secs => $1)
	  AND (` + devices.MetricsStatusSQL + `) = 'fresh'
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
	'approvals', (SELECT count(*) FROM approval_requests WHERE status = 'pending'
		AND (expires_at IS NULL OR expires_at > now()) AND (source <> 'managed' OR $2::boolean)),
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
