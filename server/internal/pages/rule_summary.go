package pages

import "context"

// Rule-written executive summary for periodic reports (docs/设计/报告体系重设计.md §4.2, §5.7,
// §5.8, §5.10, §5.11, §5.13, §8.1 PR-H). The platform writes these sentences from the resolved
// snapshot by fixed rules; no model is called. A sentence whose numbers are missing is left out,
// never guessed or filled with a placeholder.

const (
	SummaryRoleHeadline = "headline" // goes to ResolvedHeader.Summary (one sentence, see BuildRuleSummary for limits)
	SummaryRolePoint    = "point"    // goes to ResolvedHeader.Points (≤ headerPointsLimit, each ≤ 80 runes)
)

// SummaryLine is one platform-written sentence. Refs are the snapshot sources its numbers came
// from; they gate who may read the header, exactly like the refs of an authored summary.
type SummaryLine struct {
	Role string   `json:"role"`
	Text string   `json:"text"`
	Refs []string `json:"refs,omitempty"`
}

// SummaryThreshold is the warn and fail level of a higher-is-worse metric, in Unit.
type SummaryThreshold struct {
	Warn float64
	Fail float64
	Unit string // "%"
}

// SummaryOptions carries what the rules need besides the two snapshots.
type SummaryOptions struct {
	Language string // zh-CN | zh-TW | en; anything else is treated as zh-CN (reportText)
	// Thresholds is keyed by inspection check id ("disk", "memory"), filled by the caller from
	// inspections.Checks so the summary and the inspection agree on one number.
	Thresholds map[string]SummaryThreshold
}

// SummaryFact is one number a rule reads from a resolved snapshot.
type SummaryFact struct {
	Key    string  // stable fact key: "alerts", "active_incidents", "waterline", ...
	Value  float64 // in Unit
	Unit   string  // "count", "%", "min", ...
	Object string  // label of the object for ranked facts ("db-01 · /var/lib/pg"); empty for scalars
	Ref    string  // snapshot source ref the value came from
	// Previous is the same fact in the previous issue, or a KPI's own "previous" comparison
	// (ResolvedField.Compare with Kind "previous"). Nil means there is nothing to compare with.
	Previous *float64
}

// summaryFacts holds the facts of one snapshot. Scalar keys hold one fact; ranked keys
// ("waterline", "top", "forecast", "services", "rules") hold objects sorted by value, highest first.
type summaryFacts map[string][]SummaryFact

// summaryRows holds table rows by block key, plus the table's "total" before the 20-row cap.
type summaryRows struct {
	Rows  []map[string]any
	Total int
}

// RuleSummaryTemplate reports whether a template key has summary rules.
func RuleSummaryTemplate(templateKey string) bool {
	// TODO(codex): 返回 true 当且仅当 MigrateTemplateKey(templateKey) 是下列之一：
	// "daily-health-brief"、"scheduled-inspection"、"capacity-forecast"、"security-posture"、"monthly-ops-review"。
	return false
}

