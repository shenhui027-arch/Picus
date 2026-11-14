package rcaeval

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Prometheus serves a store through Prometheus' HTTP API: instant and range queries evaluated by
// the small PromQL above, label values and series. Answers have the shapes client_golang parses;
// what it cannot evaluate is a 400 with Prometheus' error body, never an empty result.
type Prometheus struct {
	st      *store
	queries atomic.Int64
	points  atomic.Int64
}

// Samples is one series given directly: labels as name, value pairs (the metric name under
// "__name__"), and its samples. For tests of other packages that need real PromQL answers.
type Samples struct {
	Labels []string
	Times  []time.Time
	Values []float64
}

// PrometheusOf serves the given series.
func PrometheusOf(data ...Samples) *Prometheus {
	st := newStore()
	for _, d := range data {
		sr := &series{labels: newLabels(d.Labels...), vals: d.Values}
		for _, at := range d.Times {
			sr.ts = append(sr.ts, at.UnixMilli())
		}
		st.add(sr)
	}
	return NewPrometheus(st)
}

// NewPrometheus serves st.
func NewPrometheus(st *store) *Prometheus { return &Prometheus{st: st} }

// Queries is the number of instant and range queries served (failed ones included).
func (p *Prometheus) Queries() int { return int(p.queries.Load()) }

// Points is the number of samples returned so far.
func (p *Prometheus) Points() int { return int(p.points.Load()) }

func promFail(w http.ResponseWriter, status int, errType, format string, args ...any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "error", "errorType": errType, "error": fmt.Sprintf(format, args...)})
}

func promOK(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": data})
}

// parsePromTime reads Unix seconds (with a fraction) or RFC3339, in milliseconds.
func parsePromTime(raw string) (int64, error) {
	if v, err := strconv.ParseFloat(raw, 64); err == nil {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("cannot parse %q to a valid timestamp", raw)
		}
		return int64(math.Round(v * 1000)), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UnixMilli(), nil
	}
	return 0, fmt.Errorf("cannot parse %q to a valid timestamp", raw)
}

func parsePromDuration(raw string) (float64, error) {
	if v, err := strconv.ParseFloat(raw, 64); err == nil {
		if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("cannot parse %q to a valid duration", raw)
		}
		return v, nil
	}
	if d, err := parseDuration(raw); err == nil {
		return d, nil
	}
	return 0, fmt.Errorf("cannot parse %q to a valid duration", raw)
}

func formatValue(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// promTime writes milliseconds as JSON seconds with up to three decimals.
type promTime int64

func (t promTime) MarshalJSON() ([]byte, error) {
	return []byte(strconv.FormatFloat(float64(t)/1000, 'f', -1, 64)), nil
}

func (p *Prometheus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "%v", err)
		return
	}
	switch {
	case r.URL.Path == "/api/v1/query":
		p.query(w, r)
	case r.URL.Path == "/api/v1/query_range":
		p.queryRange(w, r)
	case r.URL.Path == "/api/v1/series":
		p.seriesAPI(w, r)
	case r.URL.Path == "/api/v1/labels":
		p.labelNames(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v1/label/") && strings.HasSuffix(r.URL.Path, "/values"):
		p.labelValues(w, r, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/label/"), "/values"))
	default:
		promFail(w, http.StatusNotFound, "not_found", "unknown endpoint %s", r.URL.Path)
	}
}

func (p *Prometheus) query(w http.ResponseWriter, r *http.Request) {
	p.queries.Add(1)
	expr, err := parsePromQL(r.Form.Get("query"))
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "invalid parameter \"query\": %v", err)
		return
	}
	at := time.Now().UnixMilli()
	if raw := r.Form.Get("time"); raw != "" {
		if at, err = parsePromTime(raw); err != nil {
			promFail(w, http.StatusBadRequest, "bad_data", "invalid parameter \"time\": %v", err)
			return
		}
	}
	v, err := newEvaluator(p.st).eval(expr, at)
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "%v", err)
		return
	}
	switch x := v.(type) {
	case float64:
		p.points.Add(1)
		promOK(w, map[string]any{"resultType": "scalar", "result": []any{promTime(at), formatValue(x)}})
	case vec:
		result := make([]map[string]any, 0, len(x))
		for _, s := range sortVec(x) {
			result = append(result, map[string]any{"metric": s.lbls.toMap(), "value": []any{promTime(at), formatValue(s.v)}})
		}
		p.points.Add(int64(len(result)))
		promOK(w, map[string]any{"resultType": "vector", "result": result})
	case mat:
		result := make([]map[string]any, 0, len(x))
		n := 0
		for _, s := range x {
			values := make([][]any, len(s.ts))
			for i := range s.ts {
				values[i] = []any{promTime(s.ts[i]), formatValue(s.vals[i])}
			}
			n += len(values)
			result = append(result, map[string]any{"metric": s.lbls.toMap(), "values": values})
		}
		p.points.Add(int64(n))
		promOK(w, map[string]any{"resultType": "matrix", "result": result})
	}
}

func sortVec(v vec) vec {
	out := append(vec(nil), v...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].lbls.key() < out[j].lbls.key() })
	return out
}

