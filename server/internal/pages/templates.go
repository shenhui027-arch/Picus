package pages

import (
	"cmp"
	"slices"
	"strings"
)

// PageTemplate declares the data and layout shared by the template library and publishers.
// Cover lists stable block keys in display order. Example marks a template preview.
type PageTemplate struct {
	Key               string          `json:"key"`
	Version           int             `json:"version"`
	Title             string          `json:"title"`
	Purpose           string          `json:"purpose,omitempty"`
	Notes             string          `json:"notes,omitempty"`
	Entrypoints       []string        `json:"entrypoints"`
	Skills            []string        `json:"skills"`
	Slots             []TemplateSlot  `json:"slots"`
	Blocks            []TemplateBlock `json:"blocks"`
	Cover             []string        `json:"cover"`
	Example           bool            `json:"example"`
	AssistantEligible bool            `json:"assistant_eligible,omitempty"`
	ObservationLayout bool            `json:"-"`
	// Category groups the library: TemplateCategory* (docs/设计/报告体系重设计.md §5.0).
	Category string `json:"category"`
	// Theme and LayoutPreset align visual rendering and Deck/Word/HTML export styling.
	Theme        string `json:"theme,omitempty"`
	LayoutPreset string `json:"layout_preset,omitempty"`
	// Sections maps block keys to numbered document sections; the front end builds the document from it.
	Sections []TemplateSection `json:"sections,omitempty"`
	// Hidden templates stay resolvable for saved pages but are not listed (data not wired yet).
	Hidden bool `json:"hidden,omitempty"`
}

// Template categories, in library order.
const (
	TemplateCategoryIncident = "incident"
	TemplateCategoryAnalysis = "analysis"
	TemplateCategoryPeriodic = "periodic"
	TemplateCategoryChart    = "chart" // chart cards: a titled figure, no cover or contents
)

// TemplateSection is one numbered section of the document version (§4.1, §5).
type TemplateSection struct {
	Number    string   `json:"number"`              // "1", "2"
	TitleKey  string   `json:"title_key,omitempty"` // i18n key of the fallback (noun) title
	Title     string   `json:"title,omitempty"`     // custom section title for Studio templates
	BlockKeys []string `json:"block_keys"`          // blocks in this section, in order
}

// mergedTemplateKeys maps keys merged away in §5.0 to the template that absorbed them. Saved
// personal templates referring to an old key are migrated once; published snapshots are untouched.
var mergedTemplateKeys = map[string]string{
	"service-error-spike":     "service-health",
	"latency-degradation":     "service-health",
	"error-latency-dual-axis": "service-health",
	"before-after":            "post-release-verify",
	"capacity-waterline":      "capacity-forecast",
}

// MigrateTemplateKey returns the current key for a possibly merged one.
func MigrateTemplateKey(key string) string {
	if to, ok := mergedTemplateKeys[key]; ok {
		return to
	}
	return key
}

type TemplateSlot struct {
	Key      string       `json:"key"`
	Label    string       `json:"label,omitempty"`
	LabelKey string       `json:"label_key,omitempty"`
	Required bool         `json:"required"`
	Sources  []SlotSource `json:"sources"`
}

func (t PageTemplate) titleKey() string { return "templates.titles." + t.Key }

func (t PageTemplate) defaultHeader() Header {
	if IsSavedTemplate(t.Key) {
		title := strings.Join(strings.Fields(t.Title), " ")
		if present(title) && short(title, headerTitleLimit) && !IsProtocolText(title) && safeMarkdown(title) {
			return Header{Title: title}
		}
		return Header{TitleKey: "templates.titles." + GeneralAnalysisKey}
	}
	return Header{TitleKey: t.titleKey()}
}

// A slot's source must match both Kind and Pick. An empty Pick binds the reference itself.
type SlotSource struct {
	Kind string `json:"kind"`
	Pick string `json:"pick"`
}

// Slots supply a block's main data. OptionalSlots enrich it without deciding whether it appears.
type TemplateBlock struct {
	Key           string   `json:"key"`
	Type          string   `json:"type"`
	Kind          string   `json:"kind,omitempty"`
	Title         string   `json:"title,omitempty"`
	TitleKey      string   `json:"title_key,omitempty"`
	Palette       string   `json:"palette,omitempty"`
	Orientation   string   `json:"orientation,omitempty"`
	Width         string   `json:"width"`
	Fold          bool     `json:"fold,omitempty"`
	Columns       []string `json:"columns,omitempty"`
	Unit          string   `json:"unit,omitempty"`
	Slots         []string `json:"slots"`
	OptionalSlots []string `json:"optional_slots,omitempty"`
}

type TemplateBinding struct {
	Ref  string `json:"ref"`
	Pick string `json:"pick"`
}

type TemplateLayout struct {
	Blocks  []TemplateBlock `json:"blocks"`
	Cover   []string        `json:"cover"`
	Missing []string        `json:"missing"`
}

// Bind validates references after the caller resolves their permissions. It returns the layout
// that the available bindings can populate. Only platform report projections may allow gaps
// in required slots; a supplied invalid binding is always an error.
func (t PageTemplate) Bind(bindings map[string]TemplateBinding, sources map[string]Source, allowRequiredGaps bool) (TemplateLayout, []Issue) {
	return t.bind(bindings, sources, allowRequiredGaps, false)
}

