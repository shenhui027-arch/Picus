package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/logpattern"
)

// esLogOverview runs log pattern mining for GET /api/v1/telemetry/logs/overview against ES/OpenSearch.
func (m *Module) esLogOverview(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	f, err := m.parseESFilterFromRequest(r)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	fault := timeRange{start: f.Start, end: f.End}
	if fault.end.Sub(fault.start) > maxFaultWindow {
		m.failES(w, r, elasticsearchSource, badRequest("telemetry.overview_window_too_wide", "故障时间窗不能超过 6 小时，请缩短"))
		return
	}
	baseline, err := overviewBaselines(q.Get("baseline"), fault)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	store, err := m.resolveESStore(q.Get("source"), f.Environment)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), overviewTimeout)
	defer cancel()

	const esOverviewFetchLimit = 2000
	faultPage, err := m.searchESPage(ctx, store, f, esOverviewFetchLimit, "desc", "", false)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	cov := faultPage.Coverage
	queries := 1
	linesRead := len(faultPage.Items)

	body := logOverview{
		Selector:   cmp.Or(strings.TrimSpace(q.Get("query")), f.Service),
		Fault:      overviewSpan{fault.start.Unix(), fault.end.Unix()},
		Baseline:   []overviewSpan{},
		Templates:  []overviewTemplate{},
		Unmerged:   []overviewUnmerged{},
		SourceKind: store.kind,
		Status:     cov.Status,
		Coverage:   &cov,
	}

	entries := make([]logpattern.Entry, 0, len(faultPage.Items))
	refByKey := make(map[string]*LogRecordRef, len(faultPage.Items))
	appendItems := func(items []logItem, window int) {
		for _, item := range items {
			lvl := logpattern.NormalizeLevel(item.Level)
			if lvl == logpattern.LevelUnknown {
				lvl = logpattern.InferLevel(item.Line)
			}
			severe := lvl == "error" || lvl == "warn" || lvl == "fatal"
			if window == logpattern.Fault {
				if severe {
					body.Lines.Fault.Severe++
				} else {
					body.Lines.Fault.Other++
				}
			} else {
				if severe {
					body.Lines.Baseline.Severe++
				} else {
					body.Lines.Baseline.Other++
				}
			}
			entries = append(entries, logpattern.Entry{
				NS:      item.ns,
				Raw:     item.Line,
				Level:   item.Level,
				Service: item.Service,
				Window:  window,
			})
			if item.RecordRef != nil {
				refByKey[strconv.FormatInt(item.ns, 10)+"\x00"+item.Line] = item.RecordRef
			}
		}
	}
	appendItems(faultPage.Items, logpattern.Fault)

	baselineSeconds := 0.0
	baselineComplete := true
	for _, span := range baseline {
		body.Baseline = append(body.Baseline, overviewSpan{span.start.Unix(), span.end.Unix()})
		baselineSeconds += span.end.Sub(span.start).Seconds()
		bf := f
		bf.Start, bf.End = span.start, span.end
		bPage, bErr := m.searchESPage(ctx, store, bf, esOverviewFetchLimit, "desc", "", false)
		queries++
		if bErr != nil {
			baselineComplete = false
			continue
		}
		linesRead += len(bPage.Items)
		cov = mergeLogCoverage(cov, bPage.Coverage)
		if !bPage.Coverage.Complete || bPage.HitsTotal > int64(len(bPage.Items)) {
			baselineComplete = false
		}
		appendItems(bPage.Items, logpattern.Baseline)
	}

	faultComplete := faultPage.Coverage.Complete && faultPage.HitsTotal <= int64(len(faultPage.Items))
	body.Status = cov.Status
	body.Coverage = &cov
	body.Scan = overviewScan{
		Queries:                queries,
		LinesRead:              linesRead,
		SevereComplete:         faultComplete && baselineComplete,
		FaultSevereComplete:    faultComplete,
		BaselineSevereComplete: baselineComplete,
		OtherSampled:           !faultComplete,
		BaselineOtherSampled:   !baselineComplete,
		Peeled:                 []overviewPeeled{},
		LimitsHit:              []string{},
		Failed:                 []overviewFailed{},
		Gaps:                   []overviewGap{},
	}
	populateESOverviewTemplates(&body, entries, refByKey, baselineSeconds, fault.end.Sub(fault.start).Seconds(), faultComplete, baselineComplete)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func populateESOverviewTemplates(body *logOverview, entries []logpattern.Entry, refByKey map[string]*LogRecordRef, baselineSec, faultSec float64, faultComplete, baselineComplete bool) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Window != entries[j].Window {
			return entries[i].Window < entries[j].Window
		}
		return entries[i].NS < entries[j].NS
	})
	miner := logpattern.NewMiner()
	for _, entry := range entries {
		miner.Add(entry)
	}
	ranked := logpattern.RankWith(miner.Templates(), [2]float64{baselineSec, faultSec}, logpattern.RankOptions{
		BaselineUnread: [2]bool{!baselineComplete, !baselineComplete},
		FaultUnread:    [2]bool{!faultComplete, !faultComplete},
	})
	for i, rt := range ranked {
		tmpl := rt.Template
		count := int64(math.Round(tmpl.Count[logpattern.Fault]))
		if i >= maxOverviewTemplates {
			body.Rest.Templates++
			body.Rest.Lines += count
			continue
		}
		samples := make([]overviewSample, 0, len(tmpl.Samples))
		for _, s := range tmpl.Samples {
			outS := overviewOutputSample(s)
			outS.RecordRef = refByKey[strconv.FormatInt(s.NS, 10)+"\x00"+s.Raw]
			samples = append(samples, outS)
		}
		body.Templates = append(body.Templates, overviewTemplate{
			ID: tmpl.ID(), Change: rt.Change, Level: tmpl.Level, Service: tmpl.Service,
			Template: tmpl.Text(), Count: count, BaselineCount: int64(math.Round(tmpl.Count[logpattern.Baseline])),
			Estimated: !faultComplete, BaselineEstimated: !baselineComplete,
			RateRatio: math.Round(rt.RateRatio*10) / 10,
			FirstNS:   strconv.FormatInt(tmpl.FirstNS, 10), LastNS: strconv.FormatInt(tmpl.LastNS, 10),
			Query:   tmpl.Anchor(),
			Samples: samples,
		})
	}
}

