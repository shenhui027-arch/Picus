package telemetry

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/config"
	"picus/internal/logpattern"
)

var (
	// concreteIndexRe matches a single concrete Elasticsearch/OpenSearch index or backing data
	// stream index (such as ".ds-logs-prod-2026.12.25-000001") without wildcards or path segments.
	concreteIndexRe = regexp.MustCompile(`^[a-zA-Z0-9_.][a-zA-Z0-9_.:@-]{0,254}$`)
	// dataStreamSuffixRe strips trailing "-YYYY.MM.DD-NNNNNN" or "-NNNNNN" generation suffix.
	dataStreamSuffixRe = regexp.MustCompile(`(?:-\d{4}\.\d{2}\.\d{2})?-\d{6}$`)
	// Consume exactly one stage, including its quoted argument, at the current position.
	logQLStageRe = regexp.MustCompile(`^(\|=|!=|\|\s*[a-zA-Z_][a-zA-Z0-9_]*\s*(?:=~|=))\s*("(?:\\.|[^"\\])*")`)
)

// globMatch matches name against a glob pattern containing '*' and '?' without path-separator magic.
func globMatch(pattern, name string) bool {
	pi, ni := 0, 0
	starIdx, matchIdx := -1, 0
	for ni < len(name) {
		switch {
		case pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == name[ni]):
			pi++
			ni++
		case pi < len(pattern) && pattern[pi] == '*':
			starIdx = pi
			matchIdx = ni
			pi++
		case starIdx != -1:
			pi = starIdx + 1
			matchIdx++
			ni = matchIdx
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

// validConcreteIndex reports whether index is a single concrete index name (no wildcards or traversal).
func validConcreteIndex(index string) bool {
	if index == "" || index == "_all" || strings.Contains(index, "..") || strings.HasPrefix(index, "-") {
		return false
	}
	return concreteIndexRe.MatchString(index)
}

// indexMatchesAllowlist checks whether a concrete index (including a data stream backing index
// ".ds-<stream>-YYYY.MM.DD-000001") is permitted by the administrator-configured allowlist.
func indexMatchesAllowlist(index string, allowlist []string) bool {
	if !validConcreteIndex(index) || len(allowlist) == 0 {
		return false
	}
	// Reject internal system indices unless explicitly backing a data stream (".ds-...").
	if strings.HasPrefix(index, ".") && !strings.HasPrefix(index, ".ds-") {
		return false
	}
	candidates := []string{index}
	if strings.HasPrefix(index, ".ds-") {
		body := strings.TrimPrefix(index, ".ds-")
		candidates = append(candidates, body)
		if stripped := dataStreamSuffixRe.ReplaceAllString(body, ""); stripped != "" && stripped != body {
			candidates = append(candidates, stripped)
		}
	}
	for _, pattern := range allowlist {
		if !config.ValidLogIndexPattern(pattern) {
			continue
		}
		for _, cand := range candidates {
			if globMatch(pattern, cand) {
				return true
			}
		}
	}
	return false
}

// resolveAllowedIndices resolves requested index targets strictly within the datasource allowlist.
// Empty requested returns the full allowlist; any requested wildcard outside the exact allowlist or
// any concrete index not matched by the allowlist is rejected.
func resolveAllowedIndices(requested, allowlist []string) ([]string, error) {
	if len(allowlist) == 0 {
		return nil, &userError{
			status:  403,
			code:    "telemetry.indices_not_configured",
			message: "该日志数据源尚未配置允许查询的索引白名单",
		}
	}
	if len(requested) == 0 {
		out := make([]string, 0, len(allowlist))
		for _, p := range allowlist {
			if config.ValidLogIndexPattern(p) {
				out = append(out, p)
			}
		}
		if len(out) == 0 {
			return nil, &userError{status: 403, code: "telemetry.indices_not_configured", message: "该日志数据源没有有效的索引白名单"}
		}
		return out, nil
	}
	out := make([]string, 0, len(requested))
	seen := make(map[string]bool, len(requested))
	for _, raw := range requested {
		target := strings.TrimSpace(raw)
		if target == "" {
			continue
		}
		allowed := false
		for _, p := range allowlist {
			if target == p && config.ValidLogIndexPattern(p) {
				allowed = true
				break
			}
		}
		if !allowed && !strings.ContainsAny(target, "*?") && indexMatchesAllowlist(target, allowlist) {
			allowed = true
		}
		if !allowed {
			return nil, &userError{
				status:  403,
				code:    "telemetry.index_not_allowed",
				message: fmt.Sprintf("索引 %q 不在允许查询的白名单范围内", target),
				params:  map[string]any{"index": target},
			}
		}
		if !seen[target] {
			seen[target] = true
			out = append(out, target)
		}
	}
	if len(out) == 0 {
		return resolveAllowedIndices(nil, allowlist)
	}
	return out, nil
}

// esQueryFilter holds strictly parameterized, server-validated query constraints.
type esQueryFilter struct {
	Start       time.Time
	End         time.Time
	Service     string
	Services    []string
	Levels      []string
	TraceID     string
	Host        string
	Environment string
	Keyword     string
	Indices     []string

	RequireService bool     `json:",omitempty"`
	IncludePhrases []string `json:",omitempty"`
	ExcludePhrases []string `json:",omitempty"`

	// Template identity narrows, never replaces, the original overview scope.
	templateService *string
	templateLevel   string

	// Implicit time bounds follow the first page for the lifetime of its PIT.
	defaultStart bool
	defaultEnd   bool
}

// buildESBoolQuery builds a strictly parameterized ES/OpenSearch bool query from validated filters.
// Raw user or model DSL is never accepted.
func buildESBoolQuery(cfg config.LogSourceConfig, f esQueryFilter) map[string]any {
	fields := cfg.EffectiveFields()
	filters := make([]any, 0, 8)
	must := make([]any, 0, 2)
	var mustNot []any

	// Bounded time window using nanosecond-compatible format for mixed date + date_nanos indices.
	timeRangeClause := map[string]any{
		"gte":    f.Start.UTC().Format(time.RFC3339Nano),
		"lte":    f.End.UTC().Format(time.RFC3339Nano),
		"format": "strict_date_optional_time_nanos",
	}
	filters = append(filters, map[string]any{
		"range": map[string]any{fields.Timestamp: timeRangeClause},
	})

	// Explicit mappings are strict. For implicit ECS/OTel, every present field
	// must agree. Only a pinned source can supply a missing document environment.
	effectiveEnv := cmp.Or(f.Environment, cfg.Environment)
	if effectiveEnv != "" {
		if cfg.Fields.Environment != "" {
			filters = append(filters, map[string]any{"term": map[string]any{cfg.Fields.Environment: effectiveEnv}})
		} else {
			var matches []any
			for _, field := range []string{fields.Environment, "deployment.environment"} {
				match := map[string]any{"term": map[string]any{field: effectiveEnv}}
				matches = append(matches, match)
				filters = append(filters, map[string]any{"bool": map[string]any{
					"minimum_should_match": 1,
					"should": []any{
						match,
						map[string]any{"bool": map[string]any{"must_not": []any{
							map[string]any{"exists": map[string]any{"field": field}},
						}}},
					},
				}})
			}
			if cfg.Environment == "" {
				filters = append(filters, map[string]any{"bool": map[string]any{
					"minimum_should_match": 1, "should": matches,
				}})
			}
		}
	}

	if len(f.Services) > 0 {
		filters = append(filters, map[string]any{"terms": map[string]any{fields.Service: f.Services}})
	} else if f.Service != "" {
		filters = append(filters, map[string]any{"term": map[string]any{fields.Service: f.Service}})
	} else if f.RequireService {
		filters = append(filters, map[string]any{"exists": map[string]any{"field": fields.Service}})
		mustNot = append(mustNot, map[string]any{"term": map[string]any{fields.Service: ""}})
	}

	if len(f.Levels) > 0 {
		variants := expandLevelVariants(f.Levels)
		filters = append(filters, map[string]any{"terms": map[string]any{fields.Level: variants}})
	}

	if f.templateService != nil {
		if service := *f.templateService; service == "" {
			// The miner groups missing and empty service names together.
			mustNot = append(mustNot, map[string]any{"bool": map[string]any{
				"filter":   []any{map[string]any{"exists": map[string]any{"field": fields.Service}}},
				"must_not": []any{map[string]any{"term": map[string]any{fields.Service: ""}}},
			}})
		} else if service != f.Service {
			filters = append(filters, map[string]any{"term": map[string]any{fields.Service: service}})
		}
	}
	if f.templateLevel != "" {
		// Unknown or absent labels may acquire the requested level from the
		// message. Exclude known mismatches before the peak and page limits,
		// then check inferred levels with the miner's rules.
		others := []string{logpattern.LevelFatal, logpattern.LevelError, logpattern.LevelWarn, logpattern.LevelInfo, logpattern.LevelDebug, logpattern.LevelTrace}
		others = slices.DeleteFunc(others, func(level string) bool { return level == f.templateLevel })
		mustNot = append(mustNot, map[string]any{"terms": map[string]any{fields.Level: expandLevelVariants(others)}})
	}

	if f.TraceID != "" {
		filters = append(filters, map[string]any{"terms": map[string]any{fields.TraceID: traceIDVariants(f.TraceID)}})
	}

	if f.Host != "" {
		filters = append(filters, map[string]any{"term": map[string]any{fields.Host: f.Host}})
	}

	phrase := func(value string) map[string]any {
		return map[string]any{"match_phrase": map[string]any{fields.Message: value}}
	}
	if f.Keyword != "" {
		must = append(must, phrase(f.Keyword))
	}
	for _, value := range f.IncludePhrases {
		must = append(must, phrase(value))
	}
	for _, value := range f.ExcludePhrases {
		mustNot = append(mustNot, phrase(value))
	}

	boolClause := map[string]any{"filter": filters}
	if len(must) > 0 {
		boolClause["must"] = must
	}
	if len(mustNot) > 0 {
		boolClause["must_not"] = mustNot
	}
	return map[string]any{"bool": boolClause}
}

func expandLevelVariants(levels []string) []string {
	seen := make(map[string]bool, len(levels)*3)
	out := make([]string, 0, len(levels)*3)
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	for _, raw := range levels {
		lvl := strings.ToLower(strings.TrimSpace(raw))
		if lvl == "" {
			continue
		}
		aliases := []string{lvl}
		switch lvl {
		case "warn", "warning":
			aliases = []string{"warn", "warning"}
		case "error", "err":
			aliases = []string{"error", "err"}
		case "fatal", "critical", "crit", "emerg", "alert", "panic":
			aliases = []string{"fatal", "critical", "crit", "emerg", "alert", "panic"}
		case "info", "information", "notice":
			aliases = []string{"info", "information", "notice"}
		}
		for _, a := range aliases {
			add(a)
			add(strings.ToUpper(a))
			add(strings.ToUpper(a[:1]) + a[1:])
		}
	}
	return out
}

func traceIDVariants(id string) []string {
	lower := strings.ToLower(strings.TrimSpace(id))
	trimmed := strings.TrimLeft(lower, "0")
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	add(lower)
	add(strings.ToUpper(lower))
	if trimmed != "" {
		add(trimmed)
		if len(trimmed) < 32 {
			padded := strings.Repeat("0", 32-len(trimmed)) + trimmed
			add(padded)
			add(strings.ToUpper(padded))
		}
	}
	return out
}

// parseLogQLToESFilter adds the supported LogQL subset to the structured filters.
// Reject the entire query if any predicate cannot be represented, including a
// second constraint on a label that would otherwise replace the first.
func parseLogQLToESFilter(query string, f *esQueryFilter) error {
	unsupported := badRequest("telemetry.unsupported_logql", "Elasticsearch 和 OpenSearch 无法完整转换该 LogQL，请使用简单的标签筛选及 |= 或 != 文本条件")
	query = strings.TrimSpace(query)
	if !strings.HasPrefix(query, "{") {
		// The compatibility endpoint also accepts a plain-text search phrase.
		if query == "" || strings.ContainsAny(query, "{}") || strings.HasPrefix(query, "|") || strings.HasPrefix(query, "!=") || strings.HasPrefix(query, "!~") {
			return unsupported
		}
		f.IncludePhrases = append(f.IncludePhrases, query)
		return nil
	}

	selector := logSampleSelector(query)
	matchers, err := parser.ParseMetricSelector(selector)
	if err != nil || len(matchers) == 0 {
		return unsupported
	}
	for _, matcher := range matchers {
		if !addESLogQLMatcher(f, matcher, false) {
			return unsupported
		}
	}

	for rest := strings.TrimSpace(query[len(selector):]); rest != ""; {
		stage := logQLStageRe.FindStringSubmatch(rest)
		if stage == nil {
			return unsupported
		}
		switch stage[1] {
		case "|=", "!=":
			value, err := strconv.Unquote(stage[2])
			if err != nil || value == "" {
				return unsupported
			}
			if stage[1] == "|=" {
				f.IncludePhrases = append(f.IncludePhrases, value)
			} else {
				f.ExcludePhrases = append(f.ExcludePhrases, value)
			}
		default:
			matchers, err := parser.ParseMetricSelector("{" + stage[0][1:] + "}")
			if err != nil || len(matchers) != 1 || !addESLogQLMatcher(f, matchers[0], true) {
				return unsupported
			}
		}
		rest = strings.TrimSpace(rest[len(stage[0]):])
	}
	return nil
}

func addESLogQLMatcher(f *esQueryFilter, m *labels.Matcher, pipeline bool) bool {
	values := []string{m.Value}
	switch m.Type {
	case labels.MatchEqual:
	case labels.MatchRegexp:
		// SetMatches only returns values when they cover the complete regexp.
		values = m.SetMatches()
	default:
		return false
	}
	switch m.Name {
	case "detected_level", "level", "severity_text":
		if len(f.Levels) != 0 || len(values) == 0 {
			return false
		}
		for _, value := range values {
			if value == "" || strings.TrimSpace(value) != value {
				return false
			}
		}
		f.Levels = values
		return true
	case "trace_id", "traceid", "traceID", "traceId":
		if f.TraceID != "" || m.Type != labels.MatchEqual || !traceIDPattern.MatchString(m.Value) || strings.Trim(m.Value, "0") == "" {
			return false
		}
		f.TraceID = m.Value
		return true
	}
	if pipeline || m.Value == "" {
		return false
	}
	switch m.Name {
	case "service_name", "service", "app", "application", "container", "job":
		if f.Service != "" || len(f.Services) != 0 || f.RequireService {
			return false
		}
		switch {
		case m.Type == labels.MatchEqual:
			f.Service = m.Value
		case m.Value == ".+":
			f.RequireService = true
		case len(values) > 0 && !slices.Contains(values, ""):
			f.Services = values
		default:
			return false
		}
	case "deployment_environment", "deployment_environment_name", "env", "environment":
		if f.Environment != "" || m.Type != labels.MatchEqual {
			return false
		}
		f.Environment = m.Value
	case "host", "hostname", "host_name", "instance", "node_name":
		if f.Host != "" || m.Type != labels.MatchEqual {
			return false
		}
		f.Host = m.Value
	default:
		return false
	}
	return true
}

// lookupField reads a dot-separated field path from an ES _source map, supporting both flat dotted
// keys ({"service.name": "api"}) and nested objects ({"service": {"name": "api"}}).
func lookupField(doc map[string]any, path string) (any, bool) {
	if doc == nil || path == "" {
		return nil, false
	}
	if v, ok := doc[path]; ok {
		return v, true
	}
	parts := strings.Split(path, ".")
	var cur any = doc
	for i, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		// Check remaining joined suffix in case of partial nesting like {"service": {"name.raw": ...}}.
		if rem := strings.Join(parts[i:], "."); rem != part {
			if v, ok := m[rem]; ok {
				return v, true
			}
		}
		next, ok := m[part]
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func fieldString(doc map[string]any, path string) string {
	v, ok := lookupField(doc, path)
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		if math.Trunc(x) == x {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case []any:
		if len(x) > 0 {
			if s, ok := x[0].(string); ok {
				return s
			}
		}
	}
	return ""
}

// parseESTimestamp parses a timestamp from _source, fields, or sort[0] while preserving exact
// nanosecond precision for mixed date (millisecond) and date_nanos (nanosecond) indices.
func parseESTimestamp(sourceVal any, fieldVals []json.RawMessage, sortFirst json.RawMessage) (raw string, ns int64) {
	if s, ok := sourceVal.(string); ok && s != "" {
		if t, err := parseTimestampString(s); err == nil {
			return s, t.UnixNano()
		}
	}
	if n, ok := parseTimestampNumber(sourceVal); ok {
		t := time.Unix(0, n).UTC()
		return t.Format(time.RFC3339Nano), n
	}
	if len(fieldVals) > 0 {
		if r, n, ok := parseRawTimestamp(fieldVals[0]); ok {
			return r, n
		}
	}
	if len(sortFirst) > 0 {
		if r, n, ok := parseRawTimestamp(sortFirst); ok {
			return r, n
		}
	}
	return "", 0
}

func parseRawTimestamp(raw json.RawMessage) (string, int64, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", 0, false
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			if t, err := parseTimestampString(s); err == nil {
				return s, t.UnixNano(), true
			}
		}
		return "", 0, false
	}
	if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		ns := epochToNanos(i)
		return time.Unix(0, ns).UTC().Format(time.RFC3339Nano), ns, true
	}
	return "", 0, false
}

func parseTimestampNumber(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return epochToNanos(i), true
		}
	case float64:
		return epochToNanos(int64(x)), true
	case int64:
		return epochToNanos(x), true
	}
	return 0, false
}

// epochToNanos converts an epoch integer to Unix nanoseconds:
// >= 1e16 is nanoseconds (date_nanos), >= 1e13 is microseconds, >= 1e10 is milliseconds (date), else seconds.
func epochToNanos(v int64) int64 {
	abs := v
	if abs < 0 {
		abs = -abs
	}
	switch {
	case abs >= 1e16:
		return v
	case abs >= 1e13:
		return v * 1e3
	case abs >= 1e10:
		return v * 1e6
	default:
		return v * 1e9
	}
}

func parseTimestampString(s string) (time.Time, error) {
	for _, layout := range []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.999999999Z0700",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(0, epochToNanos(i)).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q", s)
}

func normalizeESLevel(raw, message string) string {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		if n := logpattern.NormalizeLevel(raw); n != logpattern.LevelUnknown {
			return n
		}
		return strings.ToLower(raw)
	}
	if inferred := logpattern.InferLevel(message); inferred != logpattern.LevelUnknown {
		return inferred
	}
	return ""
}
