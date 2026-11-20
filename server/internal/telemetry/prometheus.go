package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/api"
	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

const (
	maxSeries      = 500  // series one metric query may return
	maxLabelValues = 1000 // values one label-values request asks Prometheus for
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

type panelSet struct {
	Object     string  `json:"object"`
	Schema     string  `json:"schema"`
	HostLabel  string  `json:"host_label"`
	HostMetric string  `json:"host_metric"`
	Items      []panel `json:"items"`
}

const nodeFilesystemFilter = `fstype!~"tmpfs|overlay|squashfs|ramfs|nsfs|devtmpfs|autofs"`

// The console substitutes $sel with the matchers for the selected object.
func panelsFor(object string, caps Capabilities) panelSet {
	out := panelSet{Object: object, Items: []panel{}}
	var obj ObjectCaps
	for _, candidate := range caps.Objects {
		if candidate.Object == object && candidate.Status == "available" {
			obj = candidate
			break
		}
	}
	if obj.Object == "" {
		return out
	}
	out.Schema = obj.Schema
	probed := make(map[string]SeriesCaps, len(obj.Series))
	for _, series := range obj.Series {
		probed[series.Name] = series
	}
	add := func(item panel, metrics ...string) {
		for _, metric := range metrics {
			if !probed[metric].Present {
				return
			}
		}
		out.Items = append(out.Items, item)
	}
	switch object {
	case ObjectHost:
		out.Schema, _, _ = strings.Cut(obj.Schema, "+")
		out.HostLabel = obj.Labels["host"]
		label := out.HostLabel
		legend := "{{" + label + "}}"
		switch out.Schema {
		case "node_exporter":
			out.HostMetric = "node_uname_info"
			if label == "" {
				break
			}
			fs := `{` + nodeFilesystemFilter + `,$sel}`
			network := `{device!~"lo|veth.*|docker.*|br-.*|cali.*|flannel.*|cni.*",$sel}`
			directional := func(metric, selector, direction string) string {
				return fmt.Sprintf(`label_replace(rate(%s%s[$__rate_interval]), "direction", "%s", "__name__", ".*")`, metric, selector, direction)
			}
			add(panel{"cpu", "CPU 使用率", fmt.Sprintf(`100 * (1 - avg by (%s) (rate(node_cpu_seconds_total{mode="idle",$sel}[$__rate_interval])))`, label), "percent", legend}, "node_cpu_seconds_total")
			add(panel{"memory", "内存使用率", fmt.Sprintf(`100 * (1 - sum by (%[1]s) (node_memory_MemAvailable_bytes{$sel}) / sum by (%[1]s) (node_memory_MemTotal_bytes{$sel}))`, label), "percent", legend},
				"node_memory_MemAvailable_bytes", "node_memory_MemTotal_bytes")
			add(panel{"load", "系统负载（1 分钟）", `node_load1{$sel}`, "number", legend}, "node_load1")
			add(panel{"disk_usage", "磁盘使用率", `100 * (1 - node_filesystem_avail_bytes` + fs + ` / node_filesystem_size_bytes` + fs + `)`, "percent", legend + " {{mountpoint}}"},
				"node_filesystem_avail_bytes", "node_filesystem_size_bytes")
			add(panel{"disk_io", "磁盘读写", `sum by (` + label + `, direction) (` + directional("node_disk_read_bytes_total", `{$sel}`, "read") + ` or ` + directional("node_disk_written_bytes_total", `{$sel}`, "write") + `)`, "bytes_per_second", legend + " {{direction}}"},
				"node_disk_read_bytes_total", "node_disk_written_bytes_total")
			add(panel{"network", "网络吞吐", `sum by (` + label + `, direction) (` + directional("node_network_receive_bytes_total", network, "receive") + ` or ` + directional("node_network_transmit_bytes_total", network, "transmit") + `)`, "bytes_per_second", legend + " {{direction}}"},
				"node_network_receive_bytes_total", "node_network_transmit_bytes_total")
			add(panel{"units_failed", "失败单元", `node_systemd_unit_state{state="failed",$sel} == 1`, "number", "{{name}}"}, "node_systemd_unit_state")
		case "otel_hostmetrics":
			out.HostMetric = "system_cpu_time_seconds_total"
			// Slab states overlap with cached and used. OTel CPU time has no per-core label. Only the host's own
			// series: an application reports process-level system_* metrics under the same names, with its service_name.
			add(panel{"cpu", "CPU 使用率", `100 * (1 - sum by (host_name) (rate(system_cpu_time_seconds_total{state="idle",host_name!="",service_name="",$sel}[$__rate_interval])) / sum by (host_name) (rate(system_cpu_time_seconds_total{host_name!="",service_name="",$sel}[$__rate_interval])))`, "percent", legend}, "system_cpu_time_seconds_total")
			add(panel{"memory", "内存使用率", `100 * sum by (host_name) (system_memory_usage_bytes{state="used",host_name!="",service_name="",$sel}) / sum by (host_name) (system_memory_usage_bytes{state=~"used|free|buffered|cached",host_name!="",service_name="",$sel})`, "percent", legend}, "system_memory_usage_bytes")
			add(panel{"load", "系统负载（1 分钟）", `system_cpu_load_average_1m{host_name!="",service_name="",$sel}`, "number", legend}, "system_cpu_load_average_1m")
			add(panel{"disk_usage", "磁盘使用率", `100 * sum by (host_name, mountpoint) (system_filesystem_usage_bytes{state="used",host_name!="",service_name="",$sel}) / sum by (host_name, mountpoint) (system_filesystem_usage_bytes{state=~"used|free",host_name!="",service_name="",$sel})`, "percent", legend + " {{mountpoint}}"}, "system_filesystem_usage_bytes")
			add(panel{"disk_io", "磁盘读写", `sum by (host_name, direction) (rate(system_disk_io_bytes_total{host_name!="",service_name="",$sel}[$__rate_interval]))`, "bytes_per_second", legend + " {{direction}}"}, "system_disk_io_bytes_total")
			add(panel{"network", "网络吞吐", `sum by (host_name, direction) (rate(system_network_io_bytes_total{device!="lo",host_name!="",service_name="",$sel}[$__rate_interval]))`, "bytes_per_second", legend + " {{direction}}"}, "system_network_io_bytes_total")
		}
	case ObjectContainer, ObjectPod:
		label := obj.Labels["container"]
		if object == ObjectPod {
			label = "container"
		}
		if label == "" {
			break
		}
		filters := label + `!=""`
		if label == "container" {
			filters += `,container!="POD"`
		}
		sel := `{` + filters + `,$sel}`
		groupFor := func(metrics ...string) (string, string) {
			key := label
			legend := "{{" + label + "}}"
			if object == ObjectContainer {
				for _, scope := range []string{"namespace", "pod"} {
					// Keep the dimension if either side of a ratio has it, so they cannot match across scopes.
					if slices.ContainsFunc(metrics, func(metric string) bool {
						return slices.Contains(probed[metric].Labels, scope)
					}) {
						key += ", " + scope
						legend += " {{" + scope + "}}"
					}
				}
			}
			return "(" + key + ")", legend
		}
		sum := func(key, query string) string { return `sum by ` + key + ` (` + query + `)` }
		rate := func(metric string) string { return `rate(` + metric + sel + `[$__rate_interval])` }
		cpuKey, cpuLegend := groupFor("container_cpu_usage_seconds_total")
		memKey, memLegend := groupFor("container_memory_working_set_bytes")
		workingSet := `container_memory_working_set_bytes` + sel
		cpu, memory := sum(cpuKey, rate("container_cpu_usage_seconds_total")), sum(memKey, workingSet)
		if object == ObjectContainer {
			cpu, memory = `topk(10, `+cpu+`)`, `topk(10, `+memory+`)`
		}
		add(panel{"cpu", "CPU 核数", cpu, "number", cpuLegend}, "container_cpu_usage_seconds_total")
		add(panel{"memory", "内存工作集", memory, "bytes", memLegend}, "container_memory_working_set_bytes")
		if object == ObjectContainer {
			key, legend := groupFor("container_memory_working_set_bytes", "container_spec_memory_limit_bytes")
			add(panel{"memory_limit", "内存占上限", `100 * ` + sum(key, workingSet) + ` / (max by ` + key + ` (container_spec_memory_limit_bytes` + sel + `) > 0)`, "percent", legend},
				"container_memory_working_set_bytes", "container_spec_memory_limit_bytes")
		} else {
			podKey := `(namespace, pod, container)`
			legend := memLegend
			if obj.Labels["cluster"] != "" {
				podKey = `(namespace, pod, container, cluster)`
				legend += " {{cluster}}"
			}
			add(panel{"memory_limit", "内存占上限", `100 * ` + sum(podKey, workingSet) + ` / on ` + podKey + ` (max by ` + podKey + ` (kube_pod_container_resource_limits{resource="memory",$sel}) > 0)`, "percent", legend},
				"container_memory_working_set_bytes", "kube_pod_container_resource_limits")
		}
		throttleKey, throttleLegend := groupFor("container_cpu_cfs_throttled_periods_total", "container_cpu_cfs_periods_total")
		add(panel{"throttling", "CPU 限流率", `100 * ` + sum(throttleKey, rate("container_cpu_cfs_throttled_periods_total")) + ` / (` + sum(throttleKey, rate("container_cpu_cfs_periods_total")) + ` > 0)`, "percent", throttleLegend},
			"container_cpu_cfs_throttled_periods_total", "container_cpu_cfs_periods_total")
		if object == ObjectContainer {
			oomKey, oomLegend := groupFor("container_oom_events_total")
			fsKey, fsLegend := groupFor("container_fs_usage_bytes")
			add(panel{"oom", "OOM 次数", sum(oomKey, `increase(container_oom_events_total`+sel+`[$__rate_interval])`), "number", oomLegend}, "container_oom_events_total")
			add(panel{"fs_usage", "可写层用量", `topk(10, ` + sum(fsKey, `container_fs_usage_bytes`+sel) + `)`, "bytes", fsLegend}, "container_fs_usage_bytes")
		} else {
			add(panel{"restarts", "重启次数", `increase(kube_pod_container_status_restarts_total{$sel}[$__rate_interval])`, "number", "{{container}}"}, "kube_pod_container_status_restarts_total")
		}
	case ObjectProcess:
		const legend = "{{groupname}}"
		add(panel{"cpu", "CPU 核数", `topk(10, sum by (groupname) (rate(namedprocess_namegroup_cpu_seconds_total{$sel}[$__rate_interval])))`, "number", legend}, "namedprocess_namegroup_cpu_seconds_total")
		add(panel{"memory", "常驻内存", `sum by (groupname) (namedprocess_namegroup_memory_bytes{memtype="resident",$sel})`, "bytes", legend}, "namedprocess_namegroup_memory_bytes")
		add(panel{"fd_ratio", "文件描述符使用率", `100 * max by (groupname) (namedprocess_namegroup_worst_fd_ratio{$sel})`, "percent", legend}, "namedprocess_namegroup_worst_fd_ratio")
		add(panel{"threads", "线程数", `namedprocess_namegroup_num_threads{$sel}`, "number", legend}, "namedprocess_namegroup_num_threads")
	}
	return out
}

func (m *Module) metricPanels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	object := r.URL.Query().Get("object")
	if object == "" {
		object = ObjectHost
	}
	httpapi.WriteJSON(w, http.StatusOK, panelsFor(object, m.Capabilities(r.Context())))
}

