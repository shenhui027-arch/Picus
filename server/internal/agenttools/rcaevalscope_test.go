package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"runtime"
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

type rcaScopeRow struct {
	name, faultyEnvironment, root string
	seed                          int64
	sameNamespace                 bool
	rank                          int
	healthyVerdict                string
	healthyCandidates             int
	healthyOK                     bool
	problems                      []string
}

func TestRCAScopeEval(t *testing.T) {
	type job struct {
		name string
		seed int64
	}
	var jobs []job
	for _, name := range rcaeval.TwinNames() {
		for _, seed := range rcaeval.Seeds {
			jobs = append(jobs, job{name, seed})
		}
	}
	rows := make([]rcaScopeRow, len(jobs))
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(jobs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				rows[i] = evalRCAScope(jobs[i].name, jobs[i].seed)
			}
		}()
	}
	for i := range jobs {
		work <- i
	}
	close(work)
	wg.Wait()

	problem := t.Errorf
	if os.Getenv("RCAEVAL_SCOPE_SOFT") == "1" {
		problem = t.Logf
	}
	for _, row := range rows {
		for _, p := range row.problems {
			problem("%s/%d: %s", row.name, row.seed, p)
		}
	}
	report := rcaScopeReport(rows)
	t.Log("\n" + report)
	if path := os.Getenv("RCAEVAL_SCOPE_REPORT"); path != "" {
		if err := os.WriteFile(path, []byte(report), 0o644); err != nil {
			t.Errorf("write RCA scope report: %v", err)
		}
	}
}

type rcaScopeOutput struct {
	Verdict        string          `json:"verdict"`
	AmbiguousScope json.RawMessage `json:"ambiguous_scope"`
	Candidates     []struct {
		Object string `json:"object"`
		Kind   string `json:"kind"`
	} `json:"candidates"`
	Services []struct {
		Service string `json:"service"`
		Metrics []struct {
			Metric     string `json:"metric"`
			Status     string `json:"status"`
			OnsetStart string `json:"onset_start"`
		} `json:"metrics"`
	} `json:"services"`
}

