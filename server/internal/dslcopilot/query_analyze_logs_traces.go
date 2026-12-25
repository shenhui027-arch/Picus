package dslcopilot

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

var (
	rangeDurationRe   = regexp.MustCompile(`\[([0-9]+[smhdwy](?:[0-9]+[smhdwy])*)\]`)
	logqlRegexStageRe = regexp.MustCompile(`(\|~|!~)\s*("((?:\\.|[^"\\])*)"|` + "`([^`]*)`)")
	logqlGroupByRe    = regexp.MustCompile(`\bby\s*\(([^)]*)\)`)
	traceqlRegexRe    = regexp.MustCompile(`(=~|!~)\s*"((?:\\.|[^"\\])*)"`)
	traceqlUnscopedRe = regexp.MustCompile(`(?:^|[\s(&|!])\.([a-zA-Z_][a-zA-Z0-9_.-]*)`)
)

func analyzeLogQL(query, lang string) queryAnalysis {
	out := queryAnalysis{
		metricsUsed:      []string{},
		riskWarnings:     []string{},
		optimizationTips: []string{},
		clauses:          []QueryClause{},
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		out.syntaxError = "LogQL 查询不能为空"
		return out
	}
	if err := checkBalancedDelimiters(trimmed); err != nil {
		out.syntaxError = "LogQL 语法错误：" + err.Error()
		return out
	}

	selStart, selEnd, ok := findFirstBraceBlock(trimmed)
	if !ok {
		out.syntaxError = "LogQL 语法错误：缺少日志流选择器 {label=\"value\"}"
		return out
	}
	selector := trimmed[selStart : selEnd+1]
	matchers, err := parser.ParseMetricSelector(selector)
	if err != nil {
		out.syntaxError = fmt.Sprintf("LogQL 流选择器语法错误：%v", err)
		return out
	}
	if len(matchers) == 0 {
		out.syntaxError = "LogQL 流选择器不能为空 {}，至少需要一个标签匹配条件"
		return out
	}

	for _, m := range logqlRegexStageRe.FindAllStringSubmatch(trimmed, -1) {
		pattern := m[3]
		if pattern == "" {
			pattern = m[4]
		}
		if _, err := regexp.Compile(pattern); err != nil {
			out.syntaxError = fmt.Sprintf("LogQL 正则过滤 %q 语法无效：%v", pattern, err)
			return out
		}
		if pattern == ".*" || pattern == ".+" {
			out.riskWarnings = appendUnique(out.riskWarnings, "高扫描风险：日志管道使用了无界正则匹配（|~ \".*\"），会扫描全部日志行")
		}
	}

	for _, m := range rangeDurationRe.FindAllStringSubmatch(trimmed, -1) {
		d, err := model.ParseDuration(m[1])
		if err != nil || d <= 0 {
			out.syntaxError = fmt.Sprintf("LogQL 时间窗口 [%s] 无效", m[1])
			return out
		}
		if time.Duration(d) >= 24*time.Hour {
			out.riskWarnings = appendUnique(out.riskWarnings,
				fmt.Sprintf("长窗口扫描风险：LogQL 聚合窗口 [%s] 超过 24h，可能触发查询超时或高内存开销", m[1]))
		}
	}

	out.valid = true

	hasScope := false
	for _, m := range matchers {
		if scopingLabels[strings.ToLower(m.Name)] {
			hasScope = true
		}
		if m.Type == labels.MatchRegexp && (m.Value == ".*" || m.Value == ".+") {
			out.riskWarnings = appendUnique(out.riskWarnings,
				fmt.Sprintf("高扫描风险：流选择器 %s=~%q 过于宽泛，会导致全量日志流扫描", m.Name, m.Value))
		}
	}
	if !hasScope {
		out.riskWarnings = appendUnique(out.riskWarnings, "全量扫描风险：LogQL 流选择器缺少 service/app/namespace/job 等作用域标签")
		out.optimizationTips = appendUnique(out.optimizationTips, "建议在流选择器中指定 service 或 app 标签以缩小检索范围")
	}

	afterSel := trimmed[selEnd+1:]
	idxParser := minPositive(strings.Index(afterSel, "| json"), strings.Index(afterSel, "| logfmt"))
	idxFilter := minPositive(strings.Index(afterSel, "|="), strings.Index(afterSel, "|~"))
	if idxParser >= 0 && idxFilter > idxParser {
		out.optimizationTips = appendUnique(out.optimizationTips,
			"建议将行文本过滤（|= 或 |~）放在 | json / | logfmt 解析之前，可大幅减少日志解析开销")
	}

	for _, m := range logqlGroupByRe.FindAllStringSubmatch(trimmed, -1) {
		var bad []string
		for _, field := range strings.Split(m[1], ",") {
			lbl := strings.TrimSpace(field)
			if highCardLabels[strings.ToLower(lbl)] {
				bad = appendUnique(bad, lbl)
			}
		}
		if len(bad) > 0 {
			out.riskWarnings = appendUnique(out.riskWarnings,
				fmt.Sprintf("高基数风险：LogQL 聚合按高基数标签分组 by (%s)", strings.Join(bad, ", ")))
		}
	}

	out.clauses, out.fallbackExplain = explainLogQL(selector, afterSel, lang)
	return out
}

