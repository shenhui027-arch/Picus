package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/logeval"
	"picus/internal/logpattern"
	"picus/internal/telemetry"
)

// Each labelled scenario checks the miner on every entry (recall), then the real tools and
// telemetry routes against a Loki stand-in under the production budget (capacity).
//
//	go test ./internal/agenttools -run TestLogOverviewEval -v
//	go test ./internal/agenttools -run '^TestLogOverviewEval$/^s12$/^recall$' -v
//
// LOGEVAL_REPORT=<file> also writes the table as Markdown. LOGEVAL_LOKI_URL=<url> pushes the
// scenarios into a real Loki and scores against it instead of the stand-in (slower; used to check
// that the stand-in answers the way Loki does).

// evalEnd is the fixed "now" of the scenarios, so a run is repeatable.
var evalEnd = time.Date(2026, 11, 13, 10, 0, 0, 0, testZone)

// What a scenario has to reach. The four scenarios of the assessment are the hard acceptance; the
// six format scenarios were added with it and are held to the same bar where they reach it.
const (
	evalTopN       = 5    // the root cause template is among the first evalTopN of the overview
	evalMaxBytes   = 8192 // the overview given to the model
	evalResultCap  = 16 << 10
	evalLowFreq    = 10 // a truth template with fewer lines than this is "low-frequency"
	evalBytesToken = 3  // agent.BytesPerToken
)

// evalIncidents answers the incident list with the earlier rounds of a recurring fault.
type evalIncidents struct {
	service string
	busy    [][2]time.Time
}

func (e evalIncidents) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/incidents", "viewer", func(w http.ResponseWriter, _ *http.Request, _ auth.User) {
		items := []map[string]any{}
		for i, span := range e.busy {
			items = append(items, map[string]any{
				"id": i + 1, "service": e.service, "status": "resolved",
				"started_at":   span[0].Add(2 * time.Minute).Format(time.RFC3339), // the tool takes 2 minutes off again
				"last_seen_at": span[1].Format(time.RFC3339), "resolved_at": span[1].Format(time.RFC3339),
			})
		}
		httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	})
}

type evalRow struct {
	name, kind       string
	lines            int
	rootRank         int // 0: not in the overview
	rootChange       string
	overviewBytes    int
	lokiQueries      int
	linesRead        int
	templates        int // listed + folded
	unmerged         []string
	severeComplete   bool
	coverage         string
	stage            string
	indexTime        time.Duration
	overviewTime     time.Duration
	minerRare        [2]int // same truth set as rareSevere, mined directly without an HTTP budget
	rareSevere       [2]int // retained, total: warn-and-above truth templates with < evalLowFreq lines in the fault window
	lowFreq          [2]int // correctly separated, total (parser level, every line)
	mined, truth     int    // templates the miner made of every line, templates the generator wrote
	beforeBytes      int
	beforeRootSeen   bool
	afterBytes       int
	stackAsTemplates int
	problems         []string
}

