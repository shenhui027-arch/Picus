package telemetry

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"github.com/prometheus/common/model"
	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type apmBucket struct {
	UpperMS *float64 `json:"upper_ms"` // null is +Inf
	Points  []point  `json:"points"`
}

// The heatmap uses per-bucket (not cumulative) increments. Apdex interpolates within each
// classic bucket, like a histogram quantile. The open-ended bucket cannot be interpolated.
func apmDistribution(matrix model.Matrix, threshold float64) ([]apmBucket, []point) {
	type bucket struct {
		bound  float64
		values map[int64]float64
	}
	var buckets []bucket
	times := map[int64]bool{}
	for _, stream := range matrix {
		bound, err := strconv.ParseFloat(string(stream.Metric["le"]), 64)
		if err != nil || math.IsNaN(bound) || bound < 0 {
			continue
		}
		b := bucket{bound: bound, values: make(map[int64]float64, len(stream.Values))}
		for _, v := range stream.Values {
			t := int64(v.Timestamp)
			b.values[t] = float64(v.Value)
			times[t] = true
		}
		buckets = append(buckets, b)
	}
	slices.SortFunc(buckets, func(a, b bucket) int { return cmp.Compare(a.bound, b.bound) })
	var ordered []int64
	for t := range times {
		ordered = append(ordered, t)
	}
	slices.Sort(ordered)
	heat := make([]apmBucket, len(buckets))
	for i, b := range buckets {
		heat[i] = apmBucket{finiteMetric(b.bound * 1000), make([]point, 0, len(ordered))}
	}
	apdex := make([]point, 0, len(ordered))
	for _, t := range ordered {
		previous, bound := 0.0, 0.0
		satisfied, tolerating := math.NaN(), math.NaN()
		complete := true
		for i, b := range buckets {
			count, ok := b.values[t]
			if !ok {
				count = math.NaN()
			}
			delta := count - previous
			if math.IsInf(delta, 0) || delta < -1e-9*max(1, count) {
				delta = math.NaN()
			}
			if math.IsNaN(delta) {
				complete = false
			}
			heat[i].Points = append(heat[i].Points, point{t, max(0, delta)})
			if !math.IsInf(b.bound, 1) {
				if threshold <= b.bound && math.IsNaN(satisfied) {
					satisfied = count
					if threshold < b.bound {
						satisfied = previous + delta*(threshold-bound)/(b.bound-bound)
					}
				}
				if target := 4 * threshold; target <= b.bound && math.IsNaN(tolerating) {
					tolerating = count
					if target < b.bound {
						tolerating = previous + delta*(target-bound)/(b.bound-bound)
					}
				}
			}
			previous, bound = count, b.bound
		}
		value := math.NaN()
		if complete && math.IsInf(bound, 1) && previous > 0 {
			last := len(buckets) - 2
			if last >= 0 && buckets[last].values[t] == previous {
				// No observations in +Inf: any threshold past the last finite bound counts all samples.
				if math.IsNaN(satisfied) {
					satisfied = previous
				}
				if math.IsNaN(tolerating) {
					tolerating = previous
				}
			}
			value = min(1, max(0, (satisfied+tolerating)/(2*previous)))
		}
		apdex = append(apdex, point{t, value})
	}
	return heat, apdex
}

func (m *Module) apmLatency(w http.ResponseWriter, r *http.Request, _ auth.User) {
	selector, err := apmSelect(r.URL.Query(), "latency")
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	tr, err := m.parseRange(r)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	step, err := parseStep(r, tr)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	step = min(tr.seconds(), max(60, step, defaultStep(tr.seconds())))
	if r.URL.Query().Get("summary") == "1" {
		step = tr.seconds()
	}
	windows := max(1, int(tr.end.Sub(tr.start)/time.Second)/step)
	pointsRange := timeRange{tr.end.Add(-time.Duration((windows-1)*step) * time.Second), tr.end}
	prom, base, err := m.promAPI()
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	if err := m.bindAPMTrace(ctx, prom, base, tr, r.URL.Query(), &selector); err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	calls, errors, hist := selector.red("increase", step, 0)
	names := []string{"requests", "error_rate", "p50_ms", "p95_ms", "p99_ms", "buckets"}
	queries := []string{calls, errors, selector.quantile("0.50", hist), selector.quantile("0.95", hist), selector.quantile("0.99", hist), hist}
	matrices := make([]model.Matrix, len(queries))
	warnings := make([]v1.Warnings, len(queries))
	var baseline []apmBaselineRow
	var baselineWarnings []v1.Warnings
	g, ctx := errgroup.WithContext(ctx)
	if r.URL.Query().Get("baseline") == "1" && tr.end.Sub(tr.start) <= 24*time.Hour {
		g.Go(func() error {
			var err error
			baseline, baselineWarnings, err = m.queryApmBaseline(ctx, prom, selector, tr)
			if err != nil {
				baseline = nil
				baselineWarnings = append(baselineWarnings, v1.Warnings{apmBaselineUnavailable})
			}
			return nil
		})
	}
	for i, query := range queries {
		g.Go(func() error {
			var err error
			matrices[i], warnings[i], err = m.rangeMatrix(ctx, prom, query, pointsRange, step)
			if err == nil {
				err = tooManySeries(len(matrices[i]))
			}
			return err
		})
	}
	if err := g.Wait(); err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	series := map[string][]point{}
	for i, name := range names[:len(names)-1] {
		series[name] = []point{}
		for _, stream := range matrices[i] {
			for _, v := range stream.Values {
				series[name] = append(series[name], point{int64(v.Timestamp), float64(v.Value)})
			}
		}
	}
	threshold := m.apm.ApdexThreshold.Seconds()
	buckets := matrices[len(names)-1]
	if selector.metricGroup().durationMillis {
		for _, series := range buckets {
			if bound, err := strconv.ParseFloat(string(series.Metric["le"]), 64); err == nil {
				series.Metric["le"] = model.LabelValue(strconv.FormatFloat(bound/1000, 'g', -1, 64))
			}
		}
	}
	heat, apdex := apmDistribution(buckets, threshold)
	series["apdex"] = apdex
	body := map[string]any{
		"source": base.Label, "window": apmWindow(tr), "step": step, "apdex_threshold_ms": threshold * 1000,
		"series": series, "heatmap": heat, "warnings": apmWarnings(append(warnings, baselineWarnings...)),
	}
	if baseline != nil {
		body["baseline"] = baseline
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}

type apmAlertTemplate struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Expr      string  `json:"expr"`
	For       string  `json:"for"`
	Unit      string  `json:"unit"`
	Threshold float64 `json:"threshold"`
}

