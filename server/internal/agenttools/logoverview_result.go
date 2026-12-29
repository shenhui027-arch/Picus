package agenttools

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/logpattern"
	"picus/internal/telemetry"
)

func (t *toolset) logOverview() agent.Tool {
	out := tool("log_overview", "日志", []string{"日志模板", "聚类", "错误趋势", "Loki"},
		brief("要知道服务及其上下游在故障前后日志变了什么时用：返回归并后的模板、前后行数和变化类型。", agent.RoleInvestigation),
		"先对比故障窗和基线的日志模板，再读原文。service、services、selector 或 all:true 选一项，上游只包含直接调用者。"+
			"模板变量用 <*>，含两窗行数、级别、服务、首次出现时间和样例。new 新出现，surge 突增，gone 消失，steady 无明显变化。unseen 基线未读全，是否新增未知。unread 故障窗未读全，是否消失未知，count=0 也未确认。"+
			"estimated、baseline_estimated 分别标记故障窗、基线的估算行数。优先展示新增或突增的 warn 及以上模板。排序按行数对数加权，低频模板也可能是根因线索。blind_spots 和 scan 说明覆盖范围及盲区。unmerged.singles 是故障窗只出现一次、未能归并的原文，值得逐条看。"+
			"用 id 归并对比，拿 sample_ref 调 log_samples 取原文。按关键字或 trace_id 查原文用 query_logql，行过滤取决于数据源支持。",
		logOverviewSchema, t.runLogOverview)
	out.Digest = digestOf(t.verdicts, func(v *logOverviewOutput) (any, string) {
		if len(v.Templates) == 0 {
			return nil, ""
		}
		short := struct {
			*logOverviewOutput
			SteadyTemplates int `json:"steady_templates"`
		}{logOverviewOutput: v}
		kept := v.Templates[:0]
		for _, item := range v.Templates {
			if item.Change == "steady" {
				short.SteadyTemplates++
				continue
			}
			item.LogQL = ""
			kept = append(kept, item)
		}
		v.Templates = kept
		return short, ""
	})
	return out
}

type logRouteSample struct {
	NS       string `json:"ns"`
	Line     string `json:"line"`
	Baseline *int64 `json:"baseline"`
}

type logRouteTemplate struct {
	ID                string           `json:"id"`
	SampleRef         string           `json:"-"`
	Change            string           `json:"change"`
	Level             string           `json:"level"`
	Service           string           `json:"service"`
	Template          string           `json:"template"`
	Count             int64            `json:"count"`
	BaselineCount     int64            `json:"baseline_count"`
	Estimated         bool             `json:"estimated"`
	BaselineEstimated bool             `json:"baseline_estimated"`
	RateRatio         float64          `json:"rate_ratio"`
	FirstNS           string           `json:"first_ns"`
	LastNS            string           `json:"last_ns"`
	Query             string           `json:"query"`
	Anchor            string           `json:"anchor"`
	Samples           []logRouteSample `json:"samples"`
}

type logRouteOverview struct {
	telemetry.LogSampleOrigin
	Lines struct {
		Fault    logClassCounts `json:"fault"`
		Baseline logClassCounts `json:"baseline"`
	} `json:"lines"`
	Templates []logRouteTemplate `json:"templates"`
	Rest      struct {
		Templates int   `json:"templates"`
		Lines     int64 `json:"lines"`
	} `json:"rest"`
	Unmerged []struct {
		Service       string           `json:"service"`
		Level         string           `json:"level"`
		Count         int64            `json:"count"`
		BaselineCount int64            `json:"baseline_count"`
		Query         string           `json:"query"`
		Sample        logRouteSample   `json:"sample"`
		Singles       []logRouteSample `json:"singles"`
	} `json:"unmerged"`
	Scan struct {
		Queries                   int              `json:"queries"`
		LinesRead                 int              `json:"lines_read"`
		SevereComplete            bool             `json:"severe_complete"`
		OtherSampled              bool             `json:"other_sampled"`
		BaselineSevereComplete    bool             `json:"baseline_severe_complete"`
		BaselineOtherSampled      bool             `json:"baseline_other_sampled"`
		OtherRareComplete         bool             `json:"other_rare_complete"`
		BaselineOtherRareComplete bool             `json:"baseline_other_rare_complete"`
		Peeled                    []logRoutePeeled `json:"peeled"`
		LimitsHit                 []string         `json:"limits_hit"`
		Failed                    []struct {
			Query string `json:"query"`
			Error string `json:"error"`
		} `json:"failed"`
		FaultSevereComplete bool `json:"fault_severe_complete"`
		Gaps                []struct {
			Window string `json:"window"`
			Levels string `json:"levels"`
			Start  int64  `json:"start"`
			End    int64  `json:"end"`
			Reason string `json:"reason"`
		} `json:"gaps"`
	} `json:"scan"`
}

