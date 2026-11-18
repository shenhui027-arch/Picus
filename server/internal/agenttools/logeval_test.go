package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// The evaluation of the log overview (docs/设计/排障算法.md): eighteen labelled
// fault scenarios, served by a stand-in for Loki, go through the real telemetry routes and the
// real tools, and the answers are scored by rule. No environment and no model are needed, so it
// runs with the other tests on every change.
//
//	go test ./internal/agenttools -run TestLogOverviewEval -v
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
		sc := logeval.Build(name, end)
		if realLoki != "" && !sc.Now.IsZero() {
			// Lines stamped hours ago but pushed just now sit in the ingester, which Loki only asks
			// about the last query_ingesters_within (3h by default): a real Loki cannot serve this
			// scenario until they are flushed. It is judged on the stand-in only.
			t.Logf("%s: skipped against a real Loki (freshly pushed old lines are not queryable there)", name)
			continue
		}
		row := evalScenario(t, sc, realLoki)
		rows = append(rows, row)
		for _, p := range row.problems {
			t.Errorf("%s: %s", name, p)
		}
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
	services := evalServices(sc)

	lokiURL, selector := realLoki, ""
	var stand *logeval.Loki
	if realLoki == "" {
		stand = logeval.NewLoki(sc.Lines, map[string]string{"scenario": sc.Name})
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
	now, faultEnd := sc.End, sc.End
	if !sc.Now.IsZero() {
		now = sc.Now
	}
	if !sc.ResolvedAt.IsZero() {
		faultEnd = sc.ResolvedAt
	}
	tools := Builtin(api, nil, func() time.Time { return now })
	call := func(name string, args map[string]any) (string, map[string]any) {
		raw, _ := json.Marshal(args)
		res, err := toolNamed(t, tools, name).Run(context.Background(), viewer, raw)
		if err != nil {
			t.Fatalf("%s: %s(%s): %v", sc.Name, name, raw, err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
			t.Fatalf("%s: %s answered something that is not JSON: %v", sc.Name, name, err)
		}
		return res.Content, out
	}

	// The overview, asked the way the investigation asks it: from two minutes before the fault until now.
	faultStart := sc.FaultAt.Add(-2 * time.Minute)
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
	row.lokiQueries, row.linesRead = int(scan["loki_queries"].(float64)), int(scan["lines_read"].(float64))
	row.severeComplete = scan["warn_plus"] == "complete"
	if list, ok := overview["unmerged"].([]any); ok {
		for _, item := range list {
			row.unmerged = append(row.unmerged, fmt.Sprintf("%v/%v", asMap(t, item)["service"], asMap(t, item)["level"]))
		}
	}

	// Everything the route found, not only what the tool listed: are the rare severe templates there?
	scope := asMap(t, overview["scope"])
	var spans []string
	for _, w := range asList(t, overview["baseline_windows"]) {
		s, _ := time.Parse(time.RFC3339, fmt.Sprint(asMap(t, w)["start"]))
		e, _ := time.Parse(time.RFC3339, fmt.Sprint(asMap(t, w)["end"]))
		spans = append(spans, fmt.Sprintf("%d-%d", s.Unix(), e.Unix()))
	}
	q := url.Values{"query": {fmt.Sprint(scope["selector"])}, "start": {fmt.Sprint(faultStart.Unix())}, "end": {fmt.Sprint(faultEnd.Unix())}, "baseline": {strings.Join(spans, ",")}}
	rec := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(httpapi.WithUser(context.Background(), viewer), http.MethodGet, "/api/v1/telemetry/logs/overview?"+q.Encode(), nil)
	api.ServeHTTP(rec, req)
	var route struct {
		Templates []struct {
			Template string `json:"template"`
			Level    string `json:"level"`
			Service  string `json:"service"`
		} `json:"templates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &route); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%s: overview route: %d %v", sc.Name, rec.Code, err)
	}
	type parsed struct {
		tokens  []logpattern.Token
		service string
	}
	var found []parsed
	for _, tpl := range route.Templates {
		found = append(found, parsed{logpattern.ParseTemplate(tpl.Template), tpl.Service})
		if strings.HasPrefix(tpl.Template, "at ") || strings.HasPrefix(tpl.Template, "... ") {
			row.stackAsTemplates++
		}
	}
	entries := evalEntries(sc)
	rare := map[string][]evalEntry{} // truth -> its fault-window entries, severe only
	for _, e := range entries {
		if e.ns >= faultStart.UnixNano() && e.ns < faultEnd.UnixNano() && logpattern.Severe(logpattern.NormalizeLevel(e.level)) {
			rare[e.truth] = append(rare[e.truth], e)
		}
	}
	for truth, lines := range rare {
		// A root cause seen once in an unmergeable stream is judged as a single line below, not as a template.
		if len(lines) >= evalLowFreq || truth == sc.StormTruth || sc.RootOnce && truth == sc.RootTruth {
			continue
		}
		row.rareSevere[1]++
		if slices.ContainsFunc(found, func(p parsed) bool {
			return p.service == lines[0].service && logpattern.Matches(p.tokens, lines[0].raw)
		}) {
			row.rareSevere[0]++
		}
	}

	// Template quality on its own, with every line and no fetching: are low-frequency templates told apart?
	row.lowFreq, row.mined, row.truth = evalGrouping(entries)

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
	return row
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
	var out []evalEntry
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

// evalGrouping mines every entry and reports how many low-frequency truth templates came out as
// exactly one template of their own (the grouping accuracy of the log parsing benchmarks, kept to
// the templates that matter most here), plus the number of templates mined and written.
func evalGrouping(entries []evalEntry) (lowFreq [2]int, mined, truth int) {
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
	return lowFreq, len(miner.Templates()), len(count)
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
		source = "真实 Loki"
	}
	fmt.Fprintf(&b, "日志概览评测，数据来源：%s。token 按 %d 字节 1 个估。\n\n", source, evalBytesToken)
	b.WriteString("| 场景 | 行数 | 根因模板排名 | 概览字节 | Loki 查询 / 读取行数 | 模板数（概览 / 全量归并 / 应有） | 稀有 warn+ 模板保留 | 低频模板分对 | 不归并 | 现状 6 次查询 token（见到根因） | 概览 + 下钻 token | 结论 |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	passed, low := 0, [2]int{}
	for _, r := range rows {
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
		fmt.Fprintf(&b, "| %s %s | %d | %s | %d | %d / %d | %d / %d / %d | %d/%d | %d/%d | %s | %s | %d | %s |\n",
			r.name, r.kind, r.lines, rank, r.overviewBytes, r.lokiQueries, r.linesRead, r.templates, r.mined, r.truth,
			r.rareSevere[0], r.rareSevere[1], r.lowFreq[0], r.lowFreq[1], unmerged, before, r.afterBytes/evalBytesToken, verdict)
	}
	fmt.Fprintf(&b, "\n通过 %d / %d。低频模板（少于 %d 行）被正确分出来：%d / %d", passed, len(rows), evalLowFreq, low[0], low[1])
	if low[1] > 0 {
		fmt.Fprintf(&b, "（%.0f%%）", 100*float64(low[0])/float64(low[1]))
	}
	b.WriteString("。\n")
	return b.String()
}