func (t PageTemplate) bind(bindings map[string]TemplateBinding, sources map[string]Source, allowRequiredGaps, conversion bool) (TemplateLayout, []Issue) {
	layout := TemplateLayout{Blocks: []TemplateBlock{}, Cover: []string{}, Missing: []string{}}
	var issues []Issue
	addIssue := func(at, code, hint string) {
		if len(issues) < 5 {
			issues = append(issues, Issue{At: "bindings." + at, Code: code, Hint: hint})
		}
	}
	known := make(map[string]bool, len(t.Slots))
	bound := make(map[string]bool, len(t.Slots))
	for _, slot := range t.Slots {
		known[slot.Key] = true
		label := cmp.Or(slot.Label, slot.Key)
		binding, ok := bindings[slot.Key]
		if !ok {
			layout.Missing = append(layout.Missing, slot.Key)
			if slot.Required && !conversion && !(allowRequiredGaps && (t.Key == "rca-investigation" || t.Key == "scheduled-inspection")) {
				addIssue(slot.Key, "template_slot_required", label)
			}
			continue
		}
		source, ok := sources[binding.Ref]
		switch {
		case !ok || binding.Ref == "":
			addIssue(slot.Key, "ref_not_found", label)
		case source.Expired:
			addIssue(slot.Key, "ref_expired", "query the source again")
		case source.Forbidden:
			addIssue(slot.Key, "ref_forbidden", "choose an authorized source")
		case !slices.ContainsFunc(slot.Sources, func(choice SlotSource) bool {
			return (choice.Kind == source.Kind || choice.Kind == "*") && choice.Pick == binding.Pick
		}):
			addIssue(slot.Key, "template_slot_mismatch", label)
		default:
			bound[slot.Key] = true
		}
	}
	var unknown []string
	for key := range bindings {
		if !known[key] {
			unknown = append(unknown, key)
		}
	}
	slices.Sort(unknown)
	for _, key := range unknown {
		addIssue(key, "template_slot_unknown", t.Key)
	}
	if len(issues) > 0 {
		return layout, issues
	}

	for _, block := range t.Blocks {
		if slices.ContainsFunc(block.Slots, func(key string) bool { return !bound[key] }) {
			continue
		}
		block.Slots = slices.Clone(block.Slots)
		block.OptionalSlots = slices.DeleteFunc(slices.Clone(block.OptionalSlots), func(key string) bool { return !bound[key] })
		layout.Blocks = append(layout.Blocks, block)
	}
	for _, key := range t.Cover {
		if slices.ContainsFunc(layout.Blocks, func(b TemplateBlock) bool { return b.Key == key }) {
			layout.Cover = append(layout.Cover, key)
		}
	}
	return layout, nil
}

// Templates returns copies so a caller can adapt a layout without mutating the registry.
func Templates() []PageTemplate {
	out := make([]PageTemplate, 0, len(pageTemplates))
	for _, category := range []string{TemplateCategoryIncident, TemplateCategoryAnalysis, TemplateCategoryPeriodic, TemplateCategoryChart} {
		for _, t := range pageTemplates {
			if t.Category == category && !t.Hidden && MigrateTemplateKey(t.Key) == t.Key {
				out = append(out, cloneTemplate(t))
			}
		}
	}
	return out
}

func Template(key string) (PageTemplate, bool) {
	return templateVersion(MigrateTemplateKey(key), 0)
}

func templateVersion(key string, version int) (PageTemplate, bool) {
	for _, t := range pageTemplates {
		if t.Key == key && (version == 0 || version == t.Version) {
			return cloneTemplate(t), true
		}
	}
	for _, t := range briefTemplatesV1 {
		if t.Key == key && t.Version == version {
			return cloneTemplate(t), true
		}
	}
	return PageTemplate{}, false
}

func cloneTemplate(t PageTemplate) PageTemplate {
	t.Entrypoints = slices.Clone(t.Entrypoints)
	t.Skills = append([]string{}, t.Skills...)
	t.Cover = slices.Clone(t.Cover)
	t.Slots = slices.Clone(t.Slots)
	for i := range t.Slots {
		t.Slots[i].Sources = slices.Clone(t.Slots[i].Sources)
	}
	t.Blocks = slices.Clone(t.Blocks)
	for i := range t.Blocks {
		t.Blocks[i].Slots = slices.Clone(t.Blocks[i].Slots)
		t.Blocks[i].OptionalSlots = slices.Clone(t.Blocks[i].OptionalSlots)
		t.Blocks[i].Columns = slices.Clone(t.Blocks[i].Columns)
	}
	t.Sections = slices.Clone(t.Sections)
	for i := range t.Sections {
		t.Sections[i].BlockKeys = slices.Clone(t.Sections[i].BlockKeys)
	}
	t.Example = true
	if t.Theme == "" {
		t.Theme = defaultTemplateTheme(t.Category)
	}
	if t.LayoutPreset == "" {
		t.LayoutPreset = defaultLayoutPreset(t.Category)
	}
	return t
}

func defaultTemplateTheme(category string) string {
	switch category {
	case TemplateCategoryIncident:
		return "editorial"
	case TemplateCategoryPeriodic:
		return "executive"
	case TemplateCategoryChart:
		return "compact"
	default:
		return "auto"
	}
}

func defaultLayoutPreset(category string) string {
	switch category {
	case TemplateCategoryIncident:
		return "editorial"
	case TemplateCategoryPeriodic:
		return "executive"
	case TemplateCategoryChart:
		return "compact"
	default:
		return "standard"
	}
}

func required(key, label string, sources ...SlotSource) TemplateSlot {
	return TemplateSlot{Key: key, Label: label, Required: true, Sources: sources}
}

func optional(key, label string, sources ...SlotSource) TemplateSlot {
	return TemplateSlot{Key: key, Label: label, Sources: sources}
}

func platform(pick string) SlotSource { return SlotSource{"platform", pick} }
func prom(pick string) SlotSource     { return SlotSource{"query_promql", pick} }

