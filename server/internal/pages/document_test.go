package pages

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"picus/internal/config"
)

func testSource(kind, result string) Source {
	return Source{Kind: kind, MinRole: "viewer", SourceType: "report", SourceID: 1, Result: json.RawMessage(result)}
}

func TestSnapshotSourceAppendixUsesBlockAccessAndRedactsQueries(t *testing.T) {
	source := testSource("query_promql", `{"query":"up{password=secret-for-test}","mode":"range","window":{"start":"2026-11-26T01:00:00Z","end":"2026-11-26T02:00:00Z"},"step_seconds":60,
		"series":[{"label":"up","role":"baseline","points":2,"samples":[[1795654800000,1],[1795658400000,2]]}]}`)
	source.Meta = &SourceMeta{FetchedAt: "2026-11-26T02:01:00Z"}
	source.MinRole = "admin"
	sources := map[string]Source{
		"E1":         source,
		"incident:1": testSource("incident", `{"events":[{"at":"2026-11-26T01:20:00Z","kind":"alert"}]}`),
		"E2":         testSource("get_restarts", `{"items":[{"down_at":"2026-11-26T01:45:00Z","name":"app"}]}`),
	}
	doc := Document{Header: Header{Title: "Report"}, Blocks: []Block{
		{Key: "signals", Type: "chart", Kind: "line", Ref: "E1", Pick: "series"},
		{Key: "intro", Type: "text", Body: "Overview"},
	}}
	snapshot, err := Resolve(doc, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	meta := snapshot.Sources[0].Meta
	if meta == nil || !strings.Contains(meta.Query, "[REDACTED]") || strings.Contains(meta.Query, "secret-for-test") ||
		meta.Datasource != "prometheus" || meta.StepSeconds != 60 || meta.Samples != 2 || meta.FetchedAt == "" || meta.WindowStart == "" {
		t.Fatalf("incorrect public source metadata: %+v", meta)
	}
	block := snapshot.Blocks[0]
	chart := record(block.Data)
	series := chart["series"].([]map[string]any)[0]
	if !strings.Contains(block.Takeaway, "highest plotted") || block.Subject == nil ||
		chart["window"] != (ChartWindow{Start: "2026-11-26T01:00:00Z", End: "2026-11-26T02:00:00Z"}) ||
		series["step_ms"] != int64(60000) || series["role"] != SeriesBaseline {
		t.Fatalf("incorrect chart metadata: %+v", block)
	}
	annotations := chart["annotations"].([]ChartAnnotation)
	if len(annotations) != 2 || annotations[0].Kind != "alert" || annotations[1].Kind != "restart" {
		t.Fatalf("incorrect event annotations: %+v", annotations)
	}
	view, headerAllowed, partial := filterSnapshot(snapshot, []string{"incident:1", "E2"})
	if !headerAllowed || !partial || len(view.Sources) != 0 || len(view.Blocks) != 1 || view.Header.Period != nil {
		t.Fatalf("restricted chart data remained visible: %+v", view)
	}
}

func TestLegacySnapshotRendersWithoutReportMetadata(t *testing.T) {
	wire := []byte(`{"header":{"title":"Old report"},"blocks":[{"type":"text","key":"copy","width":"full","refs":["E1"],"data":{"body":"Original text"},"state":"ok"}],"sources":[{"ref":"E1","kind":"report","min_role":"viewer"}]}`)
	var snapshot Snapshot
	if err := json.Unmarshal(wire, &snapshot); err != nil {
		t.Fatal(err)
	}
	view, allowed, partial := filterSnapshot(snapshot, []string{"E1"})
	if !allowed || partial || view.Header.Title != "Old report" || str(record(view.Blocks[0].Data)["body"]) != "Original text" ||
		view.Blocks[0].Takeaway != "" || view.Sources[0].Meta != nil {
		t.Fatalf("legacy snapshot changed: %+v", view)
	}
}

func TestTextBlockRejectsToolOutput(t *testing.T) {
	for _, body := range []string{
		`<｜DSML｜ invoke name="publish_page">`, `结果 ‹｜DSML｜tool_calls›`, `&lt;|DSML|invoke name="publish_page"&gt;`,
		`<tool_call>{}</tool_call>`, `[{"type":"chart"}]`, `趋势如下 {"blocks":[]}`, "```json\n[1,2]\n```",
	} {
		doc := Document{Header: Header{Title: "趋势"}, Blocks: []Block{{Type: "text", Body: body}}}
		_, err := Validate(doc, "zh-CN")
		var issue Issue
		if !errors.As(err, &issue) || issue.At != "blocks[0].body" || issue.Code != "schema_invalid" {
			t.Errorf("accepted protocol text %q or returned wrong error: %v", body, err)
		}
	}
}

func TestBlockValidationAndResolution(t *testing.T) {
	sources := map[string]Source{
		"E1":               testSource("query_promql", `{"mode":"instant","query":"latency_seconds","total":1,"items":[{"labels":{"job":"api"},"value":2}]}`),
		"E2":               testSource("query_promql", `{"mode":"instant","query":"latency_seconds","total":1,"items":[{"labels":{"job":"api"},"value":4}]}`),
		"E3":               testSource("query_promql", `{"mode":"range","query":"memory_bytes","series":[{"labels":{"job":"api"},"max":1073741800,"points":3,"samples":[[1000,10],[2000,1073741800],[3000,15]]}]}`),
		"E4":               testSource("get_rca_candidates", `{"verdict":"candidates","candidates":[{"id":"C1","object":"api","kind":"service","ranks":{"strength":1,"trace":8,"order":3},"neutral_signals":["trace"],"supports":[{"summary":"dependency"}],"against":["recovering"]}]}`),
		"E5":               testSource("get_topology", `{"nodes":[{"id":1,"name":"web","kind":"service"},{"id":2,"name":"api","kind":"service"},{"id":3,"name":"db","kind":"middleware"}],"edges":[{"from":"web","to":"api","relation":"calls"},{"from":"api","to":"db","relation":"calls"}]}`),
		"E6":               testSource("get_trace", `{"trace_id":"a1","start":"2026-11-24T00:00:00Z","span_count":2,"spans":[{"span_id":"root","service":"web","offset_ms":0,"duration_ms":100},{"span_id":"child","parent_id":"root","service":"api","offset_ms":1,"duration_ms":90,"status":"error"}]}`),
		"E7":               testSource("query_logql", `{"has_more":true,"lines":[{"time":"2026-11-24T00:00:02Z","line":"masked error","level":"error"},{"time":"2026-11-24T00:00:01Z","line":"ready","level":"info"}]}`),
		"E8":               testSource("read_only_action", `{"command":"show status"}`),
		"inspection_run:1": testSource("inspection_run", `{"pass":3,"warn":1,"fail":0,"nodata":4,"devices":2,"covered_devices":1,"rows":[{"device_name":"device","check_id":"cpu","status":"warn","previous_status":"pass","change":"worse","secret":"x"}]}`),
		"incident:1":       testSource("incident", `{"severity":"P1","events":[{"at":2000,"kind":"recovery"},{"at":1000,"kind":"first_alert"}]}`),
	}
	log := sources["E7"]
	log.State, log.Summary = "abnormal", "found matching logs"
	sources["E7"] = log
	cases := []struct {
		name string
		good Block
		bad  func(*Block)
		want string
	}{
		{"stats", Block{Items: []Item{{Label: "Before", Ref: "E1", Pick: "value"}, {Label: "Ratio", Ref: "E2", Pick: "value", Of: &Field{Ref: "E1", Pick: "value"}}}},
			func(b *Block) { b.Items = b.Items[:1] }, `"of_ref":"E1","value":2`},
		{"ranking", Block{Ref: "E4", Pick: "candidates", Limit: 3, Verdicts: []Verdict{{ID: "C1", Status: "adopted"}}},
			func(b *Block) { b.Limit = 21 }, `"ranks":{"change":null,"log":null,"order":3,"strength":1,"trace":null}`},
		{"timeline", Block{Sources: []string{"incident:1"}, Marks: []Mark{{Ref: "incident:1", Index: 1, Label: "First"}}},
			func(b *Block) { b.Marks[0].Index = -1 }, `"at":1000,"kind":"first_alert","label":"First"`},
		{"sparkline", Block{Ref: "E3", Series: []map[string]string{{"job": "api"}}, Unit: "GiB"},
			func(b *Block) { b.Series = nil }, `"original_points":[[1000,10],[2000,1073741800],[3000,15]]`},
		{"topology", Block{Ref: "E5", Center: "web", Depth: 2, Highlight: json.RawMessage(`"db"`)},
			func(b *Block) { b.Depth = 3 }, `"highlight":true,"hops":2,"id":3`},
		{"evidence", Block{EvidenceRows: []EvidenceRow{{Ref: "E7", Finding: "Contains an error"}}},
			func(b *Block) { b.EvidenceRows[0].Finding = strings.Repeat("A", 61) }, `"counts":{"abnormal":1,"empty":0,"normal":0,"unknown":0}`},
		{"checklist", Block{Items: []Item{{Text: "API errors", Result: "fail", Refs: []string{"E7"}}}},
			func(b *Block) { b.Items[0].Refs = nil }, `"result":"fail"`},
		{"kv", Block{Pairs: []Pair{{Key: "Level", Ref: "incident:1", Pick: "severity"}, {Key: "Object", Text: "api"}}},
			func(b *Block) { b.Pairs[0].Text = "Mixed" }, `"value":"P1"`},
		{"table", Block{Ref: "inspection_run:1", Pick: "rows", Columns: []Column{{Key: "device_name"}, {Key: "change"}}},
			func(b *Block) { b.Columns[0].Key = "" }, `"rows":[{"change":"worse","device_name":"device"}]`},
		{"text", Block{Body: "Read **evidence** in [incident](/incidents/1).", Refs: []string{"incident:1"}},
			func(b *Block) { b.Body = "![asset](https://example.com/a.png)" }, `"body":"Read **evidence** in [incident](/incidents/1)."`},
		{"callout", Block{Title: "API errors", Points: []string{"Check logs"}, Refs: []string{"E7"}, Tone: "ok"},
			func(b *Block) { b.Points = []string{"one", "two", "three"} }, `"tone":"bad"`},
		{"scorecard", Block{Ref: "inspection_run:1", Pick: "inspection"},
			func(b *Block) { b.Pick = "" }, `"score":75`},
		{"comparison", Block{Items: []Item{{Label: "Latency", BeforeRef: "E1", AfterRef: "E2", Pick: "value", Unit: "ms", Direction: "lower_better"}}},
			func(b *Block) { b.Items[0].Direction = "up" }, `"change":1,"delta":2000`},
		{"action_list", Block{Items: []Item{{Kind: "read_only", Title: "Query status", Refs: []string{"E8"}}}},
			func(b *Block) { b.Items[0].Kind = "execute" }, `"command":"show status"`},
		{"waterfall", Block{Ref: "E6", Pick: "spans", Highlight: json.RawMessage(`"child"`)},
			func(b *Block) { b.Highlight = json.RawMessage(`{"html":true}`) }, `"parent_id":"root"`},
		{"log_excerpt", Block{Ref: "E7", Pick: "lines", Rows: []int{0}, Highlight: json.RawMessage(`{"text":"error"}`)},
			func(b *Block) { b.Rows = []int{0, 0} }, `"highlight":"error","index":0`},
		{"chart", Block{Kind: "donut", Ref: "inspection_run:1", Pick: "slices"},
			func(b *Block) { b.Kind = "option" }, `"slices":[{"key":"pass","label":"pass","label_key":"pages.inspection.pass","unit":"count","value":3}`},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			tt.good.Type = tt.name
			doc := Document{Header: Header{Title: "Report"}, Blocks: []Block{tt.good}}
			out, err := Resolve(doc, "en", sources)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(out.Blocks[0].Data)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), tt.want) {
				t.Fatalf("data = %s, want %s", raw, tt.want)
			}
			tt.bad(&doc.Blocks[0])
			_, err = Resolve(doc, "en", sources)
			assertIssue(t, err, "schema_invalid")
		})
	}
}

