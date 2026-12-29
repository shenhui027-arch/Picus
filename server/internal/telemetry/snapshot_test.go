package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/config"
)

func TestSnapshotAndRangeKeepRawEvaluationCoverage(t *testing.T) {
	const start, end = 1790000000, 1790003600
	var full [][2]any
	for at := start; at <= end; at += 15 {
		full = append(full, [2]any{at, "0"})
	}
	values := [][][2]any{
		{{start, "0"}, {end, "7"}},
		full,
		{{start + 15, "1"}, {start + 30, "NaN"}, {start + 45, "0"}},
	}
	var rows []any
	for i, points := range values {
		rows = append(rows, map[string]any{"metric": map[string]string{"id": fmt.Sprint(i)}, "values": points})
	}
	body, _ := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": rows}})
	prom := newFakePrometheus(http.StatusOK, string(body))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	read, err := m.SnapshotReader(userForTest)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := read(t.Context(), "up", start, end, len(rows))
	if err != nil {
		t.Fatal(err)
	}
	var live struct{ Items []RangeSeries }
	rec := call(m.metricQueryRange, "/?query=up"+rangeQuery)
	if err := json.Unmarshal(rec.Body.Bytes(), &live); err != nil || len(frozen) != len(rows) || len(live.Items) != len(rows) {
		t.Fatalf("range: %v, live=%d frozen=%d", err, len(live.Items), len(frozen))
	}
	window := [2]float64{start * 1000, end * 1000}
	want := []SeriesCoverage{
		{Queried: window, Observed: window, Partial: true, Gaps: [][2]float64{{(start + 15) * 1000, (end - 15) * 1000}}},
		{Queried: window, Observed: window, Gaps: [][2]float64{}},
		{Queried: window, Observed: [2]float64{(start + 15) * 1000, (start + 45) * 1000}, Partial: true,
			Gaps: [][2]float64{{start * 1000, start * 1000}, {(start + 30) * 1000, (start + 30) * 1000}, {(start + 60) * 1000, end * 1000}}},
	}
	for _, series := range [][]RangeSeries{frozen, live.Items} {
		for i, row := range series {
			if row.StepMS != 15000 || !reflect.DeepEqual(row.Coverage, &want[i]) || len(row.Points) != len(values[i]) {
				t.Fatalf("series %d: step=%d, coverage=%+v, samples=%d", i, row.StepMS, row.Coverage, len(row.Points))
			}
		}
		if series[0].Points[0][1] != 0.0 || series[2].Points[1][1] != nil {
			t.Fatal("zero or explicit null was rewritten")
		}
	}
}

func TestSnapshotReaderPinsSourceAndRejectsEchoedCredentials(t *testing.T) {
	const marker = "synthetic-source-marker"
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+marker {
			t.Error("missing test authentication")
		}
		label := "node-1"
		if r.FormValue("query") == "echo" {
			label = marker
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"instance":%q},"values":[[1790000000,"0"]]}]}}`, label)
	}))
	defer prom.Close()
	sources := fixedSources{"Prometheus": {Name: "Prometheus", URL: prom.URL, AuthHeader: "Bearer " + marker}}
	m := newModule("", "", "")
	m.UseSources(sources)
	user := auth.User{Role: "viewer"}
	read, err := m.SnapshotReader(user)
	if err != nil {
		t.Fatal(err)
	}
	sources["Prometheus"] = config.Component{}
	if _, err := m.SnapshotReader(user); err == nil {
		t.Fatal("new presentation reused a disabled source")
	}
	if rows, err := read(t.Context(), "up", 1790000000, 1790003600, 1); err != nil || len(rows) != 1 {
		t.Fatalf("pinned source: %v, rows=%d", err, len(rows))
	}
	if rows, err := read(t.Context(), "echo", 1790000000, 1790003600, 1); err == nil ||
		rows != nil || strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), prom.URL) {
		t.Fatal("source credential echo was not rejected safely")
	}
}