type logClassCounts struct {
	Severe int64 `json:"severe"`
	Other  int64 `json:"other"`
}

type logRoutePeeled struct {
	Window    string           `json:"window"`
	Service   string           `json:"service"`
	Anchor    string           `json:"anchor"`
	Lines     int64            `json:"lines"`
	Unshaped  int64            `json:"unshaped"`
	Content   string           `json:"content"`
	Query     string           `json:"query"`
	Tails     []logRouteSample `json:"tails"`
	TailLines int64            `json:"tail_lines"`
	TailQuery string           `json:"tail_query"`
}

type logPeeled struct {
	Window       string   `json:"window"`
	Service      string   `json:"service"`
	Anchor       string   `json:"anchor"`
	Lines        int64    `json:"lines"`
	Unshaped     int64    `json:"unshaped,omitempty"`
	Content      string   `json:"content,omitempty"` // only "partial" is shown; complete stays quiet
	LogQL        string   `json:"logql,omitempty"`
	Tails        []string `json:"tails,omitempty"`
	TailLines    int      `json:"tail_lines,omitempty"`    // route count when more tails exist than were shown
	TailLogQL    string   `json:"tail_logql,omitempty"`    // lookup when some tails are omitted
	TailsOmitted int      `json:"tails_omitted,omitempty"` // tails dropped to fit the output
	rawTails     []string
	rawTailLogQL string
}

const peeledTailsBlindSpot = "scan.peeled 的 tails 是和刷屏模板前面部分相同、只有结尾不同的原文，模板和计数里看不出来，要单独看。"
const logTailBaselineUnseen = "基线未见："
const logTailBaselineUnknown = "基线未知："

type logOverviewTemplate struct {
	ID            string `json:"id"`
	SampleRef     string `json:"sample_ref"`
	Change        string `json:"change"`
	Level         string `json:"level"`
	Service       string `json:"service"`
	Count         int64  `json:"count"`
	BaselineCount int64  `json:"baseline_count"`
	Estimated     bool   `json:"estimated,omitempty"`
	// BaselineEstimated says baseline_count comes from a sample.
	BaselineEstimated bool     `json:"baseline_estimated,omitempty"`
	RateRatio         *float64 `json:"rate_ratio,omitempty"`
	FirstSeen         string   `json:"first_seen,omitempty"`
	Template          string   `json:"template"`
	Sample            string   `json:"sample,omitempty"`
	LogQL             string   `json:"logql,omitempty"`
	rawTemplate       string
	rawSample         string
}

type logOverviewSingle struct {
	Time    string `json:"time"`
	Line    string `json:"line"`
	rawLine string
}

type logUnmerged struct {
	Service       string              `json:"service"`
	Level         string              `json:"level"`
	Lines         int64               `json:"lines"`
	BaselineLines int64               `json:"baseline_lines"`
	LogQL         string              `json:"logql"`
	Sample        string              `json:"sample,omitempty"`
	Singles       []logOverviewSingle `json:"singles,omitempty"`
	Note          string              `json:"note"`
	rawSample     string
}

