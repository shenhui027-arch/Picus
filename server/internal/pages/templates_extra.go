package pages

// extraTemplates are diagnosis presets built only from existing sources: one slow trace and the
// downstreams behind it, and one host whose CPU, memory, disk or IO is saturated.
func extraTemplates() []PageTemplate {
	topology := []SlotSource{{"get_topology", "topology"}, {"topology", "topology"}}
	logs := []SlotSource{{"query_logql", "lines"}, {"log_samples", "lines"}}
	return []PageTemplate{
		{
			Key: "trace-bottleneck-diagnosis", Version: 1, Title: "慢调用链与下游瓶颈分析", Category: TemplateCategoryAnalysis,
			Sections: []TemplateSection{
				{Number: "1", TitleKey: "doc.sections.traceAndTopology", BlockKeys: []string{"conclusion", "metrics", "trace", "topology"}},
				{Number: "2", TitleKey: "doc.sections.latencyHotspots", BlockKeys: []string{"hotspots", "latency"}},
				{Number: "3", TitleKey: "doc.sections.logEvidence", BlockKeys: []string{"logs"}},
				{Number: "4", TitleKey: "doc.sections.actions", BlockKeys: []string{"actions"}},
			},
			AssistantEligible: true,
			Entrypoints:       []string{"assistant", "alert_workflow"},
			Skills:            []string{"service-latency"},
			Notes:             "以一条慢调用链为主，分位延迟与基线用同一服务同一时窗；下游耗时用即时 topk 查询。",
			Slots: []TemplateSlot{
				optional("scope", "服务与时窗", platform("scope")),
				required("trace", "慢调用链", SlotSource{"get_trace", "spans"}),
				optional("p99", "P99 延迟", prom("value"), prom("series.last")),
				optional("baseline", "基线延迟", prom("value"), prom("series.last")),
				optional("topology", "调用拓扑", topology...),
				optional("hotspots", "下游或接口耗时", prom("vector.topk"), platform("items")),
				optional("latency", "延迟时序", prom("series")),
				optional("logs", "日志样本", logs...),
				optional("actions", "建议动作", platform("actions")),
			},
			Blocks: []TemplateBlock{
				{Key: "conclusion", Type: "callout", TitleKey: "blocks.defaultTitle.callout", Width: "full", Slots: []string{"trace"}, OptionalSlots: []string{"scope"}},
				{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", OptionalSlots: []string{"p99", "baseline", "scope"}},
				{Key: "trace", Type: "waterfall", TitleKey: "pages.panels.traceWaterfall", Width: "full", Slots: []string{"trace"}},
				{Key: "topology", Type: "topology", TitleKey: "pages.panels.callTopology", Width: "half", Slots: []string{"topology"}},
				{Key: "hotspots", Type: "ranking", TitleKey: "pages.panels.slowDownstreams", Width: "half", Slots: []string{"hotspots"}},
				{Key: "latency", Type: "chart", Kind: "line", TitleKey: "pages.panels.latencyTrend", Width: "full", Slots: []string{"latency"}},
				{Key: "logs", Type: "log_excerpt", TitleKey: "pages.panels.logSamples", Width: "full", Fold: true, Slots: []string{"logs"}},
				{Key: "actions", Type: "action_list", TitleKey: "blocks.defaultTitle.action_list", Width: "full", Slots: []string{"actions"}},
			},
			Cover: []string{"trace", "hotspots", "latency"},
		},
		{
			Key: "host-saturation-diagnosis", Version: 1, Title: "主机资源饱和诊断", Category: TemplateCategoryAnalysis,
			Sections: []TemplateSection{
				{Number: "1", TitleKey: "doc.sections.resourceWaterline", BlockKeys: []string{"conclusion", "metrics", "cpu", "memory", "disk", "io_net"}},
				{Number: "2", TitleKey: "doc.sections.restartRecords", BlockKeys: []string{"host", "restarts"}},
				{Number: "3", TitleKey: "doc.sections.logEvidence", BlockKeys: []string{"logs"}},
				{Number: "4", TitleKey: "doc.sections.actions", BlockKeys: []string{"actions"}},
			},
			AssistantEligible: true,
			Entrypoints:       []string{"assistant", "alert_workflow"},
			Skills:            []string{"host-load-memory", "disk-growth"},
			Notes:             "CPU、内存、IO 与网络用同一主机同一时窗的区间查询；磁盘用挂载点水位的即时 topk。",
			Slots: []TemplateSlot{
				optional("host", "主机", platform("identity")),
				required("cpu", "CPU 使用率时序", prom("series")),
				required("memory", "内存使用率时序", prom("series")),
				optional("disk", "挂载点水位", prom("vector.topk"), SlotSource{"brief_host_disk", "categories"}),
				optional("io_net", "磁盘 IO 或网络时序", prom("series")),
				optional("restarts", "重启及退出记录", SlotSource{"get_restarts", "events"}, platform("events")),
				optional("logs", "日志样本", logs...),
				optional("actions", "建议动作", platform("actions")),
			},
			Blocks: []TemplateBlock{
				{Key: "conclusion", Type: "callout", TitleKey: "blocks.defaultTitle.callout", Width: "full", Slots: []string{"cpu", "memory"}, OptionalSlots: []string{"host"}},
				{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", Slots: []string{"cpu", "memory"}, OptionalSlots: []string{"host"}},
				{Key: "cpu", Type: "chart", Kind: "line", TitleKey: "pages.panels.cpuTrend", Width: "half", Slots: []string{"cpu"}},
				{Key: "memory", Type: "chart", Kind: "line", TitleKey: "pages.panels.memoryTrend", Width: "half", Slots: []string{"memory"}},
				{Key: "disk", Type: "chart", Kind: "bar", TitleKey: "pages.panels.diskUsageTop", Unit: "%", Orientation: "horizontal", Width: "half", Slots: []string{"disk"}},
				{Key: "io_net", Type: "chart", Kind: "line", TitleKey: "pages.panels.ioNetTrend", Width: "half", Slots: []string{"io_net"}},
				{Key: "host", Type: "kv", TitleKey: "pages.panels.hostInfo", Width: "one-third", Slots: []string{"host"}},
				{Key: "restarts", Type: "timeline", TitleKey: "pages.panels.restartTimeline", Width: "two-thirds", Slots: []string{"restarts"}},
				{Key: "logs", Type: "log_excerpt", TitleKey: "pages.panels.logSamples", Width: "full", Fold: true, Slots: []string{"logs"}},
				{Key: "actions", Type: "action_list", TitleKey: "blocks.defaultTitle.action_list", Width: "full", Slots: []string{"actions"}},
			},
			Cover: []string{"metrics", "cpu", "memory", "disk"},
		},
	}
}