func TestFromReportLongActionsAndFindings(t *testing.T) {
	action := strings.Repeat("核", 200)
	finding := strings.Repeat("证", 300)
	r := ReportPage{
		Title: "调查报告", ReportRef: "report:1", Refs: []string{"E1"},
		Actions:  []Recommendation{{Text: action + "对"}},
		Evidence: []EvidenceRow{{Ref: "E1", Finding: finding + "据"}},
	}
	doc := FromReport(r, map[string]Source{"E1": testSource("query_traces", `{}`), "report:1": testSource("report", `{}`)}, "zh-CN", false)
	checked, err := Validate(doc, "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range checked.Blocks {
		switch b.Key {
		case "actions":
			if got := b.Items[0].Title; got != strings.Repeat("核", 199)+"…" {
				t.Fatalf("action title = %q", got)
			}
		case "evidence":
			if got := b.EvidenceRows[0].Finding; got != strings.Repeat("证", 299)+"…" {
				t.Fatalf("finding = %q", got)
			}
		}
	}
}

func TestFromReportChartsCitedRangeQueries(t *testing.T) {
	rangeResult := func(query string) string {
		return `{"query":"` + query + `","mode":"range","window":{"start":"2026-11-26T01:00:00Z","end":"2026-11-26T02:00:00Z"},"step_seconds":60,
			"series":[{"labels":{"instance":"node-1"},"points":3,"samples":[[1795654800000,1],[1795656600000,4],[1795658400000,2]]}]}`
	}
	r := ReportPage{
		Title: "调查报告", Headline: "node-1 负载升高", ReportRef: "report:1",
		GrafanaURL: "https://grafana.example.com/grafana/",
		Refs:       []string{"E1", "E2", "E3", "E4", "E5"},
		Period:     &Period{Start: "2026-11-26T01:20:00Z", End: "2026-11-26T01:40:00Z"},
		Threshold:  &IncidentThreshold{Metric: "node_load1", Value: 3, RuleExpr: "node_load1 > 3", Scope: map[string]string{"instance": "node-1"}},
		Evidence: []EvidenceRow{
			{Ref: "E1", Finding: "负载升高"}, {Ref: "E2", Finding: "同一查询"}, {Ref: "E3", Finding: "即时值"},
			{Ref: "E4", Finding: "日志"}, {Ref: "E5", Finding: "内存"},
		},
	}
	sources := map[string]Source{
		"E1":       testSource("query_promql", rangeResult(`node_load1{instance=\"node-1\"}`)),
		"E2":       testSource("query_promql", rangeResult(`node_load1{instance=\"node-1\"}`)),
		"E3":       testSource("query_promql", `{"query":"up","mode":"instant","series":[{"value":1}]}`),
		"E4":       testSource("query_logql", `{}`),
		"E5":       testSource("query_promql", rangeResult(`node_memory_MemAvailable_bytes`)),
		"report:1": testSource("report", `{"metric_threshold":3}`),
		"prom:E1":  testSource("platform", rangeResult(`node_load1{instance=\"node-1\"}`)),
		"prom:E5":  testSource("platform", rangeResult(`node_memory_MemAvailable_bytes`)),
	}
	doc := FromReport(r, sources, "zh-CN", false)
	var charts []Block
	for _, b := range doc.Blocks {
		if b.Type == "chart" {
			charts = append(charts, b)
		}
	}
	if len(charts) != 2 || charts[0].Ref != "prom:E1" || charts[1].Ref != "prom:E5" {
		t.Fatalf("charts = %+v", charts)
	}
	if charts[0].Title != "node-1 系统负载" || charts[1].Title != "node-1 内存" || charts[0].ThresholdRef == nil || charts[1].ThresholdRef != nil {
		t.Fatalf("chart titles and thresholds = %+v", charts)
	}
	if charts[0].Width != "half" || len(charts[0].Highlight) == 0 {
		t.Fatalf("chart layout = %+v", charts[0])
	}
	snapshot, err := Resolve(doc, "zh-CN", sources)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range snapshot.Blocks {
		if b.Type == "chart" && (b.State != "ok" || b.Data.(map[string]any)["explore_url"] != nil) {
			t.Fatalf("unexpected chart without a matched Grafana data source: %+v", b)
		}
	}
	r.GrafanaSource = &config.ExploreRef{UID: "prod", Type: "prometheus", OrgID: 3}
	snapshot, err = Resolve(FromReport(r, sources, "zh-CN", false), "zh-CN", sources)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range snapshot.Blocks {
		if b.Type != "chart" {
			continue
		}
		want := map[string]string{"metric-1": `node_load1{instance="node-1"}`, "metric-2": "node_memory_MemAvailable_bytes"}[b.Key]
		u, err := url.Parse(str(b.Data.(map[string]any)["explore_url"]))
		if err != nil || u.Path != "/grafana/explore" {
			t.Fatalf("chart %s Explore URL = %v, %v", b.Key, u, err)
		}
		panes := u.Query().Get("panes")
		if !strings.Contains(panes, "1795654800000") || !strings.Contains(panes, "1795658400000") ||
			!strings.Contains(panes, strings.ReplaceAll(want, `"`, `\"`)) {
			t.Fatalf("chart %s Explore pane = %s", b.Key, panes)
		}
	}
}