// BuildRuleSummary writes the headline and points of a periodic report. previous is the previous
// issue of the same series (nil when there is none, or when it could not be read); its facts are
// only used for "compared with last period" clauses. The result is empty when the template has no
// rules or when not a single sentence has the numbers it needs.
//
// The order of the result is: at most one SummaryRoleHeadline line, then at most headerPointsLimit
// SummaryRolePoint lines, in the order listed for each template below.
func BuildRuleSummary(templateKey string, current Snapshot, previous *Snapshot, opts SummaryOptions) []SummaryLine {
	// TODO(codex): 总体流程
	//  1. key := MigrateTemplateKey(templateKey)；!RuleSummaryTemplate(key) → 返回 nil。
	//  2. cur := extractSummaryFacts(key, current)；prev 只有 previous != nil 时才取；
	//     上期数值写进 cur 对应事实的 Previous（同 Key、同 Object 才算同一事实；月报的 KPI 用
	//     ResolvedField.Compare 里 Kind=="previous" 的 Value，不读 previous 快照）。
	//     previous 可能来自旧版本模板（块键不同），取不到的事实就当没有上期，绝不报错。
	//  3. word := previousPeriodWord(key, current, previous, opts.Language)。
	//  4. 按模板分派到下面五个规则函数（inspectionSummary 的 hasPrevious = previous != nil；
	//     capacitySummary 另传上期事实，previous == nil 时传 nil）；每句的 Refs 取该句用到的事实的 Ref（去重，保持出现顺序）。
	//  5. 措辞（§7.3）：数字一律带单位，不写「波动」「略高」「基本正常」这类无量化的形容词；
	//     差值用 U+2212「−」和「+」，0 写「持平」；计数取整，百分比保留 1 位小数（86.4%），分钟取整；
	//     英文版用 30 词以内的一句话，句式与中文对应，文案见各规则函数的说明。
	//     英文按数量用单复数（1 active alert / 2 active alerts，1 new incident / 3 new incidents）。
	//  6. 对象名来自设备与挂载点，长度不可控：中文 headline > 120 字（英文 > 240 字符）、point > 80 字（英文 > 160 字符）时
	//     按子句从后往前丢弃，直到不超长；不截断半句。（§4.2 的 60 字是调查报告 headline 的上限，这里放宽。）
	return nil
}

// ApplyRuleSummary writes the lines into the snapshot header. Authored text wins: when the
// header already has a Summary or Points (a person or the assistant wrote them), it is left alone.
func ApplyRuleSummary(s *Snapshot, lines []SummaryLine) {
	// TODO(codex):
	//  - len(lines)==0 → 什么都不改。
	//  - s.Header.Summary != "" 或 len(s.Header.Points) > 0 → 不改（作者写的优先）。
	//  - headline 行写入 s.Header.Summary，并清空 s.Header.SummaryKey（前端 resolveLabel 里 key 优先于文本，
	//    巡检页现在带着通用的 pages.inspection.* key，不清空就看不到规则摘要）。
	//  - point 行按顺序写入 s.Header.Points，最多 headerPointsLimit 条。
	//  - 每行的 Refs 用 appendRef 并入 s.Header.Refs；只并入 s.Sources 里存在的 ref（防止引用了不在快照里的来源）。
	//  - 文本先过 redact.String 与 SafeText，并把 "{{"/"}}" 换成全角（与 inspections.buildRunPage 的 literal 一致），
	//    因为对象名来自设备名、服务名，不能被当成插值占位符。
	//  - 不写 Header.Interpolations：规则摘要的数字不是模型写的，不需要逐个核对来源。
}

// PreviousBriefSnapshot returns the current version of the previous issue in a workflow brief
// series (same workflow and publish step, published for an earlier run). It returns nil, nil when
// there is none. The caller holds the brief series lock (Publish → lockBriefSeries), or reads
// inside the publishing transaction.
func PreviousBriefSnapshot(ctx context.Context, q pageQuerier, workflowID int64, publishStep string, runID int64) (*Snapshot, error) {
	// TODO(codex): 与 versions.go comparePreviousIssue 同口径，但以本次运行为界，重放同一运行时不能把自己当上期：
	//   SELECT v.resolved FROM pages p
	//     JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
	//    WHERE p.workflow_id = $1 AND p.publish_step = $2 AND p.deleted_at IS NULL
	//      AND NOT (p.source_type = 'workflow_run' AND p.source_id = $3)
	//      AND p.id < COALESCE((SELECT id FROM pages WHERE source_type = 'workflow_run' AND source_id = $3
	//                           AND workflow_id = $1 AND publish_step = $2), 9223372036854775807)
	//    ORDER BY p.id DESC LIMIT 1
	//  pgx.ErrNoRows → nil, nil；json.Unmarshal 到 Snapshot，失败也返回 nil, nil（坏的旧快照只是没有上期）。
	return nil, nil
}

