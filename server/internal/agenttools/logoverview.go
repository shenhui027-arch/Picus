package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/logpattern"
	"picus/internal/telemetry"
)

type scopeArgs struct {
	All      bool     `json:"all"`
	Service  string   `json:"service"`
	Services []string `json:"services"`
	Selector string   `json:"selector"`
}

const logScopeProperties = `
    "all": {"type":"boolean","description":"为 true 时查看所有有服务标签的日志。与 service、services、selector 互斥。"},
    "service": {"type":"string","description":"一个服务名；log_overview 会包含它的上下游依赖。"},
    "services": {"type":"array","minItems":1,"maxItems":30,"items":{"type":"string"},"description":"只看这些服务，不扩展依赖。"},
    "selector": {"type":"string","description":"Loki 流选择器，不能带管道。"},
    "start": {"type":"string","description":"开始时间，RFC3339；与 lookback_minutes 二选一。"},
    "end": {"type":"string","description":"结束时间，RFC3339，默认现在。"}`

const logStatsSchema = `{"type":"object","additionalProperties":false,"properties":{` + logScopeProperties + `,
    "lookback_minutes":{"type":"integer","minimum":1,"maximum":1440,"default":60}
}}`

const logOverviewSchema = `{"type":"object","additionalProperties":false,"properties":{` + logScopeProperties + `,
    "environment":{"type":"string","description":"只看这个部署环境的日志；告警带了就照抄。"},
    "lookback_minutes":{"type":"integer","minimum":1,"maximum":360,"default":30},
    "baseline_start":{"type":"string","description":"RFC3339，与 baseline_end 同填。自动基线取故障前 2 倍窗长（10 分钟至 2 小时），尽量跳过同范围旧告警，最多回看 24 小时。"},
    "baseline_end":{"type":"string","description":"RFC3339，不晚于故障开始。"}
}}`

const logSamplesSchema = `{"type":"object","additionalProperties":false,"required":["ref"],"properties":{
    "ref":{"type":"string","pattern":"^S[0-9a-f]{16}:T-[0-9a-f]{6}$","description":"使用 log_overview 返回的 sample_ref 或 get_rca_candidates 返回的 sample_refs 中的一项。"},
    "order":{"type":"string","enum":["first","peak","latest"],"default":"first"},
    "limit":{"type":"integer","minimum":1,"maximum":20,"default":5},
    "window":{"type":"string","enum":["fault","baseline"],"default":"fault"}
}}`

var logServiceName = regexp.MustCompile(`^[A-Za-z0-9_.:/-]+$`)

func (a scopeArgs) validate() error {
	n := 0
	if a.All {
		n++
	}
	if a.Service != "" {
		n++
	}
	if a.Services != nil {
		n++
	}
	if a.Selector != "" {
		n++
	}
	if n != 1 {
		return userError("service、services、selector 或 all:true 只能选一项")
	}
	if a.Selector != "" {
		if !strings.HasPrefix(a.Selector, "{") || !strings.HasSuffix(a.Selector, "}") || strings.Contains(a.Selector, "|") {
			return userError("selector 只能是流选择器，不能带管道；要过滤内容请用 query_logql")
		}
		return nil
	}
	if a.Services != nil && (len(a.Services) < 1 || len(a.Services) > 30) {
		return userError("services 必须包含 1 到 30 个服务名")
	}
	names := a.Services
	if a.Service != "" {
		names = []string{a.Service}
	}
	for _, name := range names {
		if !logServiceName.MatchString(name) {
			return userError("服务名里有不支持的字符：%s", name)
		}
	}
	return nil
}

func (t *toolset) logServiceLabel(ctx context.Context, user auth.User) string {
	var body struct {
		Label string `json:"loki_service_label"`
	}
	if err := t.get(ctx, user, "/api/v1/telemetry/logs/service-label", nil, &body); err == nil && body.Label != "" {
		return body.Label
	}
	return config.DefaultLokiServiceLabels()[0]
}

func logSelector(names []string, serviceLabel, label, value string) string {
	if serviceLabel == "" {
		serviceLabel = config.DefaultLokiServiceLabels()[0]
	}
	suffix := "}"
	if label != "" {
		suffix = ", " + label + "=" + strconv.Quote(value) + suffix
	}
	if len(names) == 0 {
		return "{" + serviceLabel + `=~".+"` + suffix
	}
	quote := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}
	if len(names) == 1 {
		return "{" + serviceLabel + "=" + quote(names[0]) + suffix
	}
	escaped := make([]string, len(names))
	for i, name := range names {
		escaped[i] = regexp.QuoteMeta(name)
	}
	return "{" + serviceLabel + "=~" + quote(strings.Join(escaped, "|")) + suffix
}

