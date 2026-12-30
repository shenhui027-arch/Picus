package pages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/telemetry"
)

func TestChartDSLWhitelist(t *testing.T) {
	for _, extra := range []string{
		`"option":{"series":[]}`, `"xAxis":{}`, `"tooltip":{"formatter":"function(){}"}`,
		`"series":[{"by":"pod","formatter":"x"}]`, `"highlight":{"ids":["api"],"formatter":"x"}`,
		`"threshold_ref":{"ref":"E2","pick":"value","of":{"ref":"E3","pick":"value"}}`,
	} {
		t.Run(extra, func(t *testing.T) {
			raw := `{"header":{"title":"用量"},"blocks":[{"type":"chart","kind":"bar","ref":"E5","pick":"vector.topk",` + extra + `}]}`
			var d Document
			err := json.Unmarshal([]byte(raw), &d)
			if err == nil {
				_, err = Validate(d, "zh-CN")
			}
			if err == nil || !strings.Contains(err.Error(), "schema_invalid") {
				t.Fatalf("accepted %s: %v", extra, err)
			}
		})
	}
}

func TestChartDSLResolvesPromQLAndRegisteredTable(t *testing.T) {
	var d Document
	if err := json.Unmarshal([]byte(`{
		"header":{"title":"用量"},
		"blocks":[
			{"type":"chart","kind":"line","ref":"m42:E1","pick":"series","series":[{"by":"pod"}],"unit":"KiB"},
			{"type":"chart","kind":"bar","ref":"E2","pick":"rows","series":[{"by":"status"}],"stack":true},
			{"type":"chart","kind":"line","ref":"E2","pick":"rows","series":[{"by":"host"}]}
		]}`), &d); err != nil {
		t.Fatal(err)
	}
	src := map[string]Source{
		"m42:E1": {Kind: "query_promql", MinRole: "viewer", SourceType: "conversation", SourceID: 1,
			Result: json.RawMessage(`{"mode":"range","series":[{"labels":{"pod":"api"},"unit":"bytes","samples":[[1763956800000,2048],[1763956860000,null],[1763956920000,4096]]}]}`)},
		"E2": {Kind: "platform", MinRole: "viewer", Result: json.RawMessage(`{"rows":[
			{"label":"api","status":"fail","host":"h1","at":"2025-11-24T04:00:00Z","value":7,"unit":"count"},
			{"label":"api","status":"pass","host":"h1","at":"2025-11-24T04:01:00Z","value":3,"unit":"count"}]}`)},
	}
	out, err := Resolve(d, "zh-CN", src)
	if err != nil {
		t.Fatal(err)
	}
	wants := [][]string{
		{`"label":"api"`, `"points":[[1763956800000,2],[1763956860000,null],[1763956920000,4]]`, `"original_unit":"bytes"`},
		{`"stack":true`, `"series":"fail"`, `"series":"pass"`, `"value":7`},
		{`"label":"h1"`, `"points":[[1763956800000,7],[1763956860000,3]]`},
	}
	for i, block := range out.Blocks {
		wire, _ := json.Marshal(block.Data)
		for _, want := range wants[i] {
			if block.State != "ok" || !strings.Contains(string(wire), want) {
				t.Fatalf("block %d: want %s in %s (state=%s)", i, want, wire, block.State)
			}
		}
	}
	wire, _ := json.Marshal(out)
	if strings.Contains(string(wire), `"samples":[`) || !strings.Contains(string(wire), `"ref":"m42:E1"`) {
		t.Fatalf("snapshot did not freeze the projected result: %s", wire)
	}
}

func TestCoverPreservesComparisonRoles(t *testing.T) {
	for _, kind := range []string{"chart", "sparkline"} {
		t.Run(kind, func(t *testing.T) {
			roles := []string{"actual", "baseline", "previous"}
			var series []map[string]any
			for _, role := range roles {
				series = append(series, map[string]any{"role": role, "points": [][2]int{{1, 2}, {2, 4}}})
			}
			cover := makeCover([]ResolvedBlock{{Type: kind, State: "ok", Data: map[string]any{"kind": "line", "series": series}}}, "")
			var data struct{ Series []struct{ Role string } }
			if err := json.Unmarshal(cover[0].Data, &data); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, row := range data.Series {
				got = append(got, row.Role)
			}
			if !slices.Equal(got, roles) {
				t.Fatalf("cover roles = %q, want %q", got, roles)
			}
		})
	}
}