func TestLogOverviewEval(t *testing.T) {
	realLoki := os.Getenv("LOGEVAL_LOKI_URL")
	end := evalEnd
	if realLoki != "" {
		end = time.Now().Add(-time.Minute).Truncate(time.Second).In(testZone)
	}
	var rows []evalRow
	for _, name := range logeval.Names() {
		t.Run(name, func(t *testing.T) {
			sc := logeval.Build(name, end)
			source := realLoki
			if realLoki != "" && !sc.Now.IsZero() {
				// A real Loki cannot query freshly pushed historical lines until they are flushed.
				source = ""
				sc.Kind += "（Loki 替身）"
			}
			row := evalScenario(t, sc, source)
			if row.stage != "" { // A recall-only run has no HTTP results to report.
				rows = append(rows, row)
			}
		})
	}
	if len(rows) == 0 {
		return
	}
	report := evalReport(rows, realLoki != "")
	t.Log("\n" + report)
	if path := os.Getenv("LOGEVAL_REPORT"); path != "" {
		if err := os.WriteFile(path, []byte(report), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func evalScenario(t *testing.T, sc logeval.Scenario, realLoki string) evalRow {
	t.Helper()
	row := evalRow{name: sc.Name, kind: sc.Kind, lines: len(sc.Lines)}
	fault := window{start: sc.FaultAt.Add(-2 * time.Minute), end: sc.End}
	if !sc.ResolvedAt.IsZero() {
		fault.end = sc.ResolvedAt
	}
	entries := evalEntries(sc)
	rare := evalRareEntries(sc, entries, fault)
	if sc.Name == "s12" && (row.lines != 300_000 || len(rare) != 4) {
		t.Fatalf("long-tail fixture: got %d lines and %d rare warn-and-above templates, want 300000 and 4", row.lines, len(rare))
	}
	t.Run("recall", func(t *testing.T) {
		var mined []*logpattern.Template
		row.lowFreq, mined, row.truth = evalGrouping(entries)
		row.mined = len(mined)
		var found []evalTemplate
		for _, tpl := range mined {
			found = append(found, evalTemplate{tpl.Tokens, tpl.Service})
		}
		row.minerRare = evalRecall(rare, found)
		t.Logf("source=%d mined=%d rare_warn_plus=%d/%d", row.lines, row.mined, row.minerRare[0], row.minerRare[1])
		if row.minerRare[0] != row.minerRare[1] {
			problem := fmt.Sprintf("full-input miner retained %d/%d rare warn-and-above templates", row.minerRare[0], row.minerRare[1])
			row.problems = append(row.problems, problem)
			t.Error(problem)
		}
	})
	t.Run("capacity", func(t *testing.T) {
		first := len(row.problems)
		row.stage, row.coverage = "setup", "unknown"
		defer func() {
			if t.Failed() && len(row.problems) == first {
				row.problems = append(row.problems, "failed during "+row.stage)
			}
			t.Logf("stage=%s fixture_index=%s overview=%s coverage=%s %s",
				row.stage, row.indexTime, row.overviewTime, row.coverage, row.scanSummary())
		}()
		evalCapacity(t, sc, realLoki, fault, rare, &row)
		for _, problem := range row.problems[first:] {
			t.Error(problem)
		}
	})
	return row
}

func evalCapacity(t *testing.T, sc logeval.Scenario, realLoki string, fault window, rare []evalEntry, row *evalRow) {
	t.Helper()
	services := evalServices(sc)

	lokiURL, selector := realLoki, ""
	var stand *logeval.Loki
	if realLoki == "" {
		start := time.Now()
		stand = logeval.NewLoki(sc.Lines, map[string]string{"scenario": sc.Name})
		row.indexTime = time.Since(start)
		server := httptest.NewServer(stand)
		defer server.Close()
		lokiURL = server.URL
	} else {
		run := fmt.Sprintf("%s-%d", sc.Name, time.Now().Unix())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := logeval.Push(ctx, realLoki, sc.Lines, map[string]string{"scenario": run}); err != nil {
			t.Fatalf("%s: push to Loki: %v", sc.Name, err)
		}
		time.Sleep(5 * time.Second) // let the ingester make the lines queryable
		selector = fmt.Sprintf(`{scenario=%q}`, run)
	}
	tm := telemetry.New(config.Config{Components: []config.Component{{Name: "Loki", URL: lokiURL}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	api := httpapi.ReadOnly(tm, evalIncidents{service: sc.AlertService, busy: sc.Busy})
	// The investigation's clock and window: it may run long after the incident, and looks at the
	// incident's own time (see investigate.openingWindow), not at "now".
	now := sc.End
	if !sc.Now.IsZero() {
		now = sc.Now
	}
	// Keep the exact route response the tool consumes, including templates later folded for
	// the model. A second request would get a new time budget and possibly different gaps.
	var snapshot *httptest.ResponseRecorder
	capture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/telemetry/logs/overview" {
			api.ServeHTTP(w, r)
			return
		}
		if snapshot != nil {
			t.Fatal("log_overview requested the overview route more than once")
		}
		snapshot = httptest.NewRecorder()
		queriesBefore := 0
		if stand != nil {
			queriesBefore = stand.Queries()
		}
		start := time.Now()
		api.ServeHTTP(snapshot, r)
		row.overviewTime = time.Since(start)
		if stand != nil {
			row.lokiQueries = stand.Queries() - queriesBefore // requests observed even without a scan
		}
		for key, values := range snapshot.Header() {
			w.Header()[key] = values
		}
		w.WriteHeader(snapshot.Code)
		_, _ = w.Write(snapshot.Body.Bytes())
	})
	tools := Builtin(capture, nil, func() time.Time { return now })
	call := func(name string, args map[string]any) (string, map[string]any) {
		row.stage = name
		raw, _ := json.Marshal(args)
		res, err := toolNamed(t, tools, name).Run(context.Background(), viewer, raw)
		if err != nil {
			problem := fmt.Sprintf("stage=%s %s overview=%s: %v", name, row.scanSummary(), row.overviewTime, err)
			row.problems = append(row.problems, problem)
			t.Fatal(problem)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
			t.Fatalf("%s: %s answered something that is not JSON: %v", sc.Name, name, err)
		}
		return res.Content, out
	}

	// The overview, asked the way the investigation asks it: from two minutes before the fault until now.
	faultStart, faultEnd := fault.start, fault.end
	args := map[string]any{"start": faultStart.Format(time.RFC3339), "end": faultEnd.Format(time.RFC3339)}
	if selector == "" {
		args["services"] = services
	} else {
		args["selector"] = selector
		if len(sc.Busy) > 0 { // a selector has no services to look incidents up by: plan the baseline here
			var busy []logpattern.Span
			for _, b := range sc.Busy {
				busy = append(busy, logpattern.Span{Start: b[0], End: b[1]})
			}
			clean, _ := logpattern.PlanBaseline(faultStart, 2*faultEnd.Sub(faultStart), busy, 24*time.Hour)
			args["baseline_start"], args["baseline_end"] = clean[len(clean)-1].Start.Format(time.RFC3339), clean[len(clean)-1].End.Format(time.RFC3339)
		}
	}
	content, overview := call("log_overview", args)
	if snapshot == nil {
		t.Fatal("log_overview did not request the overview route")
	}
	var route logRouteOverview
	if err := json.Unmarshal(snapshot.Body.Bytes(), &route); err != nil {
		t.Fatalf("decode overview snapshot: %v", err)
	}
	row.overviewBytes = len(content)
	listed := asList(t, overview["templates"])
	rootID := ""
	for i, item := range listed {
		tpl := asMap(t, item)
		if strings.Contains(fmt.Sprint(tpl["sample"]), sc.RootPattern) || strings.Contains(fmt.Sprint(tpl["template"]), sc.RootPattern) {
			row.rootRank, row.rootChange, rootID = i+1, fmt.Sprint(tpl["change"]), fmt.Sprint(tpl["sample_ref"])
			break
		}
	}
	others := asMap(t, overview["others"])
	row.templates = len(listed) + int(others["templates"].(float64))
	scan := asMap(t, overview["scan"])
	row.lokiQueries, row.linesRead = route.Scan.Queries, route.Scan.LinesRead
	row.severeComplete = scan["warn_plus"] == "complete" && scan["baseline_warn_plus"] == "complete"
	row.coverage = fmt.Sprint(asMap(t, overview["coverage"])["status"])
	if scan["loki_queries"] != float64(row.lokiQueries) || scan["lines_read"] != float64(row.linesRead) {
		row.problems = append(row.problems, "tool and overview route disagree about query or line counts")
	}
	if list, ok := overview["unmerged"].([]any); ok {
		for _, item := range list {
			row.unmerged = append(row.unmerged, fmt.Sprintf("%v/%v", asMap(t, item)["service"], asMap(t, item)["level"]))
		}
	}

	var found []evalTemplate
	for _, tpl := range route.Templates {
		found = append(found, evalTemplate{logpattern.ParseTemplate(tpl.Template), tpl.Service})
		if strings.HasPrefix(tpl.Template, "at ") || strings.HasPrefix(tpl.Template, "... ") {
			row.stackAsTemplates++
		}
	}
	row.rareSevere = evalRecall(rare, found)
	if problem := row.coverageProblem(route); problem != "" {
		row.problems = append(row.problems, problem)
	}

	// The log part of an investigation before and after, in bytes given to the model.
	if rootID == "" && len(listed) > 0 {
		rootID = fmt.Sprint(asMap(t, listed[0])["sample_ref"])
	}
	row.afterBytes = len(content) + 120
	if rootID != "" {
		samples, out := call("log_samples", map[string]any{"ref": rootID})
		row.afterBytes += len(samples) + 120
		if row.rootRank > 0 {
			// Evidence must lead back to the raw lines: the samples of the root cause template are
			// there, and its LogQL, run as the logs page would run it, finds lines.
			var raw strings.Builder
			for _, l := range asList(t, out["lines"]) {
				raw.WriteString(fmt.Sprint(asMap(t, l)["line"]) + "\n")
			}
			if !strings.Contains(raw.String(), sc.RootPattern) {
				row.problems = append(row.problems, "log_samples of the root cause template does not show a root cause line")
			}
			_, lines := call("query_logql", map[string]any{"query": out["logql"], "limit": 5,
				"start": faultStart.Format(time.RFC3339), "end": faultEnd.Format(time.RFC3339)})
			if lines["returned"] == float64(0) {
				row.problems = append(row.problems, fmt.Sprintf("the LogQL of the root cause template finds nothing: %v", out["logql"]))
			}
		}
	}
	if sc.Name == "s5" {
		// A stack trace delivered line by line: the sample of the entry shows the whole of it.
		for _, item := range listed {
			if tpl := asMap(t, item); tpl["service"] == "order-svc" && tpl["level"] == "error" {
				if stack, _ := call("log_samples", map[string]any{"ref": tpl["sample_ref"], "limit": 1}); !strings.Contains(stack, "Caused by:") {
					row.problems = append(row.problems, "the sample of a stack trace does not show its Caused by line")
				}
				break
			}
		}
	}
	if selector == "" {
		row.stage = "comparison"
		row.beforeBytes, row.beforeRootSeen = evalBefore(t, tools, sc, services, faultStart)
	}

	// The bar.
	if sc.RootOnce {
		// The root cause line occurs once in a stream that cannot be merged: it is no template, so
		// it has to be among the single lines the overview shows the model for that stream.
		seen := false
		if list, ok := overview["unmerged"].([]any); ok {
			for _, item := range list {
				singles, _ := asMap(t, item)["singles"].([]any)
				for _, single := range singles {
					seen = seen || strings.Contains(fmt.Sprint(asMap(t, single)["line"]), sc.RootPattern)
				}
			}
		}
		row.rootChange = "单例"
		if seen {
			row.rootRank = -1
		} else {
			row.problems = append(row.problems, fmt.Sprintf("the root cause line (%q), seen once in an unmergeable stream, is not among the singles shown to the model", sc.RootPattern))
		}
	} else if row.rootRank == 0 || row.rootRank > evalTopN {
		row.problems = append(row.problems, fmt.Sprintf("the root cause template (%q) is ranked %d, want within the first %d", sc.RootPattern, row.rootRank, evalTopN))
	}
	if row.overviewBytes > evalMaxBytes {
		row.problems = append(row.problems, fmt.Sprintf("the overview is %d bytes, want at most %d", row.overviewBytes, evalMaxBytes))
	}
	if row.rareSevere[0] != row.rareSevere[1] {
		row.problems = append(row.problems, fmt.Sprintf("only %d of %d rare warn-and-above templates are in the overview", row.rareSevere[0], row.rareSevere[1]))
	}
	for _, service := range sc.Unmergeable {
		if !slices.ContainsFunc(row.unmerged, func(u string) bool { return strings.HasPrefix(u, service+"/") }) {
			row.problems = append(row.problems, fmt.Sprintf("%s, whose lines all differ, was not declared unmergeable: %v", service, row.unmerged))
		}
	}
	if row.templates > 150 {
		row.problems = append(row.problems, fmt.Sprintf("%d templates: something broke into pieces", row.templates))
	}
	if row.stackAsTemplates > 0 {
		row.problems = append(row.problems, fmt.Sprintf("%d stack frames became templates", row.stackAsTemplates))
	}
	row.stage = "scored"
}

// A partial scan can retain every expected template by chance. Keep the measured recall, but
// fail capacity independently, including a budget hit during the final baseline checks.
func (row evalRow) coverageProblem(route logRouteOverview) string {
	scan := route.Scan
	if row.coverage == "complete" && row.severeComplete && scan.SevereComplete && scan.BaselineSevereComplete &&
		len(scan.Gaps) == 0 && len(scan.Failed) == 0 && len(scan.LimitsHit) == 0 && scan.Queries > 0 && scan.LinesRead > 0 {
		return ""
	}
	stage := "log_overview"
	if len(scan.Gaps) > 0 {
		gap := scan.Gaps[0]
		stage += "/fetch"
		if gap.Reason == "failed" {
			stage = "log_overview/count"
		}
		stage += "/" + gap.Window + "/" + gap.Levels
	}
	return fmt.Sprintf("stage=%s coverage=%s warn_plus_complete=%t limits=%v failed=%d gaps=%d queries=%d lines_read=%d elapsed=%s",
		stage, row.coverage, row.severeComplete, scan.LimitsHit, len(scan.Failed), len(scan.Gaps), scan.Queries, scan.LinesRead, row.overviewTime)
}

func (row evalRow) scanSummary() string {
	if row.coverage == "unknown" {
		if row.lokiQueries > 0 {
			return fmt.Sprintf("observed_requests=%d lines_read=unknown", row.lokiQueries)
		}
		return "queries=unknown lines_read=unknown"
	}
	return fmt.Sprintf("queries=%d lines_read=%d rare_warn_plus=%d/%d", row.lokiQueries, row.linesRead, row.rareSevere[0], row.rareSevere[1])
}

func TestLogOverviewEvalCoverage(t *testing.T) {
	// Matching every rare template may still hide an unread window or a late timeout.
	row := evalRow{coverage: "complete", severeComplete: true, rareSevere: [2]int{4, 4}}
	var route logRouteOverview
	route.Scan.SevereComplete, route.Scan.BaselineSevereComplete = true, true
	route.Scan.Queries, route.Scan.LinesRead = 36, 7037
	if problem := row.coverageProblem(route); problem != "" {
		t.Fatal(problem)
	}
	partial := row
	partial.coverage = "partial"
	if partial.coverageProblem(route) == "" {
		t.Error("accepted partial coverage despite complete recall")
	}
	empty := route
	empty.Scan.LinesRead = 0
	if row.coverageProblem(empty) == "" {
		t.Error("accepted a scan that read no lines")
	}
	route.Scan.LimitsHit = []string{"timeout"}
	if row.coverageProblem(route) == "" {
		t.Error("accepted an overview that exhausted its budget")
	}
}

func evalServices(sc logeval.Scenario) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range sc.Lines {
		if !seen[l.Service] {
			seen[l.Service] = true
			out = append(out, l.Service)
		}
	}
	sort.Strings(out)
	return out
}

// evalEntry is a logical log entry: a line with the physical lines that continue it.
type evalEntry struct {
	ns                         int64
	service, level, truth, raw string
}

// evalEntries joins continuation lines the way the telemetry module does, per service.
func evalEntries(sc logeval.Scenario) []evalEntry {
	out := make([]evalEntry, 0, len(sc.Lines))
	last := map[string]int{}
	for _, l := range sc.Lines {
		if logpattern.Continuation(l.Text) {
			if i, ok := last[l.Service]; ok {
				out[i].raw += "\n" + l.Text
			}
			continue
		}
		last[l.Service] = len(out)
		out = append(out, evalEntry{l.NS, l.Service, l.Level, l.Truth, l.Text})
	}
	return out
}

// Keep one witness per rare truth. A one-off root in an unmergeable stream is checked as a
// single raw line in the tool output. The threshold and exclusions apply to both evaluations.
func evalRareEntries(sc logeval.Scenario, entries []evalEntry, fault window) []evalEntry {
	counts := map[string]int{}
	var first []evalEntry
	start, end := fault.start.UnixNano(), fault.end.UnixNano()
	for _, e := range entries {
		if e.ns < start || e.ns >= end || !logpattern.Severe(logpattern.NormalizeLevel(e.level)) ||
			e.truth == sc.StormTruth || sc.RootOnce && e.truth == sc.RootTruth {
			continue
		}
		counts[e.truth]++
		if counts[e.truth] == 1 {
			first = append(first, e)
		}
	}
	return slices.DeleteFunc(first, func(e evalEntry) bool { return counts[e.truth] >= evalLowFreq })
}

type evalTemplate struct {
	tokens  []logpattern.Token
	service string
}

func evalRecall(rare []evalEntry, found []evalTemplate) [2]int {
	retained := 0
	for _, line := range rare {
		if slices.ContainsFunc(found, func(tpl evalTemplate) bool {
			return tpl.service == line.service && logpattern.Matches(tpl.tokens, line.raw)
		}) {
			retained++
		}
	}
	return [2]int{retained, len(rare)}
}

// evalGrouping mines every entry and reports how many low-frequency truth templates came out as
// exactly one template of their own (the grouping accuracy of the log parsing benchmarks, kept to
// the templates that matter most here), plus the mined templates and the number written.
func evalGrouping(entries []evalEntry) (lowFreq [2]int, mined []*logpattern.Template, truth int) {
	miner := logpattern.NewMiner()
	byTruth := map[string]map[*logpattern.Template]int{}
	byTemplate := map[*logpattern.Template]map[string]int{}
	count := map[string]int{}
	for _, e := range entries {
		count[e.truth]++
		tpl := miner.Add(logpattern.Entry{NS: e.ns, Raw: e.raw, Level: e.level, Service: e.service, Window: logpattern.Fault})
		if byTruth[e.truth] == nil {
			byTruth[e.truth] = map[*logpattern.Template]int{}
		}
		byTruth[e.truth][tpl]++
		if tpl != nil {
			if byTemplate[tpl] == nil {
				byTemplate[tpl] = map[string]int{}
			}
			byTemplate[tpl][e.truth]++
		}
	}
	for name, n := range count {
		if n >= evalLowFreq {
			continue
		}
		lowFreq[1]++
		if len(byTruth[name]) != 1 {
			continue
		}
		for tpl := range byTruth[name] {
			if tpl != nil && len(byTemplate[tpl]) == 1 {
				lowFreq[0]++
			}
		}
	}
	return lowFreq, miner.Templates(), len(count)
}

// evalBefore replays the six log queries a model typically made before the overview existed (the
// same six the assessment measured): the alerting service's errors, its warnings and errors, all
// its lines, and the errors of three other services. It returns the bytes the model would be given
// (each result capped as the engine caps it) and whether a root cause line was among them.
func evalBefore(t *testing.T, tools []agent.Tool, sc logeval.Scenario, services []string, faultStart time.Time) (int, bool) {
	t.Helper()
	sel := func(svc string) string { return fmt.Sprintf(`{service_name=%q}`, svc) }
	const errs, warns = ` | detected_level=~"error|fatal|critical"`, ` | detected_level=~"error|warn|warning|fatal|critical"`
	plan := []struct {
		query string
		limit int
	}{{sel(sc.AlertService) + errs, 50}, {sel(sc.AlertService) + warns, 200}, {sel(sc.AlertService), 100}}
	for _, svc := range services {
		if svc != sc.AlertService && len(plan) < 6 {
			plan = append(plan, struct {
				query string
				limit int
			}{sel(svc) + errs, 100})
		}
	}
	bytes, seen := 0, false
	for _, p := range plan {
		raw, _ := json.Marshal(map[string]any{"query": p.query, "limit": p.limit,
			"start": sc.Start.Format(time.RFC3339), "end": sc.End.Format(time.RFC3339)})
		res, err := toolNamed(t, tools, "query_logql").Run(context.Background(), viewer, raw)
		if err != nil {
			t.Fatalf("%s: query_logql(%s): %v", sc.Name, raw, err)
		}
		given := res.Content
		if len(given) > evalResultCap {
			given = given[:evalResultCap]
		}
		bytes += len(given) + 120
		seen = seen || strings.Contains(given, sc.RootPattern)
	}
	return bytes, seen
}

func evalReport(rows []evalRow, real bool) string {
	var b strings.Builder
	source := "Loki 替身（确定性生成的场景）"
	if real {
		source = "真实 Loki（历史场景单独标出替身）"
	}
	fmt.Fprintf(&b, "日志概览评测，数据来源：%s。token 按 %d 字节 1 个估。\n\n", source, evalBytesToken)
	b.WriteString("| 场景 | 行数 | 根因模板排名 | 概览字节 | 替身索引 / 概览耗时 | 覆盖 | Loki 查询 / 读取行数 | 模板数（概览 / 全量归并 / 应有） | 稀有 warn+ 保留（全量 / 概览） | 低频模板分对 | 不归并 | 现状 6 次查询 token（见到根因） | 概览 + 下钻 token | 结论 |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	passed, low := 0, [2]int{}
	for _, r := range rows {
		if r.coverage == "unknown" {
			fmt.Fprintf(&b, "| %s %s | %d | — | — | — | 未返回 | %s | — | — | — | — | — | — | 未通过 |\n",
				r.name, r.kind, r.lines, r.scanSummary())
			continue
		}
		rank := "未进概览"
		if r.rootRank < 0 {
			rank = "作为单例原文给出"
		} else if r.rootRank > 0 {
			rank = fmt.Sprintf("第 %d（%s）", r.rootRank, r.rootChange)
		}
		before := "—"
		if r.beforeBytes > 0 {
			before = fmt.Sprintf("%d（%s）", r.beforeBytes/evalBytesToken, map[bool]string{true: "是", false: "否"}[r.beforeRootSeen])
		}
		verdict := "通过"
		if len(r.problems) > 0 {
			verdict = "未通过"
		} else {
			passed++
		}
		low[0], low[1] = low[0]+r.lowFreq[0], low[1]+r.lowFreq[1]
		unmerged := "—"
		if len(r.unmerged) > 0 {
			unmerged = strings.Join(r.unmerged, "、")
		}
		index, fullCounts, fullRecall, grouping := "—", "—", "—", "—"
		if r.indexTime > 0 {
			index = r.indexTime.Round(time.Millisecond).String()
		}
		if r.truth > 0 {
			fullCounts = fmt.Sprintf("%d / %d", r.mined, r.truth)
			fullRecall = fmt.Sprintf("%d/%d", r.minerRare[0], r.minerRare[1])
			grouping = fmt.Sprintf("%d/%d", r.lowFreq[0], r.lowFreq[1])
		}
		fmt.Fprintf(&b, "| %s %s | %d | %s | %d | %s / %s | %s | %d / %d | %d / %s | %s / %d/%d | %s | %s | %s | %d | %s |\n",
			r.name, r.kind, r.lines, rank, r.overviewBytes, index, r.overviewTime.Round(time.Millisecond), r.coverage,
			r.lokiQueries, r.linesRead, r.templates, fullCounts, fullRecall, r.rareSevere[0], r.rareSevere[1], grouping, unmerged, before, r.afterBytes/evalBytesToken, verdict)
	}
	fmt.Fprintf(&b, "\n通过 %d / %d。", passed, len(rows))
	if low[1] > 0 {
		fmt.Fprintf(&b, "低频模板（少于 %d 行）被正确分出来 %d / %d（%.0f%%）。", evalLowFreq, low[0], low[1], 100*float64(low[0])/float64(low[1]))
	}
	b.WriteString("\n")
	for _, r := range rows {
		for _, problem := range r.problems {
			fmt.Fprintf(&b, "\n- %s %s\n", r.name, problem)
		}
	}
	return b.String()
}