func (t *toolset) exactLogScope(ctx context.Context, user auth.User, a scopeArgs) logScope {
	if a.Selector != "" {
		return logScope{How: "selector", Selector: a.Selector}
	}
	names := a.Services
	if a.Service != "" {
		names = []string{a.Service}
	}
	label := t.logServiceLabel(ctx, user)
	how := "services"
	if a.All {
		how = "all"
	}
	return logScope{How: how, Services: names, Selector: logSelector(names, label, "", ""), serviceLabel: label}
}

func (t *toolset) logWindow(a timeArgs, def, maxMinutes int) (window, error) {
	if a.LookbackMinutes != nil && (*a.LookbackMinutes < 1 || *a.LookbackMinutes > maxMinutes) {
		return window{}, userError("lookback_minutes 必须在 1 到 %d 之间", maxMinutes)
	}
	w, err := t.resolveWindow(a, def)
	if err != nil {
		return window{}, err
	}
	if !w.end.After(w.start) {
		return window{}, userError("start 必须早于 end")
	}
	return w, nil
}

func (t *toolset) logStats() agent.Tool {
	return tool("log_stats", "日志", []string{"日志聚合", "频次", "Loki", "statistics"},
		brief("要看日志量按级别、服务和时间怎么分布时用：返回行数统计，不含日志原文。"),
		"日志行数的分布，不取原文：时间窗内按级别、按服务（每个服务再分级别）的行数，以及按级别的时间走势。何时用：先看哪个服务、哪个级别的日志在什么时候变多，再决定看谁的概览。参数：service、services、selector 或 all:true 选一项。按数据源统计，覆盖不完整时不得视为全量。", logStatsSchema, t.runLogStats)
}

type logStatsLevel struct {
	Level string `json:"level"`
	Count int64  `json:"count"`
}

type logStatsService struct {
	Service string           `json:"service"`
	Count   int64            `json:"count"`
	Levels  map[string]int64 `json:"levels"`
}

type logOtherServices struct {
	Services int   `json:"services"`
	Count    int64 `json:"count"`
}