func TestReportChartTitle(t *testing.T) {
	tests := []struct {
		query, object string
		want          [3]string
	}{
		{`topk(8, histogram_quantile(0.99, sum by (le, span_name) (rate(traces_spanmetrics_latency_bucket{service="portal"}[5m]))))`, "",
			[3]string{"portal 各接口 P99 延迟", "portal 各端點 P99 延遲", "portal per-endpoint P99 latency"}},
		{`histogram_quantile(0.95, sum by (le) (rate(traces_spanmetrics_latency_bucket{service="portal"}[5m])))`, "",
			[3]string{"portal P95 延迟", "portal P95 延遲", "portal P95 latency"}},
		{`histogram_quantile(0.99, sum by (http_route) (rate(traces_spanmetrics_latency{service="portal"}[5m])))`, "",
			[3]string{"portal 各接口 P99 延迟", "portal 各端點 P99 延遲", "portal per-endpoint P99 latency"}},
		{`{__name__=~"mysql_global_status_(threads_running|threads_connected|slow_queries)"}`, "",
			[3]string{"MySQL 连接与慢查询", "MySQL 連線與慢查詢", "MySQL connections & slow queries"}},
		{`rate(mysql_global_status_slow_queries{job="mysql"}[5m])`, "",
			[3]string{"MySQL 慢查询", "MySQL 慢查詢", "MySQL slow queries"}},
		{`sum(rate(custom_widget_refresh_total[5m]))`, "worker",
			[3]string{"worker custom 指标", "worker custom 指標", "worker custom metrics"}},
		{`node_load1{instance="10.0.0.20:9104"}`, "",
			[3]string{"10.0.0.20 系统负载", "10.0.0.20 系統負載", "10.0.0.20 System load"}},
		{`http_requests_total{service="a-very-long-service-label-that-does-not-fit"}`, "",
			[3]string{"HTTP 请求", "HTTP 請求", "HTTP requests"}},
	}
	for _, tt := range tests {
		identity := promChartIdentity(tt.query)
		for i, lang := range [...]string{"zh-CN", "zh-TW", "en"} {
			got := reportChartTitle(identity, chartObject(identity.scope, ""), tt.object, "", lang)
			if got != tt.want[i] {
				t.Errorf("%s %s: title = %q, want %q", lang, tt.query, got, tt.want[i])
			}
		}
	}
}