func TestCoverChecksLegacyStepBeforeThinning(t *testing.T) {
	var points [][2]int
	for i := 0; i <= 240; i++ {
		points = append(points, [2]int{1000 + i*15000, i})
	}
	row := map[string]any{"points": points, "step_ms": 15000}
	thumb, _, _ := thumbData(ResolvedBlock{Type: "chart", Data: map[string]any{"kind": "line", "series": []any{row}}})
	var data struct{ Series []telemetry.RangeSeries }
	if err := json.Unmarshal(thumb, &data); err != nil || len(data.Series) != 1 {
		t.Fatalf("thumbnail: %s (%v)", thumb, err)
	}
	got := data.Series[0]
	if len(got.Points) > 5 || got.StepMS != 15000 || got.Coverage == nil || got.Coverage.Gaps == nil || len(got.Coverage.Gaps) > 0 {
		t.Fatalf("thumbnail sampling manufactured gaps: %s", thumb)
	}
}

func TestReportChartCoverageStaysWithChart(t *testing.T) {
	const conclusion = "The checkout metric stayed flat."
	const annotation = "Checkout release"
	const start, middle, late, end = 1763956800000.0, 1763956860000.0, 1763956920000.0, 1763956980000.0
	doc := Document{Header: Header{Title: "Checkout report", Points: []string{conclusion}}, Blocks: []Block{{
		Type: "chart", Key: "signals", Kind: "line", Ref: "E1", Pick: "series",
		Highlight: json.RawMessage(`{"text":"Checkout release"}`),
	}}}
	sources := map[string]Source{"E1": testSource("query_promql", `{
		"mode":"range","window":{"start":1763956800000,"end":1763956980000},"step_seconds":60,
		"series":[
			{"label":"cart","samples":[[1763956800000,1],[1763956860000,2],[1763956920000,3],[1763956980000,4]]},
			{"label":"checkout","samples":[[1763956860000,0],[1763956920000,0]]},
			{"label":"currency","samples":[[1763956860000,1],[1763956920000,2]]}
		]}`)}
	snapshot, err := Resolve(doc, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	chart := record(snapshot.Blocks[0].Data)
	wantSummary := chartCoverageSummary{Observed: [2]float64{start, end}, Total: 3, Partial: 2}
	if chart["coverage"] != wantSummary || !slices.Equal(snapshot.Header.Points, []string{conclusion}) || len(snapshot.Header.Refs) != 0 {
		t.Fatalf("coverage should be summarized on the chart: %+v, %+v", chart, snapshot.Header)
	}
	series := chart["series"].([]map[string]any)
	for i, observed := range [][2]float64{{start, end}, {middle, late}, {middle, late}} {
		got := series[i]["coverage"].(telemetry.SeriesCoverage)
		if got.Queried != [2]float64{start, end} || got.Observed != observed || got.Partial != (i > 0) {
			t.Errorf("series %s coverage = %+v, want bounds %v", series[i]["label"], got, observed)
		}
	}
	if got := str(record(chart["highlight"])["text"]); got != annotation {
		t.Fatalf("annotation = %q, want %q", got, annotation)
	}

	// Older resolved versions froze the notice both as a conclusion point and as a chart caption.
	legacy := "Observed window cart 04:00:00–04:03:00 UTC · checkout 04:01:00–04:02:00 UTC"
	snapshot.Header.Points = append(snapshot.Header.Points, legacy)
	snapshot.Header.Refs = []string{"E1"}
	delete(chart, "coverage")
	record(chart["highlight"])["text"] = legacy + " · " + annotation
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var stored Snapshot
	if err := json.Unmarshal(encoded, &stored); err != nil {
		t.Fatal(err)
	}
	page := pageDetail{pageSummary: pageSummary{Language: "en"}}
	page.filterVersion(stored, []string{"E1"})
	shown := record(page.Snapshot.Blocks[0].Data)
	if shown["coverage"] != wantSummary || str(record(shown["highlight"])["text"]) != annotation ||
		!slices.Equal(page.Snapshot.Header.Points, []string{conclusion}) || len(stored.Header.Points) != 2 {
		t.Fatalf("legacy coverage projection: %+v, %+v", shown, page.Snapshot.Header)
	}
}

func TestReportChartKeepsPromQLGaps(t *testing.T) {
	const start = int64(1763956800000)
	at := func(minute int) int64 { return start + int64(minute)*60000 }
	for _, mode := range []string{"data_gaps", "explicit_null", "sampled_full"} {
		t.Run(mode, func(t *testing.T) {
			var rows []map[string]any
			for _, signal := range []struct {
				label, unit string
				value       float64
			}{
				{"P99", "ms", 230}, {"error rate", "ratio", 0},
			} {
				var samples [][2]any
				count := 31
				for i := range 31 {
					var value any = signal.value
					if i >= 10 && i < 20 && mode != "sampled_full" {
						if mode == "data_gaps" {
							count--
							continue
						}
						value = nil
					}
					if mode == "sampled_full" && i%3 != 0 {
						continue
					}
					samples = append(samples, [2]any{at(i), value})
				}
				row := map[string]any{"label": signal.label, "unit": signal.unit, "points": count, "samples": samples}
				if mode == "data_gaps" {
					row["data_gaps"] = []map[string]any{{
						"start": time.UnixMilli(at(10)).UTC().Format(time.RFC3339),
						"end":   time.UnixMilli(at(19)).UTC().Format(time.RFC3339),
					}}
				}
				rows = append(rows, row)
			}
			raw, err := json.Marshal(map[string]any{"mode": "range", "step_seconds": 60, "series": rows,
				"window": map[string]int64{"start": at(0), "end": at(30)}})
			if err != nil {
				t.Fatal(err)
			}
			doc := Document{Header: Header{Title: "Signals"}, Blocks: []Block{
				{Type: "chart", Kind: "line", Ref: "E1", Pick: "series", Limit: 4},
			}}
			snapshot, err := Resolve(doc, "en", map[string]Source{"E1": testSource("query_promql", string(raw))})
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(snapshot.Blocks[0].Data)
			if err != nil {
				t.Fatal(err)
			}
			var chart struct {
				Series []struct {
					Points   [][2]*float64            `json:"points"`
					Coverage telemetry.SeriesCoverage `json:"coverage"`
				} `json:"series"`
			}
			if err := json.Unmarshal(wire, &chart); err != nil || len(chart.Series) != 2 {
				t.Fatalf("chart = %s: %v", wire, err)
			}
			wantGap := mode != "sampled_full"
			for i, line := range chart.Series {
				if line.Coverage.Partial != wantGap || len(line.Points) > 4 || len(line.Points) < 2 {
					t.Fatalf("coverage or sample limit: %s", wire)
				}
				var gaps int
				for _, p := range line.Points {
					if p[1] == nil {
						gaps++
						if *p[0] < float64(at(10)) || *p[0] > float64(at(19)) {
							t.Fatalf("break outside the gap: %s", wire)
						}
					} else if want := []float64{230, 0}[i]; *p[1] != want {
						t.Fatalf("lost observation %g: %s", want, wire)
					}
				}
				first, last := line.Points[0], line.Points[len(line.Points)-1]
				if (gaps > 0) != wantGap || first[1] == nil || last[1] == nil ||
					*first[0] != float64(at(0)) || *last[0] != float64(at(30)) {
					t.Fatalf("incorrect break or endpoints: %s", wire)
				}
			}
		})
	}
}

func TestRangeCoverageThroughReportCoverAndExport(t *testing.T) {
	const start, end = 1790000000000, 1790003600000
	for _, tc := range []struct {
		name        string
		step, count int
		sampling    string
		wantGaps    [][2]float64
	}{
		{"sparse", 15, 2, "", [][2]float64{{start + 15000, end - 15000}}},
		{"continuous before sampling", 15, 241, "", [][2]float64{}},
		{"legacy unknown", 0, 2, "", nil},
		{"irregular", 0, 2, "irregular", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := map[string]any{"points": tc.count, "samples": [][2]int64{{start, 0}, {end, 1}}}
			// There is no expected evaluation in the final second. It must not
			// turn into an artificial null at the end of a continuous series.
			until := int64(end)
			if tc.count == 241 {
				until += 1000
			}
			data := map[string]any{"mode": "range", "series": []any{row}, "window": map[string]int64{"start": start, "end": until}}
			if tc.sampling != "" {
				row["sampling"] = tc.sampling
			}
			if tc.step > 0 {
				data["step_seconds"] = tc.step
			}
			doc := Document{Header: Header{Title: "Report"}, Blocks: []Block{{Type: "chart", Key: "trend", Kind: "line", Ref: "E1", Pick: "series"}}}
			src := testSource("query_promql", exportWire(t, data))
			before := string(src.Result)
			snap, err := Resolve(doc, "en", map[string]Source{"E1": src})
			if err != nil || len(snap.Blocks) != 1 {
				t.Fatalf("resolve: %v", err)
			}
			file := makeVersionExport(pageDetail{Snapshot: snap}, time.Now(), "")
			thumb, _, _ := thumbData(snap.Blocks[0])
			for view, raw := range map[string]any{"report": snap.Blocks[0].Data, "cover": thumb, "export": file.Snapshot.Blocks[0].Data} {
				var result struct{ Series []telemetry.RangeSeries }
				if json.Unmarshal([]byte(exportWire(t, raw)), &result) != nil || len(result.Series) != 1 {
					t.Fatalf("missing %s series: %s", view, exportWire(t, raw))
				}
				got := result.Series[0]
				var gaps [][2]float64
				if got.Coverage != nil {
					gaps = got.Coverage.Gaps
				}
				if got.StepMS != int64(tc.step)*1000 || got.Sampling != tc.sampling || len(got.Points) != 2 || got.Points[0][1] != 0.0 ||
					(gaps == nil) != (tc.wantGaps == nil) || !slices.Equal(gaps, tc.wantGaps) {
					t.Fatalf("wrong %s coverage: %s", view, exportWire(t, raw))
				}
				if view != "cover" && tc.step > 0 && (got.Coverage.Partial != (len(tc.wantGaps) > 0) || got.Coverage.Observed != [2]float64{start, end}) {
					t.Fatalf("wrong %s extent: %+v", view, got.Coverage)
				}
			}
			if before != string(src.Result) {
				t.Fatal("report changed the source points")
			}
		})
	}
}