// promAPI builds a client and returns the source setting it used.
func (m *Module) promAPI() (v1.API, config.Component, error) {
	base, err := m.baseURL(prometheusSource)
	if err != nil {
		return nil, base, err
	}
	client, err := api.NewClient(api.Config{Address: base.URL, Client: m.httpClient(base, &limitTransport{base: api.DefaultRoundTripper, max: m.maxBody})})
	if err != nil {
		return nil, base, &userError{status: http.StatusServiceUnavailable, code: "telemetry.prometheus_url_invalid", message: "Prometheus 的地址不合法，请到「设置 → 数据源」修改"}
	}
	return v1.NewAPI(client), base, nil
}

// limitTransport caps response bodies. client_golang reads the whole answer into memory, so the
// cap has to sit in the transport, below it.
type limitTransport struct {
	base http.RoundTripper
	max  int64
}

func (t *limitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength > t.max {
		resp.Body.Close()
		return nil, errResponseTooLarge
	}
	resp.Body = &limitedBody{ReadCloser: resp.Body, max: t.max}
	return resp, nil
}

// limitedBody fails with errResponseTooLarge once more than max bytes have been read.
type limitedBody struct {
	io.ReadCloser
	max, read int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	if b.read > b.max {
		return 0, errResponseTooLarge
	}
	return n, err
}