func TestReportChartBackfillKeepsLegacyChart(t *testing.T) {
	legacy := ResolvedBlock{Type: "chart", Key: "metric-1", State: "ok", Refs: []string{"E1"},
		Data: map[string]any{"threshold": map[string]any{"value": float64(4)}}}
	in := Publication{
		SourceID: 1, Language: "en",
		Document: Document{Blocks: []Block{{Type: "callout", Key: "conclusion"},
			{Type: "chart", Key: "metric-1", Ref: "E1", Pick: "series"}}},
		Snapshot: Snapshot{Blocks: []ResolvedBlock{{Type: "callout", Key: "conclusion"}, legacy},
			Sources: []Source{{Kind: "query_promql", Ref: "E1", Meta: &SourceMeta{Query: "node_load1"}}}},
	}
	samples := func(query string) Source {
		return testSource("platform", fmt.Sprintf(`{"query":%q,"source":"Prometheus","series":[{"samples":[[1000,2],[2000,8]]}]}`, query))
	}
	added, err := in.AddReportCharts(ReportPage{Evidence: []EvidenceRow{{Ref: "E1"}, {Ref: "E2"}}},
		map[string]Source{"prom:E1": samples("node_load1"), "prom:E2": samples("node_load5")})
	if err != nil || !added || len(in.Snapshot.Blocks) != 3 {
		t.Fatalf("could not add to legacy snapshot: %+v, %v", in.Snapshot.Blocks, err)
	}
	if before, after := in.Document.Blocks[1], in.Document.Blocks[2]; before.Ref != "E1" ||
		after.Ref != "prom:E2" || before.Key == after.Key || record(in.Snapshot.Blocks[1].Data)["threshold"] == nil {
		t.Fatalf("legacy chart was replaced: %+v", in.Document.Blocks)
	}
}