func (t *toolset) runLogStats(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		scopeArgs
		timeArgs
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if err := a.scopeArgs.validate(); err != nil {
		return agent.ToolResult{}, err
	}
	w, err := t.logWindow(a.timeArgs, 60, 1440)
	if err != nil {
		return agent.ToolResult{}, err
	}
	selector := t.exactLogScope(ctx, user, a.scopeArgs).Selector
	q := url.Values{"query": {selector}}
	w.values(q)
	var resp struct {
		telemetry.LogEvidence
		ServiceLabel  string            `json:"service_label"`
		Total         *int64            `json:"total"`
		Levels        []logStatsLevel   `json:"levels"`
		Services      []logStatsService `json:"services"`
		OtherServices logOtherServices  `json:"other_services"`
		Step          int               `json:"step"`
		Points        []struct {
			Time   int64            `json:"time"`
			Counts map[string]int64 `json:"counts"`
		} `json:"points"`
	}
	if err := t.get(ctx, user, "/api/v1/telemetry/logs/stats", q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	type point struct {
		Time   string           `json:"time"`
		Counts map[string]int64 `json:"counts"`
	}
	out := struct {
		telemetry.LogEvidence
		PartialResult bool              `json:"partial,omitempty"`
		Selector      string            `json:"selector"`
		Window        windowOut         `json:"window"`
		Total         *int64            `json:"total,omitempty"`
		Levels        []logStatsLevel   `json:"levels"`
		Services      []logStatsService `json:"services"`
		OtherServices logOtherServices  `json:"other_services"`
		Timeline      struct {
			StepSeconds int     `json:"step_seconds"`
			Points      []point `json:"points"`
		} `json:"timeline"`
		Note string `json:"note,omitempty"`
	}{Selector: selector, Window: w.out(), Total: resp.Total, Levels: append([]logStatsLevel{}, resp.Levels...), Services: append([]logStatsService{}, resp.Services...), OtherServices: resp.OtherServices}
	out.Timeline.StepSeconds = resp.Step
	out.Timeline.Points = []point{}
	for _, p := range resp.Points {
		out.Timeline.Points = append(out.Timeline.Points, point{t.formatTime(time.UnixMilli(p.Time)), p.Counts})
	}
	out.Include(resp.LogEvidence)
	if out.Partial() {
		// A seen error remains evidence, but cannot make a partial distribution
		// eligible for a chart or ranking that requires a complete result.
		out.PartialResult = true
		out.Note = partialLogsNote
	} else if resp.Total == nil {
		return agent.ToolResult{}, userError("日志统计缺少总行数，无法确认查询结果")
	} else if *resp.Total == 0 {
		out.Note = noLogsNote
	}
	k := len(resp.Services) + resp.OtherServices.Services
	var errors, fatal, warnings, unknown int64
	for _, level := range resp.Levels {
		switch logpattern.NormalizeLevel(level.Level) {
		case logpattern.LevelError:
			errors += level.Count
		case logpattern.LevelFatal:
			fatal += level.Count
		case logpattern.LevelWarn:
			warnings += level.Count
		case logpattern.LevelUnknown:
			if level.Level == "" || strings.EqualFold(level.Level, "unknown") {
				unknown += level.Count
			}
		}
	}
	warnPlus := errors + fatal + warnings
	for {
		size, err := logJSONSize(out)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if size <= 3000 {
			break
		}
		if len(out.Services) == 0 {
			return agent.ToolResult{}, userError("日志统计超过 3000 字节，请缩小服务范围或简化 selector 后重试")
		}
		i := len(out.Services) - 1
		out.OtherServices.Services++
		out.OtherServices.Count += out.Services[i].Count
		out.Services = out.Services[:i]
	}
	// An unverified scope has no total. Preserve that distinction from both
	// a verified empty range and an incomplete read that returned zero rows.
	if resp.Total == nil || (out.Partial() && *resp.Total == 0) {
		return w.withSpan(result(out, summaryPartial))
	}
	total := *resp.Total
	summary := fmt.Sprintf("共 %d 行，%d 个服务", total, k)
	if out.Partial() {
		summary = fmt.Sprintf("已统计 %d 行", total)
	}
	if errors > 0 {
		summary += fmt.Sprintf("，error %d 行", errors)
	}
	if fatal > 0 {
		summary += fmt.Sprintf("，fatal %d 行", fatal)
	}
	if warnings > 0 {
		summary += fmt.Sprintf("，warn %d 行", warnings)
	}
	var targets []agent.Target
	if total == 0 {
		summary = summaryNoLogs
	} else {
		for _, item := range resp.Services {
			// The stats route uses this bucket for lines that carry no service label.
			if item.Service == "(无 "+cmp.Or(resp.ServiceLabel, config.DefaultLokiServiceLabels()[0])+")" {
				continue
			}
			targets = appendTarget(targets, map[string]string{"service_name": item.Service})
		}
	}
	finish := w.withTargets(targets)
	if out.Partial() {
		return finish(result(out, partialLogSummary(summary, warnPlus > 0)))
	}
	if t.verdicts.Off {
		return finish(result(out, summary))
	}
	source := cmp.Or(out.SourceKind, "Loki")
	if total == 0 {
		return w.withSpan(concluded(out, summary, noDataConclusion("log_stats", quoted(selector), t.span(w), source, "没有日志", noLogsCaveat)))
	}
	gaps := 0
	for _, p := range resp.Points {
		var n int64
		for _, c := range p.Counts {
			n += c
		}
		if n == 0 {
			gaps++
		}
	}
	// A stream that falls silent may be the fault itself, so a gap in the timeline is never normal.
	if warnPlus > t.verdicts.LogWarnLines || gaps > 0 || len(resp.Points) == 0 {
		return finish(result(out, summary))
	}
	found := fmt.Sprintf("共 %d 行、%d 个服务，没有 warn 及以上级别的日志，%d 个时间桶（全部服务合计）都有日志、没有中断", total, k, len(resp.Points))
	if warnPlus > 0 {
		found = fmt.Sprintf("共 %d 行、%d 个服务，warn 及以上只有 %d 行，未超过阈值 %d 行，%d 个时间桶（全部服务合计）都有日志、没有中断", total, k, warnPlus, t.verdicts.LogWarnLines, len(resp.Points))
	}
	var blind []string
	if unknown > 0 {
		blind = append(blind, fmt.Sprintf("有 %d 行日志没有级别，按级别看不出其中有没有报错", unknown))
	}
	// The timeline counts all streams together: one service, or one instance of a service, falling
	// silent hides behind the rest. A single service may still run as several instances.
	if k > 1 {
		blind = append(blind, fmt.Sprintf("只检查了 %d 个服务（含各自全部实例）合计的日志有没有中断，没有逐个服务、逐个实例检查；某个服务或某个实例停止输出日志时合计可能看不出", k))
	} else {
		blind = append(blind, "只检查了该服务全部实例合计的日志有没有中断，没有逐个实例检查；服务有多个实例时某个实例停止输出日志会被合计掩盖")
	}
	return finish(concluded(out, summary, normalConclusion("log_stats", quoted(selector), t.span(w), source, found, blind...)))
}

func logJSONSize(v any) (int, error) {
	s, err := marshal(v)
	return len(s), err
}

type logScope struct {
	How         string   `json:"how"`
	Services    []string `json:"services,omitempty"`
	Selector    string   `json:"selector"`
	Environment string   `json:"environment,omitempty"`

	serviceLabel         string
	environmentLabel     string
	environmentConflict  bool
	requestedEnvironment string
}

func (s logScope) evidenceScope() rcaEvidenceScope {
	var confirmed *telemetry.RCAScope
	if s.Environment != "" {
		confirmed = &telemetry.RCAScope{Environment: s.Environment}
	}
	return (rcaArgs{Environment: s.requestedEnvironment}).scopeOutput(confirmed, false)
}

func (s *logScope) setEnvironment(label, value string) {
	s.Selector = logSelector(s.Services, s.serviceLabel, label, value)
	s.Environment, s.environmentLabel = value, label
}

// Breadth-first discovery keeps nearby services when the scope has to be capped.
func (t *toolset) overviewScope(ctx context.Context, user auth.User, a scopeArgs, environment string) (logScope, []string) {
	scope := t.exactLogScope(ctx, user, a)
	scope.requestedEnvironment = environment
	if a.Service == "" {
		return scope, nil
	}
	scope.How = "service_dependencies"
	type serviceItem struct {
		Name         string `json:"name"`
		Environment  string `json:"environment"`
		Dependencies []struct {
			Name string `json:"name"`
		} `json:"dependencies"`
	}
	var resp struct {
		Items      []serviceItem `json:"items"`
		Components []struct {
			Name string `json:"name"`
		} `json:"components"`
	}
	err := t.get(ctx, user, "/api/v1/telemetry/services", nil, &resp)
	// A component without traces has no dependencies, but it is known.
	for _, c := range resp.Components {
		resp.Items = append(resp.Items, serviceItem{Name: c.Name})
	}
	index := make(map[string]int)
	excluded := make(map[string]bool)
	for i, item := range resp.Items {
		key := strings.ToLower(item.Name)
		if environment != "" && item.Environment != "" && item.Environment != environment {
			excluded[key] = true
			continue
		}
		if previous, ok := index[key]; ok && environment != "" &&
			resp.Items[previous].Environment == environment && item.Environment != environment {
			continue
		}
		index[key] = i
	}
	scope.environmentConflict = excluded[strings.ToLower(a.Service)]
	root, found := index[strings.ToLower(a.Service)]
	if err != nil || !found {
		reason := "服务概览里没有这个服务"
		if err != nil {
			reason = err.Error()
		}
		return scope, []string{fmt.Sprintf("没能取得 %s 的依赖关系（%s），只看了它自己的日志；根因在依赖里时这里看不到。", a.Service, reason)}
	}
	scope.Services = []string{resp.Items[root].Name}
	seen := map[string]bool{strings.ToLower(resp.Items[root].Name): true}
	type hop struct {
		name  string
		depth int
	}
	queue := []hop{{resp.Items[root].Name, 0}}
	queued := map[string]bool{strings.ToLower(resp.Items[root].Name): true}
	add := func(name string, depth int, descend bool) {
		key := strings.ToLower(name)
		if i, ok := index[key]; ok {
			name = resp.Items[i].Name
			scope.environmentConflict = scope.environmentConflict || excluded[key]
		} else if excluded[key] {
			return
		}
		if !seen[key] {
			seen[key] = true
			scope.Services = append(scope.Services, name)
		}
		if descend && !queued[key] {
			queued[key] = true
			queue = append(queue, hop{name, depth})
		}
	}
	for head := 0; head < len(queue); head++ {
		current := queue[head]
		if current.depth >= 3 {
			continue
		}
		if i, ok := index[strings.ToLower(current.name)]; ok {
			for _, dep := range resp.Items[i].Dependencies {
				add(dep.Name, current.depth+1, true)
			}
		}
		if head == 0 {
			for i, item := range resp.Items {
				preferred, ok := index[strings.ToLower(item.Name)]
				if !ok || environment != "" && i != preferred {
					continue
				}
				for _, dep := range item.Dependencies {
					if strings.EqualFold(dep.Name, a.Service) {
						// Callers belong to the scope, but their own dependencies do not.
						add(item.Name, 1, false)
					}
				}
			}
		}
	}
	var blind []string
	if len(scope.Services) > 30 {
		blind = append(blind, fmt.Sprintf("依赖范围共有 %d 个服务，只保留最近的 30 个服务；更远的服务没有包含在概览里。", len(scope.Services)))
		scope.Services = scope.Services[:30]
	}
	scope.Selector = logSelector(scope.Services, scope.serviceLabel, "", "")
	return scope, blind
}

func (t *toolset) overviewBaseline(ctx context.Context, user auth.User, fault window, scope logScope, start, end string) ([]logpattern.Span, []logpattern.Span, []string, error) {
	if (start == "") != (end == "") {
		return nil, nil, nil, userError("baseline_start 和 baseline_end 必须一起给出")
	}
	if start != "" {
		s, err := parseTime("baseline_start", start)
		if err != nil {
			return nil, nil, nil, err
		}
		e, err := parseTime("baseline_end", end)
		if err != nil {
			return nil, nil, nil, err
		}
		if !e.After(s) || e.After(fault.start) || s.Before(fault.start.Add(-24*time.Hour)) {
			return nil, nil, nil, userError("基线时间窗必须在故障时间窗之前、且不早于它之前 24 小时")
		}
		s, e = s.Truncate(time.Second), e.Truncate(time.Second)
		if !e.After(s) {
			return nil, nil, nil, userError("baseline_start 必须早于 baseline_end（至少相隔一秒）")
		}
		return []logpattern.Span{{Start: s, End: e}}, nil, nil, nil
	}
	want := min(max(2*fault.end.Sub(fault.start), 10*time.Minute), 2*time.Hour)
	var resp struct {
		Items []incidentView `json:"items"`
		Total int            `json:"total"`
	}
	var busy []logpattern.Span
	var blind []string
	if err := t.get(ctx, user, "/api/v1/incidents", url.Values{"page_size": {"100"}}, &resp); err != nil {
		blind = append(blind, "没能读取历史事件，基线没有跳过之前的告警时段；如果故障反复出现，「新出现」的判断可能偏少。")
	} else {
		if resp.Total > len(resp.Items) {
			blind = append(blind, "历史事件只读取了最近 100 条，更早的告警时段可能没有从基线里跳过。")
		}
		for _, inc := range resp.Items {
			if env := incidents.ScopeOf(inc.Labels).Environment; scope.requestedEnvironment != "" && env != "" && env != scope.requestedEnvironment {
				continue
			}
			for _, service := range scope.Services {
				if !strings.EqualFold(inc.Service, service) {
					continue
				}
				end := inc.LastSeenAt
				if inc.ResolvedAt != nil {
					end = *inc.ResolvedAt
				}
				if !inc.StartedAt.IsZero() && end.After(inc.StartedAt.Add(-2*time.Minute)) {
					busy = append(busy, logpattern.Span{Start: inc.StartedAt.Add(-2 * time.Minute), End: end})
				}
				break
			}
		}
	}
	clean, skipped := logpattern.PlanBaseline(fault.start, want, busy, 24*time.Hour)
	if len(clean) == 0 {
		clean = []logpattern.Span{{Start: fault.start.Add(-want), End: fault.start}}
		blind = append(blind, "故障开始前 24 小时内都在告警时段里，基线取了紧邻的一段，其中可能已经包含故障。")
	}
	for i := range clean {
		clean[i].Start = clean[i].Start.Truncate(time.Second)
		clean[i].End = clean[i].End.Truncate(time.Second)
	}
	return clean, skipped, blind, nil
}
