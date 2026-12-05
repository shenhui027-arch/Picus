package investigate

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
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/config"
	"picus/internal/datasources"
	"picus/internal/httpapi"
	"picus/internal/pages"
	"picus/internal/telemetry"
)

type report124Runner struct {
	Runner
	steps []agent.Step
}

func (r report124Runner) Steps(context.Context, int64) ([]agent.Step, error) {
	// Engine.Steps omits full_result even when the stored compact result is a digest.
	steps := slices.Clone(r.steps)
	for i := range steps {
		steps[i].FullResult = ""
	}
	return steps, nil
}

func (r report124Runner) Step(_ context.Context, id int64) (agent.Step, error) {
	for _, step := range r.steps {
		if step.ID == id {
			return step, nil
		}
	}
	return agent.Step{}, agent.ErrNoStep
}

func TestRepublishReport124RequeriesDigestedPrometheusEvidence(t *testing.T) {
	read := func(name string, dest any) {
		t.Helper()
		raw, err := os.ReadFile("testdata/report124/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, dest); err != nil {
			t.Fatal(err)
		}
	}
	var report Report
	var rows []struct {
		agent.Step
		SpanStart *time.Time `json:"span_start"`
		SpanEnd   *time.Time `json:"span_end"`
	}
	var sources []struct{ Kind, URL string }
	read("report124", &report)
	read("steps124", &rows)
	read("datasources", &sources)
	runner := report124Runner{}
	for _, row := range rows {
		if row.SpanStart != nil && row.SpanEnd != nil {
			row.Step.Span = &agent.Span{Start: *row.SpanStart, End: *row.SpanEnd}
		}
		runner.steps = append(runner.steps, row.Step)
	}
	promIndex := slices.IndexFunc(sources, func(s struct{ Kind, URL string }) bool { return s.Kind == "prometheus" })
	if promIndex < 0 {
		t.Fatal("missing Prometheus datasource in report 124 fixture")
	}
	archived, err := url.Parse(sources[promIndex].URL)
	if err != nil || archived.Host == "" {
		t.Fatalf("invalid archived datasource: %v", err)
	}

	ctx := context.Background()
	compact, err := runner.Steps(ctx, *report.RunID)
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := citable(compact)
	stored, _ := citable(runner.steps)
	type rangeQuery struct {
		Query, Mode, Source string
		Window              struct{ Start, End time.Time }
		Step                int `json:"step_seconds"`
	}
	wantRefs := []string{"E15", "E17", "E22"}
	queries := make(map[string]rangeQuery)
	for _, ref := range wantRefs {
		step, ok := origin(listed[ref], listed)
		source := pageStep(ref, step, report.ID)
		t.Logf("%s compact: origin=%s status=%s truncated=%t concluded=%t state=%s result_json=%t min_role=%s",
			ref, step.Ref, step.Status, step.Truncated, step.Concluded, source.State, json.Valid(source.Result), source.MinRole)
		if !ok || step.Ref != ref || step.Name != "query_promql" || step.Truncated || step.Concluded ||
			len(source.Result) != 0 || source.State == "error" || source.MinRole != "viewer" {
			t.Fatalf("%s no longer reproduces the compact digest shape", ref)
		}
		full := stored[ref]
		var query rangeQuery
		if err := json.Unmarshal([]byte(full.ResultContent()), &query); err != nil {
			t.Fatalf("%s stored result: %v", ref, err)
		}
		if query.Mode != "range" || query.Source != archived.Host || query.Step <= 0 || !query.Window.Start.Before(query.Window.End) {
			t.Fatalf("%s stored result is not a replayable range: %+v", ref, query)
		}
		t.Logf("%s stored: mode=%s datasource=%s start=%s end=%s step=%d", ref, query.Mode, query.Source,
			query.Window.Start, query.Window.End, query.Step)
		queries[ref] = query
	}

	pointCounts := map[string]int{"E15": 204, "E17": 85, "E22": 241}
	chartTitles := map[string]string{"E15": "portal P99 延迟", "E17": "portal 各接口 P99 延迟", "E22": "node-b MySQL 连接与慢查询"}
	metricLabels := map[string]string{
		"E15": `{}`,
		"E17": `{"span_name":"GET /system/notice"}`,
		"E22": `{"__name__":"mysql_global_status_slow_queries","host":"node-b","instance":"10.0.0.20:9104","job":"mysql"}`,
	}
	calls := make(chan string, 2*pages.ReportChartLimit)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/v1/query_range" && req.ParseForm() == nil {
			for ref, q := range queries {
				if req.Form.Get("query") != q.Query || req.Form.Get("start") != fmt.Sprint(q.Window.Start.Unix()) ||
					req.Form.Get("end") != fmt.Sprint(q.Window.End.Unix()) || req.Form.Get("step") != fmt.Sprint(q.Step) {
					continue
				}
				calls <- ref
				values := make([][2]any, pointCounts[ref])
				for i := range values {
					values[i] = [2]any{q.Window.Start.Unix() + int64(i*q.Step), fmt.Sprint(i)}
				}
				fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":%s,"values":`, metricLabels[ref])
				_ = json.NewEncoder(w).Encode(values)
				fmt.Fprint(w, `}]}}`)
				return
			}
		}
		t.Errorf("unexpected Prometheus request: %s %v", req.URL.Path, req.Form)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	}))
	t.Cleanup(prom.Close)
	const publicGrafana = "https://grafana.example.com/browser"
	grafana := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/datasources" {
			t.Errorf("unexpected Grafana request to %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `[{"type":"prometheus","uid":"lab-prom","orgId":3,"url":%q}]`, prom.URL)
	}))
	t.Cleanup(grafana.Close)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{Components: []config.Component{{Name: "Prometheus", URL: prom.URL},
		{Name: "Grafana", URL: grafana.URL, PublicURL: publicGrafana}}}
	registry := datasources.New(nil, nil, cfg, log)
	metrics := telemetry.New(cfg, log)
	metrics.UseSources(registry)
	m := Module{runner: runner, api: httpapi.ReadOnly(metrics), pageSources: registry, log: log, loc: time.FixedZone("site", 8*60*60)}
	p := m.reportPageVisuals(ctx, report, nil)
	doc, snapshot, err := buildReportPage(report, compact, "Report 124", report.Object, "zh-CN", nil, p, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	initial := pages.Publication{SourceID: report.ID, Language: "zh-CN", Document: doc, Snapshot: snapshot}
	if got := initial.ReportChartSources(); len(got) != 0 {
		t.Fatalf("expected a chartless publication, got %d frozen charts", len(got))
	}
	steps, err := m.storedPageSteps(ctx, report)
	if err != nil {
		t.Fatal(err)
	}
	checkCalls := func(want []string) {
		t.Helper()
		var got []string
		for len(calls) > 0 {
			got = append(got, <-calls)
		}
		if !slices.Equal(got, want) {
			t.Errorf("Prometheus requery refs = %v, want %v", got, want)
		}
	}

	charts, failed := m.reportChartSources(ctx, report, steps, initial.ReportChartSources(), "")
	checkCalls(wantRefs)
	if len(charts) != len(wantRefs) || failed != 0 {
		t.Fatalf("got %d chart sources and %d failed queries, want %d sources and no failures", len(charts), failed, len(wantRefs))
	}
	p = m.reportPageVisuals(ctx, report, charts)
	for _, e := range report.Evidence {
		p.Evidence = append(p.Evidence, pages.EvidenceRow{Ref: e.Ref})
	}
	for _, seedFrozenChart := range []bool{false, true} {
		previous := initial
		additions := charts
		if seedFrozenChart {
			if added, err := previous.AddReportCharts(p, map[string]pages.Source{"prom:E15": charts["prom:E15"]}); err != nil || !added {
				t.Fatalf("seed frozen E15: added=%t, err=%v", added, err)
			}
			additions, failed = m.reportChartSources(ctx, report, steps, previous.ReportChartSources(), "")
			checkCalls(wantRefs[1:])
			if failed != 0 || len(additions) != 2 {
				t.Fatalf("requery with frozen E15: %d additions, %d failures", len(additions), failed)
			}
		}
		current := previous
		if added, err := current.AddReportCharts(p, additions); err != nil || !added {
			t.Fatalf("add report 124 charts: added=%t, err=%v", added, err)
		}
		frozen := current.ReportChartSources()
		if len(frozen) != len(wantRefs) {
			t.Fatalf("got %d frozen charts, want %d", len(frozen), len(wantRefs))
		}
		for _, ref := range wantRefs {
			key := "prom:" + ref
			source := frozen[key]
			if source.Meta == nil || source.Meta.Samples != pointCounts[ref] || source.MinRole != "viewer" ||
				source.Meta.Datasource != registry.Source("Prometheus").Label {
				t.Fatalf("%s frozen source: role=%s meta=%+v", ref, source.MinRole, source.Meta)
			}
			isChart := func(b pages.ResolvedBlock) bool {
				return b.Type == "chart" && slices.Contains(b.Refs, key)
			}
			idx := slices.IndexFunc(current.Snapshot.Blocks, isChart)
			if idx < 0 || current.Snapshot.Blocks[idx].State != "ok" {
				t.Fatalf("missing rendered chart for %s", ref)
			}
			chart := current.Snapshot.Blocks[idx]
			link, _ := chart.Data.(map[string]any)["explore_url"].(string)
			explore, err := url.Parse(link)
			if err != nil || !strings.HasPrefix(link, publicGrafana+"/explore?") || explore.Query().Get("orgId") != "3" ||
				!strings.Contains(explore.Query().Get("panes"), "lab-prom") {
				t.Errorf("%s Explore link = %q", ref, link)
			}
			if want := chartTitles[ref]; chart.Title != want {
				t.Errorf("%s chart title = %q, want %q", ref, chart.Title, want)
			}
			if ref == "E22" {
				query := queries[ref]
				last := query.Window.Start.Add(time.Duration((pointCounts[ref]-1)*query.Step) * time.Second)
				wantTime := last.In(m.loc).Format("01-02 15:04")
				if !strings.HasPrefix(chart.Takeaway, "node-b ") || !strings.Contains(chart.Takeaway, wantTime) {
					t.Errorf("%s takeaway = %q, want node-b and %s", ref, chart.Takeaway, wantTime)
				}
			}
			if oldIdx := slices.IndexFunc(previous.Snapshot.Blocks, isChart); oldIdx >= 0 {
				if !reflect.DeepEqual(source, previous.ReportChartSources()[key]) ||
					!reflect.DeepEqual(current.Snapshot.Blocks[idx].Data, previous.Snapshot.Blocks[oldIdx].Data) {
					t.Fatalf("republish changed frozen source or chart data for %s", ref)
				}
			}
		}
		if added, err := current.AddReportCharts(p, charts); err != nil || added {
			t.Fatalf("republish with all charts frozen: added=%t, err=%v", added, err)
		}
	}
}