func TestFromReportChartThresholdRequiresEquivalentAlertQuery(t *testing.T) {
	const loadRule = `node_load1 > 4`
	const histogramRule = `histogram_quantile(0.99, sum by (le, instance) (rate(http_request_duration_seconds_bucket[5m]))) > 4`
	const p99 = `histogram_quantile(0.99, sum by (instance, le) (rate(http_request_duration_seconds_bucket{instance="node-1"}[5m])))`
	for _, tc := range []struct {
		name, rule, query string
		line              bool
	}{
		{"scoped rule signal", loadRule, `node_load1{instance="node-1"}`, true},
		{"scoped from rule regex", `node_load1{instance=~"node-.*"} > 4`, `node_load1{instance="node-1"}`, true},
		{"exact rule expression", `node_load1{instance="node-1"} > 4`, `(node_load1{instance="node-1"}>4.0)`, true},
		{"same metric on a comparison host", loadRule, `node_load1{instance="node-2"}`, false},
		{"query leaves scope open", loadRule, `node_load1{instance=~"node-.*"}`, false},
		{"rule unavailable", "", `node_load1{instance="node-1"}`, false},
		{"threshold differs from rule", `node_load1 > 5`, `node_load1{instance="node-1"}`, false},
		{"same histogram transform", histogramRule, p99, true},
		{"same buckets but different quantile", histogramRule, strings.Replace(p99, "0.99", "0.95", 1), false},
		{"different rate window", histogramRule, strings.Replace(p99, "[5m]", "[1m]", 1), false},
		{"different aggregation", histogramRule, strings.Replace(p99, "sum by", "avg by", 1), false},
		{"rule aggregates across hosts", strings.Replace(histogramRule, "le, instance", "le", 1), strings.Replace(p99, "instance, le", "le", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := ReportPage{
				ReportRef: "report:1",
				Evidence:  []EvidenceRow{{Ref: "E1"}},
				Threshold: &IncidentThreshold{Value: 4, RuleExpr: tc.rule, Scope: map[string]string{"instance": "node-1"}},
			}
			sources := map[string]Source{
				"report:1": testSource("report", `{"metric_threshold":4}`),
				"E1":       testSource("query_promql", fmt.Sprintf(`{"query":%q,"mode":"range"}`, tc.query)),
				"prom:E1":  testSource("platform", `{"series":[{"samples":[[1000,3],[2000,5]]}]}`),
			}
			doc := FromReport(page, sources, "en", false)
			snapshot, err := Resolve(doc, "en", sources)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			var published Snapshot
			if err := json.Unmarshal(wire, &published); err != nil {
				t.Fatal(err)
			}
			for _, b := range published.Blocks {
				if b.Type == "chart" {
					data := record(b.Data)
					threshold, hasLine := data["threshold"]
					if b.State != "ok" || len(list(data["series"])) == 0 ||
						hasLine != tc.line || hasLine && record(threshold)["value"] != float64(4) {
						t.Fatalf("unexpected published chart: %+v", b)
					}
					return
				}
			}
			t.Fatal("the evidence curve was dropped")
		})
	}
}

func TestGrafanaExploreURL(t *testing.T) {
	ref := config.ExploreRef{UID: "prod+metrics", Type: "victoriametrics-metrics-datasource", OrgID: 7}
	query := `sum(rate(http_requests_total{path="/a?foo=甲&bar=+",status=~"5.."}[5m]))`
	window := [2]float64{1795654800123, 1795658400456}
	got := grafanaExploreURL("https://grafana.example.com/team/?old=value#discard", &ref, query, window)
	u, err := url.Parse(got)
	if err != nil || u.Path != "/team/explore" || u.Fragment != "" || strings.Contains(got, "foo=") {
		t.Fatalf("Explore URL = %q (%v)", got, err)
	}
	params := u.Query()
	if params.Get("schemaVersion") != "1" || params.Get("orgId") != "7" || len(params) != 3 {
		t.Fatalf("Explore parameters = %v", params)
	}
	var panes map[string]struct {
		Datasource string
		Queries    []struct {
			RefID, Expr, QueryType string
			Datasource             struct{ UID, Type string }
			Range                  bool
		}
		Range struct{ From, To string }
	}
	if err := json.Unmarshal([]byte(params.Get("panes")), &panes); err != nil {
		t.Fatal(err)
	}
	pane := panes["picus"]
	if pane.Datasource != ref.UID || len(pane.Queries) != 1 || pane.Range.From != "1795654800123" || pane.Range.To != "1795658400456" {
		t.Fatalf("Explore pane = %+v", pane)
	}
	target := pane.Queries[0]
	if target.RefID != "A" || target.Expr != query || target.Datasource.UID != ref.UID || target.Datasource.Type != ref.Type ||
		target.QueryType != "range" || !target.Range {
		t.Fatalf("Explore query = %+v", target)
	}
	for _, base := range []string{"", "javascript:alert(1)", "https://token@grafana.example.com"} {
		if got := grafanaExploreURL(base, &ref, query, window); got != "" {
			t.Fatalf("invalid Grafana address %q returned %q", base, got)
		}
	}
	if grafanaExploreURL("https://grafana.example.com", nil, query, window) != "" ||
		grafanaExploreURL("https://grafana.example.com", &ref, query, [2]float64{window[1], window[0]}) != "" {
		t.Fatal("missing source or reversed window produced a link")
	}
}

