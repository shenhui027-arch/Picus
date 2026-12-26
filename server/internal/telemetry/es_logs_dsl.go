package telemetry

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"picus/internal/config"
	"picus/internal/logpattern"
)

var (
	// concreteIndexRe matches a single concrete Elasticsearch/OpenSearch index or backing data
	// stream index (such as ".ds-logs-prod-2026.12.25-000001") without wildcards or path segments.
	concreteIndexRe = regexp.MustCompile(`^[a-zA-Z0-9_.][a-zA-Z0-9_.:@-]{0,254}$`)
	// dataStreamSuffixRe strips trailing "-YYYY.MM.DD-NNNNNN" or "-NNNNNN" generation suffix.
	dataStreamSuffixRe = regexp.MustCompile(`(?:-\d{4}\.\d{2}\.\d{2})?-\d{6}$`)
	// logQLMatcherRe extracts simple key="val" or key=~"val" matchers from a LogQL selector.
	logQLMatcherRe = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)\s*(=~|=)\s*"((?:\\.|[^"\\])*)"`)
	// logQLContainsRe extracts |= "..." literal phrase filters from a LogQL pipeline.
	logQLContainsRe = regexp.MustCompile(`\|=\s*"((?:\\.|[^"\\])*)"`)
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
}

// buildESBoolQuery builds a strictly parameterized ES/OpenSearch bool query from validated filters.
// Raw user or model DSL is never accepted.
func buildESBoolQuery(cfg config.LogSourceConfig, f esQueryFilter) map[string]any {
	fields := cfg.EffectiveFields()
	filters := make([]any, 0, 8)
	must := make([]any, 0, 2)

	// Bounded time window using nanosecond-compatible format for mixed date + date_nanos indices.
	timeRangeClause := map[string]any{
		"gte":    f.Start.UTC().Format(time.RFC3339Nano),
		"lte":    f.End.UTC().Format(time.RFC3339Nano),
		"format": "strict_date_optional_time_nanos",
	}
	filters = append(filters, map[string]any{
		"range": map[string]any{fields.Timestamp: timeRangeClause},
	})

	// Environment isolation:
	// 1. If the admin mapped fields.Environment explicitly, always enforce exact term match for effective env.
	// 2. If the source is not pinned to a single environment and a request asks for an environment,
	//    match standard ECS/OTel environment fields.
	// 3. If the source is pinned to cfg.Environment and fields.Environment was left default, exclude
	//    documents that carry a conflicting environment value while keeping docs that omit the field.
	effectiveEnv := cmp.Or(f.Environment, cfg.Environment)
	if effectiveEnv != "" {
		switch {
		case cfg.Fields.Environment != "":
			filters = append(filters, map[string]any{"term": map[string]any{cfg.Fields.Environment: effectiveEnv}})
		case cfg.Environment == "":
			filters = append(filters, map[string]any{
				"bool": map[string]any{
					"minimum_should_match": 1,
					"should": []any{
						map[string]any{"term": map[string]any{fields.Environment: effectiveEnv}},
						map[string]any{"term": map[string]any{"deployment.environment": effectiveEnv}},
					},
				},
			})
		default:
			// Both default fields are optional on a pinned source. Each present field must
			// agree with the binding, including when ECS and OTel coexist on one document.
			for _, field := range []string{fields.Environment, "deployment.environment"} {
				filters = append(filters, map[string]any{"bool": map[string]any{
					"minimum_should_match": 1,
					"should": []any{
						map[string]any{"term": map[string]any{field: effectiveEnv}},
						map[string]any{"bool": map[string]any{"must_not": []any{
							map[string]any{"exists": map[string]any{"field": field}},
						}}},
					},
				}})
			}
		}
	}

	if len(f.Services) > 0 {
		filters = append(filters, map[string]any{"terms": map[string]any{fields.Service: f.Services}})
	} else if f.Service != "" {
		filters = append(filters, map[string]any{"term": map[string]any{fields.Service: f.Service}})
	}

	if len(f.Levels) > 0 {
		variants := expandLevelVariants(f.Levels)
		filters = append(filters, map[string]any{"terms": map[string]any{fields.Level: variants}})
	}

	if f.TraceID != "" {
		filters = append(filters, map[string]any{"terms": map[string]any{fields.TraceID: traceIDVariants(f.TraceID)}})
	}

	if f.Host != "" {
		filters = append(filters, map[string]any{"term": map[string]any{fields.Host: f.Host}})
	}

	if f.Keyword != "" {
		must = append(must, map[string]any{
			"match_phrase": map[string]any{fields.Message: f.Keyword},
		})
	}

	boolClause := map[string]any{"filter": filters}
	if len(must) > 0 {
		boolClause["must"] = must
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
		case "fatal", "critical", "crit":
			aliases = []string{"fatal", "critical"}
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

// parseLogQLToESFilter safely translates simple LogQL stream selectors and literal line filters
// (used by existing agent tools & console routes) into structured ES/OS filters.
func parseLogQLToESFilter(query string) esQueryFilter {
	var f esQueryFilter
	query = strings.TrimSpace(query)
	if query == "" {
		return f
	}
	selector := logSampleSelector(query)
	pipeline := query
	if selector != "" {
		pipeline = strings.TrimSpace(strings.TrimPrefix(query, selector))
		for _, m := range logQLMatcherRe.FindAllStringSubmatch(selector, -1) {
			key, op, val := m[1], m[2], unquoteLogQL(m[3])
			if val == "" || val == ".+" || val == ".*" {
				continue
			}
			switch key {
			case "service_name", "service", "app", "application", "container", "job":
				if op == "=" {
					f.Service = val
				} else if op == "=~" {
					for _, part := range strings.Split(val, "|") {
						part = strings.TrimSpace(part)
						if part != "" && !strings.ContainsAny(part, ".*+?[]()^$") {
							f.Services = append(f.Services, part)
						}
					}
				}
			case "deployment_environment", "deployment_environment_name", "env", "environment":
				if op == "=" {
					f.Environment = val
				}
			case "host", "hostname", "host_name", "instance", "node_name":
				if op == "=" {
					f.Host = val
				}
			case "detected_level", "level", "severity_text":
				if op == "=" {
					f.Levels = append(f.Levels, val)
				} else if op == "=~" {
					for _, part := range strings.Split(val, "|") {
						if p := strings.TrimSpace(part); p != "" {
							f.Levels = append(f.Levels, p)
						}
					}
				}
			case "trace_id", "traceid", "traceID", "traceId":
				if op == "=" && traceIDPattern.MatchString(val) {
					f.TraceID = val
				}
			}
		}
	}
	if pipeline != "" {
		for _, m := range logQLMatcherRe.FindAllStringSubmatch(pipeline, -1) {
			key, op, val := m[1], m[2], unquoteLogQL(m[3])
			switch key {
			case "detected_level", "level", "severity_text":
				if op == "=" && val != "" {
					f.Levels = append(f.Levels, val)
				}
			case "trace_id", "traceid", "traceID", "traceId":
				if op == "=" && traceIDPattern.MatchString(val) {
					f.TraceID = val
				}
			}
		}
		if matches := logQLContainsRe.FindAllStringSubmatch(pipeline, -1); len(matches) > 0 {
			f.Keyword = unquoteLogQL(matches[0][1])
		} else if selector == "" {
			// Plain text query without LogQL selector syntax: treat safely as keyword phrase match.
			f.Keyword = query
		}
	}
	return f
}

func unquoteLogQL(s string) string {
	if u, err := strconv.Unquote(`"` + s + `"`); err == nil {
		return u
	}
	return s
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
