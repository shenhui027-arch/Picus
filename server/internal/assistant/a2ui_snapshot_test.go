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
	raw, err := m.snapshotUI(t.Context(), auth.User{Role: "viewer"}, checkedUI(t, args))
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
			raw, err := m.snapshotUI(t.Context(), tc.user, checkedUI(t, tc.args))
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
	raw, err := m.snapshotUI(t.Context(), auth.User{Role: "viewer"}, checkedUI(t, static))
	if err != nil || raw != nil {
		t.Fatalf("static = %s, error=%v", raw, err)
	}
}

func TestNoQueryForEmptyTemplate(t *testing.T) {
	args := checkedUI(t, `{"components":[{"id":"root","component":"List","children":{"componentId":"p","path":"/rows"}},{"id":"p","component":"Chart","kind":"line","query":"up"}],"data":{"rows":[]}}`)
	if data, err := (&Module{}).snapshotUI(t.Context(), auth.User{}, args); err != nil || data != nil {
		t.Fatalf("empty template queried: %s %v", data, err)
	}
}
