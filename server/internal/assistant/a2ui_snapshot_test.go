package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/pages"
	"picus/internal/telemetry"
)

func checkedUI(t *testing.T, raw string) showUIArgs {
	t.Helper()
	args, issues := checkShowUI(json.RawMessage(raw))
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	return args
}

func TestSnapshotUIFreezesOneWindowAndReusesQueries(t *testing.T) {
	var calls atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		start, _ := strconv.ParseInt(r.FormValue("start"), 10, 64)
		end, _ := strconv.ParseInt(r.FormValue("end"), 10, 64)
		step, _ := strconv.ParseFloat(r.FormValue("step"), 64)
		if r.URL.Path != "/api/v1/query_range" || r.FormValue("query") != "rate(x[60s])" ||
			(end-start != 3600 && end-start != 900) || step != 15 {
			t.Errorf("unexpected query: %v", r.Form)
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"instance":"node-1"},"values":[[%d,"0"],[%d,"NaN"],[%d,"12.5"]]}]}}`, start, start+15, end)
	}))
	defer prom.Close()
	m := &Module{}
	m.UseMetrics(telemetry.New(config.Config{Components: []config.Component{{Name: "Prometheus", URL: prom.URL, Label: prom.URL}}}, nil))
	const args = `{"components":[
		{"id":"root","component":"Column","children":["line","spark","rank"]},
		{"id":"line","component":"Chart","kind":"line","query":" rate(x[$__rate_interval]) "},
		{"id":"spark","component":"Sparkline","query":"rate(x[$__rate_interval])","range":"1h"},
		{"id":"rank","component":"BarList","query":"rate(x[$__rate_interval])","range":"15m"}],
		"data":{"note":"keep"}}`
	before := time.Now().Unix()
	raw, _, err := (&showing{module: m}).snapshotUI(t.Context(), auth.User{Role: "viewer"}, checkedUI(t, args))
	if err != nil {
		t.Fatal(err)
	}
	var got uiPresentation
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	snapshots := got.Snapshots
	line, spark, rank := snapshots["line"], snapshots["spark"], snapshots["rank"]
	if calls.Load() != 2 || got.Version != 1 || len(snapshots) != 3 ||
		strings.Contains(string(raw), prom.URL) ||
		line.End < before || line.End > time.Now().Unix() || line.End-line.Start != 3600 ||
		line.End != rank.End || rank.End-rank.Start != 900 || !reflect.DeepEqual(line, spark) ||
		line.Query != "rate(x[$__rate_interval])" || line.Source != "Prometheus" || len(line.Items) != 1 ||
		line.Items[0].Labels["instance"] != "node-1" || !reflect.DeepEqual(line.Items[0].Points, [][2]any{
		{float64(line.Start * 1000), 0.0}, {float64((line.Start + 15) * 1000), nil}, {float64(line.End * 1000), 12.5},
	}) {
		t.Fatalf("calls=%d, unexpected snapshot: %s", calls.Load(), raw)
	}
}

func TestSnapshotReplayAndFrozenChartKeepEvaluationGaps(t *testing.T) {
	const start, end = int64(1790000000), int64(1790003600)
	from, to := start*1000, end*1000
	bounds := [2]float64{float64(from), float64(to)}
	args := json.RawMessage(`{"components":[{"id":"root","component":"Chart","kind":"line","query":"up","range":"1h"}]}`)
	for _, mode := range []string{"periodic", "legacy", "irregular"} {
		item := telemetry.RangeSeries{Labels: map[string]string{}, Points: [][2]any{{from, 0.0}, {to, 1.0}}}
		switch mode {
		case "periodic":
			item.StepMS = 15000
			item.Coverage = &telemetry.SeriesCoverage{Queried: bounds, Observed: bounds, Partial: true,
				Gaps: [][2]float64{{float64(from + 15000), float64(to - 15000)}}}
		case "irregular":
			item.Sampling = "irregular"
		}
		wire, _ := json.Marshal(uiPresentation{Version: 1, Snapshots: map[string]uiSnapshot{"root": {
			Start: start, End: end, Source: "Prometheus", Query: "up", Items: []telemetry.RangeSeries{item},
		}}})
		before := string(wire)
		step := agent.Step{ID: 7, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, Arguments: args, Presentation: wire}
		var replay struct{ Presentation uiPresentation }
		if err := json.Unmarshal(publicStep(step).Arguments, &replay); err != nil || len(replay.Presentation.Snapshots["root"].Items) != 1 {
			t.Fatalf("replay: %v", err)
		}
		panels := finalUIPanels([]agent.Step{step})
		selection := uiSelection{MessageID: 1, StepID: 7, ComponentID: "root", Kind: "chart", FromMS: &from, ToMS: &to}
		selected, err := selection.resolve(panels)
		if err != nil {
			t.Fatal(err)
		}
		panels[0].prepareReport()
		doc := pages.Document{Header: pages.Header{Title: "Report"}}
		sources := map[string]pages.Source{}
		if issue := (pageRefs{user: auth.User{Role: "viewer"}, panels: panels}).appendFigures(&doc, sources); issue != nil {
			t.Fatal(issue)
		}
		resolved, err := pages.Resolve(doc, "en", sources)
		if err != nil || len(resolved.Blocks) != 1 || len(resolved.Sources) != 1 || resolved.Sources[0].Meta.StepSeconds != int(item.StepMS/1000) {
			t.Fatalf("frozen chart: %v %+v", err, resolved)
		}
		chart, _ := json.Marshal(resolved.Blocks[0].Data)
		for _, raw := range []json.RawMessage{selected, chart} {
			var data struct{ Series []telemetry.RangeSeries }
			if err := json.Unmarshal(raw, &data); err != nil || len(data.Series) != 1 {
				t.Fatalf("lost chart: %s (%v)", raw, err)
			}
			row := data.Series[0]
			if row.Sampling != item.Sampling || row.StepMS != item.StepMS || !reflect.DeepEqual(row.Coverage, item.Coverage) ||
				!reflect.DeepEqual(row.Points, replay.Presentation.Snapshots["root"].Items[0].Points) || len(row.Points) != 2 {
				t.Fatalf("%s altered evidence: %s", mode, raw)
			}
		}
		if string(step.Presentation) != before || !reflect.DeepEqual(replay.Presentation.Snapshots["root"].Items[0].Coverage, item.Coverage) {
			t.Fatal("replay changed the frozen evidence")
		}
	}
}

func TestSnapshotUIRejectsIncompleteOrSensitiveResults(t *testing.T) {
	const single = `{"components":[{"id":"root","component":"Chart","kind":"line","query":"up"}]}`
	const mixed = `{"components":[{"id":"root","component":"Column","children":["line","one"]},
		{"id":"line","component":"Chart","kind":"line","query":"up"},
		{"id":"one","component":"Sparkline","query":"up"}]}`
	const valid = `{"metric":{},"values":[[END,"1"]]}`
	const marker = "private-test-marker"
	viewer := auth.User{Role: "viewer"}
	for _, tc := range []struct {
		name, args, rows string
		user             auth.User
		requests         int32
	}{
		{"negative pie", strings.Replace(single, "line", "pie", 1), strings.Replace(valid, `"1"`, `"-1"`, 1), viewer, 1},
		{"zero donut", strings.Replace(single, "line", "donut", 1), strings.Replace(valid, `"1"`, `"0"`, 1), viewer, 1},
		{"stale bar", strings.Replace(single, "line", "bar", 1), strings.Replace(valid, "END", "START", 1), viewer, 1},
		{"missing gauge endpoint", strings.Replace(single, "line", "gauge", 1), `{"metric":{},"values":[[START,"99"],[END,"NaN"]]}`, viewer, 1},
		{"duplicate line", single, valid + "," + valid, viewer, 1},
		{"duplicate labels", strings.Replace(single, "line", "bar", 1), valid + "," + valid, viewer, 1},
		{"role", single, valid, auth.User{}, 0},
		{"password change", single, valid, auth.User{Role: "admin", MustChangePassword: true}, 0},
		{"sensitive query", strings.Replace(single, "up", `up{password=\"private-test-marker\"}`, 1), valid, viewer, 0},
		{"empty", single, "", viewer, 1},
		{"all missing", single, `{"metric":{},"values":[[END,"+Inf"]]}`, viewer, 1},
		{"outside window", single, `{"metric":{},"values":[[1,"1"]]}`, viewer, 1},
		{"unordered", single, `{"metric":{},"values":[[END,"1"],[END,"2"]]}`, viewer, 1},
		{"too many series", single, strings.Repeat(valid+",", a2uiMaxSeries) + valid, viewer, 1},
		{"cache must honor single series", mixed, valid + "," + valid, viewer, 1},
		{"credentials", single, `{"metric":{"password":"private-test-marker"},"values":[[END,"1"]]}`, viewer, 1},
		{"oversized", single, `{"metric":{"x":"` + strings.Repeat("a", a2uiMaxSnapshotBytes) + `"},"values":[[END,"1"]]}`, viewer, 1},
		{"upstream error", single, valid, viewer, 1},
		{"partial", single, valid, viewer, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.name == "upstream error" {
					http.Error(w, marker, http.StatusInternalServerError)
					return
				}
				warnings := ""
				if tc.name == "partial" {
					warnings = `"warnings":["private-test-marker"],`
				}
				fmt.Fprintf(w, `{"status":"success",%s"data":{"resultType":"matrix","result":[%s]}}`,
					warnings, strings.NewReplacer("END", r.FormValue("end"), "START", r.FormValue("start")).Replace(tc.rows))
			}))
			defer prom.Close()
			m := &Module{}
			m.UseMetrics(telemetry.New(config.Config{Components: []config.Component{{Name: "Prometheus", URL: prom.URL}}}, nil))
			raw, _, err := (&showing{module: m}).snapshotUI(t.Context(), tc.user, checkedUI(t, tc.args))
			var userErr *agent.UserError
			if calls.Load() != tc.requests || raw != nil || !errors.As(err, &userErr) ||
				strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), prom.URL) {
				t.Fatalf("calls=%d, payload bytes=%d, error=%v", calls.Load(), len(raw), err)
			}
		})
	}
}

