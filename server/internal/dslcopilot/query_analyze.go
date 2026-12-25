package dslcopilot

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

// QueryClause explains one logical sub-expression or pipeline stage of a query.
type QueryClause struct {
	Expr    string `json:"expr"`
	Meaning string `json:"meaning"`
}

type queryAnalysis struct {
	valid            bool
	syntaxError      string
	metricsUsed      []string
	riskWarnings     []string
	optimizationTips []string
	clauses          []QueryClause
	fallbackExplain  string
}

var (
	scopingLabels = map[string]bool{
		"service": true, "service_name": true, "app": true, "application": true,
		"job": true, "namespace": true, "instance": true, "host": true, "hostname": true,
		"cluster": true, "env": true, "environment": true, "deployment": true,
		"container": true, "pod": true, "component": true,
	}
	highCardLabels = map[string]bool{
		"pod": true, "instance": true, "path": true, "url": true, "uri": true,
		"http_target": true, "user_id": true, "request_id": true, "trace_id": true,
		"span_id": true, "container_id": true, "client_ip": true,
	}
	promCounterFunctions = map[string]bool{
		"rate": true, "irate": true, "increase": true, "resets": true,
	}
)

func analyzeQuery(dialect, query, lang string) queryAnalysis {
	switch dialect {
	case "promql":
		return analyzePromQL(query, lang)
	case "logql":
		return analyzeLogQL(query, lang)
	case "traceql":
		return analyzeTraceQL(query, lang)
	default:
		return queryAnalysis{syntaxError: "不支持的查询方言：" + dialect}
	}
}

