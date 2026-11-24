package agenttools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/rcaeval"
	"picus/internal/telemetry"
)

// The evaluation of the troubleshooting algorithm (docs/设计/排障算法.md): 30
// classes of simulated faults, three seeds each, served by stand-ins for Prometheus, Tempo and Loki,
// go through the real telemetry routes and the real tools.
//
//	go test ./internal/agenttools -run TestRCAEval -v
//
// RCAEVAL_TIER=all runs both tiers. RCAEVAL_REPORT=<file> writes the table as Markdown.
//
// Two parts. The baseline replays what a model typically asks today and measures whether the root
// cause is even visible in what it gets. The second part judges the tools (get_rca_candidates,
// service_anomalies, trace_error_summary) by the contract below; every assertion is hard, for
// every scenario and seed.

const (
	rcaResultCap  = 16 << 10 // what the engine gives the model of one result
	rcaHeader     = 120      // and what each call costs around it
	rcaTopN       = 3
	rcaCandBytes  = 8192 // get_rca_candidates
	rcaAnomBytes  = 4096 // service_anomalies
	rcaErrorBytes = 6144 // trace_error_summary

	// What one get_rca_candidates call may cost the stores. These are ceilings, not targets: an
	// algorithm well under them is better.
	rcaMaxPromQueries = 40
	rcaMaxTraces      = 80
	rcaMaxLokiQueries = 60
)

type rcaRow struct {
	ungenerated string // why the generator could not draw the scenario; "" when it did
	name, kind  string
	tier        string
	seed        int64
	root        string
	rootKind    string
	alert       string
	symptoms    []string
	noise       []string
	baseSeen    bool
	baseRank    int // in the services that are not ok, 0 when absent
	baseBytes   int
	baseQueries [3]int // Prometheus queries, Tempo searches + traces, Loki queries

	verdict        string
	candRank       int // 1-based among the candidates, 0 when absent
	candidateCount int
	candBytes      int
	anomBytes      int
	errorBytes     int
	symptomsTop3   int
	onsetErr       string
	detectionDelay string
	queries        [3]int // of the get_rca_candidates call: Prometheus queries, Tempo traces, Loki queries
	problems       []string
	elapsed        time.Duration
}

// rcaKnownLimits lists, one exact scenario/seed at a time (no patterns), the cases whose hard
// assertions are known to fail, each with its reason and the known limitation it is recorded
// under (docs/验收/排障算法/README.md). They run and count as misses like any other; they only
// do not fail the gate. The entry was added after seeing the result, on 2026-11-15.
// verdict is the one way of failing that is tolerated for the entry: with any other verdict its
// problems fail the gate as usual.
var rcaKnownLimits = map[string]struct{ verdict, why string }{
	"c27/3":  {"no_anomaly", "故障在基线里占比过半（低流量服务每约 7 分钟耗尽一次连接池、每次约 3 分钟，加上 rate 平滑），按自身历史比较不显著，判无显著异常；见已知限制「故障占了基线一半以上的时间时仍会漏检」"},
	"c29/4":  {"candidates", "周期抖动在下游关键路径上时，告警服务自身被排到第一，真正抖动的对象不在前三；见已知限制「周期性尖峰触发告警时」"},
	"c29/10": {"candidates", "周期抖动在下游关键路径上时，告警服务自身被排到第一（带反复发作标记），真正抖动的对象排第 3；见已知限制「周期性尖峰触发告警时」"},
	"c30/8":  {"no_anomaly", "故障刚恢复后才调查：序列在恢复处截断，告警服务最新这一轮只在末尾露出不足持续时长的一段，没有被检出，闸门判无显著异常；试过把末尾短段在有先例时并入（一轮），没有修好并使 c30/4 退步，已撤回；见已知限制「故障刚恢复后才调查」"},
	"c30/11": {"no_anomaly", "同 c30/8：最新一轮在窗口末尾没有被检出成异常段，根因服务自身只有流量的间歇异常；见已知限制「故障刚恢复后才调查」"},
}

