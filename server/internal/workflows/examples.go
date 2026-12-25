package workflows

import (
	"encoding/json"

	"picus/internal/pages"
)

// Template is an unsaved example. Its notify channel is deliberately unset; a person must pick
// a channel before saving it as an ordinary workflow. Templates never create database rows.
type Template struct {
	Key         string     `json:"key"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Definition  Definition `json:"definition"`
	CanEnable   bool       `json:"can_enable,omitempty"`
}

type exampleText struct {
	name, description   string
	steps               []string
	prompt, title, text string
	reason              string
}

// templates shares graph structure while all authored text is written separately for each
// language. Unknown or omitted languages use Simplified Chinese. Step and input ids are stable.
// Prompts expand bounded snapshot fields or count summaries. The agent reads details on demand.
func templates(lang string) []Template {
	var words []exampleText
	switch lang {
	case "en":
		words = []exampleText{
			{
				name:        "P1 incident: collect evidence → AI analysis → notify",
				description: "Analyse a P1 incident and send a candidate assessment. Configure an investigation or chat model and select an enabled notification channel. For manual runs, select an incident.",
				steps:       []string{"Initial AI analysis", "Notify"},
				prompt: "Incident snapshot: ID {{ trigger.incident.id }}, severity {{ trigger.incident.severity }}, status {{ trigger.incident.status }}, first seen {{ trigger.incident.started_at }}, last seen {{ trigger.incident.last_seen_at }}, firing alerts {{ trigger.incident.firing_count }}.\n" +
					"Use query_incidents with this ID for the title, alert labels and relevant timeline entries. If details are unavailable, work from the snapshot. Only look up service evidence with read-only tools when there is an explicit service clue, such as a service label. A job label or a fallback service field alone is insufficient. Say when service evidence is missing. If needed, read up to 5 recent incidents and search_knowledge with limit=2 using the title or error text. Use only relevant fields and report the total, returned and omitted counts when available. Briefly describe facts, possible causes, missing evidence and suggested checks in English for human review.",
				title: "Initial analysis of incident #{{ trigger.incident.id }}",
				text:  "{{ steps.analyze.output.text }}\n\nThis AI analysis is a candidate and needs human review.",
			},
			{
				name:        "Daily health digest",
				description: "Summarise device health and open incidents each day. Configure an investigation or chat model, select an enabled notification channel, and enable the schedule after saving.",
				steps:       []string{"Device health", "Open incidents", "AI health digest", "Digest is present", "Notify"},
				prompt: "Device inventory counts: {{ steps.devices.output.summary }}\nOpen incident counts: {{ steps.incidents.output.summary }}\n" +
					"The prompt includes counts only. Device rows are omitted. The incident query sampled one page of up to 8 firing or acknowledged incidents. Report the total, returned and omitted counts where available. Use query_devices or query_incidents (status firing and acknowledged, limit 8) only as needed to name noteworthy devices or incidents. Keep their IDs, names or titles, status and latest report times. State any sampling limits or missing evidence. Write a short digest in English for human review.",
				title: "Daily health digest",
				text:  "{{ steps.digest.output.text }}\n\nThis AI analysis is a candidate and needs human review.",
			},
			{
				name:        "Service restart: check first, then approve",
				description: "Request approval to restart a service. Select an enabled notification channel and an online Edge device authorised for service.restart, and make sure another eligible user can approve the request.",
				steps:       []string{"Check device inventory", "Request restart approval", "Notify result"},
				title:       "Service restart result",
				text:        "Device {{ trigger.inputs.device_id }}, service {{ trigger.inputs.unit }}. Restart step status: {{ steps.restart.status }}. See the workflow run below for details.",
				reason:      "{{ trigger.by }} requested a restart of service {{ trigger.inputs.unit }} on device {{ trigger.inputs.device_id }} through a workflow. Check the device and service before deciding.",
			},
		}
	case "zh-TW":
		words = []exampleText{
			{
				name:        "P1 事件：蒐集證據 → AI 分析 → 通知",
				description: "分析 P1 事件並傳送待人工確認的結果。請先設定調查或聊天模型，並選擇已啟用的通知管道。手動執行時請選擇事件。",
				steps:       []string{"AI 初步分析", "傳送通知"},
				prompt: "事件快照：編號 {{ trigger.incident.id }}，等級 {{ trigger.incident.severity }}，狀態 {{ trigger.incident.status }}，首次發生 {{ trigger.incident.started_at }}，最近觸發 {{ trigger.incident.last_seen_at }}，仍在觸發的告警數 {{ trigger.incident.firing_count }}。\n" +
					"用 query_incidents 帶入此編號，讀取標題、告警標籤及相關時間線。明細讀不到時依據快照分析。只有出現 service 標籤等明確的服務線索時，才按需呼叫唯讀工具。job 標籤或從 job 帶入的 service 欄位本身不夠，查不到服務證據請如實說明。需要時查最多 5 筆近期事件，並用標題或錯誤訊息搜尋 search_knowledge（limit=2）。只用相關欄位，有數量時說明總數、已取筆數和省略筆數。用繁體中文簡述事實、可能原因、缺少的證據及查證步驟，供人工確認。",
				title: "事件 #{{ trigger.incident.id }} 初步分析",
				text:  "{{ steps.analyze.output.text }}\n\n以上為 AI 初步分析，仍需人工確認。",
			},
			{
				name:        "每日巡檢摘要",
				description: "每天彙整裝置健康狀態與尚未解除的事件。請先設定調查或聊天模型，選擇已啟用的通知管道，並在儲存後啟用排程。",
				steps:       []string{"裝置健康狀態", "尚未解除的事件", "AI 巡檢摘要", "有摘要內容", "傳送通知"},
				prompt: "裝置統計：{{ steps.devices.output.summary }}\n尚未解除的事件統計：{{ steps.incidents.output.summary }}\n" +
					"提示只帶入統計。裝置明細已省略，事件查詢只取一頁最多 8 筆觸發中或已認領的事件。有數量時列出總數、已取筆數與省略筆數。需要指出具體裝置或事件時，再用 query_devices 或 query_incidents（status 為 firing 和 acknowledged，limit=8），只取編號、名稱或標題、狀態和最近上報時間。寫明抽樣限制與缺少的證據，用繁體中文整理簡短摘要，供人工確認。",
				title: "每日巡檢摘要",
				text:  "{{ steps.digest.output.text }}\n\n以上為 AI 初步分析，仍需人工確認。",
			},
			{
				name:        "服務重新啟動：先查證，再核准",
				description: "申請核准後重新啟動服務。請選擇已啟用的通知管道和已授權 service.restart 的連線中 Edge 裝置，並確認有另一位具備資格的簽核人員。",
				steps:       []string{"核對裝置清單", "申請重新啟動", "通知執行結果"},
				title:       "服務重新啟動結果",
				text:        "裝置 {{ trigger.inputs.device_id }}，服務 {{ trigger.inputs.unit }}，重新啟動步驟狀態為 {{ steps.restart.status }}。詳細原因請查看下方的執行紀錄。",
				reason:      "{{ trigger.by }} 透過工作流程申請重新啟動裝置 {{ trigger.inputs.device_id }} 上的服務 {{ trigger.inputs.unit }}；請簽核人員核對裝置與服務後再決定。",
			},
		}
	default:
		words = []exampleText{
			{
				name:        "P1 事件：收集证据 → AI 分析 → 通知",
				description: "分析 P1 事件并发送候选结论。请先配置调查或聊天模型，选择一个已启用的通知渠道。手动运行时请选择事件。",
				steps:       []string{"AI 初步分析", "通知"},
				prompt: "事件快照：编号 {{ trigger.incident.id }}，级别 {{ trigger.incident.severity }}，状态 {{ trigger.incident.status }}，首次发生 {{ trigger.incident.started_at }}，最近触发 {{ trigger.incident.last_seen_at }}，触发中的告警数 {{ trigger.incident.firing_count }}。\n" +
					"用 query_incidents 按此编号查看标题、告警标签和相关时间线。明细取不到时依据快照分析。确认有 service 标签等明确服务线索后，再按需调用只读工具。job 标签或从 job 回退得到的 service 字段本身不够，查不到就写明缺少服务证据。需要时查看最多 5 条近期事件，并用标题或错误信息调用 search_knowledge（limit=2）。只用相关字段，有计数时说明总数、已取条数和省略条数。用简体中文简述事实、可能原因、缺失证据和核对步骤，供人工确认。",
				title: "事件 #{{ trigger.incident.id }} 初步分析",
				text:  "{{ steps.analyze.output.text }}\n\n以上为 AI 候选分析，需要人工确认。",
			},
			{
				name:        "每日巡查摘要",
				description: "每天汇总设备健康与未恢复事件。请先配置调查或聊天模型，选择一个已启用的通知渠道，保存后启用定时触发。",
				steps:       []string{"设备健康", "进行中事件", "AI 巡查摘要", "有摘要", "通知"},
				prompt: "设备统计：{{ steps.devices.output.summary }}\n未恢复事件统计：{{ steps.incidents.output.summary }}\n" +
					"提示只带入统计。设备明细已省略，事件查询只取一页最多 8 条进行中或已认领的事件。有计数时列出总数、已取条数和省略条数。需要指出具体设备或事件时，再用 query_devices 或 query_incidents（status 为 firing 和 acknowledged，limit=8），只取编号、名称或标题、状态和最近上报时间。写明抽样限制和缺失证据，用简体中文生成简短摘要，供人工确认。",
				title: "每日巡查摘要",
				text:  "{{ steps.digest.output.text }}\n\n以上为 AI 候选分析，需要人工确认。",
			},
			{
				name:        "服务重启：先查后批",
				description: "申请审批后重启服务。请选择已启用的通知渠道和已授权 service.restart 的在线 Edge 设备，并确认有另一位符合条件的审批人。",
				steps:       []string{"核对设备清单", "申请重启", "通知执行结果"},
				title:       "服务重启结果",
				text:        "设备 {{ trigger.inputs.device_id }}，服务 {{ trigger.inputs.unit }}，重启步骤状态为 {{ steps.restart.status }}。具体原因请查看下方的运行记录。",
				reason:      "{{ trigger.by }} 通过工作流申请重启设备 {{ trigger.inputs.device_id }} 的服务 {{ trigger.inputs.unit }}；请审批人核对设备与服务后决定。",
			},
		}
	}
	query := func(id, name, tool string, args map[string]any, x, y float64) Step {
		return Step{ID: id, Type: StepQuery, Name: name, Position: Position{X: x, Y: y}, Config: exampleConfig(QueryConfig{Tool: tool, Args: args})}
	}
	queryRetry := &RetryPolicy{MaxAttempts: 2, BackoffSeconds: 5}
	notifyRetry := &RetryPolicy{MaxAttempts: 2, BackoffSeconds: 10}
	p1, daily, restart := words[0], words[1], words[2]
	examples := []Template{
		{Key: "p1-evidence", Name: p1.name, Description: p1.description, Definition: Definition{
			Trigger: Trigger{Type: TriggerIncident, Events: []string{"created", "reopened"}, Severities: []string{"P1"}, Position: Position{X: 0, Y: 120}},
			Steps: []Step{
				{ID: "analyze", Type: StepAI, Name: p1.steps[0], Position: Position{X: 260, Y: 120}, Config: exampleConfig(AIConfig{Prompt: p1.prompt})},
				{ID: "notify", Type: StepNotify, Name: p1.steps[1], Retry: notifyRetry, Position: Position{X: 520, Y: 120}, Config: exampleConfig(NotifyConfig{Title: p1.title, Text: p1.text})},
			},
			Edges: []Edge{{From: TriggerNode, To: "analyze"}, {From: "analyze", To: "notify"}},
		}},
		{Key: "daily-digest", Name: daily.name, Description: daily.description, Definition: Definition{
			Trigger: Trigger{Type: TriggerSchedule, Cron: "0 9 * * *", Timezone: "Asia/Shanghai", Position: Position{X: 0, Y: 60}},
			Steps: []Step{
				func() Step {
					s := query("devices", daily.steps[0], "query_devices", map[string]any{}, 260, 0)
					s.Retry = queryRetry
					return s
				}(),
				func() Step {
					s := query("incidents", daily.steps[1], "query_incidents", map[string]any{"status": []string{"firing", "acknowledged"}, "limit": 8}, 260, 120)
					s.Retry = queryRetry
					return s
				}(),
				{ID: "digest", Type: StepAI, Name: daily.steps[2], Position: Position{X: 520, Y: 60}, Config: exampleConfig(AIConfig{Prompt: daily.prompt})},
				{ID: "has_text", Type: StepCondition, Name: daily.steps[3], Position: Position{X: 780, Y: 60}, Config: exampleConfig(ConditionConfig{Left: "{{ steps.digest.output.text }}", Op: OpNotEmpty})},
				{ID: "notify", Type: StepNotify, Name: daily.steps[4], Retry: notifyRetry, Position: Position{X: 1040, Y: 60}, Config: exampleConfig(NotifyConfig{Title: daily.title, Text: daily.text})},
			},
			Edges: []Edge{{From: TriggerNode, To: "devices"}, {From: TriggerNode, To: "incidents"},
				{From: "devices", To: "digest"}, {From: "incidents", To: "digest"}, {From: "digest", To: "has_text"}, {From: "has_text", To: "notify", Branch: "true"}},
		}},
		{Key: "restart-with-approval", Name: restart.name, Description: restart.description, Definition: Definition{
			Trigger: Trigger{Type: TriggerManual, Inputs: []string{"device_id", "unit"}},
			Steps: []Step{
				// Manual inputs are strings; the inventory tool requires an integer id, so read its list.
				query("devices", restart.steps[0], "query_devices", map[string]any{}, 260, 0),
				{ID: "restart", Type: StepPropose, Name: restart.steps[1], Position: Position{X: 520, Y: 0}, Config: exampleConfig(ProposeConfig{
					Action: "service.restart", DeviceID: json.RawMessage(`"{{ trigger.inputs.device_id }}"`), Params: map[string]string{"unit": "{{ trigger.inputs.unit }}"}, Reason: restart.reason})},
				{ID: "notify", Type: StepNotify, Name: restart.steps[2], JoinMode: JoinModeAny, Position: Position{X: 780, Y: 0}, Config: exampleConfig(NotifyConfig{Title: restart.title, Text: restart.text})},
			},
			Edges: []Edge{{From: TriggerNode, To: "devices"}, {From: "devices", To: "restart"}, {From: "restart", To: "notify"}, {From: TriggerNode, To: "notify"}},
		}},
	}
	return append(examples, briefTemplates(lang)...)
}

// Keep the observed and projected waterlines on the same percent scale. Selectors
// distinguish hosts and service processes that report the same OpenTelemetry metric names.
const hostDisk = `(100 * sum by (host_name, mountpoint) (system_filesystem_usage_bytes{host_name!="",service_name="",state="used"})
	/ sum by (host_name, mountpoint) (system_filesystem_usage_bytes{host_name!="",service_name="",state=~"used|free"}))
	or (100 * (1 - node_filesystem_avail_bytes{fstype!~"tmpfs|overlay|squashfs|ramfs|nsfs|devtmpfs|autofs"}
	/ node_filesystem_size_bytes{fstype!~"tmpfs|overlay|squashfs|ramfs|nsfs|devtmpfs|autofs"}))`
const serviceMemory = `100 * sum by (service_name, service_namespace, deployment_environment) (system_memory_usage_bytes{service_name!="",state="used"})
	/ sum by (service_name, service_namespace, deployment_environment) (system_memory_usage_bytes{service_name!="",state=~"used|free|buffered|cached"})`

func briefTemplates(lang string) []Template {
	// Give the workflow its own name while keeping the report step and template titles.
	dailyName := "每日基础设施健康简报"
	names := [4]string{"每日健康简报", "容量周报", "安全周报", "运行月报"}
	descriptions := [4]string{"告警、事件、服务健康、主机磁盘和待审批", "主机与服务水位趋势、Top 10 和 14 日预测", "严重和高危主机发现与本周处置进度", "近 30 天事件数、发现与恢复用时、问题分布和改进措施"}
	labels := map[string]string{"activity": "告警、事件与审批", "services": "服务健康", "waterline": "主机磁盘水位",
		"hosts": "主机磁盘趋势", "service_memory": "服务内存趋势", "peak": "最高水位趋势", "top": "当前水位 Top 10", "forecast": "14 日水位预测", "security": "高危发现与处置",
		"month": "事件与用时", "month_services": "按服务的事件", "month_rules": "告警规则排行", "month_actions": "改进措施"}
	switch lang {
	case "en":
		dailyName = "Daily infrastructure health brief"
		names = [4]string{"Daily health brief", "Weekly capacity report", "Weekly security report", "Monthly operations review"}
		descriptions = [4]string{"Alerts, incidents, service health, host disks and pending approvals", "Host and service utilization, top 10 and a 14-day forecast", "Critical and high host findings and this week's remediation", "Incidents, detection and recovery times, hotspots and follow-up actions over 30 days"}
		labels = map[string]string{"activity": "Alerts, incidents and approvals", "services": "Service health", "waterline": "Host disk utilization",
			"hosts": "Host disk trend", "service_memory": "Service memory trend", "peak": "Peak utilization trend", "top": "Current top 10", "forecast": "14-day forecast", "security": "High-risk findings and remediation",
			"month": "Incidents and times", "month_services": "Incidents by service", "month_rules": "Alert rule ranking", "month_actions": "Follow-up actions"}
	case "zh-TW":
		dailyName = "每日基礎設施健康簡報"
		names = [4]string{"每日健康簡報", "容量週報", "安全週報", "運行月報"}
		descriptions = [4]string{"告警、事件、服務健康、主機磁碟和待審批", "主機與服務水位趨勢、Top 10 和 14 日預測", "嚴重和高危主機發現與本週處置進度", "近 30 天事件數、發現與恢復用時、問題分布和改進措施"}
		labels = map[string]string{"activity": "告警、事件與審批", "services": "服務健康", "waterline": "主機磁碟水位",
			"hosts": "主機磁碟趨勢", "service_memory": "服務記憶體趨勢", "peak": "最高水位趨勢", "top": "目前水位 Top 10", "forecast": "14 日水位預測", "security": "高危發現與處置",
			"month": "事件與用時", "month_services": "依服務的事件", "month_rules": "告警規則排行", "month_actions": "改進措施"}
	}
	query := func(id, tool string, args map[string]any) Step {
		return Step{
			ID:     id,
			Name:   labels[id],
			Type:   StepQuery,
			Retry:  &RetryPolicy{MaxAttempts: 2, BackoffSeconds: 5},
			Config: exampleConfig(QueryConfig{Tool: tool, Args: args}),
		}
	}
	prom := func(id, expr string, instant bool) Step {
		// Arithmetic strips the metric name. Label the resulting percent series so the
		// chart resolver keeps the output unit instead of inferring bytes from its inputs.
		promQL := `label_replace((` + expr + `), "__name__", "picus_waterline_pct", "__name__", ".*")`
		args := map[string]any{"instant": instant, "query": promQL}
		if !instant {
			args["lookback_minutes"] = 10080
		}
		return query(id, "query_promql", args)
	}
	bind := func(step, pick string) pages.TemplateBinding {
		return pages.TemplateBinding{Ref: workflowStepRef + step, Pick: pick}
	}
	build := func(index, interval int, cronExpr, key string, queries []Step, bindings map[string]pages.TemplateBinding) Template {
		trigger := Trigger{Type: TriggerSchedule, Position: Position{Y: 60}}
		if cronExpr != "" {
			trigger.Cron = cronExpr
			trigger.Timezone = "Asia/Shanghai"
		} else {
			trigger.IntervalMinutes = interval
		}
		def := Definition{Trigger: trigger}
		for i, node := range queries {
			node.Position = Position{X: 260, Y: float64(i * 120)}
			def.Steps = append(def.Steps, node)
			def.Edges = append(def.Edges, Edge{From: TriggerNode, To: node.ID}, Edge{From: node.ID, To: "page"})
		}
		def.Steps = append(def.Steps, Step{ID: "page", Type: StepPage, Name: names[index], Position: Position{X: 520, Y: 60},
			Config: exampleConfig(PageConfig{TemplateKey: key, Bindings: bindings})})
		return Template{Key: key, Name: names[index], Description: descriptions[index], Definition: def, CanEnable: true}
	}
	combined := "(" + hostDisk + ") or (" + serviceMemory + ")"
	// Require at least two half-day observations, as predict_linear does, and keep the
	// projection visibly separate from measured utilization. Values above 100% show risk.
	forecast := "clamp_min(predict_linear((" + combined + ")[7d:12h], 14 * 86400), 0)"
	presets := []Template{
		build(0, 0, "0 8 * * *", "daily-health-brief", []Step{
			query("activity", briefActivity, map[string]any{}), query("services", "get_service_overview", map[string]any{}),
			query("waterline", briefHostDisk, map[string]any{}),
		}, map[string]pages.TemplateBinding{"alerts": bind("activity", "alerts"), "active_incidents": bind("activity", "active_incidents"),
			"approvals": bind("activity", "approvals"), "incidents": bind("activity", "categories"), "services": bind("services", "rows"), "waterline": bind("waterline", "categories")}),
		build(1, 10080, "", "capacity-forecast", []Step{
			prom("hosts", "topk(4, ("+hostDisk+"))", false), prom("service_memory", "topk(4, ("+serviceMemory+"))", false),
			prom("top", "topk(10, ("+combined+"))", true), prom("forecast", "topk(10, "+forecast+")", true),
			// A gauge needs one series. Reuse its history for the capacity trend.
			prom("peak", "max("+combined+")", false),
		}, map[string]pages.TemplateBinding{"hosts": bind("hosts", "series"), "services": bind("service_memory", "series"),
			"top": bind("top", "vector.topk"), "forecast": bind("forecast", "vector.topk"),
			"waterline": bind("peak", "series.last"), "trend": bind("peak", "series")}),
		build(2, 10080, "", "security-posture", []Step{query("security", briefSecurity, map[string]any{})},
			map[string]pages.TemplateBinding{"critical": bind("security", "critical"), "high": bind("security", "high"),
				"fixed": bind("security", "fixed"), "scanned": bind("security", "scanned"), "progress": bind("security", "categories"), "findings": bind("security", "rows")}),
	}
	presets[0].Name = dailyName
	if monthlyPresetReady {
		// 运行月报 (PR-H): every 30 days, covering the 30 days before the run (see brief_queries.go).
		presets = append(presets, build(3, monthlyInterval, "", "monthly-ops-review", []Step{
			query("month", briefMonth, map[string]any{}), query("month_services", briefMonthServices, map[string]any{}),
			query("month_rules", briefMonthRules, map[string]any{}), query("month_actions", briefMonthActions, map[string]any{}),
		}, map[string]pages.TemplateBinding{"incidents": bind("month", "incidents"), "detect": bind("month", "detect_minutes"),
			"recover": bind("month", "recover_minutes"), "adoption": bind("month", "adoption_pct"), "trend": bind("month", "categories"),
			"compression": bind("month", "compression_ratio"), "previous_compression": bind("month", "previous_compression_ratio"),
			"services": bind("month_services", "categories"), "rules": bind("month_rules", "categories"),
			"major": bind("month", "rows"), "actions": bind("month_actions", "rows")}))
	}
	return presets
}

// monthlyInterval is the schedule of the monthly preset: 30 days, the workflow maximum.
const monthlyInterval = 30 * 1440

const monthlyPresetReady = true

func exampleConfig(value any) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}
