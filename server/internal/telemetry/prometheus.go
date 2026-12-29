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

// The console substitutes $sel with the matchers for the selected object.
func panelsFor(object string, caps Capabilities) panelSet {
	return panelsForSchema(object, "", caps)
}

func panelsForSchema(object, schema string, caps Capabilities) panelSet {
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

	dir := activeDialects.Load()
	schemas := strings.Split(obj.Schema, "+")
	owners := dir.byObject[object]
	supports := func(owner *Dialect, schema string) bool {
		return schema == owner.Dialect || slices.ContainsFunc(owner.Borrow, func(b Borrow) bool { return schema == b.From })
	}
	if schema != "" && (!slices.Contains(schemas, schema) || !slices.ContainsFunc(owners, func(owner *Dialect) bool {
		return supports(owner, schema)
	})) {
		schema = ""
	}
	probed := make(map[string]SeriesCaps, len(obj.Series))
	for _, series := range obj.Series {
		probed[series.Name] = series
	}
	for _, owner := range owners {
		if schema != "" && !supports(owner, schema) {
			continue
		}
		var matched []string
		for _, name := range schemas {
			if supports(owner, name) {
				matched = append(matched, name)
			}
		}
		if len(matched) == 0 {
			continue
		}
		labels, ok := obj.LabelsBySchema[owner.Dialect]
		if !ok {
			labels = obj.Labels
		}
		set := panelSet{Object: object, Schema: strings.Join(matched, "+"), Items: []panel{}}
		if selector := owner.Selector; selector != nil {
			set.HostLabel = labels[selector.Role]
			set.HostMetric = dir.metrics[selector.Metric].actual
		}
		if out.Schema == "" {
			out = set
		}
		if slices.ContainsFunc(owner.PanelsRequire, func(role string) bool { return labels[role] == "" }) {
			continue
		}
		for _, capability := range owner.Capabilities {
			if capability.Use != "" || slices.ContainsFunc(capability.Requires, func(name string) bool {
				return !probed[dir.metrics[name].actual].Present
			}) {
				continue
			}
			query, legend, err := dir.renderCapability(owner, capability, labels, probed, "")
			if err == nil {
				set.Items = append(set.Items, panel{capability.ID, capability.Title, query, capability.Unit, legend})
			}
		}
		if len(set.Items) > 0 {
			return set
		}
	}
	return out
}

func (m *Module) metricPanels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	params := r.URL.Query()
	object := params.Get("object")
	if object == "" {
		object = ObjectHost
	}
	last := m.capabilities.last.Load()
	schema := params.Get("schema")
	set := panelsForSchema(object, schema, m.Capabilities(r.Context()))
	// An exporter may start after the hourly probe. Recheck an empty cached
	// panel set once, without probing again on every dashboard poll.
	if len(set.Items) == 0 && last != nil && last.caps.Error == "" && slices.Contains(objectKinds, object) &&
		!m.now().Before(last.panelRetryAfter) && r.Context().Err() == nil {
		caps, _ := m.probe(r.Context(), true, last)
		set = panelsForSchema(object, schema, caps)
	}
	httpapi.WriteJSON(w, http.StatusOK, set)
}

// promAPI builds a client and returns the source setting it used.
func (m *Module) promAPI() (v1.API, config.Component, error) {
	client, base, err := m.promClient()
	if err != nil {
		return nil, base, err
	}
	return v1.NewAPI(client), base, nil
}

func (m *Module) promClient() (api.Client, config.Component, error) {
	base, err := m.baseURL(prometheusSource)
	if err != nil {
		return nil, base, err
	}
	client, err := api.NewClient(api.Config{Address: base.URL, Client: m.httpClient(base, &limitTransport{base: defaultTransport, max: m.maxBody})})
	if err != nil {
		return nil, base, &userError{status: http.StatusServiceUnavailable, code: "telemetry.prometheus_url_invalid", message: "Prometheus 的地址不合法，请到「设置 → 数据源」修改"}
	}
	return client, base, nil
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
	Labels   map[string]string `json:"labels"`
	Points   []point           `json:"points"`
	StepMS   int64             `json:"step_ms"`
	Coverage *SeriesCoverage   `json:"coverage,omitempty"`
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
	window := [2]float64{float64(tr.start.UnixMilli()), float64(tr.end.UnixMilli())}
	var observed []float64
	for _, series := range matrix {
		item := rangeItem{Labels: labelMap(series.Metric), Points: make([]point, 0, len(series.Values)), StepMS: int64(step) * 1000}
		observed = observed[:0]
		for _, sample := range series.Values {
			item.Points = append(item.Points, point{int64(sample.Timestamp), float64(sample.Value)})
			if nullable(float64(sample.Value)) != nil {
				observed = append(observed, float64(sample.Timestamp))
			}
		}
		item.Coverage = MeasureSeriesCoverage(window, float64(item.StepMS), observed)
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
