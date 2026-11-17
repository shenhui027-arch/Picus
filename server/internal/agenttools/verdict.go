package agenttools

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"picus/internal/agent"
)

// Verdicts are the rules by which the query tools decide, in code, that a result shows nothing
// wrong, so that the model is given one sentence instead of the detail (agent.ToolResult.Conclusion).
// They look at the shape of the data only (how far the points of a series stray, the levels of log
// lines, whether traces failed), never at the name of a service, host, port or metric (beyond the
// suffixes counters carry by convention). When a rule cannot tell, the tool gives the detail as
// before: a conclusion is only ever "nothing found", "no data" or, for a metric, "no sudden change"
// (which does not judge the level), each with what was looked at.
type Verdicts struct {
	// Off gives the model every result in full, as before conclusions existed.
	Off bool
	// MetricDeviation: a series of a range query is steady when no point lies further from the
	// median of the series than this fraction of the median (0.5: 50%). A series whose median is 0
	// is steady only when every point is 0.
	MetricDeviation float64
	// LogWarnLines: logs with more lines at warn or worse (or, without a level, lines that read like
	// an error) than this are not normal. 0: any such line.
	LogWarnLines int64
	// TraceErrors: traces with more failed traces than this are not normal. 0: any failed trace.
	TraceErrors int
}

// DefaultVerdicts are the rules when the configuration says nothing.
func DefaultVerdicts() Verdicts { return Verdicts{MetricDeviation: 0.5} }

// withDefaults fills what is unset or out of range.
func (v Verdicts) withDefaults() Verdicts {
	if v.MetricDeviation <= 0 || math.IsNaN(v.MetricDeviation) {
		v.MetricDeviation = DefaultVerdicts().MetricDeviation
	}
	v.LogWarnLines = max(v.LogWarnLines, 0)
	v.TraceErrors = max(v.TraceErrors, 0)
	return v
}

// Wording shared by the conclusions. A conclusion is one sentence (a caveat may follow): the tool,
// what it looked at, when, in which source, and what it found.
const (
	conclusionNormal = "%s：%s 在 %s（%s）无异常：%s。"
	conclusionNoData = "%s：%s 在 %s（%s）无数据：%s。没有数据不等于没有问题：%s"
	conclusionBlind  = "盲区：%s。"
	// conclusionSteady is for a metric: how much it moved, never whether its level is right.
	conclusionSteady = "%s：%s 在 %s（%s）未见突变/波动：%s。"
	blindLevel       = "只看了波动，没有判断取值本身是否正常（一直为 0 或一直 100% 也算平稳）"
)

// steadyConclusion says a metric query saw no sudden change, and that its level was not judged.
func steadyConclusion(tool, subject, span, source, found string, blind ...string) string {
	return withBlind(fmt.Sprintf(conclusionSteady, tool, subject, span, source, found), append([]string{blindLevel}, blind...))
}

// normalConclusion says a query found nothing wrong, with the blind spots it knows of.
func normalConclusion(tool, subject, span, source, found string, blind ...string) string {
	return withBlind(fmt.Sprintf(conclusionNormal, tool, subject, span, source, found), blind)
}

// noDataConclusion says a query came back empty, and why that is not the same as all being well.
func noDataConclusion(tool, subject, span, source, found, caveat string, blind ...string) string {
	return withBlind(fmt.Sprintf(conclusionNoData, tool, subject, span, source, found, caveat), blind)
}

func withBlind(text string, blind []string) string {
	var kept []string
	for _, b := range blind {
		if b = strings.TrimRight(strings.TrimSpace(b), "。；;."); b != "" && !slices.Contains(kept, b) {
			kept = append(kept, b)
		}
	}
	if len(kept) == 0 {
		return text
	}
	return text + fmt.Sprintf(conclusionBlind, strings.Join(kept, "；"))
}

// concluded packs a value with its summary and the conclusion the model is given instead.
func concluded(v any, summary, conclusion string) (agent.ToolResult, error) {
	res, err := result(v, summary)
	res.Conclusion = conclusion
	return res, err
}

// span is a window as a conclusion writes it: to the second, with the zone, the date once when both
// ends fall on the same day.
func (t *toolset) span(w window) string {
	start, end := w.start.In(t.location()), w.end.In(t.location())
	if start.Format("2006-01-02") == end.Format("2006-01-02") {
		return start.Format("2006-01-02 15:04:05") + "–" + end.Format("15:04:05 -07:00")
	}
	return start.Format("2006-01-02 15:04:05") + " 至 " + end.Format("2006-01-02 15:04:05 -07:00")
}

// quoted is a query or selector as a conclusion names it, cut so a long one does not fill it.
func quoted(s string) string { return "`" + clip(singleLine(s), 200) + "`" }

// steady reports whether every value lies within deviation of the median of values, relative to
// it; with a median of 0 every value has to be 0. An empty series is not steady: nothing was seen.
func steady(values []float64, deviation float64) bool {
	if len(values) == 0 {
		return false
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	median := sorted[len(sorted)/2]
	if len(sorted)%2 == 0 {
		median = (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
	}
	limit := math.Abs(median) * deviation
	for _, v := range values {
		if math.Abs(v-median) > limit {
			return false
		}
	}
	return true
}

// errorish matches the words of a log line that reads like a failure, for lines that carry no level.
var errorish = regexp.MustCompile(`(?i)\b(error|err|exception|fail(ed|ure)?|fatal|panic|critical|timeout|timed out|refused|denied|unavailable|traceback)\b|错误|异常|失败|超时|拒绝`)

// suspectLine reports a log line at warn or worse, or one without a level that reads like a failure.
func suspectLine(level, line string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "unknown":
		return errorish.MatchString(line)
	}
	return logWarnPlus(level)
}

// lineFilter reports whether a LogQL query filters lines by content (|= "x", |~ "x"): it looks for
// something in particular, and the lines it found are the answer, not a sample to judge.
func lineFilter(query string) bool {
	return strings.Contains(query, "|=") || strings.Contains(query, "|~")
}

// rangeText writes lo–hi as a conclusion does.
func rangeText(lo, hi float64) string {
	if lo == hi {
		return fmt.Sprint(number(lo))
	}
	return fmt.Sprintf("%v–%v", number(lo), number(hi))
}

// percent writes a fraction as a whole percentage.
func percent(f float64) string { return fmt.Sprintf("%d%%", int(math.Round(f*100))) }
