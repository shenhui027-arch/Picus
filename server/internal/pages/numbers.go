package pages

import (
	"cmp"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

type Interpolation struct {
	At     string  `json:"at,omitempty"`
	Ref    string  `json:"ref"`
	Pick   string  `json:"pick"`
	Value  float64 `json:"value"`
	Unit   string  `json:"unit,omitempty"`
	Format string  `json:"format"`
	Text   string  `json:"text"`
	Start  int     `json:"start"` // UTF-8 byte offsets in the resolved string
	End    int     `json:"end"`
}

func locatedValues(at string, values []Interpolation) []Interpolation {
	for i := range values {
		values[i].At = at
	}
	return values
}

type scale struct {
	dimension string
	factor    float64
}

var unitScales = map[string]scale{
	"count": {"count", 1}, "次": {"count", 1}, "条": {"count", 1}, "个": {"count", 1},
	"ratio": {"ratio", 1}, "%": {"ratio", 0.01},
	"ns": {"time", 1e-9}, "µs": {"time", 1e-6}, "us": {"time", 1e-6}, "ms": {"time", .001}, "毫秒": {"time", .001},
	"s": {"time", 1}, "秒": {"time", 1}, "min": {"time", 60}, "分钟": {"time", 60},
	"h": {"time", 3600}, "小时": {"time", 3600}, "d": {"time", 86400}, "天": {"time", 86400},
	"B": {"bytes", 1}, "bytes": {"bytes", 1}, "字节": {"bytes", 1},
	"kB": {"bytes", 1000}, "KB": {"bytes", 1000}, "MB": {"bytes", 1e6}, "GB": {"bytes", 1e9}, "TB": {"bytes", 1e12},
	"KiB": {"bytes", 1 << 10}, "MiB": {"bytes", 1 << 20}, "GiB": {"bytes", 1 << 30}, "TiB": {"bytes", 1 << 40},
	"QPS": {"rate", 1}, "qps": {"rate", 1}, "req/s": {"rate", 1},
}

func convertUnit(n float64, source, target string) (float64, bool) {
	if source == target {
		return n, true
	}
	from, fromOK := unitScales[source]
	to, toOK := unitScales[target]
	if fromOK && toOK && from.dimension == to.dimension {
		value := n * (from.factor / to.factor)
		return value, !math.IsInf(value, 0)
	}
	return 0, false
}

func formatMeasurement(n float64, unit string) string {
	number := strconv.FormatFloat(n, 'f', -1, 64)
	switch unit {
	case "", "count", "ratio":
		return number
	case "%":
		return number + unit
	default:
		return number + " " + unit
	}
}

var (
	interpolationToken = regexp.MustCompile(`\{\{([^{}]+)\}\}`)
	numberToken        = regexp.MustCompile(`[-+]?\d+(?:\.\d+)?(?:[eE][-+]?\d+)?`)
	unitsAtStart       = regexp.MustCompile(`^\s*(GiB|MiB|KiB|TiB|TB|GB|MB|KB|kB|bytes|字节|小时|毫秒|分钟|req/s|QPS|qps|count|ns|µs|us|ms|min|B|s|h|d|秒|天|%|次|条|个)`)
	identifiers        = regexp.MustCompile(`(?i)(?:\b\d{4}[-/]\d{1,2}[-/]\d{1,2}(?:T\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[-+]\d{2}:\d{2})?)?|\b\d{4}年\d{1,2}月\d{1,2}日|\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?|\b\d{1,2}:\d{2}(?::\d{2})?|\bv?\d+(?:\.\d+){2,}\b|\bm\d+:E\d+\b|(?:port\s+|端口\s*)\d+|(?:[:#]|@)\d+\b|\b[a-z_][a-z0-9_./:-]*\d[a-z0-9_./:-]*\b)`)
	sentenceBreak      = regexp.MustCompile(`[。；！？!?;\n]`)
	approximate        = regexp.MustCompile(`(?i)(约|大约|大概|接近|左右|≈|~|about|approx|roughly|around)`)
)

// Interpolate checks short model prose against its declared masked sources.
func Interpolate(text string, refs []string, sources map[string]Source) (string, []Interpolation, []Issue, error) {
	r := newResolver(sources)
	for _, ref := range refs {
		if _, err := r.source(ref); err != nil {
			return "", nil, nil, err
		}
	}
	return r.interpolate(text, refs)
}

func (r *resolver) interpolate(text string, refs []string) (string, []Interpolation, []Issue, error) {
	var out strings.Builder
	var values []Interpolation
	last := 0
	bad := func(why, ref, near string) (string, []Interpolation, []Issue, error) {
		return "", nil, nil, Issue{Code: "interpolation_invalid", Hint: why + "。" + r.interpolationExample(ref, near, refs)}
	}
	for _, span := range interpolationToken.FindAllStringSubmatchIndex(text, -1) {
		prefix := text[last:span[0]]
		if strings.Contains(prefix, "{{") || strings.Contains(prefix, "}}") {
			return bad("占位符格式错误", "", "")
		}
		out.WriteString(prefix)
		token := strings.TrimSpace(text[span[2]:span[3]])
		f, ok := r.interpolationField(token, refs)
		if !ok {
			return bad("请使用已声明的引用、取数器和精确的序列标签", f.Ref, prefix)
		}
		field, err := r.field("interpolation", f)
		n, ok := numberValue(field.Value)
		if err != nil || !ok {
			return bad("该引用和取数器未得到唯一数值", f.Ref, prefix)
		}
		unit := field.OriginalUnit
		display := n
		requestedUnit := readUnit(text[span[1]:])
		if requestedUnit != "" && unit != "" {
			converted, ok := convertUnit(n, unit, requestedUnit)
			if !ok {
				return bad("占位符后的单位与来源不兼容，请省略该单位", f.Ref, prefix)
			}
			display = converted
		}
		if requestedUnit != "" {
			unit = ""
		}
		formatted := formatMeasurement(display, unit)
		start := out.Len()
		out.WriteString(formatted)
		values = append(values, Interpolation{Ref: f.Ref, Pick: f.Pick, Value: n, Unit: field.OriginalUnit, Format: "decimal", Text: formatted, Start: start, End: out.Len()})
		last = span[1]
	}
	suffix := text[last:]
	if strings.Contains(suffix, "{{") || strings.Contains(suffix, "}}") {
		return bad("占位符格式错误", "", "")
	}
	out.WriteString(suffix)
	warnings, err := r.checkNumbers(interpolationToken.ReplaceAllString(text, " "), refs)
	if err != nil {
		return "", nil, nil, err
	}
	return out.String(), values, warnings, nil
}

func (r *resolver) defaultInterpolationPick(source Source) string {
	if source.Kind == "query_promql" && promMode(r, source, source.Ref) == "range" {
		return "series.last"
	}
	return "value"
}

func (r *resolver) interpolationField(token string, refs []string) (Field, bool) {
	ref, rest := "", ""
	// Match the longest declared prefix so a historical or native ref keeps its internal colon.
	for _, candidate := range refs {
		if len(candidate) <= len(ref) || !strings.HasPrefix(token, candidate) {
			continue
		}
		tail := strings.TrimSpace(token[len(candidate):])
		if tail == "" || strings.HasPrefix(tail, ":") {
			ref, rest = candidate, strings.TrimPrefix(tail, ":")
		}
	}
	if alias, ok := strings.CutPrefix(token, "ref:"); ref == "" && ok && slices.Contains(refs, strings.TrimSpace(alias)) {
		ref = strings.TrimSpace(alias)
	}
	if ref == "" {
		return Field{}, false
	}
	source, err := r.source(ref)
	if err != nil {
		return Field{}, false
	}
	f := Field{Ref: ref, Pick: r.defaultInterpolationPick(source)}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return f, !strings.HasSuffix(token, ":")
	}
	pick, selector, hasSelector := strings.Cut(rest, ":")
	if Registered("interpolation", source.Kind, strings.TrimSpace(pick)) {
		f.Pick = strings.TrimSpace(pick)
		if !hasSelector {
			return f, true
		}
	} else {
		selector = rest
	}
	// A bare label selector is shorthand for the latest point (or the instant value).
	parts := strings.Split(selector, ",")
	for i, part := range parts {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		value = strings.TrimSpace(value)
		if !ok || value == "" {
			return f, false
		}
		if !strings.HasPrefix(value, `"`) {
			value = strconv.Quote(value)
		}
		parts[i] = strings.TrimSpace(key) + "=" + value
	}
	matchers, err := parser.ParseMetricSelector("{" + strings.Join(parts, ",") + "}")
	if err != nil {
		return f, false
	}
	f.Series = make(map[string]string, len(matchers))
	for _, m := range matchers {
		if _, duplicate := f.Series[m.Name]; duplicate || m.Type != labels.MatchEqual || m.Value == "" {
			return f, false
		}
		f.Series[m.Name] = m.Value
	}
	return f, len(f.Series) > 0
}