var pageTemplates = append(append(append(artifactTemplates(), postmortemTemplate()), []PageTemplate{
	{
		Key: "service-health", Version: 1, Title: "服务健康分析", Category: TemplateCategoryAnalysis,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.requestsErrorsLatency", BlockKeys: []string{"conclusion", "metrics", "quantiles", "qps", "signals", "error_rate"}},
			{Number: "2", TitleKey: "doc.sections.errorDistribution", BlockKeys: []string{"error_groups"}},
			{Number: "3", TitleKey: "doc.sections.latencyHotspots", BlockKeys: []string{"hotspots", "topology", "trace", "actions"}},
			{Number: "4", TitleKey: "doc.sections.latencyDistribution", BlockKeys: []string{"distribution"}},
			{Number: "5", TitleKey: "doc.sections.logEvidence", BlockKeys: []string{"logs"}},
		},
		AssistantEligible: true,
		Entrypoints:       []string{"assistant", "alert_workflow"},
		Skills:            []string{"service-error-rate", "service-latency"},
		Notes:             "分别绑定请求量、错误率和延迟。错误分组使用即时查询，延迟分布使用保留 le 标签的累计桶区间查询。",
		Slots: []TemplateSlot{
			optional("scope", "服务与时窗", platform("scope")),
			optional("qps", "QPS 时序", prom("series")),
			optional("error_rate", "错误率时序", prom("series"), platform("series")),
			optional("latency", "延迟时序", prom("series"), platform("series")),
			optional("p50", "P50 延迟", prom("value"), prom("series.last")),
			optional("p95", "P95 延迟", prom("value"), prom("series.last")),
			optional("p99", "P99 延迟", prom("value"), prom("series.last")),
			optional("baseline", "基线延迟", prom("value"), prom("series.last")),
			optional("error_groups", "状态码或下游分组", prom("vector.topk"), platform("categories")),
			optional("topology", "故障拓扑", SlotSource{"get_topology", "topology"}, SlotSource{"topology", "topology"}),
			optional("trace", "失败或慢调用链", SlotSource{"get_trace", "spans"}),
			optional("hotspots", "接口或下游耗时", prom("vector.topk"), platform("items")),
			optional("distribution", "延迟分布", prom("histogram"), platform("points")),
			optional("logs", "日志样本", SlotSource{"query_logql", "lines"}, SlotSource{"log_samples", "lines"}),
			optional("actions", "建议动作", platform("actions")),
		},
		Blocks: []TemplateBlock{
			{Key: "conclusion", Type: "callout", TitleKey: "blocks.defaultTitle.callout", Width: "full", Slots: []string{"error_rate"}, OptionalSlots: []string{"scope", "latency"}},
			{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", Slots: []string{"error_rate", "qps"}, OptionalSlots: []string{"scope", "error_groups"}},
			{Key: "quantiles", Type: "stats", TitleKey: "pages.panels.latencyQuantiles", Width: "full", OptionalSlots: []string{"p50", "p95", "p99", "baseline", "scope"}},
			{Key: "qps", Type: "chart", Kind: "line", Width: "full", TitleKey: "pages.slots.qps", Slots: []string{"qps"}},
			{Key: "signals", Type: "chart", Kind: "line", TitleKey: "templates.titles.error-latency-dual-axis", Palette: "signals", Width: "full", OptionalSlots: []string{"error_rate", "latency"}},
			// Fallback only: the draft drops it whenever signals already plots the same error-rate series.
			{Key: "error_rate", Type: "chart", Kind: "line", TitleKey: "pages.panels.errorRateTrend", Width: "full", Slots: []string{"error_rate"}},
			{Key: "error_groups", Type: "chart", Kind: "bar", TitleKey: "pages.panels.errorBreakdown", Width: "half", Slots: []string{"error_groups"}},
			{Key: "hotspots", Type: "ranking", TitleKey: "pages.panels.slowEndpoints", Width: "half", Slots: []string{"hotspots"}},
			{Key: "topology", Type: "topology", TitleKey: "pages.panels.callTopology", Width: "half", Slots: []string{"topology"}},
			{Key: "trace", Type: "waterfall", TitleKey: "pages.panels.slowTrace", Width: "half", Slots: []string{"trace"}},
			{Key: "distribution", Type: "chart", Kind: "heatmap", TitleKey: "pages.panels.latencyDistribution", Width: "full", Slots: []string{"distribution"}},
			{Key: "logs", Type: "log_excerpt", TitleKey: "pages.panels.logSamples", Width: "full", Fold: true, Slots: []string{"logs"}},
			{Key: "actions", Type: "action_list", TitleKey: "blocks.defaultTitle.action_list", Width: "full", Slots: []string{"actions"}},
		},
		Cover: []string{"signals", "error_rate", "qps", "metrics", "error_groups", "topology", "quantiles", "distribution", "trace"},
	},
	{
		Key: "rca-investigation", Version: 1, Title: "故障根因调查", Category: TemplateCategoryIncident,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.phenomenon", BlockKeys: []string{"conclusion", "metrics", "impact", "timeline"}},
			{Number: "2", TitleKey: "doc.sections.rootCause", BlockKeys: []string{"context", "topology", "evidence"}},
			{Number: "3", TitleKey: "doc.sections.ruledOut", BlockKeys: []string{"candidates", "verification", "gaps"}},
			{Number: "4", TitleKey: "doc.sections.actions", BlockKeys: []string{"actions", "process"}},
		},
		Entrypoints: []string{"investigation"},
		Slots: []TemplateSlot{
			required("conclusion", "调查结论与运行指标", SlotSource{"report", ""}),
			required("verification", "推翻核验", SlotSource{"report", ""}),
			required("evidence", "调查依据", SlotSource{"report", ""}),
			required("window", "事件时间窗", SlotSource{"incident", "events"}),
			optional("candidates", "根因候选及算法判定", SlotSource{"get_rca_candidates", "candidates"}),
			optional("topology", "影响拓扑", SlotSource{"get_topology", "topology"}, SlotSource{"topology", "topology"}),
			optional("impact", "影响对象", SlotSource{"report", "object"}),
			optional("context", "同期上下文", SlotSource{"report", ""}),
			optional("gaps", "盲区", SlotSource{"report", ""}),
		},
		Blocks: []TemplateBlock{
			{Key: "conclusion", Type: "callout", TitleKey: "blocks.defaultTitle.callout", Width: "full", Slots: []string{"conclusion"}},
			{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", Slots: []string{"conclusion"}},
			{Key: "candidates", Type: "ranking", TitleKey: "pages.panels.rootCauseCandidates", Width: "two-thirds", Slots: []string{"candidates"}},
			{Key: "timeline", Type: "timeline", TitleKey: "pages.panels.incidentTimeline", Width: "one-third", Slots: []string{"window"}, OptionalSlots: []string{"candidates"}},
			{Key: "topology", Type: "topology", TitleKey: "pages.panels.impactTopology", Width: "two-thirds", Slots: []string{"topology"}},
			{Key: "impact", Type: "kv", TitleKey: "pages.panels.impactScope", Width: "one-third", Slots: []string{"impact"}},
			{Key: "verification", Type: "checklist", TitleKey: "pages.report.refutation_checks", Width: "full", Slots: []string{"verification"}},
			{Key: "evidence", Type: "evidence", TitleKey: "blocks.defaultTitle.evidence", Width: "full", Slots: []string{"evidence"}},
			{Key: "context", Type: "text", TitleKey: "pages.report.conclusion_details", Width: "two-thirds", Fold: true, Slots: []string{"context"}},
			{Key: "gaps", Type: "checklist", TitleKey: "pages.panels.evidenceGaps", Width: "one-third", Fold: true, Slots: []string{"gaps"}},
			{Key: "actions", Type: "action_list", TitleKey: "blocks.defaultTitle.action_list", Width: "full", Slots: []string{"conclusion"}},
			{Key: "process", Type: "stats", TitleKey: "pages.panels.investigationProcess", Width: "full", Fold: true, Slots: []string{"conclusion"}},
		},
		Cover: []string{"metrics", "candidates", "timeline"},
	},
	{
		Key: "service-error-spike", Version: 1, Title: "服务错误率突增诊断", Category: TemplateCategoryAnalysis,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.requestsErrorsLatency", BlockKeys: []string{"conclusion", "metrics", "error_rate"}},
			{Number: "2", TitleKey: "doc.sections.errorDistribution", BlockKeys: []string{"error_groups"}},
			{Number: "3", TitleKey: "doc.sections.traceAndTopology", BlockKeys: []string{"topology", "trace"}},
			{Number: "4", TitleKey: "doc.sections.logEvidence", BlockKeys: []string{"logs"}},
		},
		AssistantEligible: true,
		Entrypoints:       []string{"assistant", "alert_workflow"}, Skills: []string{"service-error-rate"},
		Notes: "分别查询错误率、总请求速率和错误分组。分组使用按状态码或下游聚合的即时查询。",
		Slots: []TemplateSlot{
			optional("scope", "服务与故障窗", platform("scope")),
			required("error_rate", "错误率时序", prom("series")),
			required("qps", "QPS 时序", prom("series")),
			required("error_groups", "状态码或下游分组", prom("vector.topk"), platform("categories")),
			optional("topology", "故障拓扑", SlotSource{"get_topology", "topology"}, SlotSource{"topology", "topology"}),
			optional("trace", "失败调用链", SlotSource{"get_trace", "spans"}),
			optional("logs", "日志样本", SlotSource{"query_logql", "lines"}, SlotSource{"log_samples", "lines"}),
		},
		Blocks: []TemplateBlock{
			{Key: "conclusion", Type: "callout", Width: "full", Slots: []string{"error_rate"}, OptionalSlots: []string{"scope"}},
			{Key: "metrics", Type: "stats", Width: "full", Slots: []string{"error_rate", "qps"}, OptionalSlots: []string{"scope", "error_groups"}},
			{Key: "error_rate", Type: "chart", Kind: "line", Width: "two-thirds", Slots: []string{"error_rate"}, OptionalSlots: []string{"qps"}},
			{Key: "error_groups", Type: "chart", Kind: "bar", Width: "one-third", Slots: []string{"error_groups"}},
			{Key: "topology", Type: "topology", Width: "half", Slots: []string{"topology"}},
			{Key: "trace", Type: "waterfall", Width: "half", Slots: []string{"trace"}},
			{Key: "logs", Type: "log_excerpt", Width: "full", Fold: true, Slots: []string{"logs"}},
		},
		Cover: []string{"metrics", "error_groups", "topology"},
	},
	{
		Key: "latency-degradation", Version: 1, Title: "接口延迟劣化分析", Category: TemplateCategoryAnalysis,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.latencyDistribution", BlockKeys: []string{"quantiles", "distribution"}},
			{Number: "2", TitleKey: "doc.sections.latencyHotspots", BlockKeys: []string{"hotspots", "trace"}},
			{Number: "3", TitleKey: "doc.sections.actions", BlockKeys: []string{"actions"}},
		},
		AssistantEligible: true,
		Entrypoints:       []string{"assistant", "alert_workflow"}, Skills: []string{"service-latency"},
		Notes: "分别绑定各分位数，延迟分布用保留 le 标签的累计桶区间查询。",
		Slots: []TemplateSlot{
			optional("scope", "服务与时窗", platform("scope")),
			required("p50", "P50 延迟", prom("value"), prom("series.last")),
			required("p95", "P95 延迟", prom("value"), prom("series.last")),
			required("p99", "P99 延迟", prom("value"), prom("series.last")),
			required("distribution", "延迟分布", prom("histogram"), platform("points")),
			optional("baseline", "基线延迟", prom("value"), prom("series.last")),
			optional("trace", "慢调用链", SlotSource{"get_trace", "spans"}),
			optional("hotspots", "接口或下游耗时", prom("vector.topk"), platform("items")),
			optional("actions", "建议动作", platform("actions")),
		},
		Blocks: []TemplateBlock{
			{Key: "quantiles", Type: "stats", Width: "full", Slots: []string{"p50", "p95", "p99"}, OptionalSlots: []string{"baseline", "scope"}},
			{Key: "distribution", Type: "chart", Kind: "heatmap", Width: "full", Slots: []string{"distribution"}},
			{Key: "trace", Type: "waterfall", Width: "two-thirds", Slots: []string{"trace"}},
			{Key: "hotspots", Type: "ranking", Width: "one-third", Slots: []string{"hotspots"}},
			{Key: "actions", Type: "action_list", Width: "full", Slots: []string{"actions"}},
		},
		Cover: []string{"quantiles", "distribution", "trace"},
	},
	{
		Key: "pod-oom-restart", Version: 1, Title: "容器 OOM 与异常重启复盘", Category: TemplateCategoryAnalysis,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.memoryTrend", BlockKeys: []string{"conclusion", "metrics", "memory"}},
			{Number: "2", TitleKey: "doc.sections.restartRecords", BlockKeys: []string{"timeline"}},
			{Number: "3", TitleKey: "doc.sections.workloadIdentity", BlockKeys: []string{"identity"}},
			{Number: "4", TitleKey: "doc.sections.actions", BlockKeys: []string{"actions"}},
		},
		AssistantEligible: true,
		Entrypoints:       []string{"assistant", "incident_assistant", "workflow"}, Skills: []string{"container-resources"},
		Notes: "重启记录与内存时序使用同一 Pod 和观测窗。",
		Slots: []TemplateSlot{
			optional("scope", "Pod 与节点", platform("identity")),
			required("restarts", "重启及退出记录", SlotSource{"get_restarts", "events"}, platform("events")),
			required("memory", "内存时序", prom("series")),
			optional("memory_limit", "容器内存限额", prom("value"), prom("series.last")),
			optional("image", "容器镜像", platform("identity")),
			optional("actions", "建议动作", platform("actions")),
		},
		Blocks: []TemplateBlock{
			{Key: "conclusion", Type: "callout", TitleKey: "blocks.defaultTitle.callout", Width: "full", Slots: []string{"restarts", "memory"}, OptionalSlots: []string{"scope"}},
			{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", Slots: []string{"restarts", "memory"}, OptionalSlots: []string{"memory_limit"}},
			{Key: "memory", Type: "sparkline", TitleKey: "pages.panels.memoryTrend", Width: "two-thirds", Slots: []string{"memory"}, OptionalSlots: []string{"memory_limit"}},
			{Key: "timeline", Type: "timeline", TitleKey: "pages.panels.restartTimeline", Width: "one-third", Slots: []string{"restarts"}},
			{Key: "identity", Type: "kv", TitleKey: "pages.panels.workloadInfo", Width: "half", Slots: []string{"scope"}, OptionalSlots: []string{"image"}},
			{Key: "actions", Type: "action_list", TitleKey: "blocks.defaultTitle.action_list", Width: "half", Slots: []string{"actions"}},
		},
		Cover: []string{"metrics", "memory", "timeline"},
	},
	{
		Key: "log-surge-analysis", Version: 1, Title: "日志异常突增分析", Category: TemplateCategoryAnalysis,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.logSurgeTrend", BlockKeys: []string{"conclusion", "metrics", "levels", "changes"}},
			{Number: "2", TitleKey: "doc.sections.logPatterns", BlockKeys: []string{"patterns"}},
			{Number: "3", TitleKey: "doc.sections.logEvidence", BlockKeys: []string{"samples"}},
		},
		AssistantEligible: true,
		Entrypoints:       []string{"assistant", "alert_workflow"}, Skills: []string{"log-surge"},
		Notes: "显式绑定故障窗和基线窗的 log_stats 引用。可将故障窗引用同时用于日志级别分布。",
		Slots: []TemplateSlot{
			required("window", "日志故障窗", SlotSource{"log_stats", "count"}, platform("window")),
			required("baseline", "日志基线窗", SlotSource{"log_stats", "count"}, platform("window")),
			required("levels", "级别时间桶", SlotSource{"log_stats", "categories"}, platform("categories")),
			required("patterns", "模式排行", SlotSource{"log_overview", "patterns"}),
			optional("samples", "日志样本", SlotSource{"log_samples", "lines"}, SlotSource{"query_logql", "lines"}),
			optional("changes", "变更及重启", SlotSource{"get_restarts", "events"}, platform("events")),
		},
		Blocks: []TemplateBlock{
			{Key: "conclusion", Type: "callout", TitleKey: "blocks.defaultTitle.callout", Width: "full", Slots: []string{"window"}, OptionalSlots: []string{"baseline"}},
			{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", Slots: []string{"window", "baseline", "levels", "patterns"}},
			{Key: "levels", Type: "chart", Kind: "stacked_bar", TitleKey: "pages.panels.logLevels", Width: "two-thirds", Slots: []string{"levels"}},
			{Key: "patterns", Type: "ranking", TitleKey: "pages.panels.surgePatterns", Width: "one-third", Slots: []string{"patterns"}},
			{Key: "samples", Type: "log_excerpt", TitleKey: "pages.panels.logSamples", Width: "full", Fold: true, Slots: []string{"samples"}},
			{Key: "changes", Type: "timeline", TitleKey: "pages.panels.concurrentChanges", Width: "full", Slots: []string{"changes"}},
		},
		Cover: []string{"metrics", "levels", "patterns"},
	},
	{
		Key: "daily-health-brief", Version: 2, Title: "每日健康简报", Category: TemplateCategoryPeriodic,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.incidentTrend", BlockKeys: []string{"metrics", "incidents"}},
			{Number: "2", TitleKey: "doc.sections.resourceWaterline", BlockKeys: []string{"waterline"}},
			{Number: "3", TitleKey: "doc.sections.serviceHealth", BlockKeys: []string{"services"}},
			{Number: "4", TitleKey: "doc.sections.incidentToday", BlockKeys: []string{}},
		},
		Entrypoints: []string{"scheduled_workflow"},
		Slots: []TemplateSlot{
			{Key: "alerts", LabelKey: "pages.briefSlots.alerts", Required: true, Sources: []SlotSource{{"brief_activity", "alerts"}}},
			{Key: "active_incidents", LabelKey: "pages.briefSlots.activeIncidents", Required: true, Sources: []SlotSource{{"brief_activity", "active_incidents"}}},
			{Key: "approvals", LabelKey: "pages.briefSlots.approvals", Required: true, Sources: []SlotSource{{"brief_activity", "approvals"}}},
			{Key: "incidents", LabelKey: "pages.briefSlots.incidents", Required: true, Sources: []SlotSource{{"brief_activity", "categories"}}},
			{Key: "services", LabelKey: "pages.briefSlots.services", Required: true, Sources: []SlotSource{{"get_service_overview", "rows"}}},
			{Key: "waterline", LabelKey: "pages.briefSlots.waterline", Required: true, Sources: []SlotSource{{"brief_host_disk", "categories"}, prom("vector.topk")}},
		},
		Blocks: []TemplateBlock{
			{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", Slots: []string{"alerts", "active_incidents", "approvals"}},
			{Key: "incidents", Type: "chart", Kind: "bar", Width: "half", TitleKey: "pages.panels.recentIncidents", Unit: "count", Orientation: "vertical", Slots: []string{"incidents"}},
			{Key: "waterline", Type: "chart", Kind: "bar", Width: "half", TitleKey: "pages.panels.hostDiskTop", Unit: "%", Orientation: "horizontal", Slots: []string{"waterline"}},
			{Key: "services", Type: "table", Width: "full", TitleKey: "pages.panels.serviceHealth", Columns: []string{"name", "namespace", "environment", "status", "error_rate", "p99_seconds"}, Slots: []string{"services"}},
		},
		Cover: []string{"metrics", "waterline", "incidents"},
	},
	{
		Key: "scheduled-inspection", Version: 1, Title: "定时巡检结果", Category: TemplateCategoryPeriodic,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.inspectionFindings", BlockKeys: []string{"score", "counts", "distribution", "changes"}},
			{Number: "2", TitleKey: "doc.sections.inspectionRecovered", BlockKeys: []string{}},
			{Number: "3", TitleKey: "doc.sections.inspectionChecks", BlockKeys: []string{"checks"}},
		},
		Entrypoints: []string{"inspection"},
		Slots: []TemplateSlot{
			required("run", "本次巡检的结果", SlotSource{"inspection_run", "inspection"}),
			required("coverage", "设备覆盖", SlotSource{"inspection_run", "devices"}),
			optional("previous", "上次巡检结果", SlotSource{"inspection_run", "rows"}),
		},
		Blocks: []TemplateBlock{
			{Key: "score", Type: "scorecard", TitleKey: "pages.panels.inspectionScore", Width: "one-third", Slots: []string{"run", "coverage"}},
			{Key: "counts", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "two-thirds", Slots: []string{"run"}},
			{Key: "distribution", Type: "chart", Kind: "donut", TitleKey: "pages.panels.checkResultMix", Width: "one-third", Slots: []string{"run"}},
			{Key: "changes", Type: "table", TitleKey: "pages.panels.sinceLastRun", Width: "two-thirds", Slots: []string{"run"}, OptionalSlots: []string{"previous"}},
			{Key: "checks", Type: "checklist", TitleKey: "pages.panels.checkItems", Width: "full", Slots: []string{"run"}},
		},
		Cover: []string{"counts", "distribution", "changes"},
	},
	{
		Key: "k8s-cluster-audit", Version: 1, Title: "K8s 集群资源与健康评估", Category: TemplateCategoryPeriodic, Hidden: true,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.clusterNodes", BlockKeys: []string{"metrics", "nodes"}},
			{Number: "2", TitleKey: "doc.sections.clusterWorkloads", BlockKeys: []string{"workloads"}},
			{Number: "3", TitleKey: "doc.sections.clusterEvents", BlockKeys: []string{"events", "system"}},
		},
		Entrypoints: []string{"scheduled_workflow"}, Skills: []string{"k8s-pod-restarts", "container-resources"},
		Slots: []TemplateSlot{
			required("cluster", "集群状态及标识", platform("identity")),
			required("nodes", "节点就绪与分配率", platform("categories"), prom("vector.topk")),
			required("pods", "Pod 状态与异常负载", platform("rows")),
			optional("events", "高频 Warning 事件", platform("rows")),
			optional("system", "系统命名空间检查", platform("checks")),
		},
		Blocks: []TemplateBlock{
			{Key: "metrics", Type: "stats", Width: "full", Slots: []string{"cluster", "nodes", "pods"}},
			{Key: "nodes", Type: "chart", Kind: "bar", Width: "two-thirds", Slots: []string{"nodes"}},
			{Key: "workloads", Type: "table", Width: "one-third", Slots: []string{"pods"}},
			{Key: "events", Type: "table", Width: "two-thirds", Slots: []string{"events"}},
			{Key: "system", Type: "checklist", Width: "one-third", Slots: []string{"system"}},
		},
		Cover: []string{"metrics", "nodes", "workloads"},
	},
	{
		Key: "post-release-verify", Version: 1, Title: "发布或变更后健康验证", Category: TemplateCategoryAnalysis,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.beforeAfter", BlockKeys: []string{"conclusion", "comparison"}},
			{Number: "2", TitleKey: "doc.sections.seriesEvidence", BlockKeys: []string{"error_rate", "p99", "evidence"}},
			{Number: "3", TitleKey: "doc.sections.logEvidence", BlockKeys: []string{"errors"}},
			{Number: "4", TitleKey: "doc.sections.verification", BlockKeys: []string{"probes"}},
		},
		AssistantEligible: true,
		Entrypoints:       []string{"assistant", "manual_workflow"}, Skills: []string{"post-release-check"},
		Notes: "显式绑定发布前后同对象、同指标、同单位且互不重叠的查询以生成对比；没有发布记录仍可展示观察时序。",
		Slots: []TemplateSlot{
			optional("release", "发布点", platform("events")),
			optional("before", "发布前标量观测", prom("value"), prom("series.last"), platform("value")),
			optional("after", "发布后同口径标量观测", prom("value"), prom("series.last"), platform("value")),
			optional("error_rate", "错误率时序", prom("series")),
			optional("p99", "P99 时序", prom("series")),
			optional("errors", "新增错误", SlotSource{"query_logql", "lines"}, SlotSource{"log_samples", "lines"}),
			optional("probes", "探针和下游验证", platform("checks")),
		},
		Blocks: []TemplateBlock{
			{Key: "conclusion", Type: "callout", TitleKey: "blocks.defaultTitle.callout", Width: "full", Slots: []string{"error_rate", "p99"}, OptionalSlots: []string{"release", "before", "after"}},
			{Key: "comparison", Type: "comparison", TitleKey: "blocks.defaultTitle.comparison", Width: "full", Slots: []string{"before", "after"}},
			{Key: "error_rate", Type: "sparkline", TitleKey: "pages.panels.errorRateTrend", Width: "half", Slots: []string{"error_rate"}, OptionalSlots: []string{"release"}},
			{Key: "p99", Type: "sparkline", TitleKey: "pages.panels.p99Trend", Width: "half", Slots: []string{"p99"}, OptionalSlots: []string{"release"}},
			{Key: "errors", Type: "log_excerpt", TitleKey: "pages.panels.errorLogs", Width: "full", Fold: true, Slots: []string{"errors"}},
			{Key: "probes", Type: "checklist", TitleKey: "pages.panels.probeChecks", Width: "full", Slots: []string{"probes"}},
			{Key: "evidence", Type: "evidence", TitleKey: "pages.panels.comparisonEvidence", Width: "full", OptionalSlots: []string{"before", "after"}},
		},
		Cover: []string{"conclusion", "comparison", "error_rate"},
	},
	{
		Key: "capacity-forecast", Version: 2, Title: "容量周报与水位预测", Category: TemplateCategoryPeriodic,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.capacityRisks", BlockKeys: []string{"top", "forecast", "waterline"}},
			{Number: "2", TitleKey: "doc.sections.capacityTrends", BlockKeys: []string{"hosts", "trend"}},
			{Number: "3", TitleKey: "doc.sections.serviceMemory", BlockKeys: []string{"services"}},
		},
		AssistantEligible: true,
		Entrypoints:       []string{"scheduled_workflow", "assistant"}, Skills: []string{"disk-growth"},
		Notes: "显式区分主机磁盘和服务内存的水位时序，以及当前与预测的即时排行。",
		Slots: []TemplateSlot{
			required("hosts", "主机磁盘水位趋势", prom("series")),
			required("services", "服务内存水位趋势", prom("series")),
			required("top", "当前水位 Top 10", prom("vector.topk")),
			required("forecast", "未来 14 日水位预测", prom("vector.topk")),
			optional("waterline", "比例或百分比", prom("value"), prom("series.last"), platform("value")),
			optional("trend", "容量时序", prom("series"), platform("series"), SlotSource{"log_stats", "series"}),
		},
		Blocks: []TemplateBlock{
			{Key: "top", Type: "chart", Kind: "bar", Width: "half", TitleKey: "pages.panels.currentWaterlineTop", Unit: "%", Orientation: "horizontal", Slots: []string{"top"}},
			{Key: "forecast", Type: "chart", Kind: "bar", Width: "half", TitleKey: "pages.panels.forecastWaterlineTop", Unit: "%", Orientation: "horizontal", Slots: []string{"forecast"}},
			{Key: "hosts", Type: "chart", Kind: "line", Width: "half", TitleKey: "pages.panels.hostDiskTrend", Unit: "%", Slots: []string{"hosts"}},
			{Key: "services", Type: "chart", Kind: "line", Width: "half", TitleKey: "pages.panels.serviceMemoryTrend", Unit: "%", Slots: []string{"services"}},
			// waterline and trend only appear for a single object (pages migrated from capacity-waterline).
			{Key: "waterline", Type: "chart", Kind: "gauge", TitleKey: "pages.panels.waterline", Palette: "capacity", Width: "one-third", Slots: []string{"waterline"}},
			{Key: "trend", Type: "chart", Kind: "area", TitleKey: "pages.panels.capacityTrend", Palette: "capacity", Width: "two-thirds", Slots: []string{"trend"}},
		},
		Cover: []string{"top", "forecast", "hosts", "services", "waterline", "trend"},
	},
	{
		Key: "middleware-health", Version: 1, Title: "数据库或中间件专项体检", Category: TemplateCategoryPeriodic, Hidden: true,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.middlewareOverview", BlockKeys: []string{"instance", "metrics", "connections", "series"}},
			{Number: "2", TitleKey: "doc.sections.middlewareDetails", BlockKeys: []string{"details"}},
			{Number: "3", TitleKey: "doc.sections.middlewareChecks", BlockKeys: []string{"gaps"}},
		},
		Entrypoints: []string{"scheduled_workflow"},
		Skills:      []string{"db-connections", "mysql-troubleshooting", "postgres-troubleshooting", "oracle-troubleshooting", "redis-troubleshooting", "kafka-troubleshooting", "rabbitmq-troubleshooting"},
		Slots: []TemplateSlot{
			required("instance", "实例、版本和角色", platform("identity")),
			required("connections", "连接数或使用率", prom("value"), prom("series.last")),
			required("throughput", "吞吐", prom("value"), prom("series.last")),
			required("latency", "延迟", prom("value"), prom("series.last")),
			required("backlog", "积压", prom("value"), prom("series.last")),
			optional("series", "近 1 小时时序", prom("series"), platform("series")),
			optional("details", "活跃会话、慢查或消费组", platform("rows")),
			optional("gaps", "权限与盲区", platform("checks")),
		},
		Blocks: []TemplateBlock{
			{Key: "instance", Type: "kv", Width: "one-third", Slots: []string{"instance"}},
			{Key: "metrics", Type: "stats", Width: "two-thirds", Slots: []string{"connections", "throughput", "latency", "backlog"}},
			{Key: "connections", Type: "chart", Kind: "gauge", Width: "one-third", Slots: []string{"connections"}},
			{Key: "series", Type: "sparkline", Width: "two-thirds", Slots: []string{"series"}},
			{Key: "details", Type: "table", Width: "two-thirds", Slots: []string{"details"}},
			{Key: "gaps", Type: "checklist", Width: "one-third", Slots: []string{"gaps"}},
		},
		Cover: []string{"metrics", "connections", "instance"},
	},
	{
		Key: "security-posture", Version: 2, Title: "主机安全态势与合规周报", Category: TemplateCategoryPeriodic,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.securityProgress", BlockKeys: []string{"severity", "progress"}},
			{Number: "2", TitleKey: "doc.sections.securityFindings", BlockKeys: []string{"findings"}},
			{Number: "3", TitleKey: "doc.sections.securityHosts", BlockKeys: []string{}},
		},
		Entrypoints: []string{"security_scan", "scheduled_workflow"},
		Slots: []TemplateSlot{
			required("critical", "未处理严重发现", SlotSource{"brief_security", "critical"}),
			required("high", "未处理高危发现", SlotSource{"brief_security", "high"}),
			required("fixed", "本周已修复高危发现", SlotSource{"brief_security", "fixed"}),
			required("scanned", "本周已扫描主机", SlotSource{"brief_security", "scanned"}),
			required("progress", "本周处置进度", SlotSource{"brief_security", "categories"}),
			required("findings", "严重和高危发现", SlotSource{"brief_security", "rows"}),
		},
		Blocks: []TemplateBlock{
			{Key: "severity", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "full", Slots: []string{"critical", "high", "fixed", "scanned"}},
			{Key: "progress", Type: "chart", Kind: "donut", Width: "one-third", TitleKey: "pages.panels.remediationProgress", Slots: []string{"progress"}},
			{Key: "findings", Type: "table", Width: "two-thirds", TitleKey: "pages.panels.highRiskFindings", Columns: []string{"host", "rule", "severity", "status", "title"}, Slots: []string{"findings"}},
		},
		Cover: []string{"severity", "progress", "findings"},
	},
	{
		// 运行月报（报告体系重设计 §5.13, PR-H）: rolling 30 days against the 30 days before. The data
		// come from the brief_month* read tools (workflows/brief_queries.go). Every slot but the
		// incident count and the trend is optional so an environment with one incident still renders.
		Key: "monthly-ops-review", Version: 1, Title: "运行月报", Category: TemplateCategoryPeriodic,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.monthlyTrend", BlockKeys: []string{"metrics", "compression", "trend"}},
			{Number: "2", TitleKey: "doc.sections.monthlyHotspots", BlockKeys: []string{"services", "rules"}},
			{Number: "3", TitleKey: "doc.sections.majorIncidents", BlockKeys: []string{"major"}},
			{Number: "4", TitleKey: "doc.sections.improvementTracking", BlockKeys: []string{"actions"}},
		},
		Entrypoints: []string{"scheduled_workflow"},
		Slots: []TemplateSlot{
			{Key: "incidents", LabelKey: "pages.briefSlots.monthIncidents", Required: true, Sources: []SlotSource{{"brief_month", "incidents"}}},
			{Key: "detect", LabelKey: "pages.briefSlots.monthDetect", Sources: []SlotSource{{"brief_month", "detect_minutes"}}},
			{Key: "recover", LabelKey: "pages.briefSlots.monthRecover", Sources: []SlotSource{{"brief_month", "recover_minutes"}}},
			{Key: "adoption", LabelKey: "pages.briefSlots.monthAdoption", Sources: []SlotSource{{"brief_month", "adoption_pct"}}},
			{Key: "compression", LabelKey: "diff.currentIssue", Sources: []SlotSource{{"brief_month", "compression_ratio"}}},
			{Key: "previous_compression", LabelKey: "diff.previousIssue", Sources: []SlotSource{{"brief_month", "previous_compression_ratio"}}},
			{Key: "trend", LabelKey: "pages.briefSlots.monthTrend", Required: true, Sources: []SlotSource{{"brief_month", "categories"}}},
			{Key: "services", LabelKey: "pages.briefSlots.monthServices", Sources: []SlotSource{{"brief_month_services", "categories"}}},
			{Key: "rules", LabelKey: "pages.briefSlots.monthRules", Sources: []SlotSource{{"brief_month_rules", "categories"}}},
			{Key: "major", LabelKey: "pages.briefSlots.monthMajor", Sources: []SlotSource{{"brief_month", "rows"}}},
			{Key: "actions", LabelKey: "pages.briefSlots.monthActions", Sources: []SlotSource{{"brief_month_actions", "rows"}}},
		},
		Blocks: []TemplateBlock{
			{Key: "metrics", Type: "stats", TitleKey: "blocks.defaultTitle.stats", Width: "two-thirds", Slots: []string{"incidents"}, OptionalSlots: []string{"detect", "recover", "adoption"}},
			{Key: "compression", Type: "kv", TitleKey: "pages.panels.alertCompression", Width: "one-third", Slots: []string{"compression"}, OptionalSlots: []string{"previous_compression"}},
			{Key: "trend", Type: "chart", Kind: "stacked_bar", Width: "full", TitleKey: "pages.panels.monthlyIncidentTrend", Unit: "count", Slots: []string{"trend"}},
			{Key: "services", Type: "chart", Kind: "bar", Width: "half", TitleKey: "pages.panels.incidentsByService", Unit: "count", Orientation: "horizontal", Slots: []string{"services"}},
			{Key: "rules", Type: "chart", Kind: "bar", Width: "half", TitleKey: "pages.panels.repeatedAlertRules", Unit: "count", Orientation: "horizontal", Slots: []string{"rules"}},
			{Key: "major", Type: "table", Width: "full", TitleKey: "pages.panels.majorIncidents", Columns: []string{"title", "severity", "service", "duration_minutes", "root_cause", "postmortem"}, Slots: []string{"major"}},
			{Key: "actions", Type: "table", Width: "full", TitleKey: "pages.panels.postmortemActions", Columns: []string{"text", "owner", "status", "incident"}, Slots: []string{"actions"}},
		},
		Cover: []string{"metrics", "trend", "services"},
	},
	{
		Key: "cert-and-dep-expiry", Version: 1, Title: "证书到期与外部依赖巡检", Category: TemplateCategoryPeriodic, Hidden: true,
		Sections: []TemplateSection{
			{Number: "1", TitleKey: "doc.sections.certExpiry", BlockKeys: []string{"urgency", "counts", "expiry"}},
			{Number: "2", TitleKey: "doc.sections.dependencyStatus", BlockKeys: []string{"dependencies"}},
			{Number: "3", TitleKey: "doc.sections.actions", BlockKeys: []string{"actions"}},
		},
		Entrypoints: []string{"scheduled_workflow", "inspection"},
		Slots: []TemplateSlot{
			required("endpoints", "证书或端点及检查时间", platform("identity")),
			required("expiry", "实际到期时间和剩余天数", platform("categories")),
			required("dependencies", "依赖状态", platform("rows")),
			optional("issuer", "证书颁发者及关联服务", platform("identity")),
			optional("actions", "续签建议", platform("actions")),
		},
		Blocks: []TemplateBlock{
			{Key: "urgency", Type: "callout", Width: "full", Slots: []string{"endpoints", "expiry"}},
			{Key: "counts", Type: "stats", Width: "full", Slots: []string{"expiry", "dependencies"}},
			{Key: "expiry", Type: "chart", Kind: "bar", Width: "half", Slots: []string{"expiry"}},
			{Key: "dependencies", Type: "table", Width: "half", Slots: []string{"dependencies"}, OptionalSlots: []string{"issuer"}},
			{Key: "actions", Type: "action_list", Width: "full", Slots: []string{"actions"}},
		},
		Cover: []string{"counts", "expiry"},
	},
}...), extraTemplates()...)
