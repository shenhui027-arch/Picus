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
	tools := []agent.Tool{
		read(briefActivity, "告警、事件和待审批汇总", activitySQL, zone),
		read(briefSecurity, "主机安全高危发现与处置进度", securitySQL),
		read(briefHostDisk, "在线 Edge 主机磁盘使用率前 10 名", hostDiskSQL, edgeproto.OfflineAfter.Seconds()),
	}
	// TODO(codex): 填好下面四段月报 SQL 后注册取数器（参数都是站点时区 zone，与 activitySQL 一致）：
	//   read(briefMonth, "近 30 天事件数、发现与恢复用时、AI 定位采纳率与重大事件", monthSQL, zone),
	//   read(briefMonthServices, "近 30 天按服务的事件数", monthServicesSQL, zone),
	//   read(briefMonthRules, "近 30 天重复触发最多的告警规则", monthRulesSQL, zone),
	//   read(briefMonthActions, "复盘改进措施跟踪", monthActionsSQL, zone),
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

// monthSQL returns the KPIs, the daily trend and the P1/P2 table. $1 is the site time zone.
//
// TODO(codex): 写成单条 SELECT jsonb_build_object(...)::text，形状：
//
//	{
//	  "window": {"start": period_start, "end": period_end},
//	  "incidents": n, "previous_incidents": n,                        -- incident_episodes.started_at 落在本期 / 上期的个数
//	  "recover_minutes": x|null, "previous_recover_minutes": x|null,  -- avg(ended_at − started_at)/60，只算 ended_at 非空的 episode，保留 1 位小数
//	  "detect_minutes": x|null, "previous_detect_minutes": x|null,    -- 见下「发现用时」
//	  "adoption_pct": x|null, "previous_adoption_pct": x|null,        -- 见下「AI 定位采纳率」
//	  "categories": [{"label": "MM-DD", "series": "P1".."P4", "value": n, "unit": "count"}, ...],
//	  "rows": [{"title","severity","service","duration_minutes","root_cause","postmortem","status"}, ...],
//	  "total": n
//	}
//
// 表与列（00001_baseline.sql）：
//   - incident_episodes(id, incident_id, started_at, ended_at)
//   - incidents(id, title, severity 'P1'..'P4', status, service, object, rule, started_at, resolved_at, closed_at)
//   - investigation_reports(id, incident_id, status, window_start, started_at, finished_at, root_cause, headline)
//     status ∈ queued/investigating/awaiting_review/confirmed/rejected/inconclusive/failed/skipped
//   - postmortems(id, incident_id, status 'draft'|'confirmed', action_items jsonb)
//
// 发现用时 = 告警触发时刻 − 故障开始时刻：对本期每个 episode，取同一 incident 下 started_at >= episode.started_at
// 的第一份 finished_at 非空、status ∈ (awaiting_review, confirmed) 且 window_start 非空的调查报告；
// 若 window_start <= episode.started_at 且相差不超过 24 小时，样本 = (episode.started_at − window_start)/60；
// 其余 episode 不计入。均值保留 1 位小数，无样本 → null。（调查报告的 window_start 是调查认定的问题起点。）
//
// AI 定位采纳率 = 本期 finished_at 落在周期内、status ∈ (confirmed, rejected) 的调查报告中 confirmed 的占比 × 100，
// 保留 1 位小数；分母为 0 → null。只看人工确认过的结论，未审阅的不算。
//
// categories：本期 30 天 × 4 个级别全部输出（没有事件的天也输出 value 0），按日期再按级别排序；
// 日期按 $1 时区的 to_char(day, 'MM-DD')，episode 归入其 started_at 所在的那一天，级别取 incidents.severity。
//
// rows：本期有 episode 的 P1/P2 incident（去重），按 severity、started_at 排序，最多 20 行，total 为去重后的总数：
//   - title = incidents.title（left 160），severity，service = COALESCE(NULLIF(object, 空串), service)，
//   - duration_minutes = 该 incident 本期 episode 的 (COALESCE(ended_at, period_end) − started_at) 之和 / 60，取整，
//   - root_cause = 最新一份 finished_at 非空的调查报告 COALESCE(NULLIF(headline, 空串), root_cause)（left 160），没有就 null，
//   - postmortem = postmortems.status（'draft'|'confirmed'），没有复盘就 null，
//   - status = incidents.status。
const monthSQL = ``

// monthServicesSQL ranks services by incident count in the period. $1 is the site time zone.
//
// TODO(codex): {"window": {...}, "categories": [{"label": service, "value": n, "unit": "count"}, ...]}
// service = COALESCE(NULLIF(incidents.object, 空串), NULLIF(incidents.service, 空串))，两者都空的不计；
// 计数单位是本期 episode；按 value 降序、label 升序，最多 10 项。没有事件时 categories 为 []。
const monthServicesSQL = ``

// monthRulesSQL ranks alert rules by how often they fired in the period. $1 is the site time zone.
//
// TODO(codex): {"window": {...}, "categories": [{"label": rule, "value": n, "unit": "count"}, ...]}
// 表：incident_alert_cycles(incident_id, opened_at, trigger_count) JOIN incidents(rule)。
// value = 本期 opened_at 的告警周期的 sum(trigger_count)，按 incidents.rule 分组，rule 为空的不计；
// 按 value 降序、label 升序，最多 10 项。没有数据时 categories 为 []。
const monthRulesSQL = ``

// monthActionsSQL lists postmortem action items to follow up. $1 is the site time zone.
//
// TODO(codex): {"window": {...}, "rows": [{"text","owner","status","incident"}, ...], "total": n}
// 来源：postmortems.action_items（jsonb 数组，元素 {text, owner, status: 'open'|'done'}，见 postmortem/model.go ActionItem），
// 用 jsonb_array_elements 展开。范围 = 本期有 episode 的 incident 的复盘里的全部措施，加上更早复盘里仍为 open 的措施；
// incident = incidents.title（left 80），text left 200，owner 可为空串。
// 排序：open 在前，再按 postmortems.updated_at 降序；最多 20 行，total 为范围内总数。
// 复盘行动项目前没有期限字段（PR-F 才加 type/due），所以没有「期限」列，不要编造。
const monthActionsSQL = ``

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