func TestReportChartRequiresPlatformSamples(t *testing.T) {
	r := ReportPage{
		ReportRef: "report:1", GrafanaURL: "https://grafana.example.com",
		GrafanaSource: &config.ExploreRef{UID: "prod", Type: "prometheus", OrgID: 1},
		Evidence:      []EvidenceRow{{Ref: "E1"}},
	}
	sources := map[string]Source{
		"report:1": testSource("report", `{}`),
		"E1": testSource("query_promql", `{"mode":"range","query":"up{password=\"[REDACTED]\"}",
			"window":{"start":1,"end":2},"series":[{"samples":[[1,0],[2,1]]}]}`),
	}
	snapshot, err := Resolve(FromReport(r, sources, "en", false), "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(snapshot.Blocks, func(b ResolvedBlock) bool { return b.Type == "chart" })
	if i >= 0 {
		t.Fatalf("unexpected chart using archived tool samples: %+v", snapshot.Blocks[i])
	}
}

func TestFromReportOmitsUnavailableMetrics(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		picks []string
	}{
		{`{"metric_peak":null,"incident_duration_seconds":null}`, nil},
		{`{"incident_duration_seconds":0,"metric_threshold":null}`, []string{"incident_duration_seconds"}},
		{`{"metric_peak":0,"metric_threshold":20,"affected_service_count":null}`, []string{"metric_peak", "metric_threshold"}},
	} {
		r := ReportPage{ReportRef: "report:1"}
		sources := map[string]Source{"report:1": testSource("report", tc.raw)}
		snapshot, err := Resolve(FromReport(r, sources, "en", false), "en", sources)
		if err != nil {
			t.Fatal(err)
		}
		var picks []string
		for _, b := range snapshot.Blocks {
			if b.Key == "metrics" {
				for _, field := range b.Data.(map[string]any)["items"].([]ResolvedField) {
					if _, ok := numberValue(field.Value); !ok || field.State != "ok" {
						t.Fatalf("unavailable metric was rendered: %+v", field)
					}
					picks = append(picks, field.Pick)
				}
			}
		}
		if !slices.Equal(picks, tc.picks) {
			t.Fatalf("metrics from %s = %v, want %v", tc.raw, picks, tc.picks)
		}
	}
}

func TestRefACLAndRegisteredSelectors(t *testing.T) {
	source := testSource("inspection_run", `{"pass":3,"warn":1,"secret":989}`)
	source.MinRole = "admin"
	doc := Document{
		Header: Header{Title: "Inspection", Refs: []string{"inspection_run:1"}, Badges: []Field{{Ref: "inspection_run:1", Pick: "pass"}}},
		Blocks: []Block{{Type: "stats", Items: []Item{
			{Ref: "inspection_run:1", Pick: "pass", Label: "Pass"}, {Ref: "inspection_run:1", Pick: "warn", Label: "Warn"},
		}}},
	}
	sources := map[string]Source{"inspection_run:1": source}
	out, err := Resolve(doc, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Sources) != 1 || out.Sources[0].MinRole != "admin" || out.Sources[0].Result != nil || out.Header.Badges[0].Ref != "inspection_run:1" ||
		!slices.Equal(out.Blocks[0].Refs, []string{"inspection_run:1"}) {
		t.Fatalf("snapshot did not preserve only source permission metadata: %+v", out)
	}
	doc.Blocks[0].Items[0].Pick = "secret"
	_, err = Resolve(doc, "en", sources)
	assertIssue(t, err, "pick_invalid")
	doc.Blocks[0].Items[0].Pick = "pass"
	source.Forbidden = true
	sources["inspection_run:1"] = source
	_, err = Resolve(doc, "en", sources)
	assertIssue(t, err, "ref_forbidden")
}