func evalRCAScope(name string, seed int64) (row rcaScopeRow) {
	row.name, row.seed = name, seed
	fail := func(format string, args ...any) {
		row.problems = append(row.problems, fmt.Sprintf(format, args...))
	}
	sc, ungenerated := buildRCAScenario(name, seed)
	if ungenerated != "" {
		fail("scenario could not be generated: %s", ungenerated)
		return row
	}
	row.root, row.faultyEnvironment = sc.RootObject, sc.AlertEnvironment
	row.sameNamespace = sc.AlertNamespace == sc.Twin.Namespace
	prom, tempo, loki := sc.Prometheus(), sc.Tempo(), sc.Loki()
	ps, ts, ls := httptest.NewServer(prom), httptest.NewServer(tempo), httptest.NewServer(loki)
	defer ps.Close()
	defer ts.Close()
	defer ls.Close()
	tm := telemetry.New(config.Config{Components: []config.Component{
		{Name: "Prometheus", URL: ps.URL}, {Name: "Tempo", URL: ts.URL}, {Name: "Loki", URL: ls.URL},
	}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	api := httpapi.ReadOnly(tm, evalIncidents{service: sc.AlertService})
	tools := map[string]agent.Tool{}
	for _, tool := range Builtin(api, nil, func() time.Time { return sc.Now }) {
		tools[tool.Name] = tool
	}

	start, end := sc.AlertAt.Add(-2*time.Minute), sc.Now
	if !sc.ResolvedAt.IsZero() {
		end = sc.ResolvedAt
	}
	quotedFault, _ := json.Marshal(sc.Twin.FaultText)
	escapedFault := string(quotedFault[1 : len(quotedFault)-1])
	call := func(tool, env, ns string, byteCap int) *rcaScopeOutput {
		args := map[string]any{
			"service": sc.AlertService, "environment": env,
			"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339),
		}
		if tool != "log_overview" {
			args["namespace"] = ns
		}
		raw, _ := json.Marshal(args)
		res, err := tools[tool].Run(context.Background(), viewer, raw)
		if err != nil {
			fail("%s %s failed: %v", env, tool, err)
			return nil
		}
		if byteCap > 0 && len(res.Content) > byteCap {
			fail("%s %s is %d bytes, want at most %d", env, tool, len(res.Content), byteCap)
		}
		if env == sc.Twin.Environment {
			for _, dep := range sc.Twin.FaultyOnly {
				if mentions(res.Content, dep) {
					fail("%s %s mentions faulty-only dependency %s", env, tool, dep)
				}
			}
			if mentions(res.Content, sc.Twin.FaultText) || mentions(res.Content, escapedFault) {
				fail("%s %s contains the faulty error message", env, tool)
			}
		}
		var out *rcaScopeOutput
		if err := json.Unmarshal([]byte(res.Content), &out); err != nil || out == nil {
			fail("%s %s returned an invalid JSON object: %v", env, tool, err)
			return nil
		}
		if out.AmbiguousScope != nil || out.Verdict == "ambiguous_scope" || res.Observation == "ambiguous_scope" {
			fail("%s %s reported ambiguous_scope", env, tool)
		}
		return out
	}

	p0, t0, l0 := prom.Queries(), tempo.Fetched(), loki.Queries()
	cands := call("get_rca_candidates", sc.AlertEnvironment, sc.AlertNamespace, rcaCandBytes)
	p, tr, l := prom.Queries()-p0, tempo.Fetched()-t0, loki.Queries()-l0
	if p > rcaMaxPromQueries || tr > rcaMaxTraces || l > rcaMaxLokiQueries {
		fail("%s get_rca_candidates cost %d Prometheus queries, %d traces, %d Loki queries; ceilings %d/%d/%d",
			sc.AlertEnvironment, p, tr, l, rcaMaxPromQueries, rcaMaxTraces, rcaMaxLokiQueries)
	}
	if cands != nil {
		for i, cand := range cands.Candidates {
			if cand.Object == sc.RootObject && cand.Kind == "service" {
				row.rank = i + 1
				break
			}
		}
		if row.rank == 0 || row.rank > rcaTopN {
			fail("%s root %s ranked %d, want within the first %d", sc.AlertEnvironment, sc.RootObject, row.rank, rcaTopN)
		}
	}
	call("service_anomalies", sc.AlertEnvironment, sc.AlertNamespace, rcaAnomBytes)
	call("trace_error_summary", sc.AlertEnvironment, sc.AlertNamespace, rcaErrorBytes)

	healthyProblemsStart := len(row.problems)
	env, ns := sc.Twin.Environment, sc.Twin.Namespace
	if out := call("get_rca_candidates", env, ns, 0); out != nil {
		row.healthyVerdict, row.healthyCandidates = out.Verdict, len(out.Candidates)
		for _, cand := range out.Candidates {
			if cand.Object == sc.RootObject || contains(sc.Twin.FaultyOnly, cand.Object) {
				fail("%s get_rca_candidates ranked faulty object %s (%s)", env, cand.Object, cand.Kind)
			}
		}
	}
	if out := call("service_anomalies", env, ns, 0); out != nil {
		for _, svc := range out.Services {
			if svc.Service != sc.RootObject {
				continue
			}
			// The healthy twin has background noise of its own (an occasional failed request or
			// a burst of traffic long before the fault). Only an anomaly that begins with the
			// fault in the other environment is inherited.
			for _, m := range svc.Metrics {
				onset, err := time.Parse(time.RFC3339, m.OnsetStart)
				if m.Status == "anomalous" && (err != nil || !onset.Before(sc.FaultAt.Add(-time.Minute))) {
					fail("%s service_anomalies found %s of %s anomalous from %s, with the fault in the other environment at %s",
						env, m.Metric, svc.Service, m.OnsetStart, sc.FaultAt.Format(time.RFC3339))
				}
			}
		}
	}
	call("trace_error_summary", env, ns, 0)
	call("log_overview", env, ns, 0)
	row.healthyOK = len(row.problems) == healthyProblemsStart
	return row
}

func rcaScopeReport(rows []rcaScopeRow) string {
	var b strings.Builder
	b.WriteString("| 场景 | 种子 | 故障环境 | namespace 相同 | 根因 | 根因排名 | 健康环境 verdict | 健康环境候选数 | 问题数 |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|\n")
	var top1, top3, isolated, clean int
	for _, row := range rows {
		sameNS := "否"
		if row.sameNamespace {
			sameNS = "是"
		}
		verdict, count := row.healthyVerdict, fmt.Sprint(row.healthyCandidates)
		if verdict == "" {
			verdict, count = "—", "—"
		}
		rank := "未进"
		if row.rank > 0 {
			rank = fmt.Sprint(row.rank)
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s | %s | %d |\n",
			row.name, row.seed, row.faultyEnvironment, sameNS, row.root, rank, verdict, count, len(row.problems))
		if row.rank == 1 {
			top1++
		}
		if row.rank > 0 && row.rank <= rcaTopN {
			top3++
		}
		if row.healthyOK {
			isolated++
		}
		if row.healthyVerdict == "no_anomaly" && row.healthyCandidates == 0 {
			clean++
		}
	}
	n := len(rows)
	fmt.Fprintf(&b, "\n故障环境前 1 命中 %d/%d，前 3 命中 %d/%d。健康环境无串入 %d/%d，干净 %d/%d。\n",
		top1, n, top3, n, isolated, n, clean, n)
	return b.String()
}
