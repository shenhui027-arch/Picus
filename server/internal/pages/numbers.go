package pages

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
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
	bad := func(why string) (string, []Interpolation, []Issue, error) {
		return "", nil, nil, Issue{Code: "interpolation_invalid", Hint: why}
	}
	for _, span := range interpolationToken.FindAllStringSubmatchIndex(text, -1) {
		prefix := text[last:span[0]]
		if strings.Contains(prefix, "{{") || strings.Contains(prefix, "}}") {
			return bad("malformed interpolation")
		}
		out.WriteString(prefix)
		token := text[span[2]:span[3]]
		colon := strings.LastIndexByte(token, ':')
		if colon <= 0 || colon == len(token)-1 {
			return bad("expected ref:pick")
		}
		ref, pick := token[:colon], token[colon+1:]
		if !slices.Contains(refs, ref) {
			return bad("interpolation requires a declared source")
		}
		field, err := r.field("interpolation", Field{Ref: ref, Pick: pick})
		n, ok := numberValue(field.Value)
		if err != nil || !ok {
			return bad("selector has no unique numeric value")
		}
		unit := field.OriginalUnit
		display := n
		requestedUnit := readUnit(text[span[1]:])
		if requestedUnit != "" && unit != "" {
			converted, ok := convertUnit(n, unit, requestedUnit)
			if !ok {
				return bad("written unit is not compatible with the source")
			}
			display = converted
		}
		formatted := strconv.FormatFloat(display, 'f', -1, 64)
		if unit != "" && unit != "count" && unit != "ratio" && requestedUnit == "" {
			if unit == "%" {
				formatted += unit
			} else {
				formatted += " " + unit
			}
		}
		start := out.Len()
		out.WriteString(formatted)
		values = append(values, Interpolation{Ref: ref, Pick: pick, Value: n, Unit: unit, Format: "decimal", Text: formatted, Start: start, End: out.Len()})
		last = span[1]
	}
	suffix := text[last:]
	if strings.Contains(suffix, "{{") || strings.Contains(suffix, "}}") {
		return bad("malformed interpolation")
	}
	out.WriteString(suffix)
	warnings, err := r.checkNumbers(interpolationToken.ReplaceAllString(text, " "), refs)
	if err != nil {
		return "", nil, nil, err
	}
	return out.String(), values, warnings, nil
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