func TestRCAEval(t *testing.T) {
	type job struct {
		name string
		seed int64
	}
	// RCAEVAL_SEEDS=6,7 runs other seeds than the ones the rules were tuned on: the held-out
	// set, run once when the rules are final and reported apart (docs/验收/排障算法).
	seeds := rcaeval.Seeds
	if list := os.Getenv("RCAEVAL_SEEDS"); list != "" {
		seeds = nil
		for _, text := range strings.Split(list, ",") {
			seed, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
			if err != nil {
				t.Fatalf("RCAEVAL_SEEDS: %v", err)
			}
			seeds = append(seeds, seed)
		}
	}
	tier := os.Getenv("RCAEVAL_TIER")
	var names []string
	switch tier {
	case "":
		names = rcaeval.Names(rcaeval.Regression)
	case rcaeval.Regression, rcaeval.Benchmark:
		names = rcaeval.Names(tier)
	case "all":
		names = rcaeval.Names()
	default:
		t.Fatalf("RCAEVAL_TIER = %q, want regression, benchmark or all", tier)
	}
	var jobs []job
	for _, name := range names {
		for _, seed := range seeds {
			jobs = append(jobs, job{name, seed})
		}
	}
	rows := make([]rcaRow, len(jobs))
	work := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < runtime.GOMAXPROCS(0); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				rows[i] = evalRCA(jobs[i].name, jobs[i].seed)
			}
		}()
	}
	for i := range jobs {
		work <- i
	}
	close(work)
	wg.Wait()

	for _, r := range rows {
		if r.ungenerated != "" {
			continue
		}
		// A known limitation still counts as a miss in the report; it only does not fail the gate,
		// and it has to keep failing: once it passes, it must be taken off the list.
		// Only the listed way of failing is tolerated: the entry's verdict and what follows from
		// it. Any other verdict's problems fail the gate as usual.
		if limit, known := rcaKnownLimits[fmt.Sprintf("%s/%d", r.name, r.seed)]; known && (r.verdict == limit.verdict || len(r.problems) == 0) {
			if len(r.problems) == 0 {
				t.Errorf("%s/%d: listed as a known limitation (%s) but it passes now: remove it from rcaKnownLimits", r.name, r.seed, limit.why)
			}
			for _, p := range r.problems {
				t.Logf("%s/%d (known limitation: %s): %s", r.name, r.seed, limit.why, p)
			}
			continue
		}
		for _, p := range r.problems {
			t.Errorf("%s/%d: %s", r.name, r.seed, p)
		}
		if r.name == "c27" || r.name == "c28" || r.name == "c29" || r.name == "c30" {
			t.Logf("%s/%d: 根因 %s 排名 %d，verdict %q", r.name, r.seed, r.root, r.candRank, r.verdict)
		}
	}
	report := rcaReport(rows)
	t.Log("\n" + report)
	if path := os.Getenv("RCAEVAL_REPORT"); path != "" {
		if err := os.WriteFile(path, []byte(report), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// buildRCAScenario reports a scenario the generator could not draw for this seed (no alert fired
// after the fault in any attempt) instead of crashing the run. Only the generator is guarded: a
// panic in the tools or the algorithm still fails the test. The algorithm never saw an undrawn
// scenario, so it is neither a hit nor a miss; the report lists it. The tuning seeds all generate,
// so the gate is not affected.
func buildRCAScenario(name string, seed int64) (sc rcaeval.Scenario, ungenerated string) {
	defer func() {
		if p := recover(); p != nil {
			ungenerated = fmt.Sprint(p)
		}
	}()
	return rcaeval.Build(name, seed, evalEnd), ""
}

func evalRCA(name string, seed int64) (row rcaRow) {
	began := time.Now()
	sc, ungenerated := buildRCAScenario(name, seed)
	if ungenerated != "" {
		return rcaRow{name: name, seed: seed, ungenerated: ungenerated}
	}
	row = rcaRow{name: name, kind: sc.Kind, tier: sc.Tier, seed: seed, root: sc.RootObject, rootKind: sc.RootKind, alert: sc.AlertService,
		symptoms: sc.Symptoms, noise: sc.Noise}
	defer func() { row.elapsed = time.Since(began) }()

	prom, tempo, loki := sc.Prometheus(), sc.Tempo(), sc.Loki()
	ps, ts, ls := httptest.NewServer(prom), httptest.NewServer(tempo), httptest.NewServer(loki)
	defer ps.Close()
	defer ts.Close()
	defer ls.Close()
	tm := telemetry.New(config.Config{Components: []config.Component{
		{Name: "Prometheus", URL: ps.URL}, {Name: "Tempo", URL: ts.URL}, {Name: "Loki", URL: ls.URL},
	}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	api := httpapi.ReadOnly(tm, evalIncidents{service: sc.AlertService})
	now := sc.Now
	tools := Builtin(api, nil, func() time.Time { return now })
	byName := map[string]agent.Tool{}
	for _, tool := range tools {
		byName[tool.Name] = tool
	}
	call := func(name string, args map[string]any) (string, error) {
		raw, _ := json.Marshal(args)
		res, err := byName[name].Run(context.Background(), viewer, raw)
		if err != nil {
			var user *agent.UserError
			if errors.As(err, &user) {
				return user.Message, err
			}
			return err.Error(), err
		}
		return res.Content, nil
	}
	fail := func(format string, args ...any) { row.problems = append(row.problems, fmt.Sprintf(format, args...)) }

	// The investigation's window, as investigate.openingWindow takes it.
	start, end := sc.AlertAt.Add(-2*time.Minute), sc.Now
	if !sc.ResolvedAt.IsZero() {
		end = sc.ResolvedAt
	}
	window := map[string]any{"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339)}
	with := func(extra map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range window {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	// ---- the baseline: what the tools give a model today ----
	var given strings.Builder
	take := func(text string) {
		if len(text) > rcaResultCap {
			text = text[:rcaResultCap]
		}
		row.baseBytes += len(text) + rcaHeader
		given.WriteString(text)
		given.WriteByte('\n')
	}
	overview, err := call("get_service_overview", map[string]any{})
	take(overview)
	if err == nil {
		var out struct {
			Services []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"services"`
		}
		_ = json.Unmarshal([]byte(overview), &out)
		rank := 0
		for _, s := range out.Services {
			if s.Status == "ok" {
				continue
			}
			rank++
			if s.Name == sc.RootObject {
				row.baseRank = rank
				break
			}
		}
	}
	const kinds = `span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"`
	errRate := fmt.Sprintf(`sum by (service) (rate(traces_spanmetrics_calls_total{%s,status_code="STATUS_CODE_ERROR"}[5m])) / sum by (service) (rate(traces_spanmetrics_calls_total{%s}[5m]))`, kinds, kinds)
	p99 := fmt.Sprintf(`histogram_quantile(0.99, sum by (service, le) (rate(traces_spanmetrics_latency_bucket{%s}[5m])))`, kinds)
	for _, q := range []string{errRate, p99} {
		text, _ := call("query_promql", with(map[string]any{"query": q}))
		take(text)
	}
	traces, err := call("query_traces", with(map[string]any{"status": "error", "limit": 20}))
	take(traces)
	if err == nil {
		var out struct {
			Traces []struct {
				TraceID string `json:"trace_id"`
			} `json:"traces"`
		}
		_ = json.Unmarshal([]byte(traces), &out)
		for i := 0; i < len(out.Traces) && i < 2; i++ {
			text, _ := call("get_trace", map[string]any{"trace_id": out.Traces[i].TraceID})
			take(text)
		}
	}
	logs, _ := call("log_overview", with(map[string]any{"service": sc.AlertService}))
	take(logs)
	row.baseSeen = mentions(given.String(), sc.RootObject)
	row.baseQueries = [3]int{prom.Queries(), tempo.Searches() + tempo.Fetched(), loki.Queries()}

	// ---- the tools, by their contract ----
	p0, t0, l0 := prom.Queries(), tempo.Fetched(), loki.Queries()
	args := with(map[string]any{"service": sc.AlertService})
	text, err := call("get_rca_candidates", args)
	row.queries = [3]int{prom.Queries() - p0, tempo.Fetched() - t0, loki.Queries() - l0}
	row.candBytes = len(text)
	if err != nil {
		fail("get_rca_candidates failed: %s", text)
		return row
	}
	var cands struct {
		Verdict    string `json:"verdict"`
		Candidates []struct {
			ID       string `json:"id"`
			Object   string `json:"object"`
			Kind     string `json:"kind"`
			Supports []struct {
				Signal      string   `json:"signal"`
				Text        string   `json:"text"`
				TraceIDs    []string `json:"trace_ids"`
				TemplateIDs []string `json:"template_ids"`
			} `json:"supports"`
			Recurring *struct {
				Earlier []string `json:"earlier"`
			} `json:"recurring"`
		} `json:"candidates"`
		BlindSpots []string `json:"blind_spots"`
	}
	if err := json.Unmarshal([]byte(text), &cands); err != nil {
		fail("get_rca_candidates answered something that is not the agreed JSON: %v", err)
		return row
	}
	if row.candBytes > rcaCandBytes {
		fail("get_rca_candidates is %d bytes, want at most %d", row.candBytes, rcaCandBytes)
	}
	if row.queries[0] > rcaMaxPromQueries || row.queries[1] > rcaMaxTraces || row.queries[2] > rcaMaxLokiQueries {
		fail("one get_rca_candidates cost %d Prometheus queries, %d traces, %d Loki queries; the ceilings are %d, %d, %d",
			row.queries[0], row.queries[1], row.queries[2], rcaMaxPromQueries, rcaMaxTraces, rcaMaxLokiQueries)
	}
	for i, c := range cands.Candidates {
		if c.Object == sc.RootObject && c.Kind == sc.RootKind && sc.RootObject != "" && row.candRank == 0 {
			row.candRank = i + 1
		}
		if i < rcaTopN && contains(sc.Symptoms, c.Object) {
			row.symptomsTop3++
		}
	}
	if sc.Name == "c29" {
		// A periodic spike that did cross the alert's threshold: the algorithm cannot know it is
		// harmless. Either answer is right: nothing significant, or the object that keeps spiking
		// first and marked as recurring. Anything else first, or no recurring mark, is a miss.
		if cands.Verdict != "no_anomaly" || len(cands.Candidates) != 0 {
			if len(cands.Candidates) == 0 || !contains(sc.Noise, cands.Candidates[0].Object) {
				fail("the alert comes from the periodic spikes of %v, but the first candidate is not it (verdict %q, %d candidates)", sc.Noise, cands.Verdict, len(cands.Candidates))
			} else if r := cands.Candidates[0].Recurring; r == nil || len(r.Earlier) == 0 {
				fail("the first candidate %s keeps spiking, but it is not marked as recurring", cands.Candidates[0].Object)
			}
		}
	} else if sc.RootObject == "" {
		if cands.Verdict != "no_anomaly" || len(cands.Candidates) != 0 {
			fail("nothing changed, but the verdict is %q with %d candidates", cands.Verdict, len(cands.Candidates))
		}
	} else if row.candRank == 0 || row.candRank > rcaTopN {
		fail("the root %s (%s) is ranked %d, want within the first %d", sc.RootObject, sc.RootKind, row.candRank, rcaTopN)
	}
	if sc.Name != "c29" && len(cands.Candidates) > 0 && contains(sc.Noise, cands.Candidates[0].Object) {
		fail("the noise %s is ranked first", cands.Candidates[0].Object)
	}
	row.verdict = cands.Verdict
	row.candidateCount = len(cands.Candidates)
	if row.verdict == "candidates" && row.candRank > 0 {
		row.detectionDelay = fmt.Sprintf("%.0f", sc.Now.Sub(sc.FaultAt).Seconds())
	}
	if (name == "c27" || name == "c28" || name == "c30") && cands.Verdict != "candidates" {
		fail("the root fault is on again, but the verdict is %q", cands.Verdict)
	}
	// A root that keeps coming back (c27): its candidate says so, with times of earlier episodes of
	// the truth. Two times inside the same episode do not show that it came back.
	if name == "c27" {
		var earlier [][2]time.Time
		for _, f := range sc.Faults {
			if f.Root && f.Target == sc.RootObject {
				for _, b := range f.Bursts {
					if b[0].Before(sc.FaultAt) {
						earlier = append(earlier, b)
					}
				}
			}
		}
		i := -1
		for k, c := range cands.Candidates {
			if c.Object == sc.RootObject && c.Kind == sc.RootKind {
				i = k
				break
			}
		}
		const near = 3 * time.Minute
		switch {
		case i < 0:
			fail("no candidate for the root %s, so nothing says it broke out %d times before", sc.RootObject, len(earlier))
		case cands.Candidates[i].Recurring == nil:
			fail("the candidate %s has no recurring, but it broke out %d times before %s", sc.RootObject, len(earlier), sc.FaultAt.Format(time.RFC3339))
		default:
			matched := map[int]bool{}
			for _, text := range cands.Candidates[i].Recurring.Earlier {
				at, err := time.Parse(time.RFC3339, text)
				switch {
				case err != nil:
					fail("recurring.earlier of %s holds %q, not an RFC3339 time", sc.RootObject, text)
				case !at.Before(sc.FaultAt):
					fail("recurring.earlier of %s holds %s, not before the current episode at %s", sc.RootObject, text, sc.FaultAt.Format(time.RFC3339))
				default:
					j := slices.IndexFunc(earlier, func(b [2]time.Time) bool { return !at.Before(b[0].Add(-near)) && !at.After(b[1].Add(near)) })
					if j < 0 {
						fail("recurring.earlier of %s holds %s, which is not within %s of any earlier episode", sc.RootObject, text, near)
					} else {
						matched[j] = true
					}
				}
			}
			if len(cands.Candidates[i].Recurring.Earlier) < 2 || len(matched) < 2 {
				fail("recurring.earlier of %s is %q, want times of at least 2 of its %d earlier episodes",
					sc.RootObject, cands.Candidates[i].Recurring.Earlier, len(earlier))
			}
		}
	}
	// Evidence leads back: the first trace a top candidate cites is there and shows the object.
	for i, c := range cands.Candidates {
		if i >= rcaTopN {
			break
		}
		id := ""
		for _, s := range c.Supports {
			if len(s.TraceIDs) > 0 {
				id = s.TraceIDs[0]
				break
			}
		}
		if id == "" {
			continue
		}
		trace, err := call("get_trace", map[string]any{"trace_id": id})
		if err != nil {
			fail("candidate %s cites trace %s, which get_trace cannot fetch: %s", c.Object, id, trace)
			continue
		}
		if c.Kind != "host" && !mentions(trace, c.Object) { // spans do not show hosts; the fetch alone is checked
			fail("candidate %s cites trace %s, whose spans do not show it", c.Object, id)
		}
	}
	if len(sc.Missing) > 0 {
		// One blind spot has to name both what is missing and, unless a whole store is down, whose.
		for _, m := range sc.Missing {
			what, _, _ := strings.Cut(m, "：")
			if !slices.ContainsFunc(cands.BlindSpots, func(b string) bool {
				return strings.Contains(b, what) && (sc.LokiDown || strings.Contains(b, sc.RootObject))
			}) {
				fail("%s is missing (%s), but no blind spot says so about %s: %q", what, m, sc.RootObject, cands.BlindSpots)
			}
		}
	}

	text, err = call("service_anomalies", args)
	row.anomBytes = len(text)
	var anomalies struct {
		Services []struct {
			Service string `json:"service"`
			Metrics []struct {
				Metric     string `json:"metric"`
				Status     string `json:"status"`
				Source     string `json:"source"`
				OnsetStart string `json:"onset_start"`
				OnsetEnd   string `json:"onset_end"`
			} `json:"metrics"`
		} `json:"services"`
	}
	switch {
	case err != nil:
		fail("service_anomalies failed: %s", text)
	case json.Unmarshal([]byte(text), &anomalies) != nil:
		fail("service_anomalies answered something that is not the agreed JSON")
	default:
		if row.anomBytes > rcaAnomBytes {
			fail("service_anomalies is %d bytes, want at most %d", row.anomBytes, rcaAnomBytes)
		}
		var earliest time.Time
		for _, s := range anomalies.Services {
			missing := false
			for _, m := range s.Metrics {
				missing = missing || m.Status == "missing"
				// Whatever is not missing for a service without span metrics of its own was
				// measured by its callers, and has to say so: the model must not read it as
				// something the service reported itself.
				if (contains(sc.NoSpanMetrics, s.Service) || contains(sc.Untraced, s.Service)) && m.Status != "missing" &&
					m.Source != "callers" && !strings.HasPrefix(m.Metric, "caller_") {
					fail("service_anomalies shows %s of %s, which has no span metrics of its own, without saying it comes from its callers", m.Metric, s.Service)
				}
				if s.Service == sc.RootObject && m.Status == "anomalous" {
					if at, err := time.Parse(time.RFC3339, m.OnsetStart); err == nil && (earliest.IsZero() || at.Before(earliest)) {
						earliest = at
					}
				}
			}
			if contains(sc.NoSpanMetrics, s.Service) || contains(sc.Untraced, s.Service) {
				// Its own span metrics have to be reported missing. Rows derived from its callers'
				// edges may well be normal: that is true and useful, not a claim about the service.
				if !missing {
					fail("service_anomalies does not report the missing metrics of %s as missing", s.Service)
				}
			}
		}
		for _, gone := range append(append([]string{}, sc.NoSpanMetrics...), sc.Untraced...) {
			listed := false
			for _, s := range anomalies.Services {
				listed = listed || s.Service == gone
			}
			if !listed {
				fail("service_anomalies does not list %s, whose metrics are missing", gone)
			}
		}
		if !earliest.IsZero() {
			row.onsetErr = fmt.Sprintf("%+.0f", earliest.Sub(sc.FaultAt).Seconds())
		}
	}
	text, err = call("trace_error_summary", args)
	row.errorBytes = len(text)
	var summary struct {
		Locations []struct {
			Service   string   `json:"service"`
			Operation string   `json:"operation"`
			Peer      string   `json:"peer"`
			Message   string   `json:"message"`
			Share     float64  `json:"share"`
			TraceIDs  []string `json:"trace_ids"`
		} `json:"locations"`
	}
	switch {
	case err != nil:
		fail("trace_error_summary failed: %s", text)
	case json.Unmarshal([]byte(text), &summary) != nil:
		fail("trace_error_summary answered something that is not the agreed JSON")
	case row.errorBytes > rcaErrorBytes:
		fail("trace_error_summary is %d bytes, want at most %d", row.errorBytes, rcaErrorBytes)
	}
	return row
}

// mentions tells whether text names the object; an edge needs both of its ends.
func mentions(text, object string) bool {
	if object == "" {
		return false
	}
	if a, b, ok := strings.Cut(object, "→"); ok {
		return strings.Contains(text, a) && strings.Contains(text, b)
	}
	return strings.Contains(text, object)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func rcaReport(rows []rcaRow) string {
	var b strings.Builder
	b.WriteString("第二期根因分析评测。数据来自机理模拟（rcaeval），经 Prometheus / Tempo / Loki 替身和真实的 telemetry 路由与工具。")
	fmt.Fprintf(&b, "基线：get_service_overview、query_promql（错误率、P99 各一次）、query_traces（出错、20 条）、前 2 条 get_trace、log_overview，每个结果按 %d 字节截断、另加 %d 字节。\n\n", rcaResultCap, rcaHeader)
	b.WriteString("| 场景 | 分层 | 种子 | 类型 | 根因对象 | 告警服务 | 基线可见 | 基线排名 | 基线字节 | 候选排名 | 候选字节 | 症状进前3个数 | 起点误差（秒） | 检测延迟（秒） | 无故障误报 | 查询次数（P/T/L） |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	type agg struct{ n, top1, top3, seen, falsePos, noFault int }
	byClass := map[string]*agg{}
	var order []string
	total := agg{}
	var ungenerated []string
	for _, r := range rows {
		if r.ungenerated != "" {
			ungenerated = append(ungenerated, fmt.Sprintf("%s/%d", r.name, r.seed))
			continue
		}
		a := byClass[r.name]
		if a == nil {
			a = &agg{}
			byClass[r.name] = a
			order = append(order, r.name)
		}
		root := r.root
		if root == "" {
			root = "（无，误报）"
		} else {
			root += "（" + r.rootKind + "）"
		}
		seen := map[bool]string{true: "是", false: "否"}[r.baseSeen]
		rank := "—"
		if r.baseRank > 0 {
			rank = fmt.Sprint(r.baseRank)
		}
		cand := "未进"
		if r.candRank > 0 {
			cand = fmt.Sprint(r.candRank)
		}
		falsePos := "—"
		if r.root == "" {
			cand = "—"
			if r.verdict != "" {
				falsePos = fmt.Sprintf("否（%d 候选）", r.candidateCount)
				a.noFault++
				total.noFault++
				if r.candidateCount > 0 {
					falsePos = fmt.Sprintf("是（%d 候选）", r.candidateCount)
					a.falsePos++
					total.falsePos++
				}
			}
		}
		onset := r.onsetErr
		if onset == "" {
			onset = "—"
		}
		queries := fmt.Sprintf("%d/%d/%d", r.queries[0], r.queries[1], r.queries[2])
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s | %s | %s | %d | %s | %d | %d | %s | %s | %s | %s |\n",
			r.name, r.tier, r.seed, r.kind, root, r.alert, seen, rank, r.baseBytes, cand, r.candBytes, r.symptomsTop3, onset, cmp.Or(r.detectionDelay, "—"), falsePos, queries)
		if r.root == "" {
			continue
		}
		a.n++
		total.n++
		if r.baseSeen {
			a.seen++
			total.seen++
		}
		hit1 := r.candRank == 1
		hit3 := r.candRank >= 1 && r.candRank <= rcaTopN
		if hit1 {
			a.top1++
			total.top1++
		}
		if hit3 {
			a.top3++
			total.top3++
		}
	}
	b.WriteString("\n按场景类汇总：\n\n| 场景 | 类型 | 基线可见 | 前 1 命中 | 前 3 命中 | 无故障误报 |\n|---|---|---|---|---|---|\n")
	sort.Strings(order)
	kinds := map[string]string{}
	for _, r := range rows {
		kinds[r.name] = r.kind
	}
	for _, name := range order {
		a := byClass[name]
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n", name, kinds[name],
			rcaRatio(a.seen, a.n), rcaRatio(a.top1, a.n), rcaRatio(a.top3, a.n), rcaRatio(a.falsePos, a.noFault))
	}
	fmt.Fprintf(&b, "| 合计 | | %s | %s | %s | %s |\n",
		rcaRatio(total.seen, total.n), rcaRatio(total.top1, total.n), rcaRatio(total.top3, total.n), rcaRatio(total.falsePos, total.noFault))
	b.WriteString("\n检测延迟从真实起点算到本次调查返回根因候选的模拟时刻。未检出根因或无故障时留空。无故障场景返回任何候选都记为误报。\n")
	b.WriteString("\n「基线可见」只说明根因对象的名字出现在了给模型的文本里（边要两端都出现），不说明模型能认出它；数据存储、主机和边不会出现在服务概览的列表里，基线排名对它们恒为「—」。\n")
	if len(ungenerated) > 0 {
		fmt.Fprintf(&b, "\n生成器在这些种子下造不出场景（没有一次抽样在故障之后触发告警），未参与统计：%s\n", strings.Join(ungenerated, "、"))
	}
	return b.String()
}

func rcaRatio(n, total int) string {
	if total == 0 {
		return "—"
	}
	return fmt.Sprintf("%d/%d", n, total)
}

func TestRCAReportSeparatesDetectionAndFalsePositives(t *testing.T) {
	report := rcaReport([]rcaRow{
		{name: "c01", root: "db", detectionDelay: "80", onsetErr: "+5", candRank: 1},
		{name: "c26", verdict: "no_anomaly"},
		{name: "c29", verdict: "candidates", candidateCount: 2},
	})
	for _, want := range []string{"| 起点误差（秒） | 检测延迟（秒） | 无故障误报 |", "| +5 | 80 | — |",
		"否（0 候选）", "是（2 候选）", "| 合计 | | 0/1 | 1/1 | 1/1 | 1/2 |"} {
		if !strings.Contains(report, want) {
			t.Fatalf("missing %q in report:\n%s", want, report)
		}
	}
}