// PreviousSourceSnapshot returns the current version of the page published for an earlier source
// (for an inspection: the previous finished run of the same task). It returns nil, nil when that
// source has no page.
func PreviousSourceSnapshot(ctx context.Context, q pageQuerier, sourceType string, sourceID int64) (*Snapshot, error) {
	// TODO(codex): sourceID <= 0 → nil, nil。
	//   SELECT v.resolved FROM pages p JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
	//    WHERE p.source_type = $1 AND p.source_id = $2 AND p.deleted_at IS NULL
	//  ErrNoRows 或反序列化失败 → nil, nil。
	return nil, nil
}

// extractSummaryFacts reads the facts of one snapshot by block key and pick.
func extractSummaryFacts(templateKey string, s Snapshot) (summaryFacts, map[string]summaryRows) {
	// TODO(codex): 先把 s.Blocks json.Marshal 再 Unmarshal 成 []map[string]any 统一形状——内存里刚解析的
	// 快照 Data 是 map[string]any{"items": []ResolvedField}，从库里读回的上期快照是 []any，两边要用同一套读法。
	// 只读 State 为 "ok" 的块；stats 只读 state=="ok" 且 value 是数字的项；其余一律当没有这个事实。
	//
	// 各模板读哪些块（块键见 templates.go）：
	//  daily-health-brief
	//    metrics（stats）：按 item.pick 取 "alerts"、"active_incidents"、"approvals"，Unit "count"。
	//    incidents（chart/bar，data.categories，近 7 日按天，最后一项是今天）：
	//      "incidents_today" = 最后一项的 value；"incidents_avg7" = 全部项（含今天）的均值；少于 2 项时不产出 avg7。
	//    waterline（chart/bar，data.categories）：每项一个 "waterline" 事实，Object=label，Unit "%"。
	//  scheduled-inspection
	//    counts（stats）：pick "pass"、"warn"、"fail"、"nodata"。
	//    changes（table，data.rows / data.total）：放进 rows["changes"]，列 device_name/check_id/status/previous_status/change。
	//  capacity-forecast
	//    top、forecast（chart/bar，data.categories）：每项一个 "top"/"forecast" 事实，Object=label，Unit "%"。
	//  security-posture
	//    severity（stats）：pick "critical"、"high"、"fixed"、"scanned"。
	//  monthly-ops-review
	//    metrics（stats）：pick "incidents"、"detect_minutes"、"recover_minutes"、"adoption_pct"，
	//      Previous 取该项 compare.kind=="previous" 的 compare.value。
	//    services、rules（chart/bar，data.categories）：每项一个 "services"/"rules" 事实。
	//    major、actions（table）：放进 rows["major"]、rows["actions"]，Total 取 data.total。
	// 排名类事实按 Value 降序、同值按 Object 升序排列。
	return summaryFacts{}, map[string]summaryRows{}
}

// previousPeriodWord is the comparison word of this report: 昨日 / 上周 / 上次 / 上期.
func previousPeriodWord(templateKey string, current Snapshot, previous *Snapshot, language string) string {
	// TODO(codex): 返回不带「较」字的名词，规则函数自己拼「较昨日」「上周 9」。
	//  - scheduled-inspection：一律「上次」/「上次」/"last run"。
	//  - monthly-ops-review：一律「上期」/「上期」/"previous period"（月报是滚动 30 天，见 workflows/brief_queries.go）。
	//  - daily-health-brief：两份快照 Sources[*].Meta.FetchedAt 的最大值相差 20h~28h →「昨日」/「昨日」/"yesterday"，否则「上期」。
	//  - capacity-forecast、security-posture：相差 6 天~8 天 →「上周」/「上週」/"last week"，否则「上期」。
	//  - 任一侧拿不到 FetchedAt → 「上期」。previous == nil 时返回值不会被用到，返回「上期」即可。
	return ""
}