func explainLogQL(selector, afterSel, lang string) ([]QueryClause, string) {
	en := lang == "en"
	selMeaning := "筛选匹配标签 " + selector + " 的日志流"
	if en {
		selMeaning = "Select log streams matching " + selector
	}
	clauses := []QueryClause{{Expr: selector, Meaning: selMeaning}}

	stages := splitLogQLStages(afterSel)
	for _, st := range stages {
		var meaning string
		switch {
		case strings.HasPrefix(st, "|="):
			if en {
				meaning = "Keep lines containing substring " + strings.TrimSpace(st[2:])
			} else {
				meaning = "保留包含关键词 " + strings.TrimSpace(st[2:]) + " 的日志行"
			}
		case strings.HasPrefix(st, "!="):
			if en {
				meaning = "Exclude lines containing " + strings.TrimSpace(st[2:])
			} else {
				meaning = "排除包含 " + strings.TrimSpace(st[2:]) + " 的日志行"
			}
		case strings.HasPrefix(st, "|~"):
			if en {
				meaning = "Keep lines matching regex " + strings.TrimSpace(st[2:])
			} else {
				meaning = "保留匹配正则 " + strings.TrimSpace(st[2:]) + " 的日志行"
			}
		case strings.HasPrefix(st, "!~"):
			if en {
				meaning = "Exclude lines matching regex " + strings.TrimSpace(st[2:])
			} else {
				meaning = "排除匹配正则 " + strings.TrimSpace(st[2:]) + " 的日志行"
			}
		case strings.HasPrefix(st, "| json"):
			if en {
				meaning = "Parse JSON fields from log lines"
			} else {
				meaning = "按 JSON 格式解析日志字段"
			}
		case strings.HasPrefix(st, "| logfmt"):
			if en {
				meaning = "Parse key=value logfmt fields from log lines"
			} else {
				meaning = "按 logfmt 格式解析键值对字段"
			}
		default:
			if en {
				meaning = "Apply pipeline stage: " + st
			} else {
				meaning = "执行管道处理：" + st
			}
		}
		clauses = append(clauses, QueryClause{Expr: st, Meaning: meaning})
	}

	if en {
		return clauses, fmt.Sprintf("Query LogQL streams %s with %d pipeline stage(s).", selector, len(stages))
	}
	return clauses, fmt.Sprintf("从日志流 %s 中检索日志，并依次执行 %d 个过滤/解析阶段。", selector, len(stages))
}

func splitLogQLStages(tail string) []string {
	var stages []string
	trimmed := strings.TrimSpace(tail)
	inQuote := byte(0)
	escaped := false
	start := -1
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote != 0 {
			if c == '\\' && inQuote == '"' {
				escaped = true
			} else if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '`' {
			inQuote = c
			continue
		}
		if c == '|' || (c == '!' && i+1 < len(trimmed) && (trimmed[i+1] == '=' || trimmed[i+1] == '~')) {
			if start >= 0 {
				if part := strings.TrimSpace(trimmed[start:i]); part != "" {
					stages = append(stages, part)
				}
			}
			start = i
		} else if c == ')' || c == '[' {
			if start >= 0 {
				if part := strings.TrimSpace(trimmed[start:i]); part != "" {
					stages = append(stages, part)
				}
				start = -1
			}
		}
	}
	if start >= 0 {
		if part := strings.TrimSpace(trimmed[start:]); part != "" {
			stages = append(stages, part)
		}
	}
	return stages
}

