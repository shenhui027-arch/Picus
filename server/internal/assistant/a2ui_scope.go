package assistant

import (
	"regexp"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

var serviceRate = regexp.MustCompile(`(?i)请求速率|请求量|請求速率|請求量|错误率|錯誤率|失败率|失敗率|吞吐量|\b(?:rps|qps)\b|requests?\s*(?:/s|rate)|(?:error|failure)[ _-]*rate`)
var explicitSpan = regexp.MustCompile(`(?i)\b(?:spans?|client|outbound)\b|客户端|客戶端|出站`)
var evidenceSuffix = regexp.MustCompile(`\s*\[E[0-9]+\]\s*$`)

// Check only explicitly labelled service rates. A raw span query is legitimate
// in its own right; never rewrite it or infer a formula from a bare number.
func scopeConflicts(components []map[string]any) []string {
	var conflicts []string
	for _, c := range components {
		title, _ := c["title"].(string)
		if title == "" {
			title, _ = c["label"].(string)
		}
		query, _ := c["query"].(string)
		if c["component"] == "Stat" {
			hint, _ := c["hint"].(string)
			query = evidenceSuffix.ReplaceAllString(hint, "")
		}
		if !strings.Contains(query, "traces_spanmetrics_calls_total") || !serviceRate.MatchString(title) || explicitSpan.MatchString(title) {
			continue
		}
		query = strings.NewReplacer("$__rate_interval", "1m", "$__interval", "15s").Replace(query)
		expr, err := parser.ParseExpr(query)
		if err != nil {
			continue
		}
		mixed := false
		for _, selector := range parser.ExtractSelectors(expr) {
			calls, restricted := false, false
			for _, m := range selector {
				if m.Name == "__name__" && m.Value == "traces_spanmetrics_calls_total" {
					calls = true
				}
				if m.Name == "span_kind" && inboundOnly(m) {
					restricted = true
				}
			}
			if calls && !restricted {
				mixed = true
				break
			}
		}
		if mixed {
			id, _ := c["id"].(string)
			conflicts = append(conflicts, id)
		}
	}
	return conflicts
}

func inboundOnly(m *labels.Matcher) bool {
	for _, kind := range []string{"", "CLIENT", "Client", "client", "SPAN_KIND_CLIENT", "INTERNAL", "Internal", "internal", "SPAN_KIND_INTERNAL", "PRODUCER", "Producer", "producer", "SPAN_KIND_PRODUCER", "SPAN_KIND_UNSPECIFIED"} {
		if m.Matches(kind) {
			return false
		}
	}
	for _, kind := range []string{"SERVER", "Server", "server", "SPAN_KIND_SERVER", "CONSUMER", "Consumer", "consumer", "SPAN_KIND_CONSUMER"} {
		if m.Matches(kind) {
			return true
		}
	}
	return false
}