func TestFrozenCoverageSurvivesSelectionAndWindowEdit(t *testing.T) {
	from, to := int64(16000), int64(61000)
	for _, gaps := range []string{"[]", "[[31000,46000],[76000,106000]]"} {
		var data map[string]any
		wire := `{"kind":"line","series":[{"step_ms":15000,"points":[[1000,0],[16000,1],[61000,2],[121000,3]],"coverage":{
			"observed":[1000,121000],"queried":[1000,121000],"partial":` + exportWire(t, gaps != "[]") + `,"gaps":` + gaps + `}}]}`
		if err := json.Unmarshal([]byte(wire), &data); err != nil {
			t.Fatal(err)
		}
		before := exportWire(t, data)
		block := ResolvedBlock{Key: "trend", Type: "chart", State: "ok", Data: data}
		selection, ok := (BlockSlice{Field: "series", Rows: []int{0}, From: &from, To: &to}).project(block)
		if !ok {
			t.Fatal("selection rejected")
		}
		snap := Snapshot{Blocks: []ResolvedBlock{block}}
		if err := ApplyBlockEdits(&snap, []BlockEdit{{Key: "trend", Window: &EditWindow{FromMS: &from, ToMS: &to}}}, "en"); err != nil {
			t.Fatal(err)
		}
		for _, view := range []any{selection, snap.Blocks[0].Data} {
			var got struct{ Series []telemetry.RangeSeries }
			if !exportDecode(view, &got) || len(got.Series) != 1 || got.Series[0].StepMS != 15000 || len(got.Series[0].Points) != 2 {
				t.Fatalf("invalid clipped series: %+v", view)
			}
			c := got.Series[0].Coverage
			want := [][2]float64{}
			if gaps != "[]" {
				want = append(want, [2]float64{31000, 46000})
			}
			if c == nil || c.Gaps == nil || !slices.Equal(c.Gaps, want) || c.Partial != (len(want) > 0) ||
				c.Queried != [2]float64{16000, 61000} || c.Observed != c.Queried {
				t.Fatalf("incorrect selection bounds or gaps: %+v", c)
			}
		}
		if exportWire(t, data) != before {
			t.Fatal("editing changed the original evidence")
		}
	}
}