type logOverviewOutput struct {
	rcaEvidenceScope
	SourceKind      string      `json:"source_kind,omitempty"`
	Scope           logScope    `json:"scope"`
	FaultWindow     windowOut   `json:"fault_window"`
	BaselineWindows []windowOut `json:"baseline_windows"`
	BaselineSkipped []windowOut `json:"baseline_skipped,omitempty"`
	Lines           struct {
		Fault    logWindowCounts `json:"fault"`
		Baseline logWindowCounts `json:"baseline"`
	} `json:"lines"`
	Templates []logOverviewTemplate `json:"templates"`
	Others    struct {
		Templates int    `json:"templates"`
		Lines     int64  `json:"lines"`
		Note      string `json:"note"`
	} `json:"others"`
	Unmerged []logUnmerged `json:"unmerged,omitempty"`
	Scan     struct {
		LokiQueries         int         `json:"loki_queries"`
		LinesRead           int         `json:"lines_read"`
		WarnPlus            string      `json:"warn_plus"`
		OtherLevels         string      `json:"other_levels"`
		BaselineWarnPlus    string      `json:"baseline_warn_plus"`
		BaselineOtherLevels string      `json:"baseline_other_levels"`
		Peeled              []logPeeled `json:"peeled,omitempty"`
		LimitsHit           []string    `json:"limits_hit,omitempty"`
		FailedQueries       int         `json:"failed_queries"`
	} `json:"scan"`
	Coverage     logCoverage `json:"coverage"`
	BlindSpots   []string    `json:"blind_spots"`
	Next         string      `json:"next"`
	tailsUnseen  int
	tailsUnknown int
	tailsUnshown int
}

// logCoverage says how much of the two windows the overview read, each on its own, and which spans
// it missed. Only a complete one may be concluded as normal: a partial one shows nothing in what it
// read, the rest is unknown.
type logCoverage struct {
	Status      string   `json:"status"`   // Complete coverage allows sampling below warn.
	Fault       string   `json:"fault"`    // Either complete or partial.
	Baseline    string   `json:"baseline"` // Either complete, partial, or none.
	Missing     []logGap `json:"missing,omitempty"`
	MissingMore int      `json:"missing_more,omitempty"`
}

type logGap struct {
	Window string `json:"window"`
	Levels string `json:"levels"`
	Start  string `json:"start"`
	End    string `json:"end"`
	Reason string `json:"reason"`
}

type logWindowCounts struct {
	WarnPlus int64 `json:"warn_plus"`
	Other    int64 `json:"other"`
}

func (t *toolset) logSpansOut(spans []logpattern.Span) []windowOut {
	out := make([]windowOut, 0, len(spans))
	for _, s := range spans {
		out = append(out, windowOut{t.formatTime(s.Start), t.formatTime(s.End)})
	}
	return out
}

func (t *toolset) overviewCoverage(resp logRouteOverview, fault window, baseline []logpattern.Span) logCoverage {
	scan := resp.Scan
	coverage := logCoverage{Status: "partial", Fault: "partial", Baseline: "none"}
	faultSevereComplete := scan.SevereComplete || scan.FaultSevereComplete
	var faultMissing, baselineMissing, faultWarnMissing, baselineWarnMissing bool
	for _, gap := range scan.Gaps {
		coverage.Missing = append(coverage.Missing, logGap{
			Window: gap.Window, Levels: gap.Levels, Reason: gap.Reason,
			Start: t.formatTime(time.Unix(gap.Start, 0)), End: t.formatTime(time.Unix(gap.End, 0)),
		})
		switch gap.Window {
		case "fault":
			faultMissing = true
			faultWarnMissing = faultWarnMissing || gap.Levels == "warn_plus"
		case "baseline":
			baselineMissing = true
			baselineWarnMissing = baselineWarnMissing || gap.Levels == "warn_plus"
		}
	}
	if !faultSevereComplete && !faultWarnMissing {
		coverage.Missing = append(coverage.Missing, logGap{
			Window: "fault", Levels: "warn_plus", Reason: "partial",
			Start: t.formatTime(fault.start), End: t.formatTime(fault.end),
		})
	}
	if !scan.BaselineSevereComplete && !baselineWarnMissing {
		for _, span := range baseline {
			coverage.Missing = append(coverage.Missing, logGap{
				Window: "baseline", Levels: "warn_plus", Reason: "partial",
				Start: t.formatTime(span.Start), End: t.formatTime(span.End),
			})
		}
	}
	if faultSevereComplete && !faultMissing {
		coverage.Fault = "complete"
	}
	if len(baseline) > 0 {
		coverage.Baseline = "partial"
		if scan.BaselineSevereComplete && !baselineMissing {
			coverage.Baseline = "complete"
		}
	}
	if coverage.Fault == "complete" && coverage.Baseline == "complete" && len(scan.Failed) == 0 {
		coverage.Status = "complete"
	}
	const maxMissing = 6
	if len(coverage.Missing) > maxMissing {
		coverage.MissingMore = len(coverage.Missing) - maxMissing
		coverage.Missing = coverage.Missing[:maxMissing]
	}
	return coverage
}