// compareClause formats "（较昨日 −3）" / "（较昨日持平）" for a count-like fact, or "" when the
// fact has no previous value.
func compareClause(fact SummaryFact, word, language string) string {
	// TODO(codex):
	//  fact.Previous == nil → ""。
	//  delta := fact.Value - *fact.Previous，按 fact.Unit 格式化（formatSummaryNumber）：
	//   zh-CN：delta==0 →「（较{word}持平）」；否则「（较{word} −3）」「（较{word} +2）」，百分比差写「个百分点」：「（较{word} −1.2 个百分点）」。
	//   zh-TW：同上，「較」「持平」「個百分點」。
	//   en：" (flat vs {word})"、" (−3 vs {word})"、" (+1.2 pp vs {word})"。
	return ""
}

// formatSummaryNumber renders a value with its unit for a sentence: "2 条" is not its job (the rule
// supplies the measure word); it returns "2", "86.4%", "8 分钟" / "8 min".
func formatSummaryNumber(v float64, unit, language string) string {
	// TODO(codex): count → 整数；"%" → 1 位小数，去掉末尾 .0（90% 而不是 90.0%）；"min" → 取整加「分钟」/「分鐘」/" min"；
	// 其他单位 strconv.FormatFloat(v,'f',-1,64) 加空格加单位。负号用 U+2212。
	return ""
}

// nearestThreshold returns the object closest to (or furthest past) a higher-is-worse threshold,
// that is the highest value, and how many objects are at or above the warn level.
func nearestThreshold(objects []SummaryFact, t SummaryThreshold) (nearest SummaryFact, atOrAboveWarn int, ok bool) {
	// TODO(codex): objects 为空 → ok=false。nearest = Value 最大者（同值取 Object 字典序最小者）；
	// atOrAboveWarn = Value >= t.Warn 的个数。t.Warn==0 && t.Fail==0（调用方没给阈值）→ ok=false。
	return SummaryFact{}, 0, false
}

func dailyBriefSummary(cur summaryFacts, word string, opts SummaryOptions) []SummaryLine {
	// TODO(codex): 运行日报（§5.7、§4.2「日报、周报」句式）。阈值取 opts.Thresholds["disk"]（80 / 90）。
	//
	// headline =「{判断}：{告警子句}，{事件子句}；{水位子句}。」缺哪个子句就去掉哪个连同它前面的标点；
	//   判断、告警、事件三者都缺时，headline 只剩水位子句（首字母不用变）；四者都缺 → 不产出 headline。
	//   判断：active_incidents > 0 或任一 waterline >= Fail →「今日需关注」；否则「今日运行平稳」。
	//         active_incidents 与 waterline 都缺 → 不写判断（不能凭告警数下结论）。
	//   告警子句：「活跃告警 {alerts} 条」+ compareClause。
	//   事件子句：active_incidents == 0 →「无未解决事件」（不加对比）；否则「未解决事件 {n} 起」+ compareClause。
	//   水位子句（nearestThreshold）：
	//     nearest >= Fail →「{obj} 磁盘 {v} 已超过阈值 {Fail}」；
	//     atOrAboveWarn == 1 →「{obj} 磁盘 {v}，是唯一接近阈值的对象」；
	//     atOrAboveWarn > 1 →「{k} 个对象磁盘超过 {Warn}，最高为 {obj} {v}」；
	//     atOrAboveWarn == 0 →「主机磁盘均低于 {Warn}」；没有 waterline 事实 → 省略。
	// points（按序，最多 3 条，缺数据的跳过）：
	//   1. incidents_today 存在：「今日新增事件 {n} 起」，再有 incidents_avg7 就加「（7 日均值 {avg 1 位小数}）」。
	//   2. nearest >= Warn：「需关注：{obj} 磁盘 {v}（阈值 {Fail}）」；nearest >= Fail 时同样写这一条。
	//   3. approvals > 0：「待审批 {n} 单」+ compareClause；approvals == 0 → 跳过。
	// 英文：headline "Stable today: 2 active alerts (−3 vs yesterday), no open incidents; db-01 · /var/lib/pg disk at 86.4%, the only object near its threshold."
	//      判断 "Needs attention today"；事件 "{n} open incidents"；水位 "{obj} disk at {v} is over the {Fail} threshold" /
	//      "{k} objects above {Warn} disk, highest {obj} at {v}" / "all host disks below {Warn}"；
	//      points "{n} new incident(s) today (7-day average {avg})"、"Watch: {obj} disk at {v} (threshold {Fail})"、"{n} approval(s) pending"。
	// 期望句子以 rule_summary_test.go 为准；注释与测试不一致时改注释。
	// 繁体：用词按 reportText 习惯改为「告警」「條」「起」「審批」「閾值」「磁碟」「僅」等，句式不变（见测试期望）。
	return nil
}