// esLogSamples handles GET /api/v1/telemetry/logs/samples for ES/OpenSearch.
func (m *Module) esLogSamples(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	f, err := m.parseESFilterFromRequest(r)
	var limit int
	if err == nil {
		limit, err = parseLimit(r, defaultSamples, maxSamples)
	}
	order := strings.TrimSpace(q.Get("order"))
	if order == "" {
		order = "first"
	}
	if err == nil && order != "first" && order != "latest" && order != "peak" {
		err = badRequest("telemetry.invalid_order", "order 只能是 first、latest 或 peak")
	}
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	store, err := m.resolveESStore(q.Get("source"), f.Environment)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()

	sortOrder := "asc"
	if order == "latest" {
		sortOrder = "desc"
	}
	readLimit := min(500, max(40, limit*8))
	templateText := q.Get("template")
	if templateText != "" {
		readLimit = 500
	}
	page, err := m.searchESPage(ctx, store, f, readLimit, sortOrder, "", false)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	var parsedTmpl []logpattern.Token
	if templateText != "" {
		parsedTmpl = logpattern.ParseTemplate(templateText)
	}
	cov := page.Coverage
	body := logSamplesBody{
		Items:      []logSampleItem{},
		Query:      cmp.Or(q.Get("query"), f.Keyword),
		Start:      f.Start.Unix(),
		End:        f.End.Unix(),
		Read:       len(page.Items),
		More:       page.HitsTotal > int64(len(page.Items)),
		SourceKind: store.kind,
		Status:     cov.Status,
		Coverage:   &cov,
	}
	for _, item := range page.Items {
		if templateText != "" && !logpattern.Matches(parsedTmpl, item.Line) {
			body.Dropped++
			continue
		}
		body.Matched++
		if len(body.Items) >= limit {
			body.More = true
			continue
		}
		body.Items = append(body.Items, logSampleItem{
			NS:        item.NS,
			Time:      item.Time,
			Line:      truncateLogLine(item.Line, 4000),
			Level:     item.Level,
			Service:   item.Service,
			TraceID:   item.TraceID,
			Labels:    item.Labels,
			RecordRef: item.RecordRef,
		})
	}
	body.Total = len(body.Items)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// esRunAgg executes a read-only zero-hit aggregation query on ES/OpenSearch.
func (m *Module) esRunAgg(ctx context.Context, store esStoreResolved, f esQueryFilter, aggs map[string]any) (esSearchResponse, error) {
	indices, err := resolveAllowedIndices(f.Indices, store.cfg.Indices)
	if err != nil {
		return esSearchResponse{}, err
	}
	body := map[string]any{
		"size":             0,
		"query":            buildESBoolQuery(store.cfg, f),
		"track_total_hits": true,
		"aggs":             aggs,
	}
	var resp esSearchResponse
	path := "/" + escapeIndicesPath(indices) + "/_search"
	if _, _, err := m.esRequestJSON(ctx, store.component, http.MethodPost, path, body, &resp); err != nil {
		return esSearchResponse{}, err
	}
	return resp, nil
}

func (m *Module) esLogStats(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	f, err := m.parseESFilterFromRequest(r)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	store, err := m.resolveESStore(q.Get("source"), f.Environment)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	tr := timeRange{f.Start, f.End}
	step := max(1, (tr.seconds()+statsBuckets-1)/statsBuckets)
	fields := store.cfg.EffectiveFields()

	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	resp, err := m.esRunAgg(ctx, store, f, map[string]any{
		"by_level": map[string]any{"terms": map[string]any{"field": fields.Level, "size": 20}},
		"by_service": map[string]any{
			"terms": map[string]any{"field": fields.Service, "size": maxStatsServices + 1},
			"aggs": map[string]any{
				"levels": map[string]any{"terms": map[string]any{"field": fields.Level, "size": 20}},
			},
		},
		"timeline": map[string]any{
			"date_histogram": map[string]any{"field": fields.Timestamp, "fixed_interval": strconv.Itoa(step) + "s"},
			"aggs": map[string]any{
				"levels": map[string]any{"terms": map[string]any{"field": fields.Level, "size": 20}},
			},
		},
	})
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	var aggs struct {
		ByLevel struct {
			Buckets []struct {
				Key      string `json:"key"`
				DocCount int64  `json:"doc_count"`
			} `json:"buckets"`
		} `json:"by_level"`
		ByService struct {
			Buckets []struct {
				Key      string `json:"key"`
				DocCount int64  `json:"doc_count"`
				Levels   struct {
					Buckets []struct {
						Key      string `json:"key"`
						DocCount int64  `json:"doc_count"`
					} `json:"buckets"`
				} `json:"levels"`
			} `json:"buckets"`
		} `json:"by_service"`
		Timeline struct {
			Buckets []struct {
				Key    int64 `json:"key"`
				Levels struct {
					Buckets []struct {
						Key      string `json:"key"`
						DocCount int64  `json:"doc_count"`
					} `json:"buckets"`
				} `json:"levels"`
			} `json:"buckets"`
		} `json:"timeline"`
	}
	_ = json.Unmarshal(resp.Aggregations, &aggs)

	cov := buildCoverage(resp, nil)
	body := logStatsBody{
		ServiceLabel: fields.Service, Total: resp.Hits.Total.Value,
		Levels: []statsLevel{}, Services: []statsService{}, Points: []statsPoint{}, Step: step,
	}
	for _, b := range aggs.ByLevel.Buckets {
		body.Levels = append(body.Levels, statsLevel{Level: statsLevelName(b.Key), Count: b.DocCount})
	}
	sort.Slice(body.Levels, func(i, j int) bool { return levelRank(body.Levels[i].Level) < levelRank(body.Levels[j].Level) })
	for _, b := range aggs.ByService.Buckets {
		lvls := map[string]int64{}
		for _, lb := range b.Levels.Buckets {
			lvls[statsLevelName(lb.Key)] += lb.DocCount
		}
		body.Services = append(body.Services, statsService{Service: b.Key, Count: b.DocCount, Levels: lvls})
	}
	for _, b := range aggs.Timeline.Buckets {
		counts := map[string]int64{}
		for _, lb := range b.Levels.Buckets {
			counts[statsLevelName(lb.Key)] += lb.DocCount
		}
		body.Points = append(body.Points, statsPoint{Time: b.Key, Counts: counts})
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"service_label": body.ServiceLabel,
		"total":         body.Total,
		"levels":        body.Levels,
		"services":      body.Services,
		"step":          body.Step,
		"points":        body.Points,
		"source_kind":   store.kind,
		"status":        cov.Status,
		"coverage":      cov,
	})
}