func TestTemplateDraftUsesBoundSources(t *testing.T) {
	d, issues := DecodeDraft(json.RawMessage(`{"template_key":"service-error-spike","bindings":{
		"scope":"E1","error_rate":"m2:E17","qps":"E3","error_groups":"E4"}}`))
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	rangeResult := json.RawMessage(`{"mode":"range","series":[{"labels":{"pod":"api"},"last":7,"samples":[[1763956800000,7]]}]}`)
	src := map[string]Source{
		"E1":     {Kind: "platform", MinRole: "viewer", Result: json.RawMessage(`{"scope":"api"}`)},
		"m2:E17": {Kind: "query_promql", MinRole: "viewer", Result: rangeResult},
		"E3":     {Kind: "query_promql", MinRole: "viewer", Result: rangeResult},
		"E4":     {Kind: "query_promql", MinRole: "viewer", Result: json.RawMessage(`{"mode":"instant","items":[{"value":7}]}`)},
	}
	_, doc, dropped, _, issues := ExpandDraft(d, src, false)
	if len(issues) != 0 || len(doc.Blocks) != 5 || !slices.Contains(dropped, "trace") ||
		slices.ContainsFunc(doc.Blocks, func(b Block) bool { return b.Type == "callout" }) {
		t.Fatalf("bad layout: blocks=%+v, dropped=%v, issues=%v", doc.Blocks, dropped, issues)
	}
	snapshot, err := Resolve(doc, "zh-CN", src)
	if err != nil {
		t.Fatal(err)
	}
	for key, ref := range map[string]string{"error_rate": "m2:E17", "error_groups": "E4", "qps": "E3"} {
		if !slices.ContainsFunc(snapshot.Blocks, func(b ResolvedBlock) bool {
			return b.Key == key && b.Type == "chart" && b.State == "ok" && slices.Contains(b.Refs, ref)
		}) {
			t.Errorf("bound chart %s from %s was not resolved: %+v", key, ref, snapshot.Blocks)
		}
	}
}