func analyzeTraceQL(query, lang string) queryAnalysis {
	out := queryAnalysis{
		metricsUsed:      []string{},
		riskWarnings:     []string{},
		optimizationTips: []string{},
		clauses:          []QueryClause{},
	}
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		out.syntaxError = "TraceQL 查询不能为空"
		return out
	}
	if err := checkBalancedDelimiters(trimmed); err != nil {
		out.syntaxError = "TraceQL 语法错误：" + err.Error()
		return out
	}

	blocks := extractBraceBlocks(trimmed)
	if len(blocks) == 0 {
		out.syntaxError = "TraceQL 语法错误：至少需要一个 Span 选择器区块 { ... }"
		return out
	}

	for _, m := range traceqlRegexRe.FindAllStringSubmatch(trimmed, -1) {
		if _, err := regexp.Compile(m[2]); err != nil {
			out.syntaxError = fmt.Sprintf("TraceQL 正则 %q 无效：%v", m[2], err)
			return out
		}
		if m[1] == "=~" && (m[2] == ".*" || m[2] == ".+") {
			out.riskWarnings = appendUnique(out.riskWarnings, "高扫描风险：TraceQL 使用了无界正则 =~ \".*\"，会扫描大量 Span")
		}
	}
	out.valid = true

	hasServiceFilter := strings.Contains(trimmed, "resource.service.name") ||
		strings.Contains(trimmed, "rootServiceName") ||
		strings.Contains(trimmed, ".service.name")
	for _, b := range blocks {
		inner := strings.TrimSpace(b[1 : len(b)-1])
		if inner == "" {
			out.riskWarnings = appendUnique(out.riskWarnings, "全量扫描风险：包含空 Span 选择器 {}，会扫描全部链路数据")
		}
	}
	if !hasServiceFilter {
		out.riskWarnings = appendUnique(out.riskWarnings, "全量扫描风险：TraceQL 缺少 resource.service.name 或 rootServiceName 服务限定条件")
		out.optimizationTips = appendUnique(out.optimizationTips, "建议增加 resource.service.name = \"<service>\" 条件显著加速 Tempo 检索")
	}
	if traceqlUnscopedRe.MatchString(trimmed) {
		out.optimizationTips = appendUnique(out.optimizationTips, "检测到未限定作用域的属性（.attr），建议显式写为 span.attr 或 resource.attr 提升索引命中率")
	}

	en := lang == "en"
	for _, b := range blocks {
		inner := strings.TrimSpace(b[1 : len(b)-1])
		if inner == "" {
			meaning := "匹配任意 Span"
			if en {
				meaning = "Match any span"
			}
			out.clauses = append(out.clauses, QueryClause{Expr: b, Meaning: meaning})
			continue
		}
		if en {
			out.clauses = append(out.clauses, QueryClause{Expr: b, Meaning: "Filter spans where " + inner})
		} else {
			out.clauses = append(out.clauses, QueryClause{Expr: b, Meaning: "筛选满足条件 " + inner + " 的 Span"})
		}
	}
	if en {
		out.fallbackExplain = fmt.Sprintf("Search distributed traces matching %d span selector(s): %s", len(blocks), strings.Join(blocks, " "))
	} else {
		out.fallbackExplain = fmt.Sprintf("检索满足 %d 个 Span 条件区块的分布式链路：%s", len(blocks), strings.Join(blocks, " "))
	}
	return out
}

func checkBalancedDelimiters(s string) error {
	var stack []byte
	inQuote := byte(0)
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote != 0 {
			if c == '\\' && inQuote == '"' {
				escaped = true
			} else if c == inQuote {
				inQuote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			inQuote = c
		case '{', '(', '[':
			stack = append(stack, c)
		case '}', ')', ']':
			if len(stack) == 0 {
				return fmt.Errorf("多余的闭合符号 %q", c)
			}
			open := stack[len(stack)-1]
			if (c == '}' && open != '{') || (c == ')' && open != '(') || (c == ']' && open != '[') {
				return fmt.Errorf("括号不匹配：%q 与 %q", open, c)
			}
			stack = stack[:len(stack)-1]
		}
	}
	if inQuote != 0 {
		return fmt.Errorf("存在未闭合的引号 %q", inQuote)
	}
	if len(stack) > 0 {
		return fmt.Errorf("存在未闭合的符号 %q", stack[len(stack)-1])
	}
	return nil
}

func findFirstBraceBlock(s string) (int, int, bool) {
	inQuote := byte(0)
	escaped := false
	depth := 0
	start := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote != 0 {
			if c == '\\' && inQuote == '"' {
				escaped = true
			} else if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '`' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '{' {
			if depth == 0 {
				start = i
			}
			depth++
		} else if c == '}' && depth > 0 {
			depth--
			if depth == 0 {
				return start, i, true
			}
		}
	}
	return 0, 0, false
}

func extractBraceBlocks(s string) []string {
	var blocks []string
	inQuote := byte(0)
	escaped := false
	depth := 0
	start := -1
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote != 0 {
			if c == '\\' && inQuote == '"' {
				escaped = true
			} else if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '`' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '{' {
			if depth == 0 {
				start = i
			}
			depth++
		} else if c == '}' && depth > 0 {
			depth--
			if depth == 0 {
				blocks = append(blocks, s[start:i+1])
			}
		}
	}
	return blocks
}
