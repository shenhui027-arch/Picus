package rcaeval

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/api"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
)

// t0 of the hand-made store: samples every 15 s from here.
const fixT0 = int64(1790000000000)

func fixSeries(name string, vals []float64, kv ...string) *series {
	ts := make([]int64, len(vals))
	for i := range ts {
		ts[i] = fixT0 + int64(i)*15000
	}
	return &series{labels: newLabels(append([]string{"__name__", name}, kv...)...), ts: ts, vals: vals}
}

func fixStore() *store {
	st := newStore()
	// A counter that restarts (an instance restart) after its fourth sample.
	st.add(fixSeries("req_total", []float64{0, 10, 20, 30, 5, 15, 25, 35, 45}, "svc", "a", "code", "500"))
	st.add(fixSeries("req_total", []float64{100, 110, 120, 130, 140, 150, 160, 170, 180}, "svc", "a", "code", "200"))
	st.add(fixSeries("req_total", []float64{0, 30, 60, 90, 120, 150, 180, 210, 240}, "svc", "b", "code", "200"))
	// A histogram: at the last sample 10 below 0.1, 20 more below 0.2, 10 more below 0.4, none above.
	for _, b := range []struct {
		le   string
		last float64
	}{{"0.1", 10}, {"0.2", 30}, {"0.4", 40}, {"+Inf", 40}} {
		vals := make([]float64, 9)
		for i := range vals {
			vals[i] = b.last * float64(i) / 8
		}
		st.add(fixSeries("lat_bucket", vals, "svc", "a", "le", b.le))
	}
	st.add(fixSeries("temp", []float64{1, 5, 3, 9, 2, 2, 7, 4, 6}, "svc", "a"))
	st.add(fixSeries("temp", []float64{-3, -3, -3, -3, -3, -3, -3, -3, -3}, "svc", "b"))
	return st
}

type promResult struct {
	labels map[string]string
	value  float64
}

func instantQuery(t *testing.T, st *store, q string, atIndex int) ([]promResult, error) {
	t.Helper()
	expr, err := parsePromQL(q)
	if err != nil {
		return nil, err
	}
	v, err := newEvaluator(st).eval(expr, fixT0+int64(atIndex)*15000)
	if err != nil {
		return nil, err
	}
	switch x := v.(type) {
	case float64:
		return []promResult{{map[string]string{}, x}}, nil
	case vec:
		var out []promResult
		for _, s := range sortVec(x) {
			out = append(out, promResult{s.lbls.toMap(), s.v})
		}
		return out, nil
	}
	return nil, nil
}

func near(a, b float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.IsNaN(a) && math.IsNaN(b)
	}
	return math.Abs(a-b) < 1e-9*math.Max(1, math.Abs(b))
}

