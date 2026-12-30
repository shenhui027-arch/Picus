package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/logpattern"
)

type esSampleKey struct {
	service string
	level   string
	sample  logpattern.Sample
}

func esTemplateLevel(item logItem) string {
	if level := logpattern.NormalizeLevel(item.Level); level != logpattern.LevelUnknown {
		return level
	}
	return logpattern.InferLevel(item.Line)
}

// A sample can move from the fault to a baseline window, but never to another
// source configuration or a broader set of filters.
func (m *Module) esSampleSnapshot(store esStoreResolved, f esQueryFilter) string {
	f.Start, f.End = time.Time{}, time.Time{}
	return m.esQueryFingerprint(store, f.Indices, f, "")
}

// esLogOverview runs log pattern mining for GET /api/v1/telemetry/logs/overview against ES/OpenSearch.
func (s indexedLogs) overview(w http.ResponseWriter, r *http.Request) {
	m := s.Module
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
		Selector:       cmp.Or(strings.TrimSpace(q.Get("query")), f.Service),
		Fault:          overviewSpan{fault.start.Unix(), fault.end.Unix()},
		Baseline:       []overviewSpan{},
		Templates:      []overviewTemplate{},
		Unmerged:       []overviewUnmerged{},
		SourceKind:     store.kind,
		SourceSnapshot: m.esSampleSnapshot(store, f),
		Status:         cov.Status,
		Coverage:       &cov,
	}

	entries := make([]logpattern.Entry, 0, len(faultPage.Items))
	refByKey := make(map[esSampleKey]*LogRecordRef, len(faultPage.Items))
	appendItems := func(items []logItem, window int) {
		for _, item := range items {
			lvl := esTemplateLevel(item)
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
				key := esSampleKey{item.Service, lvl, logpattern.Sample{NS: item.ns, Raw: item.Line}}
				if prior, seen := refByKey[key]; !seen {
					refByKey[key] = item.RecordRef
				} else if prior != nil && *prior != *item.RecordRef {
					// Template samples retain text and time, not document identity.
					// Never attach an arbitrary original to an ambiguous sample.
					refByKey[key] = nil
				}
			}
		}
	}
	appendItems(faultPage.Items, logpattern.Fault)

	baselineSeconds := 0.0
	baselineComplete := true
	failed := []overviewFailed{}
	for _, span := range baseline {
		body.Baseline = append(body.Baseline, overviewSpan{span.start.Unix(), span.end.Unix()})
		baselineSeconds += span.end.Sub(span.start).Seconds()
		bf := f
		bf.Start, bf.End = span.start, span.end
		bPage, bErr := m.searchESPage(ctx, store, bf, esOverviewFetchLimit, "desc", "", false)
		queries++
		if bErr != nil {
			baselineComplete = false
			failure := esFailureCoverage(bErr)
			cov = MergeLogCoverage(cov, failure)
			failed = append(failed, overviewFailed{Query: "baseline", Error: failure.Status})
			continue
		}
		linesRead += len(bPage.Items)
		cov = MergeLogCoverage(cov, bPage.Coverage)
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
		Failed:                 failed,
		Gaps:                   []overviewGap{},
	}
	populateESOverviewTemplates(&body, q.Get("query"), entries, refByKey, baselineSeconds, fault.end.Sub(fault.start).Seconds(), faultComplete, baselineComplete)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func populateESOverviewTemplates(body *logOverview, query string, entries []logpattern.Entry, refByKey map[esSampleKey]*LogRecordRef, baselineSec, faultSec float64, faultComplete, baselineComplete bool) {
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
			outS.RecordRef = refByKey[esSampleKey{tmpl.Service, tmpl.Level, s}]
			samples = append(samples, outS)
		}
		body.Templates = append(body.Templates, overviewTemplate{
			ID: tmpl.ID(), Change: rt.Change, Level: tmpl.Level, Service: tmpl.Service,
			Template: tmpl.Text(), Count: count, BaselineCount: int64(math.Round(tmpl.Count[logpattern.Baseline])),
			Estimated: !faultComplete, BaselineEstimated: !baselineComplete,
			RateRatio: math.Round(rt.RateRatio*10) / 10,
			FirstNS:   strconv.FormatInt(tmpl.FirstNS, 10), LastNS: strconv.FormatInt(tmpl.LastNS, 10),
			Query:   query,
			Anchor:  tmpl.Anchor(),
			Samples: samples,
		})
	}
}

