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
	// conclusionNoChange is for a comparison with a baseline: whether it changed, never its level.
	conclusionNoChange = "%s：%s 在 %s（%s）相对基线未见变化：%s。"
	blindBaseline      = "只比较了与基线相比有没有变化，没有判断取值本身是否正常（基线期就一直异常，例如错误率一直 100%，也会判为未见变化）"
)

// The summaries a query tool gives a call that returned no data, whether or not its result is
// reduced to a conclusion (Verdicts.Off): NoData reads them, so the switch of the conclusions does
// not change whether a call counts as having observed anything.
const (
	summaryNoData     = "没有数据"
	summaryNoLogs     = "没有匹配的日志"
	summaryNoServices = "没有发现服务"
	summaryNoTraces   = "没有匹配的调用链"
)

// summaryPartial starts the summary of a scan that read only part of what it was asked and found
// nothing in what it read: the rest is unknown. PartialScan reads it.
const summaryPartial = "日志没有读全"

// NoData reads a step's Summary, written by the tool rather than the model, to recognize a query
// that returned no data. The result helper uses it to set Observation. Report checks read
// Observation and fall back to the summary for older records.
func NoData(summary string) bool {
	switch strings.TrimSpace(summary) {
	case summaryNoData, summaryNoLogs, summaryNoServices, summaryNoTraces, "该版本没有匹配":
		return true
	}
	return false
}

// PartialScan reads a tool-written summary for a scan that read only part of its scope and drew
// no conclusion from it. The result helper uses it to set Observation. Report checks read
// Observation and fall back to the summary for older records. A report cannot use this scan
// as an observation or as exclusion evidence.
func PartialScan(summary string) bool {
	return strings.HasPrefix(strings.TrimSpace(summary), summaryPartial)
}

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

// failureWords are the words of a log line that reads like a failure, for lines that carry no level.
// A word counts only whole, and a line splits into words at anything but a letter and at camel case:
// ERR_CONN_RESET, OOMKilled, upstream_timeout and ConnectionRefusedError count; stderr, interrupted,
// failover and room do not. The errno names (ECONNREFUSED) are one word.
var failureWords = map[string]bool{
	"err": true, "errs": true, "error": true, "errors": true, "errored": true, "erroring": true, "errno": true,
	"econnrefused": true, "econnreset": true, "econnaborted": true, "etimedout": true, "ehostunreach": true, "enetunreach": true,
	"exception": true, "exceptions": true,
	"fail": true, "fails": true, "failed": true, "failing": true, "failure": true, "failures": true,
	"fatal": true, "panic": true, "panics": true, "panicked": true, "critical": true,
	"timeout": true, "timeouts": true, "refused": true, "denied": true, "unavailable": true,
	"traceback": true, "oom": true, "oomkilled": true, "killed": true, "unhealthy": true,
	"crash": true, "crashed": true, "crashes": true, "crashing": true,
	"abort": true, "aborted": true, "aborts": true, "aborting": true,
	"unreachable": true, "deadlock": true, "deadlocked": true, "segfault": true,
}

var (
	// failurePhrases are failures said in more than one word, or in Chinese.
	failurePhrases = regexp.MustCompile(`(?i)\btimed out\b|\bout of memory\b|\bsegmentation fault\b|\bdeadline exceeded\b|\bconnection reset\b|\breset by peer\b|\bbroken pipe\b` +
		`|错误|异常|失败|超时|拒绝|崩溃|不可用`)
	// nothingValue follows a word that is (the start of) a field name, when the field reports
	// nothing: errors=0, err=<nil>, "error":null, failed: 0, error_count=0. The value has to be the
	// whole value (valueEnd): "Error: None of the hosts are healthy" reports a failure.
	nothingValue = regexp.MustCompile(`(?i)^[\w.-]*["']?\s*[=:]\s*(?:["']?(?:0+(?:\.0+)?|<nil>|nil|null|none|false)["']?|""|''|\[\]|\{\})` + valueEnd)
	// timeoutSetting follows the word timeout when it is a setting, not an event: a key with a unit
	// (timeout_ms, TimeoutSeconds), a quote, a separator and a number, with a unit after it unless
	// the key has one (timeout=30s, "timeout_ms":500); see isTimeoutSetting.
	timeoutSetting = regexp.MustCompile(`(?i)^([_.-]?(?:milliseconds|millis|seconds|secs|sec|ms|s))?(["']?)(\s*)([=:])\s*["']?\d+(?:\.\d+)?` +
		`(milliseconds|millis|seconds|minutes|secs|sec|mins|min|ms|us|µs|ns|s|m|h)?["']?`)
	// valueEnd is where a field value ends: the end of the line, a delimiter, or the next key.
	valueEndPattern = regexp.MustCompile(`^` + valueEnd)
	// httpMethodBefore is an HTTP method right before a path.
	httpMethodBefore = regexp.MustCompile(`(?:^|\W)(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+$`)
	// status5xx is a 5xx HTTP status where a status stands: after status or code (status=503,
	// "status":500, status_code: 502, code=500), after the version of a request line
	// ("GET /a HTTP/1.1" 502) or after the method and path of one (GET /pay 502 12ms). A number
	// anywhere else (limit=500, "duration_ms":523, the size of a response) is not a status.
	status5xx = regexp.MustCompile(`(?i)(?:status["']?(?:\s*[=:]\s*|\s+)|code["']?\s*[=:]\s*)["']?5\d\d(?:\D|$)` +
		`|\bHTTP(?:/\d(?:\.\d)?)?["']?\s+5\d\d(?:\D|$)` +
		`|\b(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+/\S*\s+5\d\d(?:\D|$)`)
)