// tooManySeries enforces the series cap on the two public query endpoints. It is not applied in
// instantVector/rangeMatrix because the service overview reuses them with its own bounded queries.
func tooManySeries(n int) error {
	if n > maxSeries {
		return badRequest("telemetry.too_many_series", fmt.Sprintf("结果有 %d 条序列，超过上限 %d，请加筛选条件或聚合", n, maxSeries))
	}
	return nil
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
	prom, base, err := m.promAPI()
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
	if err := tooManySeries(len(vector)); err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	items := make([]instantItem, 0, len(vector))
	for _, sample := range vector {
		items = append(items, instantItem{labelMap(sample.Metric), int64(sample.Timestamp), nullable(float64(sample.Value))})
	}
	body := list(items)
	body["source"] = base.Label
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
	return nil, warnings, badRequest("telemetry.instant_query_shape", "这里只支持返回单个数值或一组瞬时值的查询；区间向量请包一层 rate() 或聚合函数")
}

func (m *Module) rangeMatrix(ctx context.Context, prom v1.API, query string, tr timeRange, step int) (model.Matrix, v1.Warnings, error) {
	value, warnings, err := prom.QueryRange(ctx, query, v1.Range{Start: tr.start, End: tr.end, Step: time.Duration(step) * time.Second})
	if err != nil {
		return nil, warnings, err
	}
	matrix, ok := value.(model.Matrix)
	if !ok {
		return nil, warnings, badRequest("telemetry.range_query_shape", "范围查询需要返回瞬时向量的表达式")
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
	prom, base, err := m.promAPI()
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
	if err := tooManySeries(len(matrix)); err != nil {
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
	body["source"] = base.Label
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
		err = badRequest("telemetry.label_required", "请指定 label")
	case !model.LabelName(label).IsValid():
		err = badRequest("telemetry.invalid_label", "label 不是合法的标签名")
	default:
		tr, err = m.parseRange(r)
	}
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	base, err := m.baseURL(prometheusSource)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	params := url.Values{
		"start": {strconv.FormatFloat(float64(tr.start.Unix())+float64(tr.start.Nanosecond())/1e9, 'f', -1, 64)},
		"end":   {strconv.FormatFloat(float64(tr.end.Unix())+float64(tr.end.Nanosecond())/1e9, 'f', -1, 64)},
		"limit": {strconv.Itoa(maxLabelValues)},
	}
	if match := strings.TrimSpace(r.URL.Query().Get("match")); match != "" {
		params.Set("match[]", match)
	}
	var response struct {
		Status    string       `json:"status"`
		Data      []string     `json:"data"`
		Warnings  []string     `json:"warnings"`
		ErrorType v1.ErrorType `json:"errorType"`
		Error     string       `json:"error"`
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	// Grafana's Prometheus proxy rejects POST on this path, so use the shared GET client.
	err = m.getJSON(ctx, base, "/api/v1/label/"+url.PathEscape(label)+"/values", params, &response)
	var status *statusError
	if errors.As(err, &status) && (status.status == http.StatusBadRequest || status.status == http.StatusUnprocessableEntity) &&
		json.Unmarshal([]byte(status.body), &response) == nil && response.Status == "error" {
		err = &v1.Error{Type: response.ErrorType, Msg: redactAuth(response.Error, base.AuthHeader)}
	}
	if err == nil {
		switch response.Status {
		case "success":
		case "error":
			err = &v1.Error{Type: response.ErrorType, Msg: redactAuth(response.Error, base.AuthHeader)}
		default:
			err = &badResponseError{errors.New("unexpected Prometheus response status")}
		}
	}
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, list(response.Data))
}

func nonNil(warnings v1.Warnings) []string {
	if warnings == nil {
		return []string{}
	}
	return warnings
}
