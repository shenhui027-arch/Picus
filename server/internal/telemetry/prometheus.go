package telemetry

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/api"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// point is one sample, written as [unix milliseconds, value]; NaN and ±Inf become null
// because JSON cannot carry them.
type point struct {
	ms    int64
	value float64
}

func (p point) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{p.ms, nullable(p.value)})
}

// nullable maps non-finite floats to nil so they serialize as null.
func nullable(v float64) any {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return v
}

type panel struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Query  string `json:"query"`
	Unit   string `json:"unit"`
	Legend string `json:"legend"`
}

// panels are the host dashboards; $host is replaced by the console. Metric names follow what
// the OTel Collector hostmetrics receiver produces after Prometheus remote write. CPU time has
// no per-core label there, so idle is taken as a share of all states rather than averaged.
var panels = []panel{
	{"cpu", "CPU 使用率", `100 * (1 - sum by (host_name) (rate(system_cpu_time_seconds_total{state="idle",host_name=~"$host"}[$__rate_interval])) / sum by (host_name) (rate(system_cpu_time_seconds_total{host_name=~"$host"}[$__rate_interval])))`, "percent", "{{host_name}}"},
	{"memory", "内存使用率", `100 * sum by (host_name) (system_memory_usage_bytes{state="used",host_name=~"$host"}) / sum by (host_name) (system_memory_usage_bytes{host_name=~"$host"})`, "percent", "{{host_name}}"},
	{"load", "系统负载（1 分钟）", `system_cpu_load_average_1m{host_name=~"$host"}`, "number", "{{host_name}}"},
	{"disk_usage", "磁盘使用率", `100 * sum by (host_name, mountpoint) (system_filesystem_usage_bytes{state="used",host_name=~"$host"}) / sum by (host_name, mountpoint) (system_filesystem_usage_bytes{host_name=~"$host"})`, "percent", "{{host_name}} {{mountpoint}}"},
	{"disk_io", "磁盘读写", `sum by (host_name, direction) (rate(system_disk_io_bytes_total{host_name=~"$host"}[$__rate_interval]))`, "bytes_per_second", "{{host_name}} {{direction}}"},
	{"network", "网络吞吐", `sum by (host_name, direction) (rate(system_network_io_bytes_total{device!="lo",host_name=~"$host"}[$__rate_interval]))`, "bytes_per_second", "{{host_name}} {{direction}}"},
}

func (m *Module) metricPanels(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	httpapi.WriteJSON(w, http.StatusOK, list(panels))
}

// promAPI builds a client for the configured Prometheus.
func (m *Module) promAPI() (v1.API, error) {
	base, err := m.baseURL(prometheusSource)
	if err != nil {
		return nil, err
	}
	client, err := api.NewClient(api.Config{Address: base})
	if err != nil {
		return nil, &userError{http.StatusServiceUnavailable, "Prometheus 的地址不合法（" + prometheusSource.env + "）"}
	}
	return v1.NewAPI(client), nil
}

func labelMap(metric model.Metric) map[string]string {
	labels := make(map[string]string, len(metric))
	for name, value := range metric {
		labels[string(name)] = string(value)
	}
	return labels
}

type instantItem struct {
	Labels map[string]string `json:"labels"`
	Time   int64             `json:"time"`
	Value  any               `json:"value"`
}

type rangeItem struct {
	Labels map[string]string `json:"labels"`
	Points []point           `json:"points"`
}

func (m *Module) metricQuery(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query, err := requireQuery(r)
	at := m.now()
	if err == nil {
		var t time.Time
		if t, err = parseUnix(r.URL.Query().Get("time"), "time"); err == nil && !t.IsZero() {
			at = t
		}
	}
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	prom, err := m.promAPI()
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	vector, warnings, err := m.instantVector(ctx, prom, expandIntervals(query, 15), at)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	items := make([]instantItem, 0, len(vector))
	for _, sample := range vector {
		items = append(items, instantItem{labelMap(sample.Metric), int64(sample.Timestamp), nullable(float64(sample.Value))})
	}
	body := list(items)
	body["warnings"] = nonNil(warnings)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// instantVector runs an instant query; a scalar result is returned as one unlabelled sample.
func (m *Module) instantVector(ctx context.Context, prom v1.API, query string, at time.Time) (model.Vector, v1.Warnings, error) {
	value, warnings, err := prom.Query(ctx, query, at)
	if err != nil {
		return nil, warnings, err
	}
	switch result := value.(type) {
	case model.Vector:
		return result, warnings, nil
	case *model.Scalar:
		return model.Vector{{Metric: model.Metric{}, Value: result.Value, Timestamp: result.Timestamp}}, warnings, nil
	}
	return nil, warnings, badRequest("这里只支持返回单个数值或一组瞬时值的查询；区间向量请包一层 rate() 或聚合函数")
}

func (m *Module) rangeMatrix(ctx context.Context, prom v1.API, query string, tr timeRange, step int) (model.Matrix, v1.Warnings, error) {
	value, warnings, err := prom.QueryRange(ctx, query, v1.Range{Start: tr.start, End: tr.end, Step: time.Duration(step) * time.Second})
	if err != nil {
		return nil, warnings, err
	}
	matrix, ok := value.(model.Matrix)
	if !ok {
		return nil, warnings, badRequest("范围查询需要返回瞬时向量的表达式")
	}
	return matrix, warnings, nil
}

func (m *Module) metricQueryRange(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query, err := requireQuery(r)
	var tr timeRange
	var step int
	if err == nil {
		tr, err = m.parseRange(r)
	}
	if err == nil {
		step, err = parseStep(r, tr)
	}
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	prom, err := m.promAPI()
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	matrix, warnings, err := m.rangeMatrix(ctx, prom, expandIntervals(query, step), tr, step)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	items := make([]rangeItem, 0, len(matrix))
	for _, series := range matrix {
		item := rangeItem{Labels: labelMap(series.Metric), Points: make([]point, 0, len(series.Values))}
		for _, sample := range series.Values {
			item.Points = append(item.Points, point{int64(sample.Timestamp), float64(sample.Value)})
		}
		items = append(items, item)
	}
	body := list(items)
	body["step"] = step
	body["warnings"] = nonNil(warnings)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) metricLabelValues(w http.ResponseWriter, r *http.Request, _ auth.User) {
	label := r.URL.Query().Get("label")
	var tr timeRange
	var err error
	switch {
	case label == "":
		err = badRequest("请指定 label")
	case !model.LabelName(label).IsValid():
		err = badRequest("label 不是合法的标签名")
	default:
		tr, err = m.parseRange(r)
	}
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	var matches []string
	if match := strings.TrimSpace(r.URL.Query().Get("match")); match != "" {
		matches = []string{match}
	}
	prom, err := m.promAPI()
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	values, _, err := prom.LabelValues(ctx, label, matches, tr.start, tr.end)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	items := make([]string, 0, len(values))
	for _, value := range values {
		items = append(items, string(value))
	}
	httpapi.WriteJSON(w, http.StatusOK, list(items))
}

func nonNil(warnings v1.Warnings) []string {
	if warnings == nil {
		return []string{}
	}
	return warnings
}
