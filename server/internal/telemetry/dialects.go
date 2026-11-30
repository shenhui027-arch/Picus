package telemetry

// 指标口径目录：每种 exporter 的指标名、标签角色、探测方式、面板与 RCA 查询模板。
// 内置目录在 dialects/*.yaml（go:embed），现场补充在 catalog.d/metric-dialects/*.yaml，格式相同。
// 算法（探测流程、设备绑定、RCA 打分）留在代码里，这里只放随生态增长的知识。

// Dialect 是一种指标口径（一种 exporter 的命名方式）。
type Dialect struct {
	Dialect  string `yaml:"dialect"`  // 口径名，全局唯一，也是 Capabilities 里的 schema
	Display  string `yaml:"display"`  // 给人和模型看的名字（工具描述里列出）
	Object   string `yaml:"object"`   // host | container | pod | process
	Priority int    `yaml:"priority"` // 同一对象多个口径都在时，小者为主口径；也决定探测清单里的顺序

	// MetricPrefix 只在现场补充里用：渲染时给属于本口径 series 的指标名加前缀（用 PromQL 解析器定位，不做字符串替换）。
	MetricPrefix string `yaml:"metric_prefix"`

	Series []DialectSeries `yaml:"series"`
	Trace  *TraceDialect   `yaml:"trace,omitempty"`

	// Labels 是对象的标签角色 → 怎么从探测结果里取实际标签名。
	Labels map[string]LabelRole `yaml:"labels"`

	// Borrow 借用别的口径的序列（Pod 借 cAdvisor 的用量指标）。
	Borrow []Borrow `yaml:"borrow"`
	// AvailableWhen 为空时本口径任一序列存在即让对象可用；不为空时只有列出的序列能证明可用。
	AvailableWhen *AvailableWhen `yaml:"available_when"`

	Inventory *Inventory     `yaml:"inventory"` // 设备绑定用的主机清单，仅 host
	Targets   *Targets       `yaml:"targets"`   // 设备绑定用的容器/进程目标，仅 container、process
	Scrape    *Scrape        `yaml:"scrape"`    // RCA 主机采样间隔探测，仅 host
	Selector  *PanelSelector `yaml:"selector"`  // 面板页选对象用的标签角色与指标

	// PanelsRequire 列出出面板前必须解析出的角色；缺任一个就不出面板。
	PanelsRequire []string `yaml:"panels_require"`
	// Vars 是模板里可用的常量，写作 $名字。
	Vars map[string]string `yaml:"vars"`

	Capabilities []Capability `yaml:"capabilities"`

	Samples []DialectSample `yaml:"samples"`
}

// TraceDialect defines the metric roles for span and service graph queries.
type TraceDialect struct {
	Requests       string          `yaml:"requests"`
	Failed         string          `yaml:"failed,omitempty"`
	ClientDuration []TraceDuration `yaml:"client_duration,omitempty"`
	Duration       []TraceDuration `yaml:"duration"`
}

type TraceDuration struct {
	Metric string `yaml:"metric"`
	Unit   string `yaml:"unit"`
}

type DialectSeries struct {
	Name string `yaml:"name"` // 规范指标名（不含现场前缀）

	// Meaning 是供模型和日志使用的中文含义。内置项的界面文案来自
	// web/src/locales/<语言>/telemetry.json 中的 meaning.<规范指标名>，现场补充项直接显示此处的文字。
	Meaning string `yaml:"meaning"`
}

// LabelRole 解析一个角色：
//   - 写了 From：看该序列（本口径的规范名）的标签；序列不存在时取 Default；标签查询失败时为空。
//   - 没写 From：看对象所有在用序列的标签并集；命中 Unless 任一标签时为空；都没命中取 Default。
//
// Candidates 按顺序取第一个出现的。Matchers 给每个候选标签一段选择器，模板里写作 $<角色>_matchers。
type LabelRole struct {
	From       string            `yaml:"from"`
	Candidates []string          `yaml:"candidates"`
	Default    string            `yaml:"default"`
	Unless     []string          `yaml:"unless"`
	Matchers   map[string]string `yaml:"matchers"`
}

type Borrow struct {
	From   string   `yaml:"from"`   // 被借用的口径
	Series []string `yaml:"series"` // 被借用的规范指标名
	// RequireLabel：被借序列带这个标签才算进本对象。
	RequireLabel string `yaml:"require_label"`
	// Unknown：被借序列的标签查询失败、对象又因此判不出来时的原因代码。
	Unknown string `yaml:"unknown"`
}

type AvailableWhen struct {
	Any []string `yaml:"any"`
}

// Inventory 二选一：Query（瞬时查询，绑定标签取 LabelRole 解析出的角色，别名取 Aliases 各标签的值）
// 或 LabelValues（查该标签在本口径在用序列上的取值，值本身即别名）。
type Inventory struct {
	Query       string   `yaml:"query"`
	LabelRole   string   `yaml:"label_role"`
	Aliases     []string `yaml:"aliases"`
	LabelValues string   `yaml:"label_values"`
}

// Targets：count by (GroupBy[, OptionalGroupBy 中该指标带的]) (Metric)。
// GroupBy[0] 是抓取端点标签（去端口、识别共享端点），OptionalGroupBy[0] 是节点名标签（不按 IP 匹配）。
type Targets struct {
	Metric          string   `yaml:"metric"`
	GroupBy         []string `yaml:"group_by"`
	OptionalGroupBy []string `yaml:"optional_group_by"`
}

type Scrape struct {
	Metric      string `yaml:"metric"`
	SourceLabel string `yaml:"source_label"`
}

// PanelSelector 对应面板集的 host_label / host_metric。
type PanelSelector struct {
	Role   string `yaml:"role"`
	Metric string `yaml:"metric"`
}

// Capability 是一个面板或一个 RCA 主机资源查询。
type Capability struct {
	ID    string `yaml:"id"`
	Use   string `yaml:"use"` // 空 = 面板；rca = RCA 主机资源（id 须是 RCA 认识的）
	Title string `yaml:"title"`
	Unit  string `yaml:"unit"`
	// Legend 里可用 {{$角色}}；有分组扩展时自动追加 " {{标签}}"。
	Legend   string   `yaml:"legend"`
	Requires []string `yaml:"requires"` // 规范指标名，全部存在才出面板；rca 不用
	// GroupBy renders $by. GroupByIfPresent adds a label if any required series has it.
	// GroupByIfRole adds a resolved label only if every probed required series has it,
	// so both sides of an on join use the same grouping.
	GroupBy          []string `yaml:"group_by"`
	GroupByIfPresent []string `yaml:"group_by_if_present"`
	GroupByIfRole    []string `yaml:"group_by_if_role"`
	Query            string   `yaml:"query"`
}

// DialectSample 是目录自带的例子：给定存在的序列和标签，期望探测出的结果。
type DialectSample struct {
	Present []string            `yaml:"present"`
	Labels  map[string][]string `yaml:"labels"`
	Expect  SampleExpect        `yaml:"expect"`
}

type SampleExpect struct {
	Status       string            `yaml:"status"`
	Schema       string            `yaml:"schema"`
	Labels       map[string]string `yaml:"labels"`
	Capabilities []string          `yaml:"capabilities"` // 出的面板 id，按顺序
}