func analyzePromQL(query, lang string) queryAnalysis {
	out := queryAnalysis{
		metricsUsed:      []string{},
		riskWarnings:     []string{},
		optimizationTips: []string{},
		clauses:          []QueryClause{},
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		out.syntaxError = "PromQL 查询不能为空"
		return out
	}
	expr, err := parser.ParseExpr(trimmed)
	if err != nil {
		out.syntaxError = fmt.Sprintf("PromQL 语法错误：%v", err)
		return out
	}
	out.valid = true

	var (
		hasUnboundedRegex bool
		missingScopeCount int
		highCardBy        []string
		longRanges        []string
		shortRateRanges   []string
		nonCounterRates   []string
		hasAggregation    bool
	)

	inspectMatchers := func(ms []*labels.Matcher, metricName string) {
		hasScope := false
		for _, m := range ms {
			if m.Name == "__name__" {
				if m.Type == labels.MatchEqual && m.Value != "" {
					out.metricsUsed = appendUnique(out.metricsUsed, m.Value)
				}
				continue
			}
			if scopingLabels[strings.ToLower(m.Name)] {
				hasScope = true
			}
			if (m.Type == labels.MatchRegexp && (m.Value == ".*" || m.Value == ".+")) ||
				(m.Type == labels.MatchNotRegexp && m.Value == "") {
				hasUnboundedRegex = true
			}
		}
		if metricName != "" {
			out.metricsUsed = appendUnique(out.metricsUsed, metricName)
		}
		if !hasScope && metricName != "up" && !strings.HasPrefix(metricName, "ALERTS") {
			missingScopeCount++
		}
	}

	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		if node == nil {
			return nil
		}
		switch n := node.(type) {
		case *parser.VectorSelector:
			inspectMatchers(n.LabelMatchers, n.Name)
		case *parser.MatrixSelector:
			if n.Range >= 24*time.Hour {
				longRanges = appendUnique(longRanges, model.Duration(n.Range).String())
			}
		case *parser.AggregateExpr:
			hasAggregation = true
			if !n.Without {
				for _, g := range n.Grouping {
					if highCardLabels[strings.ToLower(g)] {
						highCardBy = appendUnique(highCardBy, g)
					}
				}
				if len(n.Grouping) > 4 {
					out.optimizationTips = appendUnique(out.optimizationTips,
						fmt.Sprintf("by (%s) 分组维度超过 4 个，建议精简分组标签以降低输出序列基数", strings.Join(n.Grouping, ", ")))
				}
			}
		case *parser.Call:
			if n.Func != nil && promCounterFunctions[n.Func.Name] && len(n.Args) > 0 {
				if ms, ok := n.Args[0].(*parser.MatrixSelector); ok {
					if ms.Range > 0 && ms.Range < time.Minute {
						shortRateRanges = appendUnique(shortRateRanges, model.Duration(ms.Range).String())
					}
					if vs, ok := ms.VectorSelector.(*parser.VectorSelector); ok && vs.Name != "" {
						lower := strings.ToLower(vs.Name)
						if !strings.HasSuffix(lower, "_total") && !strings.HasSuffix(lower, "_count") &&
							!strings.HasSuffix(lower, "_sum") && !strings.HasSuffix(lower, "_bucket") &&
							!strings.HasSuffix(lower, "_seconds") && !strings.HasSuffix(lower, "_bytes") {
							nonCounterRates = appendUnique(nonCounterRates, vs.Name)
						}
					}
				}
			}
		}
		return nil
	})

	if hasUnboundedRegex {
		out.riskWarnings = append(out.riskWarnings, "高扫描风险：使用了无界正则匹配（=~ \".*\" 或 =~ \".+\"），会触发全量标签扫描")
		out.optimizationTips = append(out.optimizationTips, "将 =~ \".*\" 替换为精确匹配 = 或去掉多余通配条件")
	}
	if missingScopeCount > 0 {
		out.riskWarnings = append(out.riskWarnings, "全量扫描风险：指标选择器缺少 service/app/job/namespace/instance 等作用域过滤标签")
		out.optimizationTips = append(out.optimizationTips, "建议补充 service、namespace 或 job 标签缩小序列扫描范围")
	}
	if len(highCardBy) > 0 {
		out.riskWarnings = append(out.riskWarnings,
			fmt.Sprintf("高基数风险：聚合按高基数标签分组 by (%s)，可能产生大量时间序列", strings.Join(highCardBy, ", ")))
		out.optimizationTips = append(out.optimizationTips, "若非排障需要，建议按 service/namespace 聚合或配合 topk(10, ...) 限流")
	}
	if len(longRanges) > 0 {
		out.riskWarnings = append(out.riskWarnings,
			fmt.Sprintf("长窗口扫描风险：查询包含长范围窗口 [%s]，未使用预聚合 Recording Rule 时查询开销较高", strings.Join(longRanges, ", ")))
		out.optimizationTips = append(out.optimizationTips, "长周期统计建议先配置 Recording Rule 预聚合，或缩短时间窗口")
	}
	if len(shortRateRanges) > 0 {
		out.optimizationTips = append(out.optimizationTips,
			fmt.Sprintf("rate/increase 窗口 [%s] 较短，建议至少为抓取间隔的 4 倍（常见 [5m]）以避免抖动或空值", strings.Join(shortRateRanges, ", ")))
	}
	if len(nonCounterRates) > 0 {
		out.optimizationTips = append(out.optimizationTips,
			fmt.Sprintf("指标 %s 命名不以 _total/_count/_sum 结尾，请确认其为单调递增 Counter 再使用 rate/increase", strings.Join(nonCounterRates, ", ")))
	}
	if !hasAggregation && len(out.metricsUsed) > 0 {
		out.optimizationTips = append(out.optimizationTips, "原始向量未做聚合，在大规模集群下可考虑结合 sum/avg 或 topk 控制返回序列数")
	}

	out.clauses = extractPromQLClauses(expr, lang)
	out.fallbackExplain = explainPromQLExpr(expr, lang)
	return out
}

func extractPromQLClauses(expr parser.Expr, lang string) []QueryClause {
	clauses := make([]QueryClause, 0, 6)
	seen := make(map[string]bool)
	add := func(e, m string) {
		e = strings.TrimSpace(e)
		if e == "" || seen[e] {
			return
		}
		seen[e] = true
		clauses = append(clauses, QueryClause{Expr: e, Meaning: m})
	}
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		if node == nil || len(clauses) >= 12 {
			return nil
		}
		switch n := node.(type) {
		case *parser.AggregateExpr:
			add(n.String(), explainPromQLExpr(n, lang))
		case *parser.BinaryExpr:
			add(n.String(), explainPromQLExpr(n, lang))
		case *parser.Call:
			add(n.String(), explainPromQLExpr(n, lang))
		case *parser.MatrixSelector:
			add(n.String(), explainPromQLExpr(n, lang))
		case *parser.VectorSelector:
			add(n.String(), explainPromQLExpr(n, lang))
		}
		return nil
	})
	return clauses
}