func inspectionSummary(cur summaryFacts, rows map[string]summaryRows, hasPrevious bool, word string, opts SummaryOptions) []SummaryLine {
	// TODO(codex): 巡检报告（§5.8、§4.2「巡检、体检」句式：检查范围 + 通过情况 + 最需要处理的一项）。
	//   total = pass+warn+fail+nodata（任一缺失 → 不产出任何句子；total == 0 → 不产出）。
	//   issues = rows["changes"] 里 status ∈ {fail, warn} 的行（表最多 20 行，以 counts 为准计数，以行判断「集中在」）。
	// headline：
	//   fail+warn == 0：「本次巡检 {total} 项通过 {pass} 项，无失败与警告」+（nodata>0 时「，{nodata} 项无数据」）+「。」
	//   否则：「本次巡检 {total} 项通过 {pass} 项；{fail} 项失败」+（warn>0「、{warn} 项警告」）+ 集中子句 + 变化子句 +「。」
	//     集中子句：issues 全部同一 device_name 且同一 check_id →「集中在 {device} 的{检查名}检查」；
	//               只同设备 →「集中在 {device}」；只同检查项 →「集中在{检查名}检查」；否则「分布在 {n} 台设备」。
	//               fail==0 时把「{fail} 项失败」换成「{warn} 项警告」。
	//     变化子句（hasPrevious 才写）：统计全部 changes 行的 change：new→新增、worse→恶化，各自为 0 就不写；
	//               两者都为 0 →「，较{word}无新增问题」；否则「，较{word}新增 {a} 项、恶化 {b} 项」（省略为 0 的那项）。
	//   检查名：disk 磁盘 / memory 内存 / load 负载 / service 服务状态 / cert 证书 / time 时间同步（繁体、英文对应：
	//          磁碟、記憶體、負載、服務狀態、憑證、時間同步；disk、memory、load、service、certificate、clock）；未知 id 原样输出。
	// points（最多 3 条）：
	//   1. 「通过率 {pass/total*100 1 位小数}%」，hasPrevious 且上期 counts 齐全时加「（{word} {上期通过率}%）」。
	//   2. hasPrevious 且 change==recovered 的行数 r > 0：「较{word}恢复 {r} 项」。
	//   3. nodata > 0：「{nodata} 项无数据，结论不含这些检查」。
	// 英文 headline 例："42 checks, 39 passed; 3 failed on node-2 disk checks, 1 new since the last run."
	return nil
}