func (r *resolver) interpolationExample(preferred, near string, refs []string) string {
	ordered := refs
	if preferred != "" {
		ordered = append([]string{preferred}, refs...)
	}
	for _, ref := range ordered {
		source, err := r.source(ref)
		if err != nil {
			continue
		}
		pick := r.defaultInterpolationPick(source)
		f := Field{Ref: ref, Pick: pick}
		if field, err := r.field("interpolation", f); err == nil {
			if _, ok := numberValue(field.Value); ok {
				return "可直接使用 {{" + ref + ":" + pick + "}}，或删除无法绑定的占位符。"
			}
		}
		if source.Kind != "query_promql" {
			continue
		}
		data, _ := r.object(source)
		rows := list(data["items"])
		if pick == "series.last" {
			rows = list(data["series"])
		}
		example := ""
		for _, row := range rows {
			f.Series = labelsOf(record(row))
			var selectors []string
			mentioned := false
			for _, key := range slices.Sorted(maps.Keys(f.Series)) {
				value := f.Series[key]
				if value != "" && !strings.ContainsAny(value, "{},\r\n") {
					selectors = append(selectors, key+"="+strconv.Quote(value))
					mentioned = mentioned || len(value) > 1 && strings.Contains(near, value)
				}
			}
			if len(selectors) == 0 || len(selectors) != len(f.Series) {
				continue
			}
			token := ref + ":" + pick + ":" + strings.Join(selectors, ",")
			if len(token) > 160 {
				continue
			}
			// Test the copyable example through the same parser and selector as the input.
			if selected, ok := r.interpolationField(token, refs); ok {
				if field, err := r.field("interpolation", selected); err == nil {
					if _, ok := numberValue(field.Value); ok {
						if mentioned || example == "" {
							example = token
						}
						if mentioned || near == "" {
							break
						}
					}
				}
			}
		}
		if example != "" {
			return "可直接使用 {{" + example + "}}，将标签值换成对应对象，或删除无法绑定的占位符。"
		}
	}
	return "格式示例 {{E5:series.last}} 或 {{m42:E5:value}}，请替换为本次已声明且有唯一数值的引用，或删除占位符。"
}

