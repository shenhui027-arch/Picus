package pages

// postmortemTemplate is the flagship incident report (报告体系重设计 §5.1): Picus drafts it from
// the postmortem, the investigation and what was done, and people confirm it. Section order is
// the reader's order of questions — how bad, what happened, why, what now.
//
//	① 影响        summary · metrics（持续时长 / 峰值 / 发现用时 / 恢复用时）· metric-1（-2、-3 拼接时跟在其后）· impact
//	② 时间线      timeline（阶段条 + 关键节点）
//	③ 根因        root_cause · topology · evidence
//	④ 已排除的假设 candidates · verification（gaps、process 也挂在这一节，前端放进附录 C、D）
//	⑤ 处置与恢复   disposal
//	⑥ 改进措施    action_items（措施 / 类型 / 负责人 / 期限 / 状态）
//	⑦ 经验        lessons
//
// metric-*, topology, evidence, candidates, verification, gaps and process are the investigation
// page's frozen blocks, spliced in by MergeInvestigation; the template lists one chart for them.
func postmortemTemplate() PageTemplate {
	return PageTemplate{
		Key: PostmortemTemplateKey, Version: 1, Title: "事件复盘报告", Category: TemplateCategoryIncident,
		Purpose: "事件恢复后由 Picus 起草、人工确认：影响、经过、根因、处置、改进与经验",
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.impact", BlockKeys: []string{"summary", "metrics", "metric-1", "impact"}},
			{Number: "2", TitleKey: "doc.sections.timeline", BlockKeys: []string{"timeline"}},
			{Number: "3", TitleKey: "doc.sections.rootCause", BlockKeys: []string{"root_cause", "topology", "evidence"}},
			{Number: "4", TitleKey: "doc.sections.ruledOut", BlockKeys: []string{"candidates", "verification", "gaps", "process"}},
			{Number: "5", TitleKey: "doc.sections.disposal", BlockKeys: []string{"disposal"}},
			{Number: "6", TitleKey: "doc.sections.improvements", BlockKeys: []string{"action_items"}},
			{Number: "7", TitleKey: "doc.sections.lessons", BlockKeys: []string{"lessons"}},
		},
		Entrypoints: []string{"postmortem"},
		Slots: []TemplateSlot{
			{Key: "postmortem", LabelKey: "pages.postmortemSlots.postmortem", Required: true, Sources: []SlotSource{{"postmortem", ""}}},
			{Key: "timeline", LabelKey: "pages.postmortemSlots.timeline", Required: true, Sources: []SlotSource{{"postmortem", "events"}}},
			{Key: "actions", LabelKey: "pages.postmortemSlots.actions", Sources: []SlotSource{{"postmortem_actions", "rows"}}},
			{Key: "disposal", LabelKey: "pages.postmortemSlots.disposal", Sources: []SlotSource{{"postmortem_disposal", "rows"}}},
			{Key: "metric", LabelKey: "pages.postmortemSlots.metric", Sources: []SlotSource{prom("series")}},
			{Key: "topology", LabelKey: "pages.postmortemSlots.topology", Sources: []SlotSource{{"get_topology", "topology"}, {"topology", "topology"}}},
			{Key: "evidence", LabelKey: "pages.postmortemSlots.evidence", Sources: []SlotSource{{"report", ""}}},
			{Key: "candidates", LabelKey: "pages.postmortemSlots.candidates", Sources: []SlotSource{{"get_rca_candidates", "candidates"}}},
			{Key: "verification", LabelKey: "pages.postmortemSlots.verification", Sources: []SlotSource{{"report", ""}}},
			{Key: "gaps", LabelKey: "pages.postmortemSlots.gaps", Sources: []SlotSource{{"report", ""}}},
			{Key: "process", LabelKey: "pages.postmortemSlots.process", Sources: []SlotSource{{"report", ""}}},
		},
		Blocks: []TemplateBlock{
			{Key: "summary", Type: "callout", TitleKey: "pages.postmortem.summary", Width: "full", Slots: []string{"postmortem"}},
			{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", Slots: []string{"postmortem"}},
			{Key: "metric-1", Type: "chart", Kind: "line", TitleKey: "pages.panels.metricTrend", Width: "full", Slots: []string{"metric"}},
			{Key: "impact", Type: "kv", TitleKey: "pages.panels.impactScope", Width: "one-third", Slots: []string{"postmortem"}},
			{Key: "timeline", Type: "timeline", TitleKey: "pages.panels.incidentTimeline", Width: "full", Slots: []string{"timeline"}},
			{Key: "root_cause", Type: "text", TitleKey: "pages.postmortem.rootCause", Width: "two-thirds", Slots: []string{"postmortem"}},
			{Key: "topology", Type: "topology", TitleKey: "pages.panels.impactTopology", Width: "two-thirds", Slots: []string{"topology"}},
			{Key: "evidence", Type: "evidence", TitleKey: "blocks.defaultTitle.evidence", Width: "full", Fold: true, Slots: []string{"evidence"}},
			{Key: "candidates", Type: "ranking", TitleKey: "pages.panels.rootCauseCandidates", Width: "two-thirds", Slots: []string{"candidates"}},
			{Key: "verification", Type: "checklist", TitleKey: "pages.report.refutation_checks", Width: "one-third", Slots: []string{"verification"}},
			{Key: "disposal", Type: "table", Width: "full", TitleKey: "pages.postmortem.disposal",
				Columns: []string{"at", "kind", "title", "object", "status", "finished_at"}, Slots: []string{"disposal"}},
			{Key: "action_items", Type: "table", Width: "full", TitleKey: "pages.postmortem.actionItems",
				Columns: []string{"text", "type", "owner", "due", "status"}, Slots: []string{"actions"}},
			{Key: "lessons", Type: "text", TitleKey: "pages.postmortem.lessons", Width: "full", Slots: []string{"postmortem"}},
			{Key: "gaps", Type: "checklist", TitleKey: "pages.panels.evidenceGaps", Width: "full", Fold: true, Slots: []string{"gaps"}},
			{Key: "process", Type: "stats", TitleKey: "pages.panels.investigationProcess", Width: "full", Fold: true, Slots: []string{"process"}},
		},
		Cover: []string{"metrics", "timeline", "action_items"},
	}
}
