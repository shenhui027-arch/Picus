package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/httpapi"
)

type logStatsBody struct {
	ServiceLabel  string         `json:"service_label"`
	Total         int64          `json:"total"`
	Levels        []statsLevel   `json:"levels"`
	Services      []statsService `json:"services"`
	OtherServices *statsOther    `json:"other_services,omitempty"`
	Step          int            `json:"step"`
	Points        []statsPoint   `json:"points"`
}

type statsLevel struct {
	Level string `json:"level"`
	Count int64  `json:"count"`
}

type statsService struct {
	Service string           `json:"service"`
	Count   int64            `json:"count"`
	Levels  map[string]int64 `json:"levels"`
}

type statsOther struct {
	Services int   `json:"services"`
	Count    int64 `json:"count"`
}

type statsPoint struct {
	Time   int64            `json:"time"`
	Counts map[string]int64 `json:"counts"`
}

type lokiVectorSample struct {
	Metric map[string]string `json:"metric"`
	Value  [2]any            `json:"value"`
}

type lokiMatrixSeries struct {
	Metric map[string]string `json:"metric"`
	Values [][2]any          `json:"values"`
}

// Count queries must not turn malformed or non-finite samples into plausible zeroes.
func lokiCountValue(value [2]any) (point, error) {
	p, ok := samplePoint(value)
	if !ok || math.IsNaN(p.value) || math.IsInf(p.value, 0) || p.value < 0 || p.value >= float64(math.MaxInt64) {
		return point{}, &badResponseError{fmt.Errorf("invalid Loki count sample %v", value)}
	}
	ts, ok := value[0].(float64)
	if !ok || math.IsNaN(ts) || math.IsInf(ts, 0) || math.Abs(ts) >= float64(math.MaxInt64)/1000 {
		return point{}, &badResponseError{fmt.Errorf("invalid Loki sample time %v", value[0])}
	}
	return p, nil
}

func statsLevelName(level string) string {
	if level == "" {
		return "unknown"
	}
	return strings.ToLower(level)
}

func (l lokiLogs) stats(w http.ResponseWriter, r *http.Request) {
	m := l.Module
	query, err := requireQuery(r)
	var tr timeRange
	if err == nil {
		tr, err = m.parseRange(r)
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	step := max(1, (tr.seconds()+statsBuckets-1)/statsBuckets)
	query, _ = lokiHostQuery(r, query)
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	serviceLabel := m.lokiServiceLabel(ctx)
	var vector []lokiVectorSample
	var matrix []lokiMatrixSeries
	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() error {
		kind, raw, _, err := m.lokiGet(groupCtx, "/loki/api/v1/query", url.Values{
			"query": {fmt.Sprintf("sum by (%s, %s, %s) (count_over_time((%s)[%ds]))", serviceLabel, levelLabel, textLevelLabel, query, tr.seconds())},
			"time":  {nanos(tr.end)},
		})
		if err != nil {
			return err
		}
		if kind != "vector" {
			return &badResponseError{fmt.Errorf("unexpected result type %q", kind)}
		}
		if err := json.Unmarshal(raw, &vector); err != nil {
			return &badResponseError{err}
		}
		return nil
	})
	group.Go(func() error {
		first := tr.start.Add(time.Duration(step) * time.Second)
		if first.After(tr.end) {
			first = tr.end
		}
		kind, raw, _, err := m.lokiGet(groupCtx, "/loki/api/v1/query_range", url.Values{
			"query": {fmt.Sprintf("sum by (%s, %s) (count_over_time((%s)[%ds]))", levelLabel, textLevelLabel, query, step)},
			"start": {nanos(first)},
			"end":   {nanos(tr.end)},
			"step":  {strconv.Itoa(step)},
		})
		if err != nil {
			return err
		}
		if kind != "matrix" {
			return &badResponseError{fmt.Errorf("unexpected result type %q", kind)}
		}
		if err := json.Unmarshal(raw, &matrix); err != nil {
			return &badResponseError{err}
		}
		return nil
	})
	if err := group.Wait(); err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	body := logStatsBody{
		ServiceLabel: serviceLabel, Levels: []statsLevel{}, Services: []statsService{}, Points: []statsPoint{}, Step: step,
	}
	levels := make(map[string]int64)
	services := make(map[string]*statsService)
	for _, s := range vector {
		p, err := lokiCountValue(s.Value)
		if err != nil {
			m.fail(w, r, lokiSource, err)
			return
		}
		count := int64(math.Round(p.value))
		level := statsLevelName(logLevel(s.Metric))
		service := s.Metric[serviceLabel]
		if service == "" {
			service = "(无 " + serviceLabel + ")"
		}
		if services[service] == nil {
			services[service] = &statsService{Service: service, Levels: make(map[string]int64)}
		}
		services[service].Count += count
		services[service].Levels[level] += count
		levels[level] += count
		body.Total += count
	}
	for level, count := range levels {
		body.Levels = append(body.Levels, statsLevel{level, count})
	}
	sort.Slice(body.Levels, func(i, j int) bool {
		a, b := body.Levels[i].Level, body.Levels[j].Level
		if levelRank(a) != levelRank(b) {
			return levelRank(a) < levelRank(b)
		}
		return a < b
	})
	for _, service := range services {
		body.Services = append(body.Services, *service)
	}
	body.limitServices()
	points := make(map[int64]map[string]int64)
	for _, s := range matrix {
		for _, value := range s.Values {
			p, err := lokiCountValue(value)
			if err != nil {
				m.fail(w, r, lokiSource, err)
				return
			}
			if points[p.ms] == nil {
				points[p.ms] = make(map[string]int64)
			}
			if count := int64(math.Round(p.value)); count > 0 {
				points[p.ms][statsLevelName(logLevel(s.Metric))] += count
			}
		}
	}
	for ms, counts := range points {
		body.Points = append(body.Points, statsPoint{ms, counts})
	}
	sort.Slice(body.Points, func(i, j int) bool { return body.Points[i].Time < body.Points[j].Time })
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// Keep the public service limit and the omitted totals identical across log adapters.
func (body *logStatsBody) limitServices() {
	sort.Slice(body.Services, func(i, j int) bool {
		a, b := body.Services[i], body.Services[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Service < b.Service
	})
	if len(body.Services) > maxStatsServices {
		body.OtherServices = &statsOther{Services: len(body.Services) - maxStatsServices}
		for _, service := range body.Services[maxStatsServices:] {
			body.OtherServices.Count += service.Count
		}
		body.Services = body.Services[:maxStatsServices]
	}
}