func (m *Module) apmAlertTemplates(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	s, err := apmSelect(q, "alert-templates")
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	prom, base, _ := m.promAPI()
	now := m.now()
	if err := m.bindAPMTrace(ctx, prom, base, timeRange{now.Add(-traceDialectWindow), now}, q, &s); err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	rate, errors, hist := s.red("rate", 300, 0)
	previous := s.aggregate(s.trace.span.requests, "", "rate", 300, 7, false)
	items := []apmAlertTemplate{
		{"error_rate", "APMErrorRateHigh", errors + " > 0.05", "5m", "ratio", 0.05},
		{"p95", "APMP95High", s.quantile("0.95", hist) + " > 1000", "5m", "ms", 1000},
		{"traffic_drop", "APMTrafficDrop", rate + " / (" + previous + " > 0) < 0.5", "10m", "ratio", 0.5},
	}
	body := list(items)
	body["scope"] = "service"
	labels := map[string]string{"service_name": q.Get("service")}
	if q.Get("endpoint") != "" {
		body["scope"] = "endpoint"
		labels["span_name"] = q.Get("endpoint")
	}
	for _, field := range [][2]string{{"namespace", "service_namespace"}, {"environment", "deployment_environment"}, {"instance", "service_instance_id"}} {
		if value := q.Get(field[0]); value != "" {
			labels[field[1]] = value
		}
	}
	body["labels"] = labels
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) apmBaseline(w http.ResponseWriter, r *http.Request, _ auth.User) {
	s, err := apmSelect(r.URL.Query(), "baseline")
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	tr, err := m.parseRange(r)
	if err == nil && tr.end.Sub(tr.start) > 24*time.Hour {
		err = badRequest("telemetry.apm_baseline_range", "基线窗口不能超过 24 小时")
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
	if err := m.bindAPMTrace(ctx, prom, base, tr, r.URL.Query(), &s); err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	items, warnings, err := m.queryApmBaseline(ctx, prom, s, tr)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	body := list(items)
	body["source"], body["warnings"], body["window"] = base.Label, apmWarnings(warnings), apmWindow(tr)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

type apmBaselineRow struct {
	Metric  string      `json:"metric"`
	Current *float64    `json:"current"`
	Mean    *float64    `json:"baseline"`
	Change  *float64    `json:"change_ratio"`
	History [7]*float64 `json:"history"`
	Samples int         `json:"samples"`
}

func (m *Module) queryApmBaseline(ctx context.Context, prom v1.API, s apmSelector, tr timeRange) ([]apmBaselineRow, []v1.Warnings, error) {
	items := []apmBaselineRow{{Metric: "rps"}, {Metric: "error_rate"}, {Metric: "p95_ms"}}
	terms := make([][]string, len(items))
	for day := 0; day <= 7; day++ {
		rate, errors, hist := s.red("rate", tr.seconds(), day)
		for i, expr := range []string{rate, errors, s.quantile("0.95", hist)} {
			terms[i] = append(terms[i], fmt.Sprintf(`label_replace(%s, "day", "%d", "", "")`, expr, day))
		}
	}
	warnings := make([]v1.Warnings, len(items))
	g, ctx := errgroup.WithContext(ctx)
	for i := range items {
		g.Go(func() error {
			vector, warn, err := m.instantVector(ctx, prom, strings.Join(terms[i], " or "), tr.end)
			warnings[i] = warn
			if err != nil {
				return err
			}
			item := &items[i]
			for _, sample := range vector {
				day, err := strconv.Atoi(string(sample.Metric["day"]))
				if err != nil || day < 0 || day > len(item.History) {
					continue
				}
				value := finiteMetric(float64(sample.Value))
				if day == 0 {
					item.Current = value
				} else {
					item.History[day-1] = value
				}
			}
			sum := 0.0
			for _, value := range item.History {
				if value != nil {
					sum += *value
					item.Samples++
				}
			}
			if item.Samples > 0 {
				mean := sum / float64(item.Samples)
				item.Mean = finiteMetric(mean)
				if mean > 0 && item.Current != nil {
					item.Change = finiteMetric(*item.Current/mean - 1)
				}
			}
			return nil
		})
	}
	err := g.Wait()
	return items, warnings, err
}