func TestLogStatsSamplingKeepsOnlyMissingBuckets(t *testing.T) {
	const start, step = 1790000000000, 15000
	for _, missing := range []bool{false, true} {
		var buckets []any
		for i := 1; i <= 10; i++ {
			if missing && i == 5 {
				continue
			}
			buckets = append(buckets, map[string]any{"time": start + i*step, "counts": map[string]int{"error": i}})
		}
		data := map[string]any{"window": map[string]int{"start": start, "end": start + 10*step},
			"timeline": map[string]any{"step_seconds": 15, "points": buckets}}
		doc := Document{Header: Header{Title: "Logs"}, Blocks: []Block{{Type: "chart", Kind: "line", Ref: "E1", Pick: "series", Limit: 4}}}
		snap, err := Resolve(doc, "en", map[string]Source{"E1": testSource("log_stats", exportWire(t, data))})
		if err != nil || len(snap.Blocks) != 1 {
			t.Fatalf("log trend: %v", err)
		}
		exported := makeVersionExport(pageDetail{Snapshot: snap}, time.Now(), "")
		for _, view := range []any{snap.Blocks[0].Data, exported.Snapshot.Blocks[0].Data} {
			var chart struct{ Series []telemetry.RangeSeries }
			if err := json.Unmarshal([]byte(exportWire(t, view)), &chart); err != nil || len(chart.Series) != 1 {
				t.Fatalf("invalid log series: %v", err)
			}
			row := chart.Series[0]
			c := row.Coverage
			want := [][2]float64{}
			if missing {
				want = append(want, [2]float64{start + 5*step, start + 5*step})
			}
			if row.StepMS != step || len(row.Points) != 4 || row.Points[1][1] != 2.0 || row.Points[2][1] != 9.0 ||
				c == nil || c.Gaps == nil || c.Partial != missing || !slices.Equal(c.Gaps, want) ||
				c.Queried != [2]float64{start, start + 10*step} || c.Observed != [2]float64{start + step, start + 10*step} {
				t.Fatalf("missing=%v: coverage=%+v points=%v", missing, c, row.Points)
			}
		}
	}
}

