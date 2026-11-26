package pages

// Older coverage and forecast layouts can still be saved from retained version-1 pages.
var briefTemplatesV1 = []PageTemplate{
	{
		Key: "daily-health-brief", Version: 1, Title: "每日健康简报", Category: TemplateCategoryPeriodic,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.incidentTrend", BlockKeys: []string{"score", "metrics", "incidents"}},
			{Number: "2", TitleKey: "doc.sections.serviceHealth", BlockKeys: []string{"exceptions", "components"}},
		},
		Entrypoints: []string{"scheduled_workflow"},
		Slots: []TemplateSlot{
			required("health", "设备、K8s、服务与安全合格率", SlotSource{"health", "health"}),
			required("incidents", "近 7 日事件分布", platform("categories")),
			required("restarts", "24 小时重启数", SlotSource{"get_restarts", "count"}, platform("restart_count")),
			required("components", "组件检查", platform("checks")),
			optional("exceptions", "异常对象", platform("rows")),
		},
		Blocks: []TemplateBlock{
			{Key: "score", Type: "scorecard", Width: "one-third", Slots: []string{"health"}},
			{Key: "metrics", Type: "stats", Width: "two-thirds", Slots: []string{"health", "incidents", "restarts"}},
			{Key: "incidents", Type: "chart", Kind: "stacked_bar", Width: "two-thirds", Slots: []string{"incidents"}},
			{Key: "exceptions", Type: "table", Width: "one-third", Slots: []string{"exceptions"}},
			{Key: "components", Type: "checklist", Width: "full", Slots: []string{"components"}},
		},
		Cover: []string{"score", "metrics", "incidents", "exceptions"},
	},
	{
		Key: "capacity-forecast", Version: 1, Title: "容量周报与磁盘写满预测", Category: TemplateCategoryPeriodic,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.capacityRisks", BlockKeys: []string{"risk", "metrics", "mounts", "growth"}},
			{Number: "2", TitleKey: "doc.sections.capacityTrends", BlockKeys: []string{"forecast"}},
			{Number: "3", TitleKey: "doc.sections.actions", BlockKeys: []string{"actions"}},
		},
		Entrypoints: []string{"scheduled_workflow", "assistant"}, Skills: []string{"disk-growth"},
		Slots: []TemplateSlot{
			required("mounts", "挂载点水位", platform("rows")),
			required("growth", "近 7 日磁盘增速和剩余天数", platform("categories"), prom("vector.topk")),
			required("forecast", "14 日历史与预测", platform("series"), prom("series")),
			optional("resource_p95", "CPU 与内存 P95", platform("metrics")),
			optional("actions", "建议动作", platform("actions")),
		},
		Blocks: []TemplateBlock{
			{Key: "risk", Type: "callout", Width: "full", Slots: []string{"mounts", "growth", "forecast"}},
			{Key: "metrics", Type: "stats", Width: "full", Slots: []string{"mounts", "growth"}, OptionalSlots: []string{"resource_p95"}},
			{Key: "mounts", Type: "table", Width: "full", Slots: []string{"mounts", "growth"}},
			{Key: "forecast", Type: "chart", Kind: "line", Width: "two-thirds", Slots: []string{"forecast"}},
			{Key: "growth", Type: "chart", Kind: "bar", Width: "one-third", Slots: []string{"growth"}},
			{Key: "actions", Type: "action_list", Width: "full", Slots: []string{"actions"}},
		},
		Cover: []string{"metrics", "forecast", "mounts"},
	},
	{
		Key: "security-posture", Version: 1, Title: "主机安全态势与合规周报", Category: TemplateCategoryPeriodic,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.securityProgress", BlockKeys: []string{"score", "severity", "comparison", "categories"}},
			{Number: "2", TitleKey: "doc.sections.securityFindings", BlockKeys: []string{"findings"}},
			{Number: "3", TitleKey: "doc.sections.securityHosts", BlockKeys: []string{"hosts"}},
		},
		Entrypoints: []string{"security_scan", "scheduled_workflow"},
		Slots: []TemplateSlot{
			required("coverage", "扫描覆盖与基线检查", SlotSource{"security", "security"}),
			required("severity", "严重、高、中、低风险数", platform("metrics")),
			required("hosts", "主机和风险分类分布", platform("categories")),
			required("findings", "主机与分类明细", platform("rows")),
			optional("previous", "上周风险快照", platform("metrics")),
		},
		Blocks: []TemplateBlock{
			{Key: "score", Type: "scorecard", Width: "one-third", Slots: []string{"coverage"}},
			{Key: "severity", Type: "stats", Width: "two-thirds", Slots: []string{"severity"}},
			{Key: "comparison", Type: "comparison", Width: "full", Slots: []string{"severity", "previous"}},
			{Key: "hosts", Type: "chart", Kind: "stacked_bar", Width: "two-thirds", Slots: []string{"hosts"}},
			{Key: "categories", Type: "chart", Kind: "pie", Width: "one-third", Slots: []string{"hosts"}},
			{Key: "findings", Type: "table", Width: "full", Slots: []string{"findings"}},
		},
		Cover: []string{"severity", "hosts", "findings"},
	},
}