func TestSnapshotUIStaticNeedsNoSource(t *testing.T) {
	const static = `{"components":[{"id":"root","component":"Chart","kind":"gauge","value":0}]}`
	m := &Module{}
	raw, _, err := (&showing{module: m}).snapshotUI(t.Context(), auth.User{Role: "viewer"}, checkedUI(t, static))
	if err != nil || raw != nil {
		t.Fatalf("static = %s, error=%v", raw, err)
	}
}

func TestNoQueryForEmptyTemplate(t *testing.T) {
	args := checkedUI(t, `{"components":[{"id":"root","component":"List","children":{"componentId":"p","path":"/rows"}},{"id":"p","component":"Chart","kind":"line","query":"up"}],"data":{"rows":[]}}`)
	if data, _, err := (&showing{module: &Module{}}).snapshotUI(t.Context(), auth.User{}, args); err != nil || data != nil {
		t.Fatalf("empty template queried: %s %v", data, err)
	}
}

func TestShowUITurnFreezesEvidenceAndIsolatesMissingFigures(t *testing.T) {
	var calls atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.FormValue("query") == "missing" {
			http.Error(w, "private-upstream-body", http.StatusBadGateway)
			return
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"instance":"node"},"values":[[%s,"%d"]]}]}}`, r.FormValue("end"), n)
	}))
	defer prom.Close()
	m := &Module{}
	m.UseMetrics(telemetry.New(config.Config{Components: []config.Component{{Name: "Prometheus", URL: prom.URL}}}, nil))
	s := &showing{module: m}
	user := auth.User{ID: 4, Role: "viewer"}
	run := func(raw string) (agent.ToolResult, error) {
		return s.tool().RunWithSteps(t.Context(), user, json.RawMessage(raw), nil)
	}
	const single = `{"components":[{"id":"root","component":"Chart","kind":"line","query":"up","unit":"milliseconds"}]}`
	first, err := run(single)
	if err != nil {
		t.Fatal(err)
	}
	var original uiPresentation
	if err := json.Unmarshal(first.Presentation, &original); err != nil {
		t.Fatal(err)
	}
	user.MustChangePassword = true
	if _, err := run(single); err == nil {
		t.Fatal("reused cached query after permission change")
	}
	user.MustChangePassword = false
	if _, err := run(strings.Replace(single, "milliseconds", "s", 1)); err == nil {
		t.Fatal("published conflicting units")
	}
	const mixed = `{"components":[
		{"id":"root","component":"Column","children":["good","bad","unit","zero","short","heat"]},
		{"id":"good","component":"Chart","kind":"area","query":" up ","range":"1h","unit":"ms"},
		{"id":"bad","component":"Sparkline","query":"missing"},
		{"id":"unit","component":"BarList","query":"up","unit":"s"},
		{"id":"zero","component":"BarList","query":"missing"},
		{"id":"short","component":"BarList","query":"up","range":"15m"},
		{"id":"heat","component":"Chart","kind":"heatmap","query":"up"}]}`
	if _, err := run(strings.Replace(mixed, "missing", `up{password=\"private-test-marker\"}`, 1)); err == nil {
		t.Fatal("published sensitive partial panel")
	}
	res, err := run(mixed)
	if err != nil {
		t.Fatal(err)
	}
	var got uiPresentation
	if err := json.Unmarshal(res.Presentation, &got); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 || !reflect.DeepEqual(original.Snapshots["root"], got.Snapshots["good"]) ||
		got.Snapshots["short"].End != got.Snapshots["good"].End ||
		len(got.Snapshots) != 3 || got.Snapshots["heat"].BucketReduce != "last" || !reflect.DeepEqual(got.Failures, map[string]string{"bad": "query_failed", "zero": "query_failed", "unit": "unit_conflict"}) ||
		strings.Contains(string(res.Presentation)+res.Content, "private-") || !strings.Contains(res.Content, "components[3] (unit_conflict)") || s.shown != 2 {
		t.Fatalf("unexpected partial panel, calls=%d, shown=%d: %s", calls.Load(), s.shown, res.Presentation)
	}
	step := agent.Step{ID: 9, Name: showUITool, Kind: agent.StepTool, Status: agent.StepOK, Arguments: json.RawMessage(mixed), Presentation: res.Presentation}
	if !strings.Contains(string(publicStep(step).Arguments), `"bad":"query_failed"`) {
		t.Fatal("lost failure status in stream")
	}
	panels := finalUIPanels([]agent.Step{step})
	end := got.Snapshots["good"].End * 1000
	q := uiSelection{MessageID: 7, StepID: 9, ComponentID: "bad", Kind: "chart", FromMS: &end, ToMS: &end}
	if _, err := q.resolve(panels); !errors.Is(err, errSelectionInvalid) {
		t.Fatal("selected a missing series")
	}
	q.ComponentID = "good"
	if _, err := q.resolve(panels); err != nil {
		t.Fatal(err)
	}
	panels[0].prepareReport()
	var doc pages.Document
	if issue := (pageRefs{panels: panels}).appendFigures(&doc, map[string]pages.Source{}); issue == nil || len(doc.Blocks) != 0 {
		t.Fatal("published incomplete report")
	}
	s = &showing{module: m}
	if _, err := run(single); err != nil || calls.Load() != 4 {
		t.Fatalf("cache crossed replies: %v, calls=%d", err, calls.Load())
	}
}

func TestFrozenHeatPreservesReductionPolicy(t *testing.T) {
	snap := uiSnapshot{Items: []telemetry.RangeSeries{{Labels: map[string]string{"job": "api"}, Points: [][2]any{
		{1000.0, 15.0}, {2000.0, 5.0}, {3000.0, nil}, {60000.0, nil}, {120000.0, 0.0},
	}}}}
	for policy, want := range map[string]float64{"": 10, "last": 5} {
		snap.BucketReduce = policy
		got := frozenHeat(snap, "{{job}}")
		if len(got) != 2 || got[0]["value"] != want || got[1]["x"] != 120000.0 || got[1]["value"] != 0.0 {
			t.Fatalf("policy %q: %v", policy, got)
		}
	}
}