func logWarnPlus(level string) bool {
	switch strings.ToLower(level) {
	case "warn", "warning", "error", "err", "fatal", "critical", "crit", "panic", "emerg", "alert":
		return true
	}
	return false
}

// Both overviews and RCA register the complete template set before reducing the model output.
func (t *toolset) readLogOverview(ctx context.Context, user auth.User, fault window, scope logScope, baseline []logpattern.Span) (logRouteOverview, error) {
	pairs := make([]string, 0, len(baseline))
	for _, s := range baseline {
		pairs = append(pairs, fmt.Sprintf("%d-%d", s.Start.Unix(), s.End.Unix()))
	}
	q := url.Values{"query": {scope.Selector}, "baseline": {strings.Join(pairs, ",")}}
	fault.values(q)
	runID, _ := agent.RunID(ctx)
	key := templateKey{runID: runID, userID: user.ID}

	var resp logRouteOverview
	if err := t.get(ctx, user, "/api/v1/telemetry/logs/overview", q, &resp); err != nil {
		return resp, err
	}

	// Canonicalize the selector for the reference without changing the query sent to Loki.
	selector := strings.TrimSpace(scope.Selector)
	if len(scope.Services) > 0 {
		names := slices.Clone(scope.Services)
		slices.Sort(names)
		selector = logSelector(slices.Compact(names), scope.serviceLabel, scope.environmentLabel, scope.Environment)
	}
	if matchers, err := parser.ParseMetricSelector(selector); err == nil {
		parts := make([]string, 0, len(matchers))
		for _, matcher := range matchers {
			parts = append(parts, matcher.String())
		}
		slices.Sort(parts)
		selector = "{" + strings.Join(slices.Compact(parts), ",") + "}"
	}
	q.Set("query", selector)
	resp.LogSampleOrigin.Bind(q)
	// The same selector may serve a plain request and an unverified fallback.
	// Keep those references separate without changing the query sent to the source.
	if scope.requestedEnvironment != "" {
		q.Set("requested_environment", scope.requestedEnvironment)
	}
	evidence := scope.evidenceScope()
	queryKey := q.Encode()
	stamp := t.now()
	for i := range resp.Templates {
		item := &resp.Templates[i]
		sum := sha256.Sum256([]byte(queryKey + ":" + item.ID))
		item.SampleRef = fmt.Sprintf("S%x:%s", sum[:8], item.ID)
		key.ref = item.SampleRef
		t.templates.put(key, templateEntry{
			evidence: evidence,
			query:    item.Query, text: item.Template, service: item.Service, level: item.Level, anchor: item.Anchor,
			origin: resp.LogSampleOrigin, fault: fault, baseline: baseline, inserted: stamp,
		})
	}
	return resp, nil
}

func (t *toolset) selectLogTemplates(out *logOverviewOutput, resp logRouteOverview) map[string]int {
	out.Others.Templates, out.Others.Lines = resp.Rest.Templates, resp.Rest.Lines
	out.Others.Note = "其余模板与基线相比没有明显变化，或排在后面；需要时按服务缩小范围再看"
	selected := make(map[int]bool)
	var selectionOrder []int
	// The route owns change priority, so preserve its order when selecting evidence.
	for i, item := range resp.Templates {
		if item.Change != "steady" && len(selected) < 12 {
			selected[i] = true
			selectionOrder = append(selectionOrder, i)
		}
	}
	for i, item := range resp.Templates {
		if item.Change == "steady" && logWarnPlus(item.Level) && len(selected) < 12 {
			selected[i] = true
			selectionOrder = append(selectionOrder, i)
		}
	}
	changes := make(map[string]int)
	for i, item := range resp.Templates {
		if item.Change != "steady" {
			changes[item.Change]++
		}
		if !selected[i] {
			out.Others.Templates++
			out.Others.Lines += item.Count
		}
	}
	for _, i := range selectionOrder {
		item := resp.Templates[i]
		entry := logOverviewTemplate{
			ID: item.ID, SampleRef: item.SampleRef, Change: item.Change, Level: item.Level, Service: item.Service,
			Count: item.Count, BaselineCount: item.BaselineCount, Estimated: item.Estimated, BaselineEstimated: item.BaselineEstimated,
			Template: clip(item.Template, 300), LogQL: item.Query, rawTemplate: item.Template,
		}
		if ns, err := strconv.ParseInt(item.FirstNS, 10, 64); err == nil {
			entry.FirstSeen = t.formatTime(time.Unix(0, ns))
		}
		if item.Change == "surge" {
			ratio := item.RateRatio
			entry.RateRatio = &ratio
		}
		if len(item.Samples) > 0 {
			entry.rawSample = singleLine(item.Samples[0].Line)
			entry.Sample = clip(entry.rawSample, 240)
		}
		out.Templates = append(out.Templates, entry)
	}
	return changes
}