func explainPromQLExpr(expr parser.Expr, lang string) string {
	en := lang == "en"
	switch e := expr.(type) {
	case *parser.AggregateExpr:
		op := e.Op.String()
		inner := explainPromQLExpr(e.Expr, lang)
		if len(e.Grouping) > 0 {
			dir := "by"
			if e.Without {
				dir = "without"
			}
			if en {
				return fmt.Sprintf("Compute %s %s (%s) over: %s", op, dir, strings.Join(e.Grouping, ", "), inner)
			}
			if e.Without {
				return fmt.Sprintf("排除标签 (%s) 后对「%s」执行 %s 聚合", strings.Join(e.Grouping, ", "), inner, op)
			}
			return fmt.Sprintf("按标签 (%s) 分组，对「%s」执行 %s 聚合", strings.Join(e.Grouping, ", "), inner, op)
		}
		if en {
			return fmt.Sprintf("Compute %s over: %s", op, inner)
		}
		return fmt.Sprintf("对「%s」执行 %s 聚合", inner, op)
	case *parser.BinaryExpr:
		lhs := explainPromQLExpr(e.LHS, lang)
		rhs := explainPromQLExpr(e.RHS, lang)
		if en {
			return fmt.Sprintf("Combine (%s) %s (%s)", lhs, e.Op.String(), rhs)
		}
		return fmt.Sprintf("将「%s」与「%s」执行 %s 运算", lhs, rhs, e.Op.String())
	case *parser.Call:
		name := ""
		if e.Func != nil {
			name = e.Func.Name
		}
		args := make([]string, 0, len(e.Args))
		for _, a := range e.Args {
			args = append(args, explainPromQLExpr(a, lang))
		}
		if en {
			return fmt.Sprintf("Call %s(%s)", name, strings.Join(args, ", "))
		}
		switch name {
		case "rate":
			return fmt.Sprintf("计算「%s」的每秒平均增长速率", strings.Join(args, ", "))
		case "irate":
			return fmt.Sprintf("计算「%s」的瞬时增长速率", strings.Join(args, ", "))
		case "increase":
			return fmt.Sprintf("计算「%s」在窗口内的总增量", strings.Join(args, ", "))
		case "histogram_quantile":
			if len(args) >= 2 {
				return fmt.Sprintf("基于直方图分桶「%s」计算 %s 分位延迟", args[1], args[0])
			}
		}
		return fmt.Sprintf("调用函数 %s(%s)", name, strings.Join(args, ", "))
	case *parser.MatrixSelector:
		inner := explainPromQLExpr(e.VectorSelector, lang)
		win := model.Duration(e.Range).String()
		if en {
			return fmt.Sprintf("%s over window [%s]", inner, win)
		}
		return fmt.Sprintf("取「%s」最近 %s 的时间窗口样本", inner, win)
	case *parser.VectorSelector:
		var filters []string
		for _, m := range e.LabelMatchers {
			if m.Name == "__name__" {
				continue
			}
			filters = append(filters, m.String())
		}
		metric := e.Name
		if metric == "" {
			metric = "(matcher)"
		}
		if len(filters) == 0 {
			if en {
				return fmt.Sprintf("metric %s (no label filters)", metric)
			}
			return fmt.Sprintf("指标 %s（无标签筛选）", metric)
		}
		if en {
			return fmt.Sprintf("metric %s filtered by {%s}", metric, strings.Join(filters, ", "))
		}
		return fmt.Sprintf("指标 %s，筛选条件 {%s}", metric, strings.Join(filters, ", "))
	case *parser.NumberLiteral:
		return fmt.Sprintf("%g", e.Val)
	case *parser.StringLiteral:
		return fmt.Sprintf("%q", e.Val)
	case *parser.ParenExpr:
		return explainPromQLExpr(e.Expr, lang)
	default:
		return expr.String()
	}
}

func appendUnique(list []string, item string) []string {
	if item == "" || slices.Contains(list, item) {
		return list
	}
	return append(list, item)
}

func minPositive(a, b int) int {
	switch {
	case a < 0:
		return b
	case b < 0:
		return a
	case a < b:
		return a
	default:
		return b
	}
}