func TestInterpolateAndResidualNumbers(t *testing.T) {
	sources := map[string]Source{
		"E5":     testSource("query_promql", `{"query":"memory_bytes","mode":"range","series":[{"max":1073741800}]}`),
		"m42:E5": testSource("query_promql", `{"query":"uptime_seconds","mode":"instant","items":[{"value":1822}]}`),
	}
	refs := []string{"E5", "m42:E5"}
	text, result, warnings, err := Interpolate("峰值 {{E5:series.max}}，运行 {{m42:E5:value}}", refs, sources)
	if err != nil || len(result) != 2 || len(warnings) != 0 || text != "峰值 1073741800 bytes，运行 1822 s" ||
		result[0].Value != 1073741800 || result[0].Unit != "bytes" || text[result[0].Start:result[0].End] != result[0].Text {
		t.Fatalf("got %q %+v %+v %v", text, result, warnings, err)
	}
	for _, sentence := range []string{"memory_bytes series.max 约 1 GiB", "uptime_seconds 约 30 分钟", "节点 web-01 在 2026-11-24 12:00 用 10.1.0.1:8080，版本 v0.1.0，引用 [E5]"} {
		_, _, got, err := Interpolate(sentence, refs, sources)
		if err != nil || len(got) != 0 {
			t.Fatalf("accepted sentence %q produced %+v %v", sentence, got, err)
		}
	}
	_, _, _, err = Interpolate("memory_bytes series.max 5 GiB", refs, sources)
	assertIssue(t, err, "number_conflict")
	_, _, warnings, err = Interpolate("还有 35 次重试", refs, sources)
	if err != nil || len(warnings) != 1 || warnings[0].Code != "number_unverified" {
		t.Fatalf("unmatched number: %+v %v", warnings, err)
	}
	_, _, _, err = Interpolate("结果 {{m42:E5:value}}", refs[:1], sources)
	assertIssue(t, err, "interpolation_invalid")
	_, _, _, err = Interpolate("结果 {{E5:series.max}} ms", refs, sources)
	assertIssue(t, err, "interpolation_invalid")
	sources["E5"] = testSource("query_promql", `{"mode":"range","series":[{"max":2},{"max":3}]}`)
	_, _, _, err = Interpolate("结果 {{E5:series.max}}", refs, sources)
	assertIssue(t, err, "interpolation_invalid")
}

func TestLegacyStatsReplaceGenericLabelKeys(t *testing.T) {
	report := Snapshot{Blocks: []ResolvedBlock{
		{Type: "stats", Data: map[string]any{"items": []any{
			map[string]any{"label_key": "pages.metrics.observed", "ref": "E12", "pick": "series.last", "value": .01576},
			map[string]any{"label_key": "pages.metrics.observed", "ref": "E13", "pick": "value", "value": .0165226},
			map[string]any{"label": "觀測值", "ref": "E14", "pick": "value", "value": .19679},
			map[string]any{"label_key": "pages.metrics.observed", "ref": "E11", "pick": "series.last", "value": 0.0},
		}}},
		{Type: "stats", Title: "frontend · Error rate", Refs: []string{"E11"}, Data: map[string]any{"items": []any{
			map[string]any{"label_key": "pages.metrics.latest", "ref": "E11", "pick": "series.last", "value": 0.0},
		}}},
		{Type: "chart", Title: "frontend · P99 latency", Refs: []string{"E12"}, Data: map[string]any{"series": []any{
			map[string]any{"label": "P99 latency", "unit": "s"},
		}}},
		{Type: "evidence", Data: map[string]any{"rows": []any{
			map[string]any{"ref": "E13", "observation": map[string]any{"label": "P95 latency"}},
			map[string]any{"ref": "E14", "observation": map[string]any{"label": "P50 latency"}},
		}}},
	}}
	original := record(list(record(report.Blocks[0].Data)["items"])[0])
	labelLegacyMetricCards(&report, "zh-CN")
	items := list(record(report.Blocks[0].Data)["items"])
	for i, want := range []string{"P99 延迟 最新", "P95 延迟", "P50 延迟", "错误率 最新"} {
		got := record(items[i])
		if got["label"] != want || got["label_key"] != nil {
			t.Fatalf("card %d = %+v, want label %q", i, got, want)
		}
	}
	if original["label_key"] != "pages.metrics.observed" || record(items[3])["value"] != 0.0 ||
		record(list(record(report.Blocks[1].Data)["items"])[0])["label_key"] != "pages.metrics.latest" {
		t.Fatalf("projection changed stored fields: %+v", report.Blocks[:2])
	}
}

func TestRCAVerdictDegradesWithoutForgingRanks(t *testing.T) {
	doc := Document{Header: Header{Title: "Investigation"}, Blocks: []Block{{Type: "ranking", Ref: "E1", Pick: "candidates", Limit: 3}}}
	for _, verdict := range []string{"no_anomaly", "insufficient_baseline", "ambiguous_scope"} {
		src := testSource("get_rca_candidates", `{"verdict":"`+verdict+`","candidates":[{"id":"C1","object":"api","ranks":{"trace":1},"neutral_signals":["trace"]}]}`)
		out, err := Resolve(doc, "en", map[string]Source{"E1": src})
		if err != nil || out.Blocks[0].State != verdict {
			t.Fatalf("%s = %+v %v", verdict, out, err)
		}
		data := out.Blocks[0].Data.(map[string]any)
		rows := data["items"].([]map[string]any)
		if verdict == "no_anomaly" && len(rows) != 0 || verdict != "no_anomaly" &&
			(len(rows) != 1 || rows[0]["bar"] != nil || rows[0]["coverage"] != 0) {
			t.Fatalf("%s: %+v", verdict, data)
		}
	}
}

