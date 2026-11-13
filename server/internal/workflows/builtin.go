package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

// builtin is one example workflow shipped with the product.
type builtin struct {
	key, name, description string
	def                    Definition
}

// builtins are the three examples. They are created disabled and are ordinary workflows afterwards:
// people may edit them (a new version) but not delete them. Positions lay the graph out left to
// right, 260 apart horizontally and 120 apart vertically for parallel steps.
//
//  1. key "p1-evidence": 「P1 事件：收集证据 → AI 分析 → 通知」. Trigger: incident, events created
//     and reopened, severities P1. Steps: get_service_overview (service = trigger.incident.service),
//     query_incidents (the recent incidents of that service), search_knowledge (query =
//     trigger.incident.title) in parallel -> ai (prompt quoting the incident and the three
//     summaries / data) -> notify (channel 0; title "P1 事件初步分析：{{ trigger.incident.title }}",
//     text = the ai text plus a line that it is an AI candidate to be confirmed).
//  2. key "daily-digest": 「每日巡查摘要」. Trigger: schedule, 1440 minutes. Steps: query_devices and
//     query_incidents (status firing) in parallel -> ai (a short digest of device health and open
//     incidents) -> condition (the ai text not_empty) -true-> notify (channel 0).
//  3. key "restart-with-approval": 「服务重启：先查后批」. Trigger: manual, inputs device_id, unit.
//     Steps: query_logql (recent error lines of the unit; a query that works without knowing the
//     labels of the site is not possible, so use query_devices filtered to the device instead when
//     the tool's arguments allow it) -> propose (the catalog's service restart action, device_id
//     "{{ trigger.inputs.device_id }}", its unit parameter "{{ trigger.inputs.unit }}", a reason
//     naming who asked) -> notify (channel 0; the outcome: steps.<propose>.output.status).
//
// Use only argument names the tools really take (read agenttools) and the real action id and
// parameter name (read actioncatalog). Every builtin must pass Validate with those tools and no
// channels.
func builtins() []builtin {
	query := func(id, name, tool string, args map[string]any, x, y float64) Step {
		return Step{ID: id, Type: StepQuery, Name: name, Position: Position{X: x, Y: y}, Config: builtinConfig(QueryConfig{Tool: tool, Args: args})}
	}
	p1 := Definition{
		Trigger: Trigger{Type: TriggerIncident, Events: []string{"created", "reopened"}, Severities: []string{"P1"}, Position: Position{X: 0, Y: 120}},
		Steps: []Step{
			query("service", "服务概览", "get_service_overview", map[string]any{"service": "{{ trigger.incident.service }}"}, 260, 0),
			// The incident tool has no service filter; the analysis selects that service from the returned page.
			query("incidents", "近期事件", "query_incidents", map[string]any{"limit": 100}, 260, 120),
			query("knowledge", "相关知识", "search_knowledge", map[string]any{"query": "{{ trigger.incident.title }}"}, 260, 240),
			{ID: "analyze", Type: StepAI, Name: "AI 初步分析", Position: Position{X: 520, Y: 120}, Config: builtinConfig(AIConfig{Prompt: "分析 P1 事件：{{ trigger.incident }}\n服务概览：{{ steps.service.output }}\n近期事件：{{ steps.incidents.output }}\n知识库：{{ steps.knowledge.output }}\n" +
				"近期事件没有按服务筛选，请只比对 service 与本事件相同的项，列表只是最近一页。简述事实、可能原因、缺失数据和建议的核对步骤；明确这是待人确认的候选。"})},
			{ID: "notify", Type: StepNotify, Name: "通知", Position: Position{X: 780, Y: 120}, Config: builtinConfig(NotifyConfig{ChannelID: 0,
				Title: "P1 事件初步分析：{{ trigger.incident.title }}", Text: "{{ steps.analyze.output.text }}\n\n以上为 AI 候选分析，需要人工确认。"})},
		},
		Edges: []Edge{
			{From: TriggerNode, To: "service"}, {From: TriggerNode, To: "incidents"}, {From: TriggerNode, To: "knowledge"},
			{From: "service", To: "analyze"}, {From: "incidents", To: "analyze"}, {From: "knowledge", To: "analyze"}, {From: "analyze", To: "notify"},
		},
	}
	daily := Definition{
		Trigger: Trigger{Type: TriggerSchedule, IntervalMinutes: 1440, Position: Position{X: 0, Y: 60}},
		Steps: []Step{
			query("devices", "设备健康", "query_devices", map[string]any{}, 260, 0),
			query("incidents", "进行中事件", "query_incidents", map[string]any{"status": []string{"firing"}, "limit": 100}, 260, 120),
			{ID: "digest", Type: StepAI, Name: "AI 巡查摘要", Position: Position{X: 520, Y: 60}, Config: builtinConfig(AIConfig{Prompt: "根据设备健康：{{ steps.devices.output }}\n以及进行中的事件：{{ steps.incidents.output }}\n生成简短巡查摘要，列出需要关注的设备与事件，数据缺失和分页限制要如实说明。分析为待人确认的候选。"})},
			{ID: "has_text", Type: StepCondition, Name: "有摘要", Position: Position{X: 780, Y: 60}, Config: builtinConfig(ConditionConfig{
				Left: "{{ steps.digest.output.text }}", Op: OpNotEmpty})},
			{ID: "notify", Type: StepNotify, Name: "通知", Position: Position{X: 1040, Y: 60}, Config: builtinConfig(NotifyConfig{
				ChannelID: 0, Title: "每日巡查摘要", Text: "{{ steps.digest.output.text }}\n\n以上为 AI 候选分析，需要人工确认。"})},
		},
		Edges: []Edge{{From: TriggerNode, To: "devices"}, {From: TriggerNode, To: "incidents"},
			{From: "devices", To: "digest"}, {From: "incidents", To: "digest"}, {From: "digest", To: "has_text"}, {From: "has_text", To: "notify", Branch: "true"}},
	}
	restart := Definition{
		Trigger: Trigger{Type: TriggerManual, Inputs: []string{"device_id", "unit"}, Position: Position{X: 0, Y: 0}},
		Steps: []Step{
			// Manual inputs are strings, while query_devices.id requires a JSON integer. Read the list without claiming an id filter.
			query("devices", "核对设备清单", "query_devices", map[string]any{}, 260, 0),
			{ID: "restart", Type: StepPropose, Name: "申请重启", Position: Position{X: 520, Y: 0}, Config: builtinConfig(ProposeConfig{
				Action: "service.restart", DeviceID: json.RawMessage(`"{{ trigger.inputs.device_id }}"`), Params: map[string]string{"unit": "{{ trigger.inputs.unit }}"},
				Reason: "{{ trigger.by }} 通过工作流申请重启设备 {{ trigger.inputs.device_id }} 的服务 {{ trigger.inputs.unit }}；请审批人核对设备与服务后决定。"})},
			{ID: "notify", Type: StepNotify, Name: "通知执行结果", Position: Position{X: 780, Y: 0}, Config: builtinConfig(NotifyConfig{
				ChannelID: 0, Title: "服务重启审批结果", Text: "设备 {{ trigger.inputs.device_id }}，服务 {{ trigger.inputs.unit }}，结果：{{ steps.restart.output.status }}。"})},
		},
		Edges: []Edge{{From: TriggerNode, To: "devices"}, {From: "devices", To: "restart"}, {From: "restart", To: "notify"}},
	}
	return []builtin{
		{key: "p1-evidence", name: "P1 事件：收集证据 → AI 分析 → 通知", description: "收集服务、近期事件和知识库证据，生成候选分析后通知。", def: p1},
		{key: "daily-digest", name: "每日巡查摘要", description: "每天汇总设备健康与进行中的事件，发送候选巡查摘要。", def: daily},
		{key: "restart-with-approval", name: "服务重启：先查后批", description: "核对设备清单，为指定设备和服务申请重启，批准后才执行。", def: restart},
	}
}

// Seed adds the built-in examples that are not there yet (by builtin_key), disabled, version 1,
// created_by "system". Call it at startup.
func (m *Module) Seed(ctx context.Context) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		for _, example := range builtins() {
			raw, err := normalizedDefinition(example.def)
			if err != nil {
				return fmt.Errorf("encode built-in workflow: %w", err)
			}
			var id int64
			err = tx.QueryRow(ctx, `INSERT INTO workflows (name, description, builtin_key, trigger_type, created_by, updated_by)
				VALUES ($1, $2, $3, $4, 'system', 'system') ON CONFLICT (builtin_key) WHERE builtin_key <> '' DO NOTHING RETURNING id`,
				example.name, example.description, example.key, example.def.Trigger.Type).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("seed workflow: %w", err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO workflow_versions (workflow_id, version, definition, created_by) VALUES ($1, 1, $2, 'system')`, id, raw); err != nil {
				return fmt.Errorf("seed workflow version: %w", err)
			}
			if err := auth.AuditDetailIn(ctx, tx, "system", "workflow.create", workflowTarget(id),
				map[string]any{"name": example.name, "version": 1, "builtin_key": example.key}); err != nil {
				return err
			}
		}
		return nil
	})
}

func builtinConfig(value any) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}