const maxJudgedLineBytes = 8 << 10

// errorish reports whether a line reads like a failure: a failure word (but not a path segment such
// as /api/errors, a field that reports nothing such as errors=0, or a timeout setting), a failure
// phrase, or a 5xx status. A word matched by chance only costs a conclusion, a failure missed would
// hide one; the exceptions are the shapes ordinary lines carry all the time.
// Lines longer than maxJudgedLineBytes are not judged normal, so callers keep the detail.
func errorish(line string) bool {
	if len(line) > maxJudgedLineBytes {
		return true
	}
	if status5xx.MatchString(line) || failurePhrases.MatchString(line) {
		return true
	}
	for _, w := range letterWords(line) {
		word := strings.ToLower(line[w[0]:w[1]])
		if !failureWords[word] {
			continue
		}
		rest := line[w[1]:]
		// A field name starts the identifier it is in: NullPointerException: null is no field.
		keyStart := w[0] == 0 || !isASCIILetter(line[w[0]-1])
		switch {
		case inPath(line, w[0]):
		case keyStart && nothingValue.MatchString(rest):
		case word == "timeout" && isTimeoutSetting(rest):
		default:
			return true
		}
	}
	return false
}

// valueEnd ends a field value: the end of the line, one of , ; } ] " ' &, or a space and the next
// key (key= or key:).
const valueEnd = `(?:$|[,;}\]"'&]|\s+$|\s+[\w.-]+\s*[=:])`

func isASCIILetter(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }

// isTimeoutSetting reports whether rest, what follows the word timeout, makes it a setting:
// timeout=30s, connectTimeout=5s, "timeout_ms":500, timeout: 30s at the end of the line. A timeout
// with a value that is not the whole value is an event: "Timeout: 5000ms exceeded".
func isTimeoutSetting(rest string) bool {
	m := timeoutSetting.FindStringSubmatchIndex(rest)
	if m == nil {
		return false
	}
	group := func(i int) string {
		if m[2*i] < 0 {
			return ""
		}
		return rest[m[2*i]:m[2*i+1]]
	}
	after := rest[m[1]:]
	if group(5) == "" && group(1) == "" || after != "" && isASCIILetter(after[0]) {
		return false // no unit at all, or a number that runs on into a word
	}
	// key=value written tight, or a quoted key, is a setting; otherwise the value has to end there.
	if group(4) == "=" && group(3) == "" || group(4) == ":" && group(2) != "" {
		return true
	}
	return valueEndPattern.MatchString(after)
}

// inPath reports whether the word at start sits in a URL path: the field it is part of (back at most
// 256 bytes to a space, quote, =, bracket or comma) starts with / or holds ://, or comes right after an
// HTTP method. /api/v1/errors is a path; connection reset/refused is not.
func inPath(line string, start int) bool {
	i := start
	floor := max(0, start-256)
	for i > floor && !strings.ContainsRune(" \t\"'=([,", rune(line[i-1])) {
		i--
	}
	field := line[i:start]
	return strings.HasPrefix(field, "/") || strings.Contains(field, "://") || httpMethodBefore.MatchString(line[max(0, i-16):i])
}

// letterWords splits a line into the byte ranges of its words: runs of ASCII letters, cut again at
// camel case (OOMKilled is OOM and Killed, connectionRefused is connection and Refused).
func letterWords(line string) [][2]int {
	isUpper := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	isLower := func(c byte) bool { return c >= 'a' && c <= 'z' }
	var words [][2]int
	start := -1
	for i := 0; i <= len(line); i++ {
		if i == len(line) || !isUpper(line[i]) && !isLower(line[i]) {
			if start >= 0 {
				words = append(words, [2]int{start, i})
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
			continue
		}
		// A capital starts a word after a small letter, or after a capital when a small letter follows.
		if isUpper(line[i]) && (isLower(line[i-1]) || i+1 < len(line) && isLower(line[i+1])) {
			words = append(words, [2]int{start, i})
			start = i
		}
	}
	return words
}

// suspectLine reports a log line at warn or worse, one without a level that reads like a failure,
// or one at any level that carries a 5xx status (an access log writes every request at info).
func suspectLine(level, line string) bool {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "unknown":
		return errorish(line)
	}
	return logWarnPlus(level) || status5xx.MatchString(line)
}

// picksLines reports whether a LogQL query does anything to the lines after the stream selector: a
// line filter, whether it keeps lines (|= "x", |~ "x") or drops them (!= "x", !~ "x"), a parser
// (| json, | logfmt), a label filter (| level="info") or any other stage. Its lines are the answer
// to a question, not a sample of the stream to judge: | json | level="info" returns no errors by
// design, and so do != "error" and !~ "(?i)error|timeout". Only a plain stream selector is judged.
func picksLines(query string) bool {
	quote := rune(0)
	escaped := false
	selectorClosed := false
	for _, r := range query {
		switch {
		case escaped:
			escaped = false
		case quote != 0:
			if r == '\\' && quote != '`' {
				escaped = true
			} else if r == quote {
				quote = 0
			}
		case r == '"' || r == '`':
			quote = r
		case r == '}':
			selectorClosed = true
		case (r == '|' || r == '!') && selectorClosed:
			return true
		}
	}
	return false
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

// noChangeConclusion says a comparison with a baseline saw nothing change, and that the level of
// either was not judged.
func noChangeConclusion(tool, subject, span, source, found string, blind ...string) string {
	return withBlind(fmt.Sprintf(conclusionNoChange, tool, subject, span, source, found), append([]string{blindBaseline}, blind...))
}