func TestRCANoAnomalyPreservesMetricCoverage(t *testing.T) {
	doc := Document{Header: Header{Title: "Investigation"}, Blocks: []Block{{Type: "ranking", Ref: "E1", Pick: "candidates", Limit: 3}}}
	src := testSource("get_rca_candidates", `{"verdict":"no_anomaly","candidates":[],"alert_metric":"latency",
		"requested_scope":{"environment":"prod"},"scoped":{"environment":"prod"},"blind_spots":["logs"],
		"observed_metrics":["latency"],"missing_metrics":["error_rate"],"note":"告警对象在已观测的延迟指标中未见异常。"}`)
	out, err := Resolve(doc, "en", map[string]Source{"E1": src})
	if err != nil || out.Blocks[0].State != "no_anomaly" {
		t.Fatalf("rendered no-anomaly block: %+v %v", out, err)
	}
	data := record(out.Blocks[0].Data)
	if data["alert_metric"] != "latency" || !slices.Equal(list(data["observed_metrics"]), []any{"latency"}) ||
		!slices.Equal(list(data["blind_spots"]), []any{"logs"}) ||
		record(data["requested_scope"])["environment"] != "prod" || record(data["scoped"])["environment"] != "prod" ||
		!slices.Equal(list(data["missing_metrics"]), []any{"error_rate"}) ||
		data["note"] != "告警对象在已观测的延迟指标中未见异常。" {
		t.Fatalf("rendered no-anomaly block lost its metric scope: %+v", data)
	}
}

func TestBlockJSONRejectsUnknownProperties(t *testing.T) {
	for _, raw := range []string{
		`{"header":{"title":"Report","unsafe":true},"blocks":[]}`,
		`{"header":{"title":"Report"},"blocks":[{"type":"chart","kind":"line","ref":"E1","pick":"series","formatter":"unsafe"}]}`,
		`{"header":{"title":"Report"},"blocks":[{"type":"waterfall","ref":"E1","pick":"spans","center":"x"}]}`,
	} {
		var doc Document
		if json.Unmarshal([]byte(raw), &doc) == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func assertIssue(t *testing.T, err error, code string) {
	t.Helper()
	var issue Issue
	if !errors.As(err, &issue) || issue.Code != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func TestAlertSignalChartWhenNoRangeQueryWasCited(t *testing.T) {
	const rule = `sum by (service, namespace) (rate(http_errors_total[5m])) / sum by (service, namespace) (rate(http_requests_total[5m])) > 0.05`
	scope := map[string]string{"service": "order", "namespace": "prod"}
	query, ok := AlertSignalQuery(rule, scope)
	if !ok {
		t.Fatal("a rule grouped by the alert's labels should pin to its firing group")
	}
	for range 20 {
		if again, _ := AlertSignalQuery(rule, scope); again != query {
			t.Fatalf("pinned query is not stable: %q vs %q", again, query)
		}
	}
	if !strings.Contains(query, `namespace="prod"`) || !strings.Contains(query, `service="order"`) || strings.Contains(query, "0.05") {
		t.Fatalf("query should be the scoped signal without the comparison: %q", query)
	}
	page := ReportPage{
		ReportRef: "report:1",
		Evidence:  []EvidenceRow{{Ref: "E1"}},
		Threshold: &IncidentThreshold{Value: 0.05, RuleExpr: rule, Scope: scope},
	}
	sources := map[string]Source{
		"report:1":              testSource("report", `{"metric_threshold":0.05}`),
		"E1":                    testSource("query_logql", `{"query":"{service=\"order\"}"}`),
		"prom:" + AlertChartRef: testSource("platform", fmt.Sprintf(`{"query":%q,"series":[{"samples":[[1000,0.01],[2000,0.08]]}]}`, query)),
	}
	snapshot, err := Resolve(FromReport(page, sources, "en", false), "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range snapshot.Blocks {
		if b.Type == "chart" {
			data := record(mustJSON(t, b.Data))
			if b.State != "ok" || len(list(data["series"])) == 0 || record(data["threshold"])["value"] != 0.05 {
				t.Fatalf("alert signal chart should carry the series and the alert threshold: %+v", b)
			}
			if text := str(record(data["highlight"])["text"]); !strings.HasPrefix(text, "Alert metric for context, not investigation evidence") {
				t.Fatalf("alert signal chart should say it is context, not evidence: %q", text)
			}
			return
		}
	}
	t.Fatal("no chart for the alert signal")
}

func TestAlertSignalQueryRejectsRulesThatCannotBePinned(t *testing.T) {
	for name, rule := range map[string]string{
		"no number":        `node_load1 > node_load5`,
		"bool comparison":  `node_load1 > bool 4`,
		"aggregated away":  `sum(rate(http_errors_total[5m])) > 1`,
		"not a comparison": `node_load1`,
		"unparseable":      `node_load1 >`,
		"empty":            ``,
	} {
		if q, ok := AlertSignalQuery(rule, map[string]string{"instance": "node-1"}); ok {
			t.Errorf("%s: expected no query, got %q", name, q)
		}
	}
	if q, ok := AlertSignalQuery(`4 < node_load1`, map[string]string{"instance": "node-1"}); !ok || q != `node_load1{instance="node-1"}` {
		t.Errorf("number on the left: got %q, %v", q, ok)
	}
}

func mustJSON(t *testing.T, v any) any {
	t.Helper()
	wire, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(wire, &out); err != nil {
		t.Fatal(err)
	}
	return out
}
