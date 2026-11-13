package workflows

import "encoding/json"

// Template is an unsaved example. Its notify channel is deliberately unset; a person must pick
// a channel before saving it as an ordinary workflow. Templates never create database rows.
type Template struct {
	Key         string     `json:"key"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Definition  Definition `json:"definition"`
}

type exampleText struct {
	name, description   string
	steps               []string
	prompt, title, text string
	reason              string
}

// templates shares graph structure while all authored text is written separately for each
// language. Unknown or omitted languages use Simplified Chinese. Step and input ids are stable.
func templates(lang string) []Template {
	var words []exampleText
	switch lang {
	case "en":
		words = []exampleText{
			{
				name:        "P1 incident: collect evidence → AI analysis → notify",
				description: "Gather service details, recent incidents and knowledge base evidence, then send a candidate analysis.",
				steps:       []string{"Service overview", "Recent incidents", "Related knowledge", "Initial AI analysis", "Notify"},
				prompt: "Analyse this P1 incident: {{ trigger.incident }}\nService overview: {{ steps.service.output }}\nRecent incidents: {{ steps.incidents.output }}\nKnowledge base: {{ steps.knowledge.output }}\n" +
					"The incident list is only the latest page and has no service filter. Compare only entries whose service matches this incident. Briefly describe the facts, possible causes, missing data and suggested checks. Label the analysis as a candidate for human review.",
				title: "Initial analysis of P1 incident: {{ trigger.incident.title }}",
				text:  "{{ steps.analyze.output.text }}\n\nThis AI analysis is a candidate and needs human review.",
			},
			{
				name:        "Daily health digest",
				description: "Summarise device health and open incidents each day, then send a candidate digest for review.",
				steps:       []string{"Device health", "Open incidents", "AI health digest", "Digest is present", "Notify"},
				prompt:      "Using device health: {{ steps.devices.output }}\nand open incidents: {{ steps.incidents.output }}\nWrite a brief daily digest of devices and incidents that need attention. State any missing data and pagination limits. Present the digest as a candidate for human review.",
				title:       "Daily health digest",
				text:        "{{ steps.digest.output.text }}\n\nThis AI analysis is a candidate and needs human review.",
			},
			{
				name:        "Service restart: check first, then approve",
				description: "Check the device inventory and request a restart of a specific service. Execution requires approval.",
				steps:       []string{"Check device inventory", "Request restart approval", "Notify result"},
				title:       "Service restart approval result",
				text:        "Device {{ trigger.inputs.device_id }}, service {{ trigger.inputs.unit }}, result: {{ steps.restart.output.status }}.",
				reason:      "{{ trigger.by }} requested a restart of service {{ trigger.inputs.unit }} on device {{ trigger.inputs.device_id }} through a workflow. Check the device and service before deciding.",
			},
		}
	case "zh-TW":
		words = []exampleText{
			{
				name:        "P1 事件：蒐集證據 → AI 分析 → 通知",
				description: "蒐集服務、近期事件及知識庫的證據，產生初步分析後傳送通知。",
				steps:       []string{"服務概況", "近期事件", "相關知識", "AI 初步分析", "傳送通知"},
				prompt: "分析這起 P1 事件：{{ trigger.incident }}\n服務概況：{{ steps.service.output }}\n近期事件：{{ steps.incidents.output }}\n知識庫：{{ steps.knowledge.output }}\n" +
					"近期事件未依服務篩選，且僅包含最新一頁。請只比對 service 與本事件相同的項目。簡述已知事實、可能原因、缺少的資料及建議的查證步驟，並註明分析結果仍需人工確認。",
				title: "P1 事件初步分析：{{ trigger.incident.title }}",
				text:  "{{ steps.analyze.output.text }}\n\n以上為 AI 初步分析，仍需人工確認。",
			},
			{
				name:        "每日巡檢摘要",
				description: "每天彙整裝置健康狀態與尚未解除的事件，傳送待人工確認的巡檢摘要。",
				steps:       []string{"裝置健康狀態", "尚未解除的事件", "AI 巡檢摘要", "有摘要內容", "傳送通知"},
				prompt:      "根據裝置健康狀態：{{ steps.devices.output }}\n以及尚未解除的事件：{{ steps.incidents.output }}\n撰寫簡短的巡檢摘要，列出需要留意的裝置與事件。如實說明缺少的資料與分頁限制，並註明分析結果仍需人工確認。",
				title:       "每日巡檢摘要",
				text:        "{{ steps.digest.output.text }}\n\n以上為 AI 初步分析，仍需人工確認。",
			},
			{
				name:        "服務重新啟動：先查證，再核准",
				description: "核對裝置清單，申請重新啟動指定裝置上的服務，經核准後才執行。",
				steps:       []string{"核對裝置清單", "申請重新啟動", "通知執行結果"},
				title:       "服務重新啟動簽核結果",
				text:        "裝置 {{ trigger.inputs.device_id }}，服務 {{ trigger.inputs.unit }}，結果：{{ steps.restart.output.status }}。",
				reason:      "{{ trigger.by }} 透過工作流程申請重新啟動裝置 {{ trigger.inputs.device_id }} 上的服務 {{ trigger.inputs.unit }}；請簽核人員核對裝置與服務後再決定。",
			},
		}
	default:
		words = []exampleText{
			{
				name:        "P1 事件：收集证据 → AI 分析 → 通知",
				description: "收集服务、近期事件和知识库证据，生成候选分析后通知。",
				steps:       []string{"服务概览", "近期事件", "相关知识", "AI 初步分析", "通知"},
				prompt: "分析 P1 事件：{{ trigger.incident }}\n服务概览：{{ steps.service.output }}\n近期事件：{{ steps.incidents.output }}\n知识库：{{ steps.knowledge.output }}\n" +
					"近期事件没有按服务筛选，请只比对 service 与本事件相同的项，列表只是最近一页。简述事实、可能原因、缺失数据和建议的核对步骤；明确这是待人确认的候选。",
				title: "P1 事件初步分析：{{ trigger.incident.title }}",
				text:  "{{ steps.analyze.output.text }}\n\n以上为 AI 候选分析，需要人工确认。",
			},
			{
				name:        "每日巡查摘要",
				description: "每天汇总设备健康与进行中的事件，发送候选巡查摘要。",
				steps:       []string{"设备健康", "进行中事件", "AI 巡查摘要", "有摘要", "通知"},
				prompt:      "根据设备健康：{{ steps.devices.output }}\n以及进行中的事件：{{ steps.incidents.output }}\n生成简短巡查摘要，列出需要关注的设备与事件，数据缺失和分页限制要如实说明。分析为待人确认的候选。",
				title:       "每日巡查摘要",
				text:        "{{ steps.digest.output.text }}\n\n以上为 AI 候选分析，需要人工确认。",
			},
			{
				name:        "服务重启：先查后批",
				description: "核对设备清单，为指定设备和服务申请重启，批准后才执行。",
				steps:       []string{"核对设备清单", "申请重启", "通知执行结果"},
				title:       "服务重启审批结果",
				text:        "设备 {{ trigger.inputs.device_id }}，服务 {{ trigger.inputs.unit }}，结果：{{ steps.restart.output.status }}。",
				reason:      "{{ trigger.by }} 通过工作流申请重启设备 {{ trigger.inputs.device_id }} 的服务 {{ trigger.inputs.unit }}；请审批人核对设备与服务后决定。",
			},
		}
	}
	query := func(id, name, tool string, args map[string]any, x, y float64) Step {
		return Step{ID: id, Type: StepQuery, Name: name, Position: Position{X: x, Y: y}, Config: exampleConfig(QueryConfig{Tool: tool, Args: args})}
	}
	p1, daily, restart := words[0], words[1], words[2]
	return []Template{
		{Key: "p1-evidence", Name: p1.name, Description: p1.description, Definition: Definition{
			Trigger: Trigger{Type: TriggerIncident, Events: []string{"created", "reopened"}, Severities: []string{"P1"}, Position: Position{X: 0, Y: 120}},
			Steps: []Step{
				query("service", p1.steps[0], "get_service_overview", map[string]any{"service": "{{ trigger.incident.service }}"}, 260, 0),
				// The incident tool has no service filter; the prompt selects the matching service.
				query("incidents", p1.steps[1], "query_incidents", map[string]any{"limit": 100}, 260, 120),
				query("knowledge", p1.steps[2], "search_knowledge", map[string]any{"query": "{{ trigger.incident.title }}"}, 260, 240),
				{ID: "analyze", Type: StepAI, Name: p1.steps[3], Position: Position{X: 520, Y: 120}, Config: exampleConfig(AIConfig{Prompt: p1.prompt})},
				{ID: "notify", Type: StepNotify, Name: p1.steps[4], Position: Position{X: 780, Y: 120}, Config: exampleConfig(NotifyConfig{Title: p1.title, Text: p1.text})},
			},
			Edges: []Edge{
				{From: TriggerNode, To: "service"}, {From: TriggerNode, To: "incidents"}, {From: TriggerNode, To: "knowledge"},
				{From: "service", To: "analyze"}, {From: "incidents", To: "analyze"}, {From: "knowledge", To: "analyze"}, {From: "analyze", To: "notify"},
			},
		}},
		{Key: "daily-digest", Name: daily.name, Description: daily.description, Definition: Definition{
			Trigger: Trigger{Type: TriggerSchedule, IntervalMinutes: 1440, Position: Position{X: 0, Y: 60}},
			Steps: []Step{
				query("devices", daily.steps[0], "query_devices", map[string]any{}, 260, 0),
				query("incidents", daily.steps[1], "query_incidents", map[string]any{"status": []string{"firing"}, "limit": 100}, 260, 120),
				{ID: "digest", Type: StepAI, Name: daily.steps[2], Position: Position{X: 520, Y: 60}, Config: exampleConfig(AIConfig{Prompt: daily.prompt})},
				{ID: "has_text", Type: StepCondition, Name: daily.steps[3], Position: Position{X: 780, Y: 60}, Config: exampleConfig(ConditionConfig{Left: "{{ steps.digest.output.text }}", Op: OpNotEmpty})},
				{ID: "notify", Type: StepNotify, Name: daily.steps[4], Position: Position{X: 1040, Y: 60}, Config: exampleConfig(NotifyConfig{Title: daily.title, Text: daily.text})},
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
				{ID: "notify", Type: StepNotify, Name: restart.steps[2], Position: Position{X: 780, Y: 0}, Config: exampleConfig(NotifyConfig{Title: restart.title, Text: restart.text})},
			},
			Edges: []Edge{{From: TriggerNode, To: "devices"}, {From: "devices", To: "restart"}, {From: "restart", To: "notify"}},
		}},
	}
}

func exampleConfig(value any) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}