// samples handles GET /api/v1/telemetry/logs/samples for ES/OpenSearch.
func (s indexedLogs) samples(w http.ResponseWriter, r *http.Request) {
	m := s.Module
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
	if snapshot := q.Get("source_snapshot"); snapshot != "" && snapshot != m.esSampleSnapshot(store, f) {
		m.failES(w, r, store.source, badRequest("telemetry.invalid_log_sample", "日志数据源或筛选条件已改变，请重新查询日志概览"))
		return
	}
	// An anchor comes from a log line. Treat it as a literal phrase even when
	// it looks like a selector or a pipeline stage.
	if anchor := q.Get("anchor"); anchor != "" {
		f.IncludePhrases = append(f.IncludePhrases, anchor)
	}
	if q.Has("template_service") {
		service := q.Get("template_service")
		f.templateService = &service
	}
	f.templateLevel = q.Get("template_level")
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()

	sortOrder := "asc"
	coverage := LogCoverage{Status: "complete", Complete: true}
	if order == "latest" {
		sortOrder = "desc"
	} else if order == "peak" && f.End.Sub(f.Start) > time.Minute {
		// Find the busiest minute across the full query, not just the first page.
		field := store.cfg.EffectiveFields().Timestamp
		resp, err := m.esRunAgg(ctx, store, f, map[string]any{
			"minutes": map[string]any{"date_histogram": map[string]any{
				"field": field, "fixed_interval": "60s", "min_doc_count": 1,
				"offset": strconv.FormatInt(f.Start.UnixMilli()%60000, 10) + "ms",
			}},
		})
		if err != nil {
			m.failES(w, r, store.source, err)
			return
		}
		coverage = buildCoverage(resp, nil)
		var peak, count int64
		for _, b := range resp.Aggregations["minutes"].Buckets {
			if b.DocCount > count || (b.DocCount == count && b.ms < peak) {
				peak, count = b.ms, b.DocCount
			}
		}
		if count > 0 {
			start := time.UnixMilli(peak)
			if start.After(f.Start) {
				f.Start = start
			}
			if end := start.Add(time.Minute - time.Nanosecond); end.Before(f.End) {
				f.End = end
			}
		}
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
	cov := MergeLogCoverage(coverage, page.Coverage)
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
		if (f.templateService != nil && item.Service != *f.templateService) ||
			(f.templateLevel != "" && esTemplateLevel(item) != f.templateLevel) ||
			(templateText != "" && !logpattern.Matches(parsedTmpl, item.Line)) {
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

// A terms key may be numeric (e.g. a port). Keep json.Number precision for
// terms and require integer milliseconds for the date histogram.
type esAggregation struct {
	OtherCount int64  `json:"sum_other_doc_count"`
	DocCount   *int64 `json:"doc_count"`
	Values     struct {
		Value *int64 `json:"value"`
	} `json:"values"`
	Buckets []struct {
		Key         any           `json:"key"`
		DocCount    int64         `json:"doc_count"`
		Levels      esAggregation `json:"levels"`
		KnownLevels esAggregation `json:"known_levels"`
		ms          int64
	} `json:"buckets"`
}

// A complete terms dimension includes both returned and discarded buckets.
func (a esAggregation) bucketTotal() (int64, bool) {
	if a.Buckets == nil || a.OtherCount < 0 {
		return 0, false
	}
	total := a.OtherCount
	for _, b := range a.Buckets {
		if b.Key == nil || b.DocCount < 0 || b.DocCount > math.MaxInt64-total {
			return 0, false
		}
		total += b.DocCount
	}
	return total, true
}

func (a esAggregation) levelCounts(known esAggregation, cov *LogCoverage) map[string]int64 {
	counts := make(map[string]int64, len(a.Buckets)+len(known.Buckets))
	for _, levels := range []esAggregation{known, a} {
		for _, b := range levels.Buckets {
			level := cmp.Or(normalizeESLevel(fmt.Sprint(b.Key), ""), "unknown")
			counts[level] += b.DocCount
		}
		if levels.OtherCount > 0 {
			counts["other"] += levels.OtherCount
			cov.markPartial()
		}
	}
	return counts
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
	}
	if len(aggs) != 0 {
		body["aggs"] = aggs
	}
	scope := esScopeFields(store.cfg, f, aggs)
	addESScopeChecks(body, scope)
	path := "/" + escapeIndicesPath(indices) + "/_search"
	resp, err := m.esScopedSearch(ctx, store, path, body, scope)
	if err != nil || resp.unverifiedScope {
		return resp, err
	}
	var rawLevels, knownLevels int64
	for name := range aggs {
		agg := resp.Aggregations[name]
		total, ok := agg.bucketTotal()
		if !ok {
			return esSearchResponse{}, &badResponseError{fmt.Errorf("invalid %s buckets", name)}
		}
		switch name {
		case "by_level":
			rawLevels = total
		case "known_levels":
			knownLevels = total
		case "by_service", "timeline":
			if total != resp.Hits.Total.Value {
				resp.discardScope()
				return resp, nil
			}
		}
		for i := range agg.Buckets {
			b := &agg.Buckets[i]
			if name == "timeline" || name == "by_service" {
				raw, rawOK := b.Levels.bucketTotal()
				known, knownOK := b.KnownLevels.bucketTotal()
				if !rawOK || !knownOK {
					return esSearchResponse{}, &badResponseError{fmt.Errorf("invalid %s levels", name)}
				}
				if raw != b.DocCount-known {
					resp.discardScope()
					return resp, nil
				}
			}
			if name == "timeline" || name == "minutes" {
				n, _ := b.Key.(json.Number)
				b.ms, err = n.Int64()
				if err != nil {
					return esSearchResponse{}, &badResponseError{err}
				}
			}
		}
	}
	if aggs["by_level"] != nil && rawLevels != resp.Hits.Total.Value-knownLevels {
		resp.discardScope()
	}
	return resp, nil
}

var esKnownLevels = expandLevelVariants([]string{
	logpattern.LevelFatal, logpattern.LevelError, logpattern.LevelWarn,
	logpattern.LevelInfo, logpattern.LevelDebug, logpattern.LevelTrace,
})

// Keep the query's standard spellings out of the top-N competition with custom
// labels. Missing levels count towards statistics but cannot be clicked as
// an "unknown" term in a selector.
func esLevelAggs(name, field string, limit int, countMissing bool) map[string]any {
	custom := map[string]any{"field": field, "exclude": esKnownLevels, "size": limit}
	if countMissing {
		custom["missing"] = "unknown"
	}
	return map[string]any{
		"known_levels": map[string]any{"terms": map[string]any{"field": field, "include": esKnownLevels, "size": len(esKnownLevels)}},
		name:           map[string]any{"terms": custom},
	}
}

// The product reports both the number of omitted services and their
// total. A truncated terms aggregation has only the latter. Bound the
// nested level buckets and never invent a distinct service count.
const maxIndexedStatServices = 500

func (s indexedLogs) stats(w http.ResponseWriter, r *http.Request) {
	m := s.Module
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
	aggs := esLevelAggs("by_level", fields.Level, maxFacetValues, true)
	aggs["by_service"] = map[string]any{
		"terms": map[string]any{"field": fields.Service, "size": maxIndexedStatServices, "missing": "(无 service_name)"},
		"aggs":  esLevelAggs("levels", fields.Level, maxFacetValues, true),
	}
	aggs["timeline"] = map[string]any{
		"date_histogram": map[string]any{"field": fields.Timestamp, "fixed_interval": strconv.Itoa(step) + "s"},
		"aggs":           esLevelAggs("levels", fields.Level, maxFacetValues, true),
	}
	resp, err := m.esRunAgg(ctx, store, f, aggs)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	cov := buildCoverage(resp, nil)
	if resp.Aggregations["by_service"].OtherCount > 0 {
		m.failES(w, r, store.source, badRequest("telemetry.too_many_series", fmt.Sprintf("日志统计涉及超过 %d 个服务，请缩小时间范围或按服务筛选", maxIndexedStatServices)))
		return
	}
	body := logStatsBody{
		ServiceLabel: "service_name", Total: resp.Hits.Total.Value,
		Levels: []statsLevel{}, Services: []statsService{}, Points: []statsPoint{}, Step: step,
	}
	for level, count := range resp.Aggregations["by_level"].levelCounts(resp.Aggregations["known_levels"], &cov) {
		body.Levels = append(body.Levels, statsLevel{Level: level, Count: count})
	}
	sort.Slice(body.Levels, func(i, j int) bool {
		a, b := body.Levels[i].Level, body.Levels[j].Level
		return cmp.Or(cmp.Compare(levelRank(a), levelRank(b)), cmp.Compare(a, b)) < 0
	})
	for _, b := range resp.Aggregations["by_service"].Buckets {
		body.Services = append(body.Services, statsService{Service: fmt.Sprint(b.Key), Count: b.DocCount, Levels: b.Levels.levelCounts(b.KnownLevels, &cov)})
	}
	for _, b := range resp.Aggregations["timeline"].Buckets {
		body.Points = append(body.Points, statsPoint{Time: b.ms, Counts: b.Levels.levelCounts(b.KnownLevels, &cov)})
	}
	body.limitServices()
	var total *int64
	if !resp.unverifiedScope {
		total = &body.Total
	}
	httpapi.WriteJSON(w, http.StatusOK, struct {
		logStatsBody
		Total      *int64      `json:"total,omitempty"`
		SourceKind string      `json:"source_kind"`
		Status     string      `json:"status"`
		Coverage   LogCoverage `json:"coverage"`
	}{body, total, store.kind, cov.Status, cov})
}

func (s indexedLogs) volume(w http.ResponseWriter, r *http.Request) {
	m := s.Module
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
			"aggs":           esLevelAggs("levels", fields.Level, maxFacetValues, true),
		},
	})
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	cov := buildCoverage(resp, nil)
	byLevel := map[string][]point{}
	for _, tb := range resp.Aggregations["timeline"].Buckets {
		for lvl, count := range tb.Levels.levelCounts(tb.KnownLevels, &cov) {
			byLevel[lvl] = append(byLevel[lvl], point{ms: tb.ms, value: float64(count)})
		}
	}
	items := make([]volumeItem, 0, len(byLevel))
	for lvl, pts := range byLevel {
		items = append(items, volumeItem{Level: lvl, Points: pts})
	}
	sort.SliceStable(items, func(i, j int) bool { return levelRank(items[i].Level) < levelRank(items[j].Level) })
	body := list(items)
	body["step"] = step
	if !resp.unverifiedScope {
		body["count"] = resp.Hits.Total.Value
	}
	body["source_kind"] = store.kind
	body["status"] = cov.Status
	body["coverage"] = cov
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (s indexedLogs) facets(w http.ResponseWriter, r *http.Request) {
	m := s.Module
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
	aggs := esLevelAggs("levels", fields.Level, maxFacetValues, false)
	aggs["services"] = map[string]any{"terms": map[string]any{"field": fields.Service, "size": maxFacetValues}}
	resp, err := m.esRunAgg(ctx, store, f, aggs)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	toVals := func(groups ...esAggregation) []facetValue {
		out := []facetValue{}
		for _, agg := range groups {
			for _, b := range agg.Buckets {
				out = append(out, facetValue{Value: fmt.Sprint(b.Key), Count: b.DocCount})
			}
		}
		if len(groups) > 1 {
			sort.Slice(out, func(i, j int) bool {
				return cmp.Or(cmp.Compare(out[j].Count, out[i].Count), cmp.Compare(out[i].Value, out[j].Value)) < 0
			})
		}
		return out
	}
	cov := buildCoverage(resp, nil)
	body := list([]facet{
		{Label: "service_name", Title: "服务", Values: toVals(resp.Aggregations["services"])},
		{Label: "detected_level", Title: "级别", Values: toVals(resp.Aggregations["known_levels"], resp.Aggregations["levels"])},
	})
	body["source_kind"] = store.kind
	body["status"] = cov.Status
	body["coverage"] = cov
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (s indexedLogs) labels(w http.ResponseWriter, r *http.Request) {
	m := s.Module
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
	label := indexedLogLabel(cmp.Or(strings.TrimSpace(q.Get("label")), "service_name"))
	var targetField string
	switch label {
	case "service_name":
		targetField = fields.Service
	case "detected_level":
		targetField = fields.Level
	case "host_name":
		targetField = fields.Host
	case "deployment_environment":
		targetField = fields.Environment
	case "trace_id":
		targetField = fields.TraceID
	default:
		if !config.ValidLogFieldName(label) {
			m.failES(w, r, store.source, badRequest("telemetry.invalid_label", "label 不是合法的字段名"))
			return
		}
		targetField = label
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	const limit = 200
	aggs := map[string]any{"values": map[string]any{"terms": map[string]any{"field": targetField, "size": limit}}}
	if label == "detected_level" {
		aggs = esLevelAggs("values", targetField, limit, false)
	}
	resp, err := m.esRunAgg(ctx, store, f, aggs)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	cov := buildCoverage(resp, nil)
	buckets := append(resp.Aggregations["known_levels"].Buckets, resp.Aggregations["values"].Buckets...)
	if len(buckets) > limit {
		cov.markPartial()
		buckets = buckets[:limit]
	}
	vals := make([]string, 0, len(buckets))
	for _, b := range buckets {
		if value := fmt.Sprint(b.Key); value != "" {
			vals = append(vals, value)
		}
	}
	sort.Strings(vals)
	body := list([]map[string]any{{"name": label, "values": vals}})
	body["source_kind"] = store.kind
	body["status"] = cov.Status
	body["coverage"] = cov
	httpapi.WriteJSON(w, http.StatusOK, body)
}