func readUnit(after string) string {
	m := unitsAtStart.FindStringSubmatchIndex(after)
	if len(m) == 0 {
		return ""
	}
	unit := after[m[2]:m[3]]
	if m[1] < len(after) && unit[0] < 0x80 {
		next := after[m[1]]
		if next >= 'a' && next <= 'z' || next >= 'A' && next <= 'Z' || next == '/' {
			return ""
		}
	}
	return unit
}

type measured struct {
	literal string
	unit    string
}

func measures(sentence string) []measured {
	masked := identifiers.ReplaceAllStringFunc(sentence, func(id string) string { return strings.Repeat(" ", len(id)) })
	var found []measured
	for _, span := range numberToken.FindAllStringIndex(masked, -1) {
		unit := readUnit(masked[span[1]:])
		found = append(found, measured{literal: masked[span[0]:span[1]], unit: unit})
	}
	return found
}

func (r *resolver) checkNumbers(text string, refs []string) ([]Issue, error) {
	var warning bool
	for _, sentence := range sentenceBreak.Split(text, -1) {
		found := measures(sentence)
		// Multiple written measurements or a unitless number can denote different windows,
		// thresholds, or object IDs. Keep the text and ask the reader to verify it.
		if len(found) != 1 || found[0].unit == "" {
			warning = warning || len(found) > 0
			continue
		}
		measure := found[0]
		actual, ok := r.uniqueMeasurement(sentence, measure.unit, refs)
		if !ok {
			warning = true
			continue
		}
		written, err := strconv.ParseFloat(measure.literal, 64)
		if err != nil {
			warning = true
			continue
		}
		tolerance := 0.5 * roundingStep(measure.literal)
		if approximate.MatchString(sentence) {
			tolerance = max(tolerance, math.Abs(written)*0.05)
		}
		if math.Abs(actual-written) > tolerance+math.Abs(actual)*1e-12 {
			return nil, Issue{Code: "number_conflict", Hint: "written measurement conflicts with its source"}
		}
	}
	if warning {
		return []Issue{{Code: "number_unverified", Hint: "measurement could not be matched to unique evidence"}}, nil
	}
	return nil, nil
}

func roundingStep(literal string) float64 {
	mantissa, exp, _ := strings.Cut(strings.ToLower(literal), "e")
	exponent, _ := strconv.Atoi(exp)
	_, decimals, _ := strings.Cut(mantissa, ".")
	return math.Pow10(exponent - len(decimals))
}

func (r *resolver) uniqueMeasurement(sentence, unit string, refs []string) (float64, bool) {
	var actual float64
	var identity string
	sentence = strings.ToLower(sentence)
	for _, ref := range refs {
		s, _ := r.source(ref)
		for _, pick := range scalarPicks[s.Kind] {
			field, err := r.field("interpolation", Field{Ref: ref, Pick: pick})
			if err != nil {
				continue
			}
			n, ok := numberValue(field.Value)
			if !ok || field.OriginalUnit == "" || !namesMeasurement(sentence, field, s) {
				continue
			}
			converted, ok := convertUnit(n, field.OriginalUnit, unit)
			if !ok {
				continue
			}
			key := strings.Join([]string{field.object, field.metric, pick}, "\x00")
			if identity != "" && (key != identity || converted != actual) {
				return 0, false
			}
			actual, identity = converted, key
		}
	}
	return actual, identity != ""
}

func namesMeasurement(sentence string, f ResolvedField, s Source) bool {
	explicitPick := f.Pick != "value" && f.Pick != "count" && strings.Contains(sentence, strings.ToLower(f.Pick))
	metric := cmp.Or(s.Metric, f.metric)
	explicitMetric := len(metric) >= 3 && !oneOf(metric, "value", "count") && strings.Contains(sentence, strings.ToLower(metric))
	// A range metric has multiple possible aggregations. Demand that the prose names which one
	// unless the trusted publisher explicitly associates this source with a single value.
	if strings.HasPrefix(f.Pick, "series.") && !explicitPick {
		return false
	}
	if s.Object != "" && !strings.Contains(sentence, strings.ToLower(s.Object)) {
		return false
	}
	return explicitPick || explicitMetric
}