func TestPromQLEvaluator(t *testing.T) {
	st := fixStore()
	cases := []struct {
		name  string
		query string
		at    int
		want  map[string]float64 // label set rendered as k=v,k=v -> value
	}{
		// increase over 2 minutes covers samples 0..8 (left-open window keeps 1..8): 10..45 with a
		// reset after 30: (30-10) + 5 + (45-5) = 65 over 105 s, extrapolated to 120 s.
		{"increase handles a reset", `increase(req_total{svc="a",code="500"}[2m])`, 8, map[string]float64{"code=500,svc=a": 65 * 120.0 / 105}},
		{"rate is increase per second", `rate(req_total{svc="a",code="500"}[2m])`, 8, map[string]float64{"code=500,svc=a": 65 * 120.0 / 105 / 120}},
		{"rate without a reset", `rate(req_total{svc="b"}[1m])`, 8, map[string]float64{"code=200,svc=b": 2}},
		{"irate after a reset", `irate(req_total{svc="a",code="500"}[1m])`, 4, map[string]float64{"code=500,svc=a": 5.0 / 15}},
		// The grid sits on absolute multiples of the step, as in Prometheus: fixT0 is not one, so the
		// last grid point before sample 8 sees sample 7.
		{"subquery: newest sample time over the last minute", `max_over_time(timestamp(temp{svc="a"})[1m:15s])`, 8, map[string]float64{"svc=a": float64(fixT0)/1000 + 105}},
		{"delta of a gauge", `delta(temp{svc="a"}[1m])`, 8, map[string]float64{"svc=a": (6 - 2) * 60.0 / 45}},
		{"sum by", `sum by (svc) (rate(req_total[1m]))`, 8, map[string]float64{"svc=a": 2/3.0 + 2/3.0, "svc=b": 2}},
		{"sum by written after", `sum(rate(req_total[1m])) by (svc)`, 8, map[string]float64{"svc=a": 4 / 3.0, "svc=b": 2}},
		{"sum without", `sum without (code) (req_total)`, 8, map[string]float64{"svc=a": 225, "svc=b": 240}},
		{"count and group", `count(req_total)`, 8, map[string]float64{"": 3}},
		{"group", `group by (svc) (req_total)`, 8, map[string]float64{"svc=a": 1, "svc=b": 1}},
		{"max and min", `max(temp) - min(temp)`, 3, map[string]float64{"": 12}},
		{"avg", `avg(temp)`, 3, map[string]float64{"": 3}},
		{"topk", `topk(1, req_total)`, 8, map[string]float64{"__name__=req_total,code=200,svc=b": 240}},
		{"bottomk", `bottomk(1, req_total)`, 8, map[string]float64{"__name__=req_total,code=500,svc=a": 45}},
		{"quantile interpolates inside the bucket", `histogram_quantile(0.5, lat_bucket)`, 8, map[string]float64{"svc=a": 0.15}},
		{"quantile near the top", `histogram_quantile(0.99, lat_bucket)`, 8, map[string]float64{"svc=a": 0.2 + 0.2*(39.6-30)/10}},
		{"quantile of rates", `histogram_quantile(0.25, sum by (le) (rate(lat_bucket[1m])))`, 8, map[string]float64{"": 0.1}},
		{"quantile without traffic is NaN", `histogram_quantile(0.5, lat_bucket)`, 0, map[string]float64{"svc=a": math.NaN()}},
		{"ratio, one-to-one on a label", `sum by (svc) (req_total{code="500"}) / on (svc) sum by (svc) (req_total)`, 8, map[string]float64{"svc=a": 45.0 / 225}},
		{"ignoring", `req_total{code="500"} / ignoring (code) req_total{code="200",svc="a"}`, 8, map[string]float64{"svc=a": 45.0 / 180}},
		{"no match, no result", `req_total{code="500"} / req_total{code="200"}`, 8, map[string]float64{}},
		{"comparison filters", `temp > 0`, 8, map[string]float64{"__name__=temp,svc=a": 6}},
		{"comparison with bool", `temp > bool 0`, 8, map[string]float64{"svc=a": 1, "svc=b": 0}},
		{"scalar on the left", `10 - temp`, 8, map[string]float64{"svc=a": 4, "svc=b": 13}},
		{"and", `req_total and on (svc) temp > 0`, 8, map[string]float64{"__name__=req_total,code=500,svc=a": 45, "__name__=req_total,code=200,svc=a": 180}},
		{"unless", `temp unless on (svc) req_total{svc="b"}`, 8, map[string]float64{"__name__=temp,svc=a": 6}},
		{"or", `temp{svc="a"} or temp`, 8, map[string]float64{"__name__=temp,svc=a": 6, "__name__=temp,svc=b": -3}},
		{"over time", `max_over_time(temp{svc="a"}[1m])`, 8, map[string]float64{"svc=a": 7}},
		{"min over time", `min_over_time(temp{svc="a"}[1m])`, 8, map[string]float64{"svc=a": 2}},
		{"avg over time", `avg_over_time(temp{svc="a"}[1m])`, 8, map[string]float64{"svc=a": (2 + 7 + 4 + 6) / 4.0}},
		{"sum and count over time", `sum_over_time(temp{svc="a"}[1m]) / count_over_time(temp{svc="a"}[1m])`, 8, map[string]float64{"svc=a": 19 / 4.0}},
		{"last over time", `last_over_time(temp{svc="a"}[10m])`, 8, map[string]float64{"__name__=temp,svc=a": 6}},
		{"timestamp", `timestamp(temp{svc="b"})`, 8, map[string]float64{"svc=b": float64(fixT0+8*15000) / 1000}},
		{"lookback holds the last sample for 5 minutes", `temp{svc="a"}`, 20, map[string]float64{"__name__=temp,svc=a": 6}},
		{"after the lookback it is gone", `temp{svc="a"}`, 30, map[string]float64{}},
		{"absent of nothing", `absent(nosuch{svc="x"})`, 8, map[string]float64{"svc=x": 1}},
		{"absent of something", `absent(temp)`, 8, map[string]float64{}},
		{"clamp and abs", `abs(clamp_max(temp, 4))`, 8, map[string]float64{"svc=a": 4, "svc=b": 3}},
		{"clamp_min", `clamp_min(temp, 0)`, 8, map[string]float64{"svc=a": 6, "svc=b": 0}},
		{"regex matchers", `temp{svc=~"a|c"}`, 8, map[string]float64{"__name__=temp,svc=a": 6}},
		{"negative regex", `temp{svc!~"a"}`, 8, map[string]float64{"__name__=temp,svc=b": -3}},
		{"not equal", `req_total{code!="200"}`, 8, map[string]float64{"__name__=req_total,code=500,svc=a": 45}},
		{"precedence", `1 + 2 * 3 ^ 2`, 8, map[string]float64{"": 19}},
		{"parentheses", `(1 + 2) * 3`, 8, map[string]float64{"": 9}},
		{"offset", `temp{svc="a"} offset 1m`, 8, map[string]float64{"__name__=temp,svc=a": 2}},
	}
	for _, c := range cases {
		got, err := instantQuery(t, st, c.query, c.at)
		if err != nil {
			t.Errorf("%s: %s: %v", c.name, c.query, err)
			continue
		}
		have := map[string]float64{}
		for _, r := range got {
			var parts []string
			for _, k := range sortedKeys(r.labels) {
				parts = append(parts, k+"="+r.labels[k])
			}
			have[strings.Join(parts, ",")] = r.value
		}
		if len(have) != len(c.want) {
			t.Errorf("%s: %s = %v, want %v", c.name, c.query, have, c.want)
			continue
		}
		for k, v := range c.want {
			if h, ok := have[k]; !ok || !near(h, v) {
				t.Errorf("%s: %s = %v, want %v", c.name, c.query, have, c.want)
				break
			}
		}
	}
}