func TestPartialLogStatisticsPreserveFindingsWithoutExactAggregates(t *testing.T) {
	for _, flag := range []string{`"partial":true`, `"coverage":{"complete":false}`, `"status":"partial"`} {
		source := testSource("log_stats", `{`+flag+`,"total":3,"levels":[{"level":"error","count":2}],"timeline":{"points":[{"time":"2026-11-24T08:00:00Z","counts":{"error":2}}]}}`)
		source.State, source.Summary = "abnormal", "Errors observed in a partial scan"
		sources := map[string]Source{"E1": source}
		field, err := newResolver(sources).field("stats", Field{Ref: "E1", Pick: "count"})
		if err != nil || field.State != "missing" || field.Value != nil {
			t.Errorf("partial log count shown as exact: %+v, %v", field, err)
		}
		doc := Document{Header: Header{Title: "Log review"}, Blocks: []Block{
			{Type: "chart", Key: "trend", Kind: "line", Ref: "E1", Pick: "series"},
			{Type: "ranking", Key: "levels", Ref: "E1", Pick: "levels", Limit: 5},
			{Type: "evidence", Key: "observations", EvidenceRows: []EvidenceRow{{Ref: "E1"}}},
		}}
		snapshot, err := Resolve(doc, "en", sources)
		if err != nil {
			t.Fatal(err)
		}
		for _, block := range snapshot.Blocks {
			if block.Type == "evidence" {
				row := block.Data.(map[string]any)["rows"].([]map[string]any)[0]
				if row["summary"] != source.Summary || row["state"] != "abnormal" {
					t.Errorf("lost observed signal: %+v", row)
				}
			} else if block.State != "missing" {
				t.Errorf("partial %s passed as complete: %+v", flag, block)
			}
		}
	}
}

func TestReportVisualMetadata(t *testing.T) {
	sources := map[string]Source{
		"E1": testSource("log_stats", `{"timeline":{"points":[{"time":"2026-11-24T08:00:00Z","counts":{"error":2,"info":8,"warn":1}},{"time":"2026-11-24T08:05:00Z","counts":{"error":3,"info":12,"warn":1}}]}}`),
		"E2": testSource("brief_host_disk", `{"categories":[{"label":"host-a","value":23,"unit":"%"}]}`),
		"E3": testSource("brief_host_disk", `{"categories":[{"label":"host-a","value":123,"unit":"%"}]}`),
	}
	daily, _ := Template("daily-health-brief")
	slot, _ := templateSlot(daily, "waterline")
	disk := sources["E2"]
	disk.Ref = "E2"
	if pick, ok := draftPick(daily, slot, disk, newResolver(sources), nil); !ok || pick != "categories" {
		t.Fatalf("daily brief lost its disk categories: %q", pick)
	}
	doc := Document{Header: Header{Title: "Service review"}, Blocks: []Block{
		{Type: "chart", Key: "trend", TitleKey: "pages.panels.metricTrend", Kind: "line", Ref: "E1", Pick: "series", ChartStats: true},
		{Type: "chart", Key: "waterline", Kind: "bar", Ref: "E2", Pick: "categories", Unit: "%"},
		{Type: "chart", Key: "forecast", Kind: "bar", Ref: "E3", Pick: "categories", Unit: "%"},
	}}
	snapshot, err := Resolve(doc, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	blocks := make(map[string]ResolvedBlock)
	for _, b := range snapshot.Blocks {
		blocks[b.Key] = b
	}
	trend := blocks["trend"]
	series := trend.Data.(map[string]any)["series"].([]map[string]any)
	for i, want := range []struct{ semantic, polarity string }{{"error", "lower_better"}, {"info", "neutral"}, {"warn", "lower_better"}} {
		if series[i]["semantic"] != want.semantic {
			t.Errorf("series %d = %+v", i, series[i])
		}
		items := snapshot.Blocks[i].Data.(map[string]any)["items"].([]ResolvedField)
		if len(items) != 3 || items[1].LabelKey != "pages.metrics.peak" || items[1].Polarity != want.polarity {
			t.Errorf("KPI = %+v", items)
		}
	}
	waterline := blocks["waterline"].Data.(map[string]any)
	forecast := blocks["forecast"].Data.(map[string]any)
	if trend.Title != "" || trend.TitleKey != "pages.panels.metricTrend" || waterline["scale"] != "percent_fixed" ||
		len(waterline["thresholds"].([]map[string]any)) != 2 || forecast["scale"] != nil {
		t.Fatalf("inconsistent visual metadata: trend=%+v waterline=%+v forecast=%+v", trend, waterline, forecast)
	}
}