// prev is nil when there is no previous issue.
func capacitySummary(cur, prev summaryFacts, word string, opts SummaryOptions) []SummaryLine {
	// TODO(codex): 容量周报（§5.10、§4.2「容量」句式：最紧迫对象 + 到达阈值的时间 + 其余概况）。
	//   T = opts.Thresholds["disk"].Fail（90）；缺阈值 → 不产出。按 Object 把 top（当前）与 forecast（14 日后）配对，
	//   只配上 top 的对象参与计算；没有任何 top 事实 → 不产出。
	//   对每个对象：cur >= T → 已越线；fc > T 且 fc > cur → days = ceil(14 × (T − cur) / (fc − cur))（线性外推，与预测查询同口径）；
	//   其他 → 14 天内不会越线。最紧迫 = 已越线中 cur 最大者，否则 days 最小者（同值取 cur 大者）。
	// headline：
	//   有已越线：「{obj} 当前 {cur}，已超过 {T}；其余 {n−1} 个对象中 {k} 个 14 天内将达到 {T}」（k==0 时写「其余 {n−1} 个对象 14 天内不会达到阈值」）。
	//   有 days：「{obj} 预计 {days} 天后达到 {T}；其余 {n−1} 个对象 14 天内不会达到阈值」——其余对象里还有会越线的，
	//            改成「；另有 {k} 个对象 14 天内将达到 {T}」。n−1 == 0 时去掉分号后半句。
	//   都不会越线：「{n} 个对象 14 天内均不会达到 {T}，当前最高为 {obj} {cur}」。
	// points：
	//   1. 「14 日内将越线 {k} 个」（k = 已越线 + 有 days 的对象数），previous 有同口径数据时加「（{word} {k'} 个）」——
	//      上期的 k' 用上期快照的 top/forecast 按同一算法算，不是 compareClause。
	// 英文 headline 例："db-01 · /var/lib/pg is projected to reach 90% in 9 days; the other 2 objects stay below it for 14 days."
	return nil
}

func securitySummary(cur summaryFacts, word string, opts SummaryOptions) []SummaryLine {
	// TODO(codex): 安全合规周报（§5.11）。security 来源在没有任何扫描记录时把 critical/high/fixed 置空——这时不产出任何句子。
	// headline：
	//   critical > 0：「未处理严重 {c} 项、高危 {h} 项」+ high 的 compareClause +「；本周修复 {fixed} 项。」
	//   critical == 0：「未处理高危 {h} 项」+ compareClause +「，无严重项；本周修复 {fixed} 项。」
	//   fixed 缺 → 去掉「；本周修复…」。
	// points：scanned 存在 →「本周已扫描 {scanned} 台主机」。
	// 英文 headline 例："7 open high findings (−2 vs last week), no critical; 5 fixed this week."
	return nil
}

func monthlySummary(cur summaryFacts, rows map[string]summaryRows, word string, opts SummaryOptions) []SummaryLine {
	// TODO(codex): 运行月报（§5.13）。月报是滚动 30 天，比较对象是之前的 30 天，word 为「上期」。
	//   上期数值来自 KPI 的 compare.previous，不是 previous 快照；上期为 0 也要写（「上期 0 起」）。
	// headline =「本期事件 {n} 起（上期 {p} 起），{恢复子句}；{规则子句}。」
	//   incidents 缺 → 不产出 headline。上期缺 → 去掉括号。
	//   恢复子句：recover_minutes 存在：n == 1 →「恢复用时 {m}」，否则「平均恢复 {m}」，上期存在加「（上期 {m'}）」；缺 → 省略。
	//   规则子句（rules 事实，按 value 降序）：只有 1 条规则 →「告警集中在规则 {name}（{v} 次）」；
	//            ≥ 2 条时取最小的 k ≤ 3 使前 k 条之和 ≥ 全部之和的 50% →「重复告警集中在 {k} 条规则」；
	//            前 3 条都不到一半或没有 rules → 省略。
	//   (detect_minutes、adoption_pct 不进 headline，只在 KPI 卡里出现。)
	// points（最多 3 条）：
	//   1. services 有事实：「问题最集中的服务：{obj}（{v} 起）」。
	//   2. rows["major"] 存在：Total == 0 →「无 P1/P2 事件」；否则「P1/P2 事件 {Total} 起」。块不存在 → 跳过。
	//   3. rows["actions"] 存在：open = status == "open" 的行数；Total > len(Rows) 且全部返回行都是 open →
	//      「至少 {open} 项改进措施未完成」；open > 0 →「改进措施 {open} 项未完成」；open == 0 且 Total > 0 →「改进措施已全部完成」；Total == 0 → 跳过。
	// 英文 headline 例："23 incidents this period (31 before), mean recovery 14 min (22 min before); repeated alerts concentrate on 3 rules."
	return nil
}