func (p *Prometheus) queryRange(w http.ResponseWriter, r *http.Request) {
	p.queries.Add(1)
	expr, err := parsePromQL(r.Form.Get("query"))
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "invalid parameter \"query\": %v", err)
		return
	}
	start, err := parsePromTime(r.Form.Get("start"))
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "invalid parameter \"start\": %v", err)
		return
	}
	end, err := parsePromTime(r.Form.Get("end"))
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "invalid parameter \"end\": %v", err)
		return
	}
	if end < start {
		promFail(w, http.StatusBadRequest, "bad_data", "invalid parameter \"end\": end timestamp must not be before start time")
		return
	}
	step, err := parsePromDuration(r.Form.Get("step"))
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "invalid parameter \"step\": %v", err)
		return
	}
	stepMs := int64(math.Round(step * 1000))
	if stepMs <= 0 || (end-start)/stepMs > 11000 {
		promFail(w, http.StatusBadRequest, "bad_data", "exceeded maximum resolution of 11,000 points per timeseries. Try decreasing the query resolution (?step=XX)")
		return
	}
	ev := newEvaluator(p.st)
	type acc struct {
		lbls labels
		pts  [][]any
	}
	bySeries := map[string]*acc{}
	var order []string
	for t := start; t <= end; t += stepMs {
		v, err := ev.eval(expr, t)
		if err != nil {
			promFail(w, http.StatusBadRequest, "bad_data", "%v", err)
			return
		}
		var samples vec
		switch x := v.(type) {
		case float64:
			samples = vec{{labels{}, x, t}}
		case vec:
			samples = x
		default:
			promFail(w, http.StatusBadRequest, "bad_data", "invalid expression type %q for range query, must be Scalar or instant Vector", typeName(v))
			return
		}
		for _, s := range samples {
			key := s.lbls.key()
			a := bySeries[key]
			if a == nil {
				a = &acc{lbls: s.lbls}
				bySeries[key] = a
				order = append(order, key)
			}
			a.pts = append(a.pts, []any{promTime(t), formatValue(s.v)})
		}
	}
	sort.Strings(order)
	result := make([]map[string]any, 0, len(order))
	n := 0
	for _, key := range order {
		a := bySeries[key]
		n += len(a.pts)
		result = append(result, map[string]any{"metric": a.lbls.toMap(), "values": a.pts})
	}
	p.points.Add(int64(n))
	promOK(w, map[string]any{"resultType": "matrix", "result": result})
}

// selected returns the series matching any of the match[] selectors (all when none is given) with
// a sample in [start, end].
func (p *Prometheus) selected(r *http.Request, required bool) ([]*series, error) {
	start, end := int64(math.MinInt64), int64(math.MaxInt64)
	var err error
	if raw := r.Form.Get("start"); raw != "" {
		if start, err = parsePromTime(raw); err != nil {
			return nil, fmt.Errorf("invalid parameter \"start\": %v", err)
		}
	}
	if raw := r.Form.Get("end"); raw != "" {
		if end, err = parsePromTime(raw); err != nil {
			return nil, fmt.Errorf("invalid parameter \"end\": %v", err)
		}
	}
	matches := r.Form["match[]"]
	if required && len(matches) == 0 {
		return nil, fmt.Errorf("no match[] parameter provided")
	}
	ev := newEvaluator(p.st)
	var pool []*series
	if len(matches) == 0 {
		pool = p.st.series
	}
	seen := map[*series]bool{}
	for _, m := range matches {
		e, err := parsePromQL(m)
		if err != nil {
			return nil, fmt.Errorf("invalid parameter \"match[]\": %v", err)
		}
		sel, ok := e.(*selector)
		if !ok || sel.rng > 0 {
			return nil, fmt.Errorf("invalid parameter \"match[]\": expected a vector selector")
		}
		for _, sr := range ev.match(sel) {
			if !seen[sr] {
				seen[sr] = true
				pool = append(pool, sr)
			}
		}
	}
	var out []*series
	for _, sr := range pool {
		i := sort.Search(len(sr.ts), func(i int) bool { return sr.ts[i] >= start })
		if i < len(sr.ts) && sr.ts[i] <= end {
			out = append(out, sr)
		}
	}
	return out, nil
}

func (p *Prometheus) labelValues(w http.ResponseWriter, r *http.Request, name string) {
	sel, err := p.selected(r, false)
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "%v", err)
		return
	}
	seen := map[string]bool{}
	for _, sr := range sel {
		if v := sr.labels.get(name); v != "" {
			seen[v] = true
		}
	}
	values := make([]string, 0, len(seen))
	for v := range seen {
		values = append(values, v)
	}
	sort.Strings(values)
	if raw := r.Form.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n < len(values) {
			values = values[:n]
		}
	}
	promOK(w, values)
}

func (p *Prometheus) labelNames(w http.ResponseWriter, r *http.Request) {
	sel, err := p.selected(r, false)
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "%v", err)
		return
	}
	seen := map[string]bool{}
	for _, sr := range sel {
		for _, l := range sr.labels {
			seen[l.name] = true
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	promOK(w, names)
}

func (p *Prometheus) seriesAPI(w http.ResponseWriter, r *http.Request) {
	sel, err := p.selected(r, true)
	if err != nil {
		promFail(w, http.StatusBadRequest, "bad_data", "%v", err)
		return
	}
	out := make([]map[string]string, 0, len(sel))
	for _, sr := range sel {
		out = append(out, sr.labels.toMap())
	}
	promOK(w, out)
}