func sortedKeys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestPromQLRejectsWhatItCannotDo(t *testing.T) {
	st := fixStore()
	for _, q := range []string{
		`max_over_time(rate(req_total[1m])[5m:])`,
		`quantile(0.9, temp)`,
		`label_replace(temp, "x", "$1", "svc", "(.*)")`,
		`req_total / on (svc) group_left temp`,
		`rate(temp)`,
		`sum(req_total[5m])`,
		`req_total{svc="a"`,
		`temp + `,
		`{}`,
		`temp > 1 and 1`,
		`req_total / ignoring (code) req_total`,
		`1 > 2`,
	} {
		if _, err := instantQuery(t, st, q, 8); err == nil {
			t.Errorf("%s: accepted, want an error", q)
		}
	}
}

func TestPrometheusHTTP(t *testing.T) {
	prom := NewPrometheus(fixStore())
	server := httptest.NewServer(prom)
	defer server.Close()
	client, err := api.NewClient(api.Config{Address: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	papi := v1.NewAPI(client)
	ctx := context.Background()
	at := time.UnixMilli(fixT0 + 8*15000)

	value, _, err := papi.Query(ctx, `sum by (svc) (rate(req_total[1m]))`, at)
	if err != nil {
		t.Fatal(err)
	}
	vector, ok := value.(model.Vector)
	if !ok || len(vector) != 2 || vector[1].Metric["svc"] != "b" || vector[1].Value != 2 {
		t.Fatalf("vector = %v", value)
	}
	value, _, err = papi.Query(ctx, `1 + 1`, at)
	if scalar, ok := value.(*model.Scalar); err != nil || !ok || scalar.Value != 2 {
		t.Fatalf("scalar = %v, %v", value, err)
	}
	value, _, err = papi.Query(ctx, `temp[1m]`, at)
	if matrix, ok := value.(model.Matrix); err != nil || !ok || len(matrix) != 2 || len(matrix[0].Values) != 4 {
		t.Fatalf("matrix = %v, %v", value, err)
	}
	value, _, err = papi.QueryRange(ctx, `temp{svc="a"}`, v1.Range{Start: time.UnixMilli(fixT0), End: at, Step: 30 * time.Second})
	if matrix, ok := value.(model.Matrix); err != nil || !ok || len(matrix) != 1 || len(matrix[0].Values) != 5 || matrix[0].Values[4].Value != 6 {
		t.Fatalf("range = %v, %v", value, err)
	}
	labels, _, err := papi.LabelValues(ctx, "svc", []string{`req_total`}, time.UnixMilli(fixT0), at)
	if err != nil || len(labels) != 2 {
		t.Fatalf("label values = %v, %v", labels, err)
	}
	series, _, err := papi.Series(ctx, []string{`temp`}, time.UnixMilli(fixT0), at)
	if err != nil || len(series) != 2 {
		t.Fatalf("series = %v, %v", series, err)
	}
	if prom.Queries() != 4 || prom.Points() == 0 {
		t.Fatalf("queries %d points %d", prom.Queries(), prom.Points())
	}

	// What it cannot evaluate is a 400 in Prometheus' error shape, which the client reports.
	if _, _, err := papi.Query(ctx, `max_over_time(req_total[5m:])`, at); err == nil || !strings.Contains(err.Error(), "subquery step") {
		t.Fatalf("subquery without a step: error = %v", err)
	}
	resp, err := http.Get(server.URL + "/api/v1/query?" + url.Values{"query": {"stddev(temp)"}, "time": {strconv.FormatInt(at.Unix(), 10)}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Status, ErrorType, Error string
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != 400 || body.Status != "error" || body.ErrorType != "bad_data" || body.Error == "" {
		t.Fatalf("error answer %d %+v %v", resp.StatusCode, body, err)
	}
}

func TestTraceQLSubset(t *testing.T) {
	for _, q := range []string{`{}`, `{ resource.service.name = "a" && status = error }`, `{ resource.service.name =~ "a|b" && duration > 500ms }`,
		`{ span.peer.service = "mysql-orders" }`, `{ name = "GET /api/x" && status != ok }`} {
		if _, err := parseTraceQL(q); err != nil {
			t.Errorf("%s: %v", q, err)
		}
	}
	for _, q := range []string{`{ .foo = "x" }`, `{ resource.service.name = "a" || status = error }`, `{ status = error } | count() > 2`, `{ duration > fast }`, `{ span.unknown.attr = "x" }`} {
		if _, err := parseTraceQL(q); err == nil {
			t.Errorf("%s: accepted, want an error", q)
		}
	}
}