func (t *toolset) runLogOverview(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		scopeArgs
		timeArgs
		Environment   string `json:"environment"`
		BaselineStart string `json:"baseline_start"`
		BaselineEnd   string `json:"baseline_end"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if err := a.scopeArgs.validate(); err != nil {
		return agent.ToolResult{}, err
	}
	if a.LookbackMinutes != nil && *a.LookbackMinutes > 360 {
		return agent.ToolResult{}, userError("故障时间窗不能超过 6 小时：请缩短，或分段查看")
	}
	fault, err := t.logWindow(a.timeArgs, 30, 360)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if fault.end.Sub(fault.start) > 6*time.Hour {
		return agent.ToolResult{}, userError("故障时间窗不能超过 6 小时：请缩短，或分段查看")
	}
	env := strings.TrimSpace(a.Environment)
	scope, blind := t.overviewScope(ctx, user, a.scopeArgs, env)
	var conflict bool
	if env != "" && scope.How == "selector" {
		// Leave explicit selectors intact. Only an exact environment matcher
		// establishes the scope; a matcher excluding the request rules it out.
		_, names := telemetry.ServiceScopeLabels()
		matchers, err := parser.ParseMetricSelector(scope.Selector)
		if err != nil {
			return agent.ToolResult{}, userError("日志流选择器无效")
		}
		for _, matcher := range matchers {
			if !slices.Contains(names, matcher.Name) {
				continue
			}
			if !matcher.Matches(env) {
				conflict = true
				scope.Environment = ""
				break
			}
			if matcher.Type == labels.MatchEqual {
				scope.Environment = env
			}
		}
		if !conflict && scope.Environment == "" {
			_, _, conflict = t.logEnvironment(ctx, user, fault, env)
		}
	} else if env != "" {
		label, note, other := t.logEnvironment(ctx, user, fault, env)
		if label != "" {
			scope.setEnvironment(label, env)
		} else {
			conflict = other || scope.environmentConflict
			blind = append(blind, note)
		}
	}
	baseline, skipped, baselineBlind, err := t.overviewBaseline(ctx, user, fault, scope, a.BaselineStart, a.BaselineEnd)
	if err != nil {
		return agent.ToolResult{}, err
	}
	blind = append(blind, baselineBlind...)
	out := logOverviewOutput{
		rcaEvidenceScope: scope.evidenceScope(),
		Scope:            scope, FaultWindow: windowOut{t.formatTime(fault.start), t.formatTime(fault.end)},
		BaselineWindows: t.logSpansOut(baseline), BaselineSkipped: t.logSpansOut(skipped),
		Templates: []logOverviewTemplate{}, BlindSpots: blind,
		Next: "用模板的 sample_ref 调 log_samples 取原文，按标签或 trace_id 查找用 query_logql",
	}
	if out.ScopeUnverified {
		out.BlindSpots = append(out.BlindSpots, "日志作用域未确认，不能用来排除目标环境的异常")
	}
	if conflict {
		out.Scope.Selector = ""
		out.Coverage = logCoverage{Status: "partial", Fault: "partial", Baseline: "none"}
		out.Scan.WarnPlus, out.Scan.BaselineWarnPlus = "incomplete", "incomplete"
		out.BlindSpots = append(out.BlindSpots, "环境冲突，已跳过故障窗和基线日志查询")
		out.Next = "请核对日志环境标签或指定带目标环境的选择器"
		if err := out.fit(); err != nil {
			return agent.ToolResult{}, err
		}
		return fault.withSpan(result(out, summaryNoData))
	}
	resp, err := t.readLogOverview(ctx, user, fault, scope, baseline)
	if err != nil {
		return agent.ToolResult{}, err
	}
	out.SourceKind = resp.SourceKind
	if resp.SupportsLineFilters() {
		out.Next = "用模板的 sample_ref 调 log_samples 取原文；按关键字或 trace_id 精确查找用 query_logql"
	}
	out.Lines.Fault = logWindowCounts{resp.Lines.Fault.Severe, resp.Lines.Fault.Other}
	out.Lines.Baseline = logWindowCounts{resp.Lines.Baseline.Severe, resp.Lines.Baseline.Other}
	changes := t.selectLogTemplates(&out, resp)
	if err := t.addUnmergedLogs(&out, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	if err := t.addLogScan(&out, &resp, changes["unread"]); err != nil {
		return agent.ToolResult{}, err
	}
	out.Coverage = t.overviewCoverage(resp, fault, baseline)
	lines := resp.Lines.Fault.Severe + resp.Lines.Fault.Other
	if lines == 0 && out.Coverage.Fault == "complete" {
		out.BlindSpots = append(out.BlindSpots, "故障时间窗里这个范围没有任何日志：可能是选择器不对、日志没有采集，或服务已经不再输出日志——这里无法区分。")
	}
	verdict := t.overviewVerdict(out, resp, changes, fault)
	summary, err := out.fitSummary(changes, lines, resp.Scan.SevereComplete)
	if err != nil {
		return agent.ToolResult{}, err
	}
	finish := fault.withTargets(out.evidenceTargets(&resp, a.Service))
	if verdict != "" {
		return finish(concluded(out, summary, verdict))
	}
	return finish(result(out, summary))
}

// Determine whether the scan contains a signal before reducing the output. The summary
// counts only the single lines the reader can still see after fitting.
func (out *logOverviewOutput) fitSummary(changes map[string]int, lines int64, severeComplete bool) (string, error) {
	changed := changes["new"] + changes["surge"] + changes["gone"]
	partialWithoutSignal := (out.ScopeUnverified || out.Coverage.Status != "complete") && changed == 0 && out.tailsUnseen == 0 && !logUnmergedHasSignal(out.Unmerged)
	if err := out.fit(); err != nil {
		return "", err
	}
	n := changed + changes["unseen"] + changes["unread"]
	summary := fmt.Sprintf("%d 个模板有变化（新出现 %d，突增 %d，消失 %d，基线未读全 %d），故障窗共 %d 行", n, changes["new"], changes["surge"], changes["gone"], changes["unseen"], lines)
	if changes["unread"] > 0 {
		summary += fmt.Sprintf("；故障窗未读全、无法判断是否消失 %d", changes["unread"])
	}
	if !severeComplete {
		summary += "；warn 及以上没有读全"
	}
	singles := 0
	for _, item := range out.Unmerged {
		singles += len(item.Singles)
	}
	if singles > 0 {
		summary += fmt.Sprintf("；不可归并的流里有 %d 条只出现一次的原文", singles)
	}
	if lines == 0 && out.Coverage.Fault == "complete" {
		// Nothing logged in the fault window: a report cannot lean on it as an observation (NoData).
		summary = summaryNoLogs
	} else if partialWithoutSignal {
		var unread []string
		if out.Coverage.Fault != "complete" {
			unread = append(unread, "故障窗")
		}
		if out.Coverage.Baseline == "partial" {
			unread = append(unread, "基线")
		}
		var reasons []string
		if out.ScopeUnverified {
			reasons = append(reasons, "日志作用域未确认")
		}
		if len(unread) > 0 {
			reasons = append(reasons, strings.Join(unread, "、")+"没有读全")
		}
		if out.Coverage.Baseline == "none" {
			reasons = append(reasons, "基线缺失")
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "有查询失败")
		}
		summary = fmt.Sprintf("%s：已读部分未见新出现、突增或消失的模板，其余未知（%s）；故障窗已读 %d 行", summaryPartial, strings.Join(reasons, "、"), lines)
	}
	var tailSummary []string
	if out.tailsUnseen > 0 {
		tailSummary = append(tailSummary, fmt.Sprintf("基线未见 %d 条", out.tailsUnseen))
	}
	if out.tailsUnknown > 0 {
		tailSummary = append(tailSummary, fmt.Sprintf("基线未知 %d 条", out.tailsUnknown))
	}
	if out.tailsUnshown > 0 {
		tailSummary = append(tailSummary, fmt.Sprintf("未展示待查 %d 行", out.tailsUnshown))
	}
	if len(tailSummary) > 0 && summary != summaryNoLogs {
		summary += "；刷屏尾部：" + strings.Join(tailSummary, "，") + "（scan.peeled）"
	}
	return summary, nil
}

// overviewVerdict is the conclusion of a log overview that read what it was asked (coverage
// complete) and found no change: no template new, surged, gone or unreadable against the baseline,
// and no stream that could not be merged showing anything at warn or worse that the baseline did
// not, or a line seen only once. Fault tails without a confirmed baseline match also block it.
// A fault window read through with no line in it is no data. "" when
// there is something to read, or when part of either window was not read: what was read showing
// nothing says nothing of the rest, so it is no shortcut. The blind spots of the overview go with
// it, all but the one every overview has.
func (t *toolset) overviewVerdict(out logOverviewOutput, resp logRouteOverview, changes map[string]int, fault window) string {
	if t.verdicts.Off || out.ScopeUnverified {
		return ""
	}
	var blind []string
	for _, b := range out.BlindSpots {
		if !strings.HasPrefix(b, "只看了日志") && !strings.HasPrefix(b, "故障时间窗里这个范围没有任何日志") {
			blind = append(blind, b)
		}
	}
	subject := quoted(out.Scope.Selector)
	if len(out.Scope.Services) > 0 {
		subject = fmt.Sprintf("%d 个服务（%s）", len(out.Scope.Services), strings.Join(out.Scope.Services[:min(len(out.Scope.Services), 8)], "、"))
		if len(out.Scope.Services) > 8 {
			subject = fmt.Sprintf("%d 个服务（%s 等）", len(out.Scope.Services), strings.Join(out.Scope.Services[:8], "、"))
		}
	}
	store := cmp.Or(resp.SourceKind, "Loki")
	source := store + "，无基线"
	if n := len(out.BaselineWindows); n > 0 {
		source = fmt.Sprintf("%s，对照基线 %s 至 %s", store, out.BaselineWindows[0].Start, out.BaselineWindows[n-1].End)
	}
	lines := resp.Lines.Fault.Severe + resp.Lines.Fault.Other
	if lines == 0 {
		if out.Coverage.Fault != "complete" {
			return ""
		}
		return noDataConclusion("log_overview", subject, t.span(fault), source, "故障窗里这个范围没有任何日志",
			"可能是选择器不对、日志没有采集，或服务已经不再输出日志。", blind...)
	}
	if changes["new"]+changes["surge"]+changes["gone"]+changes["unseen"]+changes["unread"] > 0 || len(out.BaselineWindows) == 0 {
		return ""
	}
	if out.tailsUnseen+out.tailsUnknown+out.tailsUnshown > 0 {
		return ""
	}
	if logUnmergedHasSignal(out.Unmerged) || out.Coverage.Status != "complete" {
		return ""
	}
	templates := len(resp.Templates) + resp.Rest.Templates
	found := fmt.Sprintf("故障窗 %d 行（warn 及以上 %d 行）归并为 %d 个模板，与基线相比没有新出现、突增或消失的模板", lines, resp.Lines.Fault.Severe, templates)
	steadyWarn := 0
	for _, item := range resp.Templates {
		if item.Change == "steady" && logWarnPlus(item.Level) {
			steadyWarn++
		}
	}
	if steadyWarn > 0 {
		found += fmt.Sprintf("；其中 %d 个 warn 及以上的模板在基线里同样存在、行数持平", steadyWarn)
	}
	return normalConclusion("log_overview", subject, t.span(fault), source, found, blind...)
}

// Progressive shrinking preserves counts and caveats before sacrificing evidence detail.
func (out *logOverviewOutput) fit() error {
	for stage := 0; ; stage++ {
		size, err := logJSONSize(out)
		if err != nil {
			return err
		}
		if size <= 8000 {
			return nil
		}
		switch stage {
		case 0:
			// Spend template places before shortening evidence that may hold a one-off cause.
			for i := len(out.Templates) - 1; i >= 0; i-- {
				if out.Templates[i].Change == "steady" {
					out.Others.Templates++
					out.Others.Lines += out.Templates[i].Count
					out.Templates = append(out.Templates[:i], out.Templates[i+1:]...)
					stage--
					break
				}
			}
		case 1, 2:
			limit := 160
			if stage == 2 {
				limit = 100
			}
			for i := range out.Templates {
				out.Templates[i].Sample = clip(out.Templates[i].rawSample, limit)
			}
			for i := range out.Unmerged {
				out.Unmerged[i].Sample = clip(out.Unmerged[i].rawSample, limit)
			}
		case 3:
			for i := range out.Templates {
				out.Templates[i].Template = clip(out.Templates[i].rawTemplate, 200)
			}
		case 4:
			if len(out.Unmerged) > 3 {
				// Whole-entry trimming must not discard singles while templates still have places.
				kept := out.Unmerged[:3]
				omitted := 0
				for _, item := range out.Unmerged[3:] {
					if len(item.Singles) > 0 {
						kept = append(kept, item)
					} else {
						omitted++
					}
				}
				out.Unmerged = kept
				if omitted > 0 {
					out.BlindSpots = append(out.BlindSpots, fmt.Sprintf("输出大小受限，未归并日志保留前 3 项和含 singles 的项，省略了 %d 项。", omitted))
				}
			}
		case 5, 6, 7:
			limit := 10 - (stage-5)*2
			if len(out.Templates) > limit {
				for _, item := range out.Templates[limit:] {
					out.Others.Templates++
					out.Others.Lines += item.Count
				}
				out.Templates = out.Templates[:limit]
			}
		case 8:
			omitted := false
			for i := range out.Templates {
				if out.Templates[i].Change == "steady" && out.Templates[i].LogQL != "" {
					out.Templates[i].LogQL = ""
					omitted = true
				}
			}
			if omitted {
				out.BlindSpots = append(out.BlindSpots, "输出大小受限，steady 模板省略了 logql；仍可用 sample_ref 调 log_samples。")
			}
		case 9:
			for i := range out.Unmerged {
				for j := range out.Unmerged[i].Singles {
					single := &out.Unmerged[i].Singles[j]
					single.Line = clip(single.rawLine, 120)
				}
			}
		case 10:
			for i := range out.Scan.Peeled {
				bucket := &out.Scan.Peeled[i]
				for j, raw := range bucket.rawTails {
					runes := []rune(raw)
					if len(runes) <= 200 {
						continue
					}
					stamp, line, _ := strings.Cut(raw, " ")
					prefix := stamp + " "
					switch {
					case strings.HasPrefix(line, logTailBaselineUnseen):
						prefix += logTailBaselineUnseen
					case strings.HasPrefix(line, logTailBaselineUnknown):
						prefix += logTailBaselineUnknown
					}
					bucket.Tails[j] = prefix + "…" + string(runes[len(runes)-160:])
				}
			}
		case 11:
			for i := range out.Scan.Peeled {
				bucket := &out.Scan.Peeled[i]
				if len(bucket.Tails) == 0 {
					continue
				}
				bucket.TailsOmitted = len(bucket.Tails)
				bucket.Tails = nil
				if bucket.rawTailLogQL != "" {
					bucket.TailLogQL = bucket.rawTailLogQL
				}
			}
			if i := slices.Index(out.BlindSpots, peeledTailsBlindSpot); i >= 0 {
				out.BlindSpots[i] = "输出大小受限，scan.peeled 省略了 tails（tails_omitted 条），可用 tail_logql 经 query_logql 取原文。"
			}
		case 12:
			omitted := false
			for i := range out.Scan.Peeled {
				if len(out.Scan.Peeled[i].TailLogQL) > 1500 {
					out.Scan.Peeled[i].TailLogQL = ""
					omitted = true
				}
			}
			if omitted {
				out.BlindSpots = append(out.BlindSpots, "tail_logql 过长已省略，可按 scan.peeled 的服务和 anchor 用 query_logql 在故障窗内补查。")
			}
		default:
			return userError("日志概览按规则缩减后仍超过 8000 字节，请缩小服务范围或简化 selector 后重试")
		}
	}
}
