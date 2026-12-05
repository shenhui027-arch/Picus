package agenttools

import (
	"cmp"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/logpattern"
	"picus/internal/redact"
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
		brief("要看日志量按级别、服务和时间怎么分布时用：返回精确的行数统计，不含日志原文。"),
		"日志行数的真实分布，不取原文：时间窗内按级别、按服务（每个服务再分级别）的行数，以及按级别的时间走势（12 个时间桶）。何时用：先看哪个服务、哪个级别的日志在什么时候变多，再决定看谁的概览。参数：service、services、selector 或 all:true 选一项。数字由 Loki 直接统计，是精确的。", logStatsSchema, t.runLogStats)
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
		ServiceLabel  string            `json:"service_label"`
		Total         int64             `json:"total"`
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
		Selector      string            `json:"selector"`
		Window        windowOut         `json:"window"`
		Total         int64             `json:"total"`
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
	if resp.Total == 0 {
		out.Note = noLogsNote
	}
	k := len(resp.Services) + resp.OtherServices.Services
	var errors int64
	for _, level := range resp.Levels {
		if level.Level == "error" {
			errors += level.Count
		}
	}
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
	summary := fmt.Sprintf("共 %d 行，error %d 行，%d 个服务", resp.Total, errors, k)
	var targets []agent.Target
	if resp.Total == 0 {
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
	if t.verdicts.Off {
		return finish(result(out, summary))
	}
	if resp.Total == 0 {
		return w.withSpan(concluded(out, summary, noDataConclusion("log_stats", quoted(selector), t.span(w), "Loki", "没有日志", noLogsCaveat)))
	}
	var warnPlus, unknown int64
	for _, level := range resp.Levels {
		switch {
		case logWarnPlus(level.Level):
			warnPlus += level.Count
		case level.Level == "" || strings.EqualFold(level.Level, "unknown"):
			unknown += level.Count
		}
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
	found := fmt.Sprintf("共 %d 行、%d 个服务，没有 warn 及以上级别的日志，%d 个时间桶（全部服务合计）都有日志、没有中断", resp.Total, k, len(resp.Points))
	if warnPlus > 0 {
		found = fmt.Sprintf("共 %d 行、%d 个服务，warn 及以上只有 %d 行，未超过阈值 %d 行，%d 个时间桶（全部服务合计）都有日志、没有中断", resp.Total, k, warnPlus, t.verdicts.LogWarnLines, len(resp.Points))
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
	return finish(concluded(out, summary, normalConclusion("log_stats", quoted(selector), t.span(w), "Loki", found, blind...)))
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

	serviceLabel     string
	environmentLabel string
}

func (s *logScope) setEnvironment(label, value string) {
	s.Selector = logSelector(s.Services, s.serviceLabel, label, value)
	s.Environment, s.environmentLabel = value, label
}

// Breadth-first discovery keeps nearby services when the scope has to be capped.
func (t *toolset) overviewScope(ctx context.Context, user auth.User, a scopeArgs, environment string) (logScope, []string) {
	scope := t.exactLogScope(ctx, user, a)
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
	for i, item := range resp.Items {
		key := strings.ToLower(item.Name)
		if previous, ok := index[key]; ok && environment != "" &&
			resp.Items[previous].Environment == environment && item.Environment != environment {
			continue
		}
		index[key] = i
	}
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
				preferred := index[strings.ToLower(item.Name)]
				if environment != "" && i != preferred && resp.Items[preferred].Environment == environment {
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

func (t *toolset) logOverview() agent.Tool {
	out := tool("log_overview", "日志", []string{"日志模板", "聚类", "错误趋势", "Loki"},
		brief("要知道服务及其上下游在故障前后日志变了什么时用：返回归并后的模板、前后行数和变化类型。", agent.RoleInvestigation),
		"先对比故障窗和基线的日志模板，再读原文。service、services、selector 或 all:true 选一项，上游只包含直接调用者。"+
			"模板变量用 <*>，含两窗行数、级别、服务、首次出现时间和样例。new 新出现，surge 突增，gone 消失，steady 无明显变化。unseen 基线未读全，是否新增未知。unread 故障窗未读全，是否消失未知，count=0 也未确认。"+
			"estimated、baseline_estimated 分别标记故障窗、基线的估算行数，其余为精确计数。优先展示新增或突增的 warn 及以上模板。排序按行数对数加权，低频模板也可能是根因线索。blind_spots 和 scan 说明覆盖范围及盲区。unmerged.singles 是故障窗只出现一次、未能归并的原文，值得逐条看。"+
			"用 id 归并对比，拿 sample_ref 调 log_samples 取原文。按关键字或 trace_id 查原文用 query_logql。",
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
	Samples           []logRouteSample `json:"samples"`
}

type logRouteOverview struct {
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
	queryKey := q.Encode()
	stamp := t.now()
	for i := range resp.Templates {
		item := &resp.Templates[i]
		sum := sha256.Sum256([]byte(queryKey + ":" + item.ID))
		item.SampleRef = fmt.Sprintf("S%x:%s", sum[:8], item.ID)
		key.ref = item.SampleRef
		t.templates.put(key,
			templateEntry{query: item.Query, text: item.Template, service: item.Service, fault: fault, baseline: baseline, inserted: stamp})
	}
	return resp, nil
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
	baseline, skipped, baselineBlind, err := t.overviewBaseline(ctx, user, fault, scope, a.BaselineStart, a.BaselineEnd)
	if err != nil {
		return agent.ToolResult{}, err
	}
	blind = append(blind, baselineBlind...)
	if env != "" && scope.How != "selector" {
		if label, note := t.logEnvironment(ctx, user, fault, env); label != "" {
			scope.setEnvironment(label, env)
		} else {
			blind = append(blind, note)
		}
	}
	resp, err := t.readLogOverview(ctx, user, fault, scope, baseline)
	if err != nil {
		return agent.ToolResult{}, err
	}
	out := logOverviewOutput{
		Scope: scope, FaultWindow: windowOut{t.formatTime(fault.start), t.formatTime(fault.end)},
		BaselineWindows: t.logSpansOut(baseline), BaselineSkipped: t.logSpansOut(skipped),
		Templates: []logOverviewTemplate{}, BlindSpots: blind,
		Next: "用模板的 sample_ref 调 log_samples 取原文；按关键字或 trace_id 精确查找用 query_logql",
	}
	out.Lines.Fault = logWindowCounts{resp.Lines.Fault.Severe, resp.Lines.Fault.Other}
	out.Lines.Baseline = logWindowCounts{resp.Lines.Baseline.Severe, resp.Lines.Baseline.Other}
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
	for _, item := range resp.Unmerged {
		entry := logUnmerged{
			Service: item.Service, Level: item.Level, Lines: item.Count, BaselineLines: item.BaselineCount,
			LogQL: item.Query, Sample: clip(singleLine(item.Sample.Line), 240),
			Note:      "这个服务这一级别的日志几乎每行都不一样，没有归并成模板，只有行数",
			rawSample: singleLine(item.Sample.Line),
		}
		for _, sample := range item.Singles {
			ns, err := strconv.ParseInt(sample.NS, 10, 64)
			if err != nil {
				return agent.ToolResult{}, fmt.Errorf("日志单次原文的时间无效：%w", err)
			}
			line := singleLine(sample.Line)
			entry.Singles = append(entry.Singles, logOverviewSingle{
				Time: t.formatTime(time.Unix(0, ns)), Line: clip(line, 240), rawLine: line,
			})
		}
		if len(entry.Singles) > 0 {
			entry.Note = "这个服务这一级别的日志几乎每行都不一样，没有归并成模板，只有行数；singles 是故障窗里只出现过一次、基线里没有的原文（最多 5 条，像报错的优先），只出现一次的严重日志可能就是原因。"
		}
		out.Unmerged = append(out.Unmerged, entry)
	}
	out.Scan.LokiQueries, out.Scan.LinesRead = resp.Scan.Queries, resp.Scan.LinesRead
	out.Scan.WarnPlus, out.Scan.OtherLevels = "complete", "exact"
	out.Scan.BaselineWarnPlus, out.Scan.BaselineOtherLevels = "complete", "exact"
	out.Scan.LimitsHit = resp.Scan.LimitsHit
	var peeledPartial, hasPeeledTails bool
	peeledComplete := len(resp.Scan.Peeled) > 0
	for _, item := range resp.Scan.Peeled {
		peeled := logPeeled{
			Window: item.Window, Service: item.Service, Anchor: item.Anchor, Lines: item.Lines,
			Unshaped: item.Unshaped, rawTailLogQL: item.TailQuery,
		}
		peeledComplete = peeledComplete && item.Content == "complete"
		if item.Content == "partial" {
			peeledPartial = true
			peeled.Content, peeled.LogQL = item.Content, item.Query
		}
		isFault := item.Window == "fault"
		if item.TailLines > int64(len(item.Tails)) {
			peeled.TailLines, peeled.TailLogQL = int(item.TailLines), item.TailQuery
			if isFault {
				out.tailsUnshown += peeled.TailLines - len(item.Tails)
			}
		}
		for _, sample := range item.Tails {
			ns, err := strconv.ParseInt(sample.NS, 10, 64)
			if err != nil {
				return agent.ToolResult{}, fmt.Errorf("剥离桶尾部原文的时间无效：%w", err)
			}
			line := singleLine(sample.Line)
			prefix := t.formatTime(time.Unix(0, ns)) + " "
			switch {
			case sample.Baseline == nil:
				prefix += logTailBaselineUnknown
				if isFault {
					out.tailsUnknown++
				}
			case *sample.Baseline == 0:
				prefix += logTailBaselineUnseen
				if isFault {
					out.tailsUnseen++
				}
			}
			peeled.rawTails = append(peeled.rawTails, prefix+line)
			if runes := []rune(line); len(runes) > 400 {
				line = string(runes[:80]) + " … " + string(runes[len(runes)-300:])
			}
			peeled.Tails = append(peeled.Tails, prefix+line)
		}
		hasPeeledTails = hasPeeledTails || len(peeled.Tails) > 0
		out.Scan.Peeled = append(out.Scan.Peeled, peeled)
	}
	out.Scan.FailedQueries = len(resp.Scan.Failed)
	out.BlindSpots = append(out.BlindSpots, "只看了日志；指标、调用链、变更记录没有包含在这份概览里。")
	// "flood_estimated": the flooding templates are estimated from a sample, every other line was read.
	if resp.Scan.OtherSampled {
		out.Scan.OtherLevels = "sampled_estimate"
		if resp.Scan.OtherRareComplete {
			out.Scan.OtherLevels = "flood_estimated"
		}
	}
	if resp.Scan.BaselineOtherSampled {
		out.Scan.BaselineOtherLevels = "sampled_estimate"
		if resp.Scan.BaselineOtherRareComplete {
			out.Scan.BaselineOtherLevels = "flood_estimated"
		}
	}
	if !resp.Scan.SevereComplete {
		out.Scan.WarnPlus = "incomplete"
		var reasons []string
		for _, limit := range resp.Scan.LimitsHit {
			switch limit {
			case "queries":
				reasons = append(reasons, "查询次数到上限")
			case "lines":
				reasons = append(reasons, "读取行数到上限")
			case "timeout":
				reasons = append(reasons, "超时")
			default:
				reasons = append(reasons, limit)
			}
		}
		if len(resp.Scan.Failed) > 0 {
			reasons = append(reasons, fmt.Sprintf("有 %d 次 Loki 查询失败", len(resp.Scan.Failed)))
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "路由未提供原因")
		}
		out.BlindSpots = append(out.BlindSpots, "warn 及以上的日志没有读全（"+strings.Join(reasons, "、")+"），可能有模板没有列出。")
	}
	if changes["unread"] > 0 {
		out.BlindSpots = append(out.BlindSpots, "故障窗没有读全：标成 unread 的模板只说明故障窗里没读到，不能说明它已经消失，count 的 0 不是确定值。")
	}
	if !resp.Scan.BaselineSevereComplete {
		out.Scan.BaselineWarnPlus = "incomplete"
		out.BlindSpots = append(out.BlindSpots, "基线里 warn 及以上的日志没有读全，所以「新出现」的判断不可靠：标成 unseen 的模板只能说明基线里没读到，不能说明它以前没有。")
	}
	faultRareMissed := resp.Scan.OtherSampled && !resp.Scan.OtherRareComplete
	baselineRareMissed := resp.Scan.BaselineOtherSampled && !resp.Scan.BaselineOtherRareComplete
	switch {
	case faultRareMissed:
		out.BlindSpots = append(out.BlindSpots, "故障窗里 info 及以下级别只抽样，少见的行可能没有采到：概览里没有某行不能说明故障窗里没有它，要确认就用 query_logql 按关键字精确查。")
	case baselineRareMissed:
		out.BlindSpots = append(out.BlindSpots, "基线里 info 及以下级别只抽样，行数少的模板可能没有采到；这类模板标成 unseen 而不是 new。")
	case resp.Scan.OtherSampled || resp.Scan.BaselineOtherSampled:
		out.BlindSpots = append(out.BlindSpots, "info 及以下级别的刷屏模板是抽样估算，其余的行已全部读取，只出现一次的行也在概览里。")
	}
	switch {
	case peeledPartial:
		out.BlindSpots = append(out.BlindSpots, "刷屏模板的内容没有读全：scan.peeled 里 content 为 partial 的，含同一短语但和已采样模板结构不同的行（unshaped）只抽样或没有读，可用它的 logql 经 query_logql 补查。")
	case peeledComplete:
		out.BlindSpots = append(out.BlindSpots, "刷屏的模板是先在它所在的服务里用行过滤排除、再由 Loki 单独计数的（见 scan.peeled）；含同一短语但结构不同的行已另外逐行读出。")
	case len(resp.Scan.Peeled) > 0:
		out.BlindSpots = append(out.BlindSpots, "刷屏的模板是先在它所在的服务里用行过滤排除、再由 Loki 单独计数的（见 scan.peeled）；同一个服务里含有同一短语的其他日志也会被一起排除，可以用 query_logql 按该短语查。")
	}
	if hasPeeledTails {
		out.BlindSpots = append(out.BlindSpots, peeledTailsBlindSpot)
	}
	if out.tailsUnknown > 0 {
		out.BlindSpots = append(out.BlindSpots, "部分刷屏尾部的基线计数没有完成（标「基线未知」），不能判断是否新出现，可用 scan.peeled 的服务和 anchor 在基线时段补查。")
	}
	out.Coverage = t.overviewCoverage(resp, fault, baseline)
	lines := resp.Lines.Fault.Severe + resp.Lines.Fault.Other
	if lines == 0 && out.Coverage.Fault == "complete" {
		out.BlindSpots = append(out.BlindSpots, "故障时间窗里这个范围没有任何日志：可能是选择器不对、日志没有采集，或服务已经不再输出日志——这里无法区分。")
	}
	verdict := t.overviewVerdict(out, resp, changes, fault)
	changed := changes["new"] + changes["surge"] + changes["gone"]
	// Check the unmerged streams before fitting, since a trimmed stream may hold a signal.
	partialWithoutSignal := out.Coverage.Status != "complete" && changed == 0 && out.tailsUnseen == 0 && !logUnmergedHasSignal(out.Unmerged)
	if err := out.fit(); err != nil {
		return agent.ToolResult{}, err
	}
	n := changed + changes["unseen"] + changes["unread"]
	summary := fmt.Sprintf("%d 个模板有变化（新出现 %d，突增 %d，消失 %d，基线未读全 %d），故障窗共 %d 行", n, changes["new"], changes["surge"], changes["gone"], changes["unseen"], lines)
	if changes["unread"] > 0 {
		summary += fmt.Sprintf("；故障窗未读全、无法判断是否消失 %d", changes["unread"])
	}
	if !resp.Scan.SevereComplete {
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
	var targets []agent.Target
	if lines > 0 {
		for _, item := range resp.Templates {
			if item.Count > 0 {
				targets = appendTarget(targets, map[string]string{"service_name": item.Service})
			}
		}
		for _, item := range resp.Unmerged {
			if item.Count > 0 {
				targets = appendTarget(targets, map[string]string{"service_name": item.Service})
			}
		}
		if len(targets) == 0 {
			switch scope.How {
			case "services", "service_dependencies":
				for _, name := range scope.Services {
					targets = appendTarget(targets, map[string]string{"service_name": name})
				}
			case "selector":
				targets = logSelectorTargets(scope.Selector)
			}
		}
	}
	finish := fault.withTargets(targets)
	if verdict != "" {
		return finish(concluded(out, summary, verdict))
	}
	return finish(result(out, summary))
}

func logUnmergedHasSignal(streams []logUnmerged) bool {
	for _, item := range streams {
		if len(item.Singles) > 0 || logWarnPlus(item.Level) && item.Lines > item.BaselineLines {
			return true
		}
	}
	return false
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
	if t.verdicts.Off {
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
	source := "Loki，无基线"
	if n := len(out.BaselineWindows); n > 0 {
		source = fmt.Sprintf("Loki，对照基线 %s 至 %s", out.BaselineWindows[0].Start, out.BaselineWindows[n-1].End)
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

type templateEntry struct {
	query    string
	text     string
	service  string
	fault    window
	baseline []logpattern.Span
	inserted time.Time
}

// Sample references belong to the run and caller that queried the template.
type templateKey struct {
	runID  int64
	userID int64
	ref    string
}

type cachedTemplate struct {
	key templateKey
	templateEntry
}

type templateCache struct {
	mu    sync.Mutex
	items map[templateKey]*list.Element
	order *list.List
}

func newTemplateCache() *templateCache {
	return &templateCache{
		items: make(map[templateKey]*list.Element),
		order: list.New(),
	}
}

func (c *templateCache) put(key templateKey, entry templateEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.baseline = append([]logpattern.Span{}, entry.baseline...)
	if old, ok := c.items[key]; ok {
		c.order.Remove(old)
	}
	c.items[key] = c.order.PushBack(cachedTemplate{key, entry})
	for len(c.items) > 5000 {
		old := c.order.Front()
		delete(c.items, old.Value.(cachedTemplate).key)
		c.order.Remove(old)
	}
}

func (c *templateCache) get(key templateKey, now time.Time) (cachedTemplate, bool) {
	if c == nil {
		return cachedTemplate{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	element := c.items[key]
	if element == nil {
		return cachedTemplate{}, false
	}
	entry := element.Value.(cachedTemplate)
	if now.Sub(entry.inserted) > 6*time.Hour {
		delete(c.items, entry.key)
		c.order.Remove(element)
		return cachedTemplate{}, false
	}
	return entry, true
}

func (t *toolset) logSamples() agent.Tool {
	return tool("log_samples", "日志", []string{"日志样本", "原始日志", "LogQL", "sample"},
		brief("按日志概览或根因候选给出的样本引用读取模板原文和 trace_id。", agent.RoleInvestigation),
		"按来源查询读取日志原文，每行带时间、级别、服务、主机和 trace_id（有的话；所有行同一主机时主机放在 common_labels），并给出 LogQL 和时间窗。"+
			"ref 填 log_overview 返回的 sample_ref 或 get_rca_candidates 返回的 sample_refs 中的一项。order 默认 first（最早几行），latest 是最新几行，peak 在每段的高峰中按匹配模板的样本数选段。"+
			"window 默认 fault，可选 baseline；limit 默认 5，最多 20。保留原文换行，长行或输出过大时会截断并标明，more 表示还有未返回的行。",
		logSamplesSchema, t.runLogSamples)
}

type logSampleLine struct {
	Time    string `json:"time"`
	Level   string `json:"level,omitempty"`
	Service string `json:"service,omitempty"`
	Host    string `json:"host,omitempty"`
	TraceID string `json:"trace_id,omitempty"`
	Line    string `json:"line"`
}

func (t *toolset) runLogSamples(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Ref    string `json:"ref"`
		Order  string `json:"order"`
		Limit  *int   `json:"limit"`
		Window string `json:"window"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Ref == "" {
		return agent.ToolResult{}, userError("请提供样本引用 ref，使用查询结果中的 sample_ref")
	}
	runID, _ := agent.RunID(ctx)
	entry, ok := t.templates.get(templateKey{runID: runID, userID: user.ID, ref: a.Ref}, t.now())
	if !ok {
		return agent.ToolResult{}, userError("没有找到样本引用 %s：请先调用 log_overview，再用该次查询返回的 sample_ref", a.Ref)
	}
	_, id, _ := strings.Cut(entry.key.ref, ":")
	if a.Order == "" {
		a.Order = "first"
	}
	if a.Order != "first" && a.Order != "peak" && a.Order != "latest" {
		return agent.ToolResult{}, userError("order 只能是 first、peak 或 latest")
	}
	if a.Window == "" {
		a.Window = "fault"
	}
	if a.Window != "fault" && a.Window != "baseline" {
		return agent.ToolResult{}, userError("window 只能是 fault 或 baseline")
	}
	limit := 5
	if a.Limit != nil {
		limit = *a.Limit
	}
	if limit < 1 || limit > 20 {
		return agent.ToolResult{}, userError("limit 必须在 1 到 20 之间")
	}
	spans := []logpattern.Span{{Start: entry.fault.start, End: entry.fault.end}}
	if a.Window == "baseline" {
		if len(entry.baseline) == 0 {
			return agent.ToolResult{}, userError("模板 %s 没有可用的基线时间窗，请重新调用 log_overview", id)
		}
		spans = entry.baseline
	}
	q := url.Values{"query": {entry.query}, "template": {entry.text}, "order": {a.Order}, "limit": {strconv.Itoa(limit)}}
	var resp struct {
		Items []struct {
			NS      string            `json:"ns"`
			Time    float64           `json:"time"`
			Line    string            `json:"line"`
			Level   string            `json:"level"`
			Service string            `json:"service"`
			TraceID string            `json:"trace_id"`
			Labels  map[string]string `json:"labels"`
		} `json:"items"`
		Query   string `json:"query"`
		Start   int64  `json:"start"`
		End     int64  `json:"end"`
		Read    int    `json:"read"`
		Dropped int    `json:"dropped"`
		Matched int    `json:"matched"`
		More    bool   `json:"more"`
	}
	merged := resp
	for i := range spans {
		j := i
		if a.Order == "latest" {
			j = len(spans) - 1 - i
		}
		span := spans[j]
		(window{span.Start, span.End}).values(q)
		part := resp
		if err := t.get(ctx, user, "/api/v1/telemetry/logs/samples", q, &part); err != nil {
			return agent.ToolResult{}, err
		}
		if i == 0 || (a.Order == "peak" && part.Matched > merged.Matched) {
			merged = part
		} else if a.Order != "peak" {
			if len(merged.Items) == 0 && len(part.Items) > 0 {
				merged.Start, merged.End = part.Start, part.End
			}
			merged.Items = append(merged.Items, part.Items...)
			merged.Read += part.Read
			merged.Dropped += part.Dropped
			merged.More = merged.More || part.More
		}
	}
	resp = merged
	out := struct {
		ID           string            `json:"id"`
		Ref          string            `json:"ref"`
		Template     string            `json:"template"`
		LogQL        string            `json:"logql"`
		Window       windowOut         `json:"window"`
		Windows      []windowOut       `json:"windows,omitempty"`
		Order        string            `json:"order"`
		Returned     int               `json:"returned"`
		More         bool              `json:"more"`
		Note         string            `json:"note,omitempty"`
		CommonLabels map[string]string `json:"common_labels,omitempty"`
		Lines        []logSampleLine   `json:"lines"`
	}{
		ID: id, Ref: entry.key.ref, Template: redact.EvidenceText(entry.text), LogQL: resp.Query,
		Window: windowOut{t.formatTime(time.Unix(resp.Start, 0)), t.formatTime(time.Unix(resp.End, 0))},
		Order:  a.Order, More: resp.More, Lines: []logSampleLine{},
	}
	if len(spans) > 1 {
		out.Windows = t.logSpansOut(spans)
	}
	if len(resp.Items) == 0 {
		out.Note = fmt.Sprintf("这个时间窗里没有取到属于这个模板的日志行（读了 %d 行，都不匹配）。可以换 window 或 order，或用 query_logql 直接按 logql 查。", resp.Read)
	} else if resp.Dropped > 0 {
		out.Note = fmt.Sprintf("logql 多选中了 %d 行不属于这个模板的日志，已略去。", resp.Dropped)
	}
	if len(spans) > 1 && a.Order == "peak" {
		out.Note = appendLogNote(out.Note, "每个基线段单独找高峰，取匹配模板的样本数最多的一段；高峰排序会受读取上限影响。")
	}
	for _, item := range resp.Items {
		if len(out.Lines) >= limit {
			out.More = true
			break
		}
		at := time.UnixMicro(int64(item.Time * 1000))
		if ns, err := strconv.ParseInt(item.NS, 10, 64); err == nil {
			at = time.Unix(0, ns)
		}
		out.Lines = append(out.Lines, logSampleLine{
			Time:    at.In(t.location()).Format("2006-01-02T15:04:05.000Z07:00"),
			Level:   item.Level,
			Service: item.Service,
			Host:    cmp.Or(item.Labels["host_name"], item.Labels["host"], item.Labels["hostname"]),
			TraceID: item.TraceID,
			Line:    clip(redact.EvidenceText(item.Line), 1500),
		})
	}
	stage := 0
	omitted := 0
	for {
		out.Returned = len(out.Lines)
		// The size limit can drop more lines after the requested limit.
		if len(out.Lines) == 0 {
			out.CommonLabels = nil
		} else if host := out.Lines[0].Host; host != "" && !slices.ContainsFunc(out.Lines[1:], func(line logSampleLine) bool {
			return line.Host != host
		}) {
			out.CommonLabels = map[string]string{"host": host}
			for i := range out.Lines {
				out.Lines[i].Host = ""
			}
		}
		size, err := logJSONSize(out)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if size <= 6000 {
			break
		}
		if stage < 2 {
			maxRunes := 800
			if stage == 1 {
				maxRunes = 400
			}
			for i := range out.Lines {
				out.Lines[i].Line = clip(resp.Items[i].Line, maxRunes)
			}
			stage++
			continue
		}
		if len(out.Lines) == 0 {
			return agent.ToolResult{}, userError("日志样例的模板和查询信息超过 6000 字节，请缩小范围后重新调用 log_overview")
		}
		out.Lines = out.Lines[:len(out.Lines)-1]
		out.More = true
		omitted++
		// Replace this suffix on each pass so the byte check includes the omission notice.
		if omitted > 1 {
			out.Note = strings.TrimSuffix(out.Note, fmt.Sprintf("输出大小受限，省略了 %d 行原文。", omitted-1))
		}
		out.Note = appendLogNote(strings.TrimSpace(out.Note), fmt.Sprintf("输出大小受限，省略了 %d 行原文。", omitted))
	}
	res, err := result(out, fmt.Sprintf("模板 %s 的 %d 行原文", id, out.Returned))
	if err == nil && out.Returned > 0 {
		res.Targets = appendTarget(nil, map[string]string{"service_name": entry.service})
	}
	if a.Window == "fault" {
		return entry.fault.withSpan(res, err)
	}
	return res, err
}

func appendLogNote(note, extra string) string {
	if note == "" {
		return extra
	}
	return note + " " + extra
}