func (m *Module) esLogVolume(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	f, err := m.parseESFilterFromRequest(r)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	store, err := m.resolveESStore(q.Get("source"), f.Environment)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	tr := timeRange{f.Start, f.End}
	step := max(1, (tr.seconds()+volumeBuckets-1)/volumeBuckets)
	fields := store.cfg.EffectiveFields()

	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	resp, err := m.esRunAgg(ctx, store, f, map[string]any{
		"timeline": map[string]any{
			"date_histogram": map[string]any{"field": fields.Timestamp, "fixed_interval": strconv.Itoa(step) + "s"},
			"aggs": map[string]any{
				"levels": map[string]any{"terms": map[string]any{"field": fields.Level, "size": 20}},
			},
		},
	})
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	var aggs struct {
		Timeline struct {
			Buckets []struct {
				Key    int64 `json:"key"`
				Levels struct {
					Buckets []struct {
						Key      string `json:"key"`
						DocCount int64  `json:"doc_count"`
					} `json:"buckets"`
				} `json:"levels"`
			} `json:"buckets"`
		} `json:"timeline"`
	}
	_ = json.Unmarshal(resp.Aggregations, &aggs)

	byLevel := map[string][]point{}
	var total float64
	for _, tb := range aggs.Timeline.Buckets {
		for _, lb := range tb.Levels.Buckets {
			lvl := statsLevelName(lb.Key)
			byLevel[lvl] = append(byLevel[lvl], point{ms: tb.Key, value: float64(lb.DocCount)})
			total += float64(lb.DocCount)
		}
	}
	items := make([]volumeItem, 0, len(byLevel))
	for lvl, pts := range byLevel {
		items = append(items, volumeItem{Level: lvl, Points: pts})
	}
	sort.SliceStable(items, func(i, j int) bool { return levelRank(items[i].Level) < levelRank(items[j].Level) })
	cov := buildCoverage(resp, nil)
	body := list(items)
	body["step"] = step
	body["count"] = total
	body["source_kind"] = store.kind
	body["status"] = cov.Status
	body["coverage"] = cov
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) esLogFacets(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	f, err := m.parseESFilterFromRequest(r)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	store, err := m.resolveESStore(q.Get("source"), f.Environment)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	fields := store.cfg.EffectiveFields()
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	resp, err := m.esRunAgg(ctx, store, f, map[string]any{
		"services": map[string]any{"terms": map[string]any{"field": fields.Service, "size": maxFacetValues}},
		"levels":   map[string]any{"terms": map[string]any{"field": fields.Level, "size": maxFacetValues}},
	})
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	var aggs struct {
		Services struct {
			Buckets []struct {
				Key      string `json:"key"`
				DocCount int64  `json:"doc_count"`
			} `json:"buckets"`
		} `json:"services"`
		Levels struct {
			Buckets []struct {
				Key      string `json:"key"`
				DocCount int64  `json:"doc_count"`
			} `json:"buckets"`
		} `json:"levels"`
	}
	_ = json.Unmarshal(resp.Aggregations, &aggs)

	toVals := func(bs []struct {
		Key      string `json:"key"`
		DocCount int64  `json:"doc_count"`
	}) []facetValue {
		out := make([]facetValue, 0, len(bs))
		for _, b := range bs {
			out = append(out, facetValue{Value: b.Key, Count: b.DocCount})
		}
		return out
	}
	cov := buildCoverage(resp, nil)
	body := list([]facet{
		{Label: fields.Service, Title: "服务", Values: toVals(aggs.Services.Buckets)},
		{Label: fields.Level, Title: "级别", Values: toVals(aggs.Levels.Buckets)},
	})
	body["source_kind"] = store.kind
	body["status"] = cov.Status
	body["coverage"] = cov
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) esLogLabels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	f, err := m.parseESFilterFromRequest(r)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	store, err := m.resolveESStore(q.Get("source"), f.Environment)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	fields := store.cfg.EffectiveFields()
	targetField := fields.Service
	if label := strings.TrimSpace(q.Get("label")); label != "" {
		switch label {
		case "service", "service_name":
			targetField = fields.Service
		case "level", "detected_level":
			targetField = fields.Level
		case "host", "host_name":
			targetField = fields.Host
		case "environment", "deployment_environment":
			targetField = fields.Environment
		default:
			if !config.ValidLogFieldName(label) {
				m.failES(w, r, store.source, badRequest("telemetry.invalid_label", "label 不是合法的字段名"))
				return
			}
			targetField = label
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	resp, err := m.esRunAgg(ctx, store, f, map[string]any{
		"values": map[string]any{"terms": map[string]any{"field": targetField, "size": 200}},
	})
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	var aggs struct {
		Values struct {
			Buckets []struct {
				Key string `json:"key"`
			} `json:"buckets"`
		} `json:"values"`
	}
	_ = json.Unmarshal(resp.Aggregations, &aggs)
	vals := make([]string, 0, len(aggs.Values.Buckets))
	for _, b := range aggs.Values.Buckets {
		if b.Key != "" {
			vals = append(vals, b.Key)
		}
	}
	sort.Strings(vals)
	cov := buildCoverage(resp, nil)
	body := list([]map[string]any{{"name": targetField, "values": vals}})
	body["source_kind"] = store.kind
	body["status"] = cov.Status
	body["coverage"] = cov
	httpapi.WriteJSON(w, http.StatusOK, body)
}
