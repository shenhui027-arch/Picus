package investigate

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/common/model"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/datasources"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/pages"
	"picus/internal/redact"
	"picus/internal/textutil"
)

func (m *Module) SetPages(service *pages.Service) { m.pages = service }

// SetPageVisualSources connects the report publisher to stored topology and live source settings.
func (m *Module) SetPageVisualSources(topology func(context.Context, pgx.Tx, incidents.Incident, time.Time, time.Time) (json.RawMessage, bool, error), sources *datasources.Service) {
	m.pageTopology, m.pageSources = topology, sources
}

type reportEvent struct {
	At          time.Time      `json:"at"`
	Kind        string         `json:"kind"`
	Label       string         `json:"label,omitempty"`
	LabelKey    string         `json:"label_key,omitempty"`
	LabelParams map[string]any `json:"label_params,omitempty"`
}

const incidentTimelineLabelPrefix = "incidents.detail.timeline.code."

func reportPageStatus(status string) bool {
	switch status {
	case StatusAwaitingReview, StatusConfirmed, StatusRejected, StatusInconclusive:
		return true
	}
	return false
}

// reportPageRule is the effective rule read when the investigation started.
type reportPageRule struct {
	name, expr string
	labels     model.LabelSet
}

type reportPageInputs struct {
	steps   []agent.Step
	charts  map[string]pages.Source
	visuals pages.ReportPage
}

func (m *Module) publishReportPage(ctx context.Context, tx pgx.Tx, r Report, inputs reportPageInputs, key, actor string, createdBy *int64, rule reportPageRule) error {
	if m.pages == nil || !reportPageStatus(r.Status) {
		return nil
	}
	inc := incidents.Incident{ID: r.IncidentID}
	var episodeStart, alertRecovery, recoveryObservedAt *time.Time
	var recoveryInferred bool
	err := tx.QueryRow(ctx, `SELECT i.title, i.service, i.object, i.object_kind, i.labels, i.group_key,
		i.started_at, i.resolved_at, e.started_at, CASE WHEN e.ended_by = 'alert' THEN e.ended_at END,
		COALESCE(e.ended_by = 'alert' AND `+incidents.EpisodeRecoveryInferredSQL+`, false),
		(SELECT t.observed_at FROM incident_timeline t WHERE t.incident_id = i.id
		 AND t.params->>'episode_id' = e.id::text AND t.code IN ($3, $4) ORDER BY t.id DESC LIMIT 1)
		FROM incidents i LEFT JOIN LATERAL (
			SELECT id, started_at, ended_at, ended_by FROM incident_episodes
			WHERE incident_id = i.id AND started_at <= COALESCE($2::timestamptz, now()) ORDER BY id DESC LIMIT 1
		) e ON true WHERE i.id = $1`, r.IncidentID, r.FinishedAt, incidents.TimelineAutoResolved, incidents.TimelineAutoReconciled).
		Scan(&inc.Title, &inc.Service, &inc.Object, &inc.ObjectKind, &inc.Labels, &inc.GroupKey,
			&inc.StartedAt, &inc.ResolvedAt, &episodeStart, &alertRecovery, &recoveryInferred, &recoveryObservedAt)
	if err != nil {
		return fmt.Errorf("load page incident for report %d: %w", r.ID, err)
	}
	events, err := reportIncidentEvents(ctx, tx, r, inc)
	if err != nil {
		return err
	}
	language := r.Language
	if !agent.KnownLanguage(language) {
		language = m.language
	}
	object := cmp.Or(r.Object, inc.Object, inc.Service)
	var ownerID *int64
	if r.RequestedBy != "" {
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username = $1`, r.RequestedBy).Scan(&ownerID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if createdBy == nil && actor == r.RequestedBy {
		createdBy = ownerID
	}
	p := inputs.visuals
	p.ChartPeriod, p.Location = reportChartPeriod(r), m.loc
	p.AlertName = inc.Labels["alertname"]
	start := events[0].At
	if episodeStart != nil {
		start = *episodeStart
		events[0].At = start
	}
	if recoveryObservedAt != nil && r.FinishedAt != nil && recoveryObservedAt.After(*r.FinishedAt) {
		// Use the visible timeline version when the episode's current end was learned later.
		alertRecovery, recoveryInferred = nil, false
	}
	var end time.Time
	for _, event := range events {
		if event.LabelKey == incidentTimelineLabelPrefix+incidents.TimelineAutoReconciled {
			recoveryInferred = true
		} else if event.Kind == "recovery" && !event.At.Before(start) && event.At.After(end) {
			end = event.At
		}
	}
	switch {
	case recoveryInferred:
		end = time.Time{}
	case alertRecovery != nil && !alertRecovery.Before(start) && (r.FinishedAt == nil || !alertRecovery.After(*r.FinishedAt)):
		end = *alertRecovery
	case end.IsZero() && episodeStart == nil && inc.ResolvedAt != nil && !inc.ResolvedAt.Before(start) &&
		(r.FinishedAt == nil || !inc.ResolvedAt.After(*r.FinishedAt)):
		end = *inc.ResolvedAt
	}
	if !end.IsZero() {
		seconds := int64(end.Sub(start).Seconds())
		p.DurationSeconds = &seconds
		p.Period = &pages.Period{Start: start.UTC().Format(time.RFC3339Nano), End: end.UTC().Format(time.RFC3339Nano)}
	}
	var affected int
	err = tx.QueryRow(ctx, `SELECT count(DISTINCT COALESCE(NULLIF(i.labels->>'service', ''), NULLIF(i.labels->>'service_name', ''),
			NULLIF(NULLIF(i.service, i.labels->>'job'), ''))) FROM incidents i
			WHERE (i.id = $1 OR i.id IN (
				SELECT peer.incident_id FROM fault_group_members own JOIN fault_group_members peer USING (group_id)
				WHERE own.incident_id = $1)) AND i.started_at <= COALESCE($2, now())`, r.IncidentID, r.FinishedAt).Scan(&affected)
	if err != nil {
		return fmt.Errorf("load incident facts for report %d: %w", r.ID, err)
	}
	if affected > 0 {
		p.AffectedCount = &affected
	}
	rows, err := tx.Query(ctx, `SELECT starts_at AS at, COALESCE(labels->>'alertname', '') AS rule, labels, annotations
		FROM incident_alerts WHERE incident_id = $1 AND starts_at >= $2 AND starts_at <= COALESCE($3, now())
			AND annotations ?| ARRAY['peak', 'threshold']
		ORDER BY starts_at DESC, fingerprint`, r.IncidentID, cmp.Or(r.WindowStart, &start), cmp.Or(r.WindowEnd, r.FinishedAt))
	if err != nil {
		return fmt.Errorf("load alert values for report %d: %w", r.ID, err)
	}
	alertValues, err := pgx.CollectRows(rows, pgx.RowToStructByName[reportAlertValue])
	if err != nil {
		return fmt.Errorf("read alert values for report %d: %w", r.ID, err)
	}
	peak, threshold, peakIsWindowMaximum := selectReportPeak(alertValues, rule)
	p.Peak, p.Threshold = peak, threshold
	topologyStart, topologyEnd := *cmp.Or(r.WindowStart, &start), *cmp.Or(r.WindowEnd, &end)
	loadTopology := func() pages.Source {
		if m.pageTopology == nil {
			return pages.Source{}
		}
		var raw json.RawMessage
		var historical bool
		// Isolate an optional graph read from the transaction that publishes the report.
		if err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
			var err error
			raw, historical, err = m.pageTopology(ctx, tx, inc, topologyStart, topologyEnd)
			return err
		}); err != nil {
			m.log.Warn("read incident topology for report", "report", r.ID, "error", err)
			return pages.Source{}
		}
		meta := &pages.SourceMeta{
			Kind: pages.TopologyReference, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano),
		}
		if historical {
			meta.Kind = pages.TopologyHistorical
			meta.WindowStart = topologyStart.UTC().Format(time.RFC3339Nano)
			meta.WindowEnd = topologyEnd.UTC().Format(time.RFC3339Nano)
		}
		masked, _ := redact.String(string(raw))
		return pages.Source{Ref: fmt.Sprintf("topology:incident-%d", r.IncidentID), Kind: "topology", MinRole: "viewer",
			SourceType: "incident", SourceID: r.IncidentID, Result: json.RawMessage(masked), Meta: meta}
	}
	doc, snapshot, err := buildReportPage(r, inputs.steps, inc.Title, object, language, events, p, peakIsWindowMaximum, loadTopology, inputs.charts)
	var issue pages.Issue
	if len(inputs.charts) > 0 && errors.As(err, &issue) && issue.Code == "snapshot_too_large" {
		doc, snapshot, err = buildReportPage(r, inputs.steps, inc.Title, object, language, events, p, peakIsWindowMaximum, loadTopology, nil)
	}
	if err != nil {
		return fmt.Errorf("resolve page for report %d: %w", r.ID, err)
	}
	return m.pages.Publish(ctx, tx, pages.Publication{
		Kind: "investigation", SourceType: "report", SourceID: r.ID, OwnerID: ownerID, Status: r.Status,
		Language: language, Object: object, TemplateKey: "rca-investigation", MinRole: "viewer",
		RunID: r.RunID, CreatedBy: createdBy, PublishKey: key, Actor: actor, Document: doc, Snapshot: snapshot,
		ReportThreshold: threshold,
	})
}

func (m *Module) reportPageVisuals(ctx context.Context, r Report, charts map[string]pages.Source) pages.ReportPage {
	p := pages.ReportPage{ChartPeriod: reportChartPeriod(r), Location: m.loc}
	if m.pageSources != nil && len(charts) > 0 {
		p.GrafanaURL, p.GrafanaSource = m.pageSources.PrometheusExplore(ctx)
	}
	return p
}

func reportChartPeriod(r Report) *pages.Period {
	if r.WindowStart == nil || r.WindowEnd == nil {
		return nil
	}
	return &pages.Period{Start: r.WindowStart.UTC().Format(time.RFC3339Nano), End: r.WindowEnd.UTC().Format(time.RFC3339Nano)}
}

func reportChartStep(e Evidence, byRef map[string]agent.Step, byID map[int64]agent.Step) (agent.Step, bool) {
	if step, ok := byRef[e.Ref]; ok {
		source, traced := origin(step, byRef)
		if traced && (e.StepID == 0 || e.StepID == source.ID || (step.Name == "read_result" && e.StepID == step.ID)) {
			return source, true
		}
		return agent.Step{}, false
	}
	// Purging may remove a reused reference while retaining its original call.
	if step, ok := byID[e.StepID]; e.StepID > 0 && ok && e.Tool == "query_promql" && step.Name == e.Tool && step.Origin == "" {
		return step, true
	}
	return agent.Step{}, false
}

// reportChartSources reads the same telemetry endpoint as query_promql, before taking publication locks.
// alertSignal, when set, is charted only if no cited range query is: see pages.AlertChartRef.
func (m *Module) reportChartSources(ctx context.Context, report Report, steps []agent.Step, frozen map[string]pages.Source, alertSignal string) (map[string]pages.Source, int) {
	if m.api == nil || len(frozen) >= pages.ReportChartLimit {
		return nil, 0
	}
	// The registry has one Prometheus slot. A matching archived label resolves to that
	// slot, and a stale label also falls back to it. Telemetry resolves the slot's address.
	var sourceLabel string
	if m.pageSources != nil {
		sourceLabel = m.pageSources.Source("Prometheus").Label
	}
	byRef := make(map[string]agent.Step)
	byID := make(map[int64]agent.Step)
	for _, step := range steps {
		if !step.Citable() || (report.RunID != nil && step.RunID != *report.RunID) {
			continue
		}
		byRef[step.Ref] = step
		if step.ID > 0 {
			byID[step.ID] = step
		}
	}
	type candidate struct {
		ref, minRole string
		query        pages.ReportChartQuery
		overlaps     bool
	}
	var candidates []candidate
	queued := make(map[pages.ReportChartQuery]bool)
	for _, source := range frozen {
		if source.Meta != nil {
			queued[source.Meta.ReportChartQuery()] = true
		}
	}
	for _, e := range report.Evidence {
		ref := "prom:" + e.Ref
		if frozen[ref].Ref != "" || frozen[e.Ref].Ref != "" {
			continue
		}
		step, ok := reportChartStep(e, byRef, byID)
		if !ok || step.Name != "query_promql" {
			continue
		}
		source := pageStep(e.Ref, step, report.ID)
		var data struct {
			Mode, Query string
			Window      *struct{ Start, End string }
			StepSeconds int `json:"step_seconds"`
		}
		if source.State == "error" || source.Truncated || json.Unmarshal(source.Result, &data) != nil || data.Mode != "range" {
			continue
		}
		query := strings.TrimSpace(data.Query)
		if query == "" || strings.Contains(query, redact.Placeholder) {
			continue
		}
		if masked, _ := redact.String(query); masked != query {
			continue
		}
		start, end := source.Meta.WindowStart, source.Meta.WindowEnd
		if data.Window != nil && data.Window.Start != "" && data.Window.End != "" {
			start, end = data.Window.Start, data.Window.End
		}
		key := (pages.SourceMeta{Datasource: sourceLabel, Query: query,
			WindowStart: start, WindowEnd: end, StepSeconds: data.StepSeconds}).ReportChartQuery()
		if key.Start.IsZero() || key.End.IsZero() || !key.Start.Before(key.End) || key.StepSeconds <= 0 || queued[key] {
			continue
		}
		queued[key] = true
		overlaps := report.WindowStart != nil && report.WindowEnd != nil && key.Overlaps(*report.WindowStart, *report.WindowEnd)
		candidates = append(candidates, candidate{ref, source.MinRole, key, overlaps})
	}
	alertRef := "prom:" + pages.AlertChartRef
	if len(candidates) == 0 && len(frozen) == 0 && alertSignal != "" && report.WindowStart != nil && report.WindowEnd != nil &&
		report.WindowStart.Before(*report.WindowEnd) {
		key := (pages.SourceMeta{Datasource: sourceLabel, Query: alertSignal,
			WindowStart: report.WindowStart.UTC().Format(time.RFC3339Nano), WindowEnd: report.WindowEnd.UTC().Format(time.RFC3339Nano),
			StepSeconds: reportAlertChartStep(report.WindowEnd.Sub(*report.WindowStart))}).ReportChartQuery()
		candidates = append(candidates, candidate{alertRef, "viewer", key, true})
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		if a.overlaps == b.overlaps {
			return 0
		}
		if a.overlaps {
			return -1
		}
		return 1
	})
	charts := make(map[string]pages.Source)
	failed := 0
	// Keep the network budget independent of how many queries yield a chart.
	for _, c := range candidates[:min(len(candidates), pages.ReportChartLimit)] {
		if len(charts)+len(frozen) == pages.ReportChartLimit || ctx.Err() != nil {
			break
		}
		key := c.query
		params := url.Values{"query": {key.Query}, "start": {strconv.FormatInt(key.Start.Unix(), 10)},
			"end": {strconv.FormatInt(key.End.Unix(), 10)}, "step": {strconv.Itoa(key.StepSeconds)}}
		callCtx, cancel := context.WithTimeout(ctx, saveTimeout)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/telemetry/metrics/query_range?"+params.Encode(), nil)
		rec := httptest.NewRecorder()
		m.api.ServeHTTP(rec, req.WithContext(httpapi.WithUser(callCtx, investigator)))
		callErr := callCtx.Err()
		cancel()
		type gap struct {
			Start float64 `json:"start"`
		}
		type line struct {
			Labels   map[string]string `json:"labels"`
			Samples  [][2]*float64     `json:"samples"`
			Points   int               `json:"points"`
			DataGaps []gap             `json:"data_gaps,omitempty"`
		}
		var result struct {
			Source string
			Error  string
			Items  []struct {
				Labels map[string]string `json:"labels"`
				Points [][2]*float64     `json:"points"`
			}
		}
		err := json.Unmarshal(rec.Body.Bytes(), &result)
		switch {
		case callErr != nil:
			err = callErr
		case rec.Code != http.StatusOK:
			err = fmt.Errorf("telemetry HTTP %d: %s", rec.Code, cmp.Or(result.Error, http.StatusText(rec.Code)))
		case err == nil && result.Items == nil:
			err = errors.New("telemetry response is missing items")
		}
		if err != nil {
			failed++
			detail, _ := redact.String(err.Error())
			m.log.Warn("requery report chart", "report", report.ID, "ref", strings.TrimPrefix(c.ref, "prom:"),
				"datasource", cmp.Or(result.Source, key.Datasource), "error", detail)
			continue
		}
		var series []line
		sampleCount, omitted := 0, 0
		stepMS := float64(key.StepSeconds) * 1000
		for _, item := range result.Items {
			observed := 0
			itemLine := line{Labels: item.Labels, Samples: item.Points, Points: len(item.Points)}
			var previous *float64
			for _, point := range item.Points {
				if point[0] == nil {
					continue
				}
				if previous != nil && *point[0]-*previous > stepMS {
					itemLine.DataGaps = append(itemLine.DataGaps, gap{*previous + stepMS})
				}
				previous = point[0]
				if point[1] != nil {
					observed++
				}
			}
			if observed < 2 {
				continue
			}
			if len(series) == 3 {
				omitted++
				continue
			}
			series = append(series, itemLine)
			sampleCount += observed
		}
		if len(series) == 0 {
			continue
		}
		start, end := key.Start.Format(time.RFC3339Nano), key.End.Format(time.RFC3339Nano)
		wire, err := json.Marshal(map[string]any{"query": key.Query, "window": map[string]string{"start": start, "end": end},
			"step_seconds": key.StepSeconds, "series": series, "omitted_series": omitted})
		if err != nil {
			continue
		}
		masked, _ := redact.String(string(wire))
		charts[c.ref] = pages.Source{Ref: c.ref, Kind: "platform", MinRole: c.minRole, SourceType: "report", SourceID: report.ID,
			Result: json.RawMessage(masked), Meta: &pages.SourceMeta{Datasource: cmp.Or(result.Source, key.Datasource), Samples: sampleCount,
				Query: key.Query, WindowStart: start, WindowEnd: end, StepSeconds: key.StepSeconds,
				FetchedAt: time.Now().UTC().Format(time.RFC3339Nano)}}
	}
	return charts, failed
}

type reportAlertValue struct {
	At          time.Time
	Rule        string
	Labels      map[string]string
	Annotations map[string]string
}

// selectReportPeak reads samples ordered newest first. Every usable sample must share a unit
// and a rule or metric identity before the maximum can describe the window.
func selectReportPeak(alerts []reportAlertValue, ruleExpr reportPageRule) (*pages.IncidentPeak, *pages.IncidentThreshold, bool) {
	var latest, maximum reportAlertValue
	var latestValue, maxValue float64
	var rule, metric, unit string
	count := 0
	comparable, allHaveRule, allHaveMetric := true, true, true
	for _, alert := range alerts {
		value, err := strconv.ParseFloat(alert.Annotations["peak"], 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || alert.At.IsZero() {
			continue
		}
		name, sampleUnit := alert.Annotations["metric"], alert.Annotations["unit"]
		if count == 0 {
			latest, latestValue, unit = alert, value, sampleUnit
		}
		if count == 0 || value > maxValue {
			maximum, maxValue = alert, value
		}
		if unit == "" || sampleUnit != unit ||
			(rule != "" && alert.Rule != "" && alert.Rule != rule) ||
			(metric != "" && name != "" && name != metric) {
			comparable = false
		}
		rule, metric = cmp.Or(rule, alert.Rule), cmp.Or(metric, name)
		allHaveRule = allHaveRule && alert.Rule != ""
		allHaveMetric = allHaveMetric && name != ""
		count++
	}
	if count == 0 {
		for _, alert := range alerts {
			if threshold := reportAlertThreshold(alert, ruleExpr); threshold != nil {
				return nil, threshold, false
			}
		}
		return nil, nil, false
	}
	isWindowMaximum := count > 1 && comparable && (allHaveRule || allHaveMetric)
	selected, value := latest, latestValue
	if isWindowMaximum {
		selected, value = maximum, maxValue
	}
	name, unit := reportAlertMetric(selected.Annotations)
	peak := &pages.IncidentPeak{Metric: name, Unit: unit, Value: value, At: selected.At.UTC().Format(time.RFC3339Nano)}
	return peak, reportAlertThreshold(selected, ruleExpr), isWindowMaximum
}

func reportAlertMetric(annotations map[string]string) (string, string) {
	name, _ := redact.String(annotations["metric"])
	unit, _ := redact.String(annotations["unit"])
	unit = pages.SafeText(unit)
	if len(unit) > 24 {
		unit = ""
	}
	return pages.SafeText(name), unit
}

func reportAlertThreshold(alert reportAlertValue, rule reportPageRule) *pages.IncidentThreshold {
	value, err := strconv.ParseFloat(alert.Annotations["threshold"], 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	name, unit := reportAlertMetric(alert.Annotations)
	threshold := &pages.IncidentThreshold{Metric: name, Unit: unit, Value: value}
	if alert.Rule == rule.name {
		if scope := reportAlertScope(alert.Labels, rule); scope != nil {
			threshold.RuleExpr, threshold.Scope = rule.expr, scope
		}
	}
	return threshold
}

// reportAlertScope is the alert's group as selectors on the measured series: its object and scope
// labels, without the labels the rule itself adds. It is nil when the rule or a label would be
// redacted, or no label names an object.
func reportAlertScope(alertLabels map[string]string, rule reportPageRule) map[string]string {
	if rule.name == "" || rule.expr == "" {
		return nil
	}
	if masked, _ := redact.String(rule.expr); masked != rule.expr {
		return nil
	}
	scope := make(map[string]string)
	hasObject := false
	for key, val := range alertLabels {
		if val == "" || key == "alertname" || key == "severity" || key == "__name__" {
			continue
		}
		object := incidents.IsObjectLabel(key)
		// Rule-added routing labels are not selectors on the measured series.
		if !object && !incidents.IsScopeLabel(key) && string(rule.labels[model.LabelName(key)]) == val {
			continue
		}
		label := key + "=" + strconv.Quote(val)
		if masked, _ := redact.String(label); masked != label {
			return nil
		}
		scope[key] = val
		hasObject = hasObject || object
	}
	if !hasObject {
		return nil
	}
	return scope
}

// reportAlertSignal is the query for the alert's own signal over its firing group, or "" when the
// rule is unknown or cannot be pinned to the group.
func reportAlertSignal(rule reportPageRule, alertLabels map[string]string) string {
	if alertLabels["alertname"] != rule.name {
		return ""
	}
	query, ok := pages.AlertSignalQuery(rule.expr, reportAlertScope(alertLabels, rule))
	if !ok {
		return ""
	}
	return query
}

// reportAlertChartStep keeps the alert signal near 120 points, on a 15 s grid.
func reportAlertChartStep(window time.Duration) int {
	step := int(window.Seconds()) / 120
	return max(15, (step+14)/15*15)
}

func buildReportPage(r Report, steps []agent.Step, title, object, language string, incidentEvents []reportEvent, p pages.ReportPage, peakIsWindowMaximum bool, loadTopology func() pages.Source, chartSources map[string]pages.Source) (pages.Document, pages.Snapshot, error) {
	reportRef := fmt.Sprintf("report:%d", r.ID)
	incidentRef := fmt.Sprintf("incident:%d", r.IncidentID)
	p.Title, p.Object, p.Headline, p.Conclusion = title, object, r.Headline, cmp.Or(r.RootCause, r.NoFault)
	p.Status, p.LegacyRefutation, p.ReportRef, p.IncidentRef = r.Status, r.Refutation, reportRef, incidentRef
	p.HasObject, p.HasAgreement = object != "", r.Agreement != ""
	p.ChartPeriod = reportChartPeriod(r)
	p.Period = cmp.Or(p.Period, p.ChartPeriod)
	if r.Status == StatusConfirmed && r.ReviewedAt != nil {
		p.ConfirmedBy, p.ConfirmedAt = r.ReviewedByName, r.ReviewedAt.UTC().Format(time.RFC3339Nano)
	}
	for _, action := range r.Actions {
		kind := "follow_up"
		if action.Kind == "approval" {
			kind = "immediate"
		}
		if text := strings.TrimSpace(pages.SafeText(action.Title)); text != "" {
			p.Actions = append(p.Actions, pages.Recommendation{Text: text, Kind: kind})
		}
	}
	for _, gap := range r.Gaps {
		p.Gaps = append(p.Gaps, pages.Item{Text: gap})
	}
	gapCodes := GapCodes()
	gapParams := make(map[string]map[string]any)
	for _, gap := range r.SystemGaps {
		if slices.Contains(gapCodes, gap.Code) {
			key := "investigate.systemGaps." + gap.Code
			p.Gaps = append(p.Gaps, pages.Item{LabelKey: key})
			if gap.Code == "draft_rejected" && gap.Params["problems"] != nil {
				gapParams[key] = map[string]any{"problems": gap.Params["problems"]}
			} else {
				gapParams[key] = gap.Params
			}
		}
	}
	byRef, _ := citable(steps)
	sources := make(map[string]pages.Source)
	maps.Copy(sources, chartSources)
	add := func(ref string) bool {
		step, ok := byRef[ref]
		if !ok {
			return false
		}
		if source, ok := origin(step, byRef); ok {
			sources[ref] = pageStep(ref, source, r.ID)
			return true
		}
		return false
	}
	evidenceSteps := make(map[string]int64, len(r.Evidence))
	for _, evidence := range r.Evidence {
		if evidence.Ref == "" {
			continue
		}
		step := byRef[evidence.Ref]
		source, resolved := origin(step, byRef)
		if !resolved || source.ID != evidence.StepID || step.Ref == "" {
			// Purge can remove a reused call's alias while retaining the cited original by ID.
			index := slices.IndexFunc(steps, func(s agent.Step) bool {
				return evidence.StepID > 0 && s.ID == evidence.StepID && s.Kind == agent.StepTool
			})
			if index >= 0 {
				if retained, ok := origin(steps[index], byRef); ok {
					source, resolved = retained, true
				}
			}
		}
		if !resolved || source.Ref == "" {
			index := slices.IndexFunc(steps, func(s agent.Step) bool {
				return s.Ref == evidence.Ref && s.Kind == agent.StepTool && (s.Status == agent.StepError || s.Status == agent.StepDenied)
			})
			if index >= 0 {
				source, resolved = steps[index], true
			}
		}
		switch {
		case resolved && source.Ref != "":
			sources[evidence.Ref] = pageStep(evidence.Ref, source, r.ID)
		case evidence.Tool != "":
			// Historical reports keep their original citation, finding and tool after steps expire.
			sources[evidence.Ref] = pages.Source{Ref: evidence.Ref, Kind: evidence.Tool, State: "unknown", MinRole: "viewer", SourceType: "report", SourceID: r.ID}
		default:
			continue
		}
		if evidence.StepID > 0 && r.RunID != nil {
			// A result page can retain its own archive after the original call expires.
			if (resolved && source.Ref != "" && source.ID == evidence.StepID && source.RunID == *r.RunID) ||
				(evidence.Tool == "read_result" && step.Name == evidence.Tool && step.ID == evidence.StepID && step.RunID == *r.RunID) {
				evidenceSteps[evidence.Ref] = evidence.StepID
			}
		}
		p.Refs = append(p.Refs, evidence.Ref)
		p.Evidence = append(p.Evidence, pages.EvidenceRow{Ref: evidence.Ref, Finding: evidence.Finding})
	}
	for _, check := range r.RefutationChecks {
		var refs []string
		for _, ref := range check.Refs {
			if add(ref) || sources[ref].Ref != "" {
				refs = append(refs, ref)
			}
		}
		result := "unknown"
		if len(refs) == len(check.Refs) && len(refs) > 0 {
			switch check.Result {
			case "held":
				result = "pass"
			case "refuted":
				result = "fail"
			}
		}
		p.Checks = append(p.Checks, pages.Item{Text: check.Check, Refs: refs, Result: result})
		p.Refs = append(p.Refs, refs...)
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if s := steps[i]; isCandidatesCall(s) && add(s.Ref) {
			if _, _, verdict := readCandidates(string(sources[s.Ref].Result)); verdict != "" {
				p.CandidatesRef = s.Ref
				p.Refs = append(p.Refs, s.Ref)
			}
			break
		}
	}
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if s.Name == "get_restarts" && add(s.Ref) && len(sources[s.Ref].Result) > 0 {
			p.TimelineRefs = []string{s.Ref}
			break
		}
	}
	var affected struct {
		Affected []string `json:"affected"`
	}
	topologyObjects := []string{r.Object, r.TopObject}
	if p.CandidatesRef != "" {
		_ = json.Unmarshal(sources[p.CandidatesRef].Result, &affected)
		candidates, objects, _ := readCandidates(string(sources[p.CandidatesRef].Result))
		topologyObjects = append(topologyObjects, objects[r.Candidate])
		for _, id := range candidates {
			topologyObjects = append(topologyObjects, objects[id])
		}
		if !r.ManualRootCause && r.Status != StatusInconclusive && r.RootCause != "" && slices.Contains(candidates, r.Candidate) {
			p.Verdicts = append(p.Verdicts, pages.Verdict{ID: r.Candidate, Status: "adopted"})
		}
		conclusion := conclusionRootCause
		if r.NoFault != "" {
			conclusion = conclusionNoFault
		}
		comparison := compareWithCandidates(submission{Conclusion: conclusion, RootCause: r.RootCause, Candidate: r.Candidate, Object: r.Object}, steps)
		seen := map[string]bool{r.Candidate: true}
		for _, v := range r.RuledOut {
			if seen[v.Candidate] || !slices.Contains(candidates, v.Candidate) {
				continue
			}
			var refs []string
			first := len(candidates) > 0 && v.Candidate == candidates[0]
			addRefs := func(candidates []string) {
				for _, ref := range candidates {
					if !slices.Contains(refs, ref) && (!first || refutes(ref, comparison, byRef)) && add(ref) {
						refs = append(refs, ref)
					}
				}
			}
			addRefs(delimited(refMention, v.Reason))
			if first && len(refs) == 0 {
				addRefs(delimited(refMention, r.Refutation))
				for _, check := range r.RefutationChecks {
					if check.Result == "refuted" {
						addRefs(check.Refs)
					}
				}
			}
			if len(refs) > 0 {
				p.Verdicts = append(p.Verdicts, pages.Verdict{ID: v.Candidate, Status: "excluded", Reason: v.Reason, Refs: refs})
				seen[v.Candidate] = true
			}
		}
	}
	// Prefer an actual walk centred on the report object, then the latest usable walk.
	// Only reports without either kind of walk need a platform lookup.
	var graph reportTopologyGraph
	for pass := 0; pass < 2 && p.TopologyRef == ""; pass++ {
		for i := len(steps) - 1; i >= 0; i-- {
			step := steps[i]
			if step.Name != "get_topology" || !add(step.Ref) {
				continue
			}
			source := sources[step.Ref]
			if source.Truncated {
				continue
			}
			walked, centre := readReportTopology(source.Result)
			onObject := sameObject(walked.Node.Name, object) || centre == object
			if centre == "" || pass == 0 && !onObject {
				continue
			}
			p.TopologyRef, p.TopologyCenter, graph = step.Ref, centre, walked
			break
		}
	}
	if p.TopologyRef == "" && loadTopology != nil {
		source := loadTopology()
		if stored, centre := readReportTopology(source.Result); centre != "" {
			sources[source.Ref] = source
			p.TopologyRef, p.TopologyCenter, graph = source.Ref, centre, stored
		}
	}
	if p.TopologyRef != "" {
		p.TopologyHighlight = []string{p.TopologyCenter}
		for _, name := range append(append(topologyObjects, object), affected.Affected...) {
			for _, node := range graph.Nodes {
				id := node.id()
				if len(p.TopologyHighlight) < 8 && id != "" && len(id) <= 120 &&
					(sameObject(node.Name, name) || id == name) && !slices.Contains(p.TopologyHighlight, id) {
					p.TopologyHighlight = append(p.TopologyHighlight, id)
				}
			}
		}
	}
	gaps := make([]pages.Item, 0, 2)
	if p.CandidatesRef == "" {
		gaps = append(gaps, pages.Item{LabelKey: "pages.gaps.candidates_unavailable"})
	}
	if p.TopologyRef == "" {
		gaps = append(gaps, pages.Item{LabelKey: "pages.gaps.topology_unavailable"})
	}
	p.Gaps = append(gaps, p.Gaps...)
	var reportEvents []reportEvent
	for _, event := range []struct {
		at   *time.Time
		kind string
	}{
		{r.WindowStart, "onset"}, {r.WindowEnd, "window_end"},
		{r.StartedAt, "investigation_started"}, {r.FinishedAt, "investigation_finished"},
	} {
		if event.at != nil {
			reportEvents = append(reportEvents, reportEvent{At: *event.at, Kind: event.kind})
		}
	}
	gapCount := len(r.Gaps) + len(r.SystemGaps)
	p.Process = &pages.ProcessFacts{Evidence: len(r.Evidence), Gaps: gapCount, Checks: len(r.RefutationChecks), RunTimeSeconds: int(r.DurationMS / 1000)}
	if p.Peak == nil {
		p.Peak = pages.ReportSeriesPeak(p.Evidence, sources)
	}
	var peak, threshold any
	if p.Peak != nil {
		peak = p.Peak.Value
	}
	if p.Threshold != nil {
		threshold = p.Threshold.Value
	}
	reportData, err := json.Marshal(map[string]any{
		"evidence_count": p.Process.Evidence, "gap_count": p.Process.Gaps, "check_count": p.Process.Checks,
		"duration_ms": r.DurationMS, "agreement": r.Agreement, "object": object,
		"status": r.Status, "started_at": r.StartedAt, "finished_at": r.FinishedAt, "events": reportEvents,
		"system_gap_params":         gapParams,
		"incident_duration_seconds": p.DurationSeconds, "metric_peak": peak, "metric_threshold": threshold, "affected_service_count": p.AffectedCount,
	})
	if err != nil {
		return pages.Document{}, pages.Snapshot{}, err
	}
	incidentData, err := json.Marshal(map[string]any{"events": incidentEvents})
	if err != nil {
		return pages.Document{}, pages.Snapshot{}, err
	}
	for ref, id := range evidenceSteps {
		source := sources[ref]
		source.StepID = id
		sources[ref] = source
	}
	sources[reportRef] = pages.Source{Ref: reportRef, Kind: "report", SourceType: "report", SourceID: r.ID, MinRole: "viewer", Result: reportData}
	sources[incidentRef] = pages.Source{Ref: incidentRef, Kind: "incident", SourceType: "incident", SourceID: r.IncidentID, MinRole: "viewer", Result: incidentData}
	if p.Impact == "" && p.AffectedCount != nil {
		value := "{{" + reportRef + ":affected_service_count}}"
		switch language {
		case "en":
			p.Impact = "The fault group included " + value + " affected services."
		case "zh-TW":
			p.Impact = "故障組涉及 " + value + " 個服務。"
		default:
			p.Impact = "故障组涉及 " + value + " 个服务。"
		}
	}
	doc := pages.FromReport(p, sources, language, peakIsWindowMaximum)
	var fullBlocks []pages.Block
	if wire, _ := json.Marshal(doc); len(wire) > pages.MaxDocumentBytes {
		fullBlocks = doc.Blocks
		doc.Blocks = slices.Clone(fullBlocks)
		for i := range doc.Blocks {
			if doc.Blocks[i].Key == "context" {
				doc.Blocks[i].Body = cmp.Or(doc.Header.Title, "…")
				break
			}
		}
		if wire, _ := json.Marshal(doc); len(wire) > pages.MaxDocumentBytes {
			for i := range doc.Blocks {
				b := &doc.Blocks[i]
				switch b.Key {
				case "evidence":
					b.EvidenceRows = slices.Clone(b.EvidenceRows)
					for j := range b.EvidenceRows {
						if len([]rune(b.EvidenceRows[j].Finding)) > 60 {
							b.EvidenceRows[j].Finding = ""
						}
					}
				case "actions":
					b.Items = slices.Clone(b.Items)
					for j := range b.Items {
						if len([]rune(b.Items[j].Title)) > 24 {
							b.Items[j].Title = textutil.ClipRunes(b.Items[j].Title, 23)
						}
					}
				}
			}
		}
	}
	checked, err := pages.Validate(doc, language)
	if err != nil {
		return doc, pages.Snapshot{}, err
	}
	// The versioned document has a smaller budget than its resolved snapshot used for display.
	for i, b := range fullBlocks {
		checked.Blocks[i].Body, checked.Blocks[i].EvidenceRows, checked.Blocks[i].Items = b.Body, b.EvidenceRows, b.Items
	}
	snapshot, err := pages.ResolveValidated(checked, sources, pages.Draft{Impact: p.Impact, Recommendations: p.Actions})
	if err != nil {
		return doc, pages.Snapshot{}, err
	}
	if p.Peak != nil {
		for i := range snapshot.Blocks {
			block := &snapshot.Blocks[i]
			if block.Key != "metrics" {
				continue
			}
			if p.Peak.SeriesRef != "" {
				// The cited series is already resolved as evidence. Carry its access dependency
				// on the frozen block alongside the report source that supplies the scalar.
				block.Refs = append(block.Refs, p.Peak.SeriesRef)
				break
			}
			// The document's stats items carry label keys; the frozen fields carry their parameters.
			data, ok := block.Data.(map[string]any)
			if !ok {
				continue
			}
			items, ok := data["items"].([]pages.ResolvedField)
			if !ok {
				continue
			}
			for i := range items {
				if items[i].Pick == "metric_peak" {
					metric := ""
					if p.Peak.Metric != "" {
						metric = " · " + textutil.ClipRunes(p.Peak.Metric, 31)
					}
					items[i].LabelParams = map[string]string{"at": p.Peak.At, "metric": metric}
					break
				}
			}
			break
		}
	}
	snapshot.Header.Period = p.Period
	snapshot.Header.ConfirmedBy, snapshot.Header.ConfirmedAt = p.ConfirmedBy, p.ConfirmedAt
	snapshot.Header.Verdict = pages.InvestigationVerdict(r.Status, r.RootCause != "", r.NoFault != "")
	snapshot.Header.GapCount = &gapCount
	return doc, snapshot, nil
}

type reportTopologyNode struct {
	ID   any    `json:"id"`
	Name string `json:"name"`
}

func (n reportTopologyNode) id() string {
	switch id := n.ID.(type) {
	case json.Number:
		return string(id)
	case string:
		return id
	}
	return ""
}

type reportTopologyGraph struct {
	Node         reportTopologyNode   `json:"node"`
	Nodes        []reportTopologyNode `json:"nodes"`
	Edges        []json.RawMessage    `json:"edges"`
	PendingEdges []json.RawMessage    `json:"pending_edges"`
}

func readReportTopology(raw json.RawMessage) (reportTopologyGraph, string) {
	var graph reportTopologyGraph
	if !json.Valid(raw) {
		return graph, ""
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&graph) != nil || len(graph.Nodes) < 2 || len(graph.Edges)+len(graph.PendingEdges) == 0 {
		return reportTopologyGraph{}, ""
	}
	centre := graph.Node.id()
	for _, node := range graph.Nodes {
		if id := node.id(); id != "" && len(id) <= 120 && (id == centre || centre == "" && sameObject(node.Name, graph.Node.Name)) {
			return graph, id
		}
	}
	return reportTopologyGraph{}, ""
}

func reportIncidentEvents(ctx context.Context, tx pgx.Tx, r Report, inc incidents.Incident) ([]reportEvent, error) {
	// Include lines whose first version was observable before applying the page's row limit.
	rows, err := tx.Query(ctx, `SELECT id, at, kind, actor, code, params, text, observed_at, previous_versions FROM incident_timeline
		WHERE incident_id = $1 AND ($2::timestamptz IS NULL OR observed_at <= $2
			OR (previous_versions->0->>'observed_at')::timestamptz <= $2)
		ORDER BY id DESC LIMIT 120`, r.IncidentID, r.FinishedAt)
	if err != nil {
		return nil, err
	}
	timeline, err := pgx.CollectRows(rows, pgx.RowToStructByName[incidents.TimelineEntry])
	if err != nil {
		return nil, err
	}
	if r.FinishedAt != nil {
		timeline = timelineAsOf(timeline, *r.FinishedAt)
	}
	episode := incidents.CurrentEpisodeTimeline(timeline)
	events := []reportEvent{{At: anchor(inc, episode), Kind: "alert"}}
	codes := incidents.TimelineCodes()
	for _, t := range episode {
		kind := cmp.Or(t.Code, t.Kind)
		switch kind {
		case incidents.TimelineAutoResolved, incidents.TimelineAutoReconciled, incidents.TimelineMarkedResolved:
			kind = "recovery"
		}
		event := reportEvent{At: t.At, Kind: kind, Label: t.Text}
		if slices.Contains(codes, t.Code) {
			event.LabelKey = incidentTimelineLabelPrefix + t.Code
			event.LabelParams = t.Params
		}
		events = append(events, event)
	}
	return events, nil
}

// reviewPageInputs gathers retained material for a legacy report before a review takes a pooled
// transaction. Most reviews already have a frozen page and do no step reads.
func (m *Module) reviewPageInputs(ctx context.Context, id int64) reportPageInputs {
	if m.pages == nil {
		return reportPageInputs{}
	}
	r, err := scanReport(m.pool.QueryRow(ctx, `SELECT `+reportColumns+` FROM investigation_reports
		WHERE id = $1 AND run_id IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM pages WHERE source_type = 'report' AND source_id = $1)`, id))
	if errors.Is(err, errNotFound) {
		return reportPageInputs{}
	}
	var inputs reportPageInputs
	if err == nil {
		inputs, err = m.storedPageInputs(ctx, r)
	}
	if err != nil {
		m.log.Warn("read retained steps for legacy report page", "report", id, "error", err)
	}
	return inputs
}

func (m *Module) storedPageInputs(ctx context.Context, r Report) (reportPageInputs, error) {
	steps, err := m.storedPageSteps(ctx, r)
	if err != nil {
		return reportPageInputs{}, err
	}
	charts, _ := m.reportChartSources(ctx, r, steps, nil, "")
	return reportPageInputs{steps: steps, charts: charts, visuals: m.reportPageVisuals(ctx, r, charts)}, nil
}

func (m *Module) storedPageSteps(ctx context.Context, r Report) ([]agent.Step, error) {
	if r.RunID == nil {
		return nil, nil
	}
	steps, err := m.runner.Steps(ctx, *r.RunID)
	if err != nil {
		return nil, err
	}
	return m.completePageSteps(ctx, steps, outcome{evidence: r.Evidence, refutationChecks: r.RefutationChecks, ruledOut: r.RuledOut}), nil
}

// republish fills missing metric charts on the current frozen version.
func (m *Module) republish(w http.ResponseWriter, req *http.Request, user auth.User) {
	id, ok := idParam(w, req.PathValue("id"), "investigate.report_not_found", "报告不存在")
	if !ok {
		return
	}
	ctx := req.Context()
	published := false
	var failedQueries int
	err := func() error {
		if m.pages == nil {
			return errNotFound
		}
		const selectReport = `SELECT ` + reportColumns + ` FROM investigation_reports WHERE id = $1
			AND EXISTS (SELECT 1 FROM pages p WHERE p.source_type = 'report' AND p.source_id = $1 AND p.deleted_at IS NULL)`
		report, err := scanReport(m.pool.QueryRow(ctx, selectReport, id))
		if err != nil {
			return err
		}
		current, err := pages.CurrentReportPublication(ctx, m.pool, id)
		if err != nil {
			return err
		}
		frozen := current.ReportChartSources()
		if len(frozen) >= pages.ReportChartLimit {
			return nil
		}
		steps, err := m.storedPageSteps(ctx, report)
		if err != nil {
			return err
		}
		var charts map[string]pages.Source
		var alertSignal string
		if t := current.ReportThreshold; t != nil {
			alertSignal, _ = pages.AlertSignalQuery(t.RuleExpr, t.Scope)
		}
		charts, failedQueries = m.reportChartSources(ctx, report, steps, frozen, alertSignal)
		if len(charts) == 0 {
			return nil
		}
		visuals := m.reportPageVisuals(ctx, report, charts)
		return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			report, err := scanReport(tx.QueryRow(ctx, selectReport+` FOR UPDATE`, id))
			if err != nil {
				return err
			}
			if !reportPageStatus(report.Status) {
				return errNotFound
			}
			current, err := pages.CurrentReportPublication(ctx, tx, id)
			if err != nil {
				return err
			}
			p := visuals
			p.ChartPeriod, p.Object = reportChartPeriod(report), report.Object
			for _, e := range report.Evidence {
				p.Evidence = append(p.Evidence, pages.EvidenceRow{Ref: e.Ref})
			}
			published, err = current.AddReportCharts(p, charts)
			if err != nil || !published {
				return err
			}
			current.PublishKey = "republish:" + time.Now().UTC().Format(time.RFC3339Nano)
			current.Actor, current.CreatedBy = user.Username, &user.ID
			return m.pages.Publish(ctx, tx, current)
		})
	}()
	switch {
	case errors.Is(err, errNotFound), errors.Is(err, pgx.ErrNoRows):
		httpapi.WriteErrorCode(w, http.StatusNotFound, "investigate.report_not_found", "已发布的报告不存在")
	case err != nil:
		httpapi.Fail(m.log, w, req, err)
	default:
		response := struct {
			Published     bool   `json:"published"`
			Reason        string `json:"reason,omitempty"`
			FailedQueries int    `json:"failed_queries,omitempty"`
		}{Published: published, FailedQueries: failedQueries}
		switch {
		case !published && failedQueries > 0:
			response.Reason = "requery_failed"
		case !published:
			response.Reason = "no_new_charts"
		}
		httpapi.WriteJSON(w, http.StatusOK, response)
	}
}

func (m *Module) reviewPage(ctx context.Context, tx pgx.Tx, r Report, user auth.User, inputs reportPageInputs) error {
	if m.pages == nil {
		return nil
	}
	var changedAt time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&changedAt); err != nil {
		return err
	}
	key := r.Status + ":" + changedAt.UTC().Format(time.RFC3339Nano)
	found, err := m.pages.RepublishStatus(ctx, tx, "report", r.ID, r.Status, key, user.Username, &user.ID, r.ReviewedByName, r.ReviewedAt)
	if err != nil || found {
		return err
	}
	return m.publishReportPage(ctx, tx, r, inputs, key, user.Username, &user.ID, reportPageRule{})
}

// completePageSteps asks the existing agent reader for the original, masked result of the few
// calls needed by the page. Steps unrelated to the document keep their compact summaries.
func (m *Module) completePageSteps(ctx context.Context, steps []agent.Step, out outcome) []agent.Step {
	reader, ok := m.runner.(interface {
		Step(context.Context, int64) (agent.Step, error)
	})
	if !ok {
		return steps
	}
	byRef, _ := citable(steps)
	wanted := map[string]bool{}
	add := func(ref string) {
		if source, ok := origin(byRef[ref], byRef); ok {
			wanted[source.Ref] = true
		}
	}
	wantedIDs := make(map[int64]bool, len(out.evidence))
	for _, e := range out.evidence {
		add(e.Ref)
		if e.StepID > 0 {
			wantedIDs[e.StepID] = true
		}
	}
	for _, check := range out.refutationChecks {
		for _, ref := range check.Refs {
			add(ref)
		}
	}
	for _, ruledOut := range out.ruledOut {
		for _, ref := range delimited(refMention, ruledOut.Reason) {
			add(ref)
		}
	}
	var haveCandidates, haveTopology, haveRestarts bool
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		switch {
		case !haveCandidates && isCandidatesCall(s):
			haveCandidates = true
			add(s.Ref)
		case !haveTopology && s.Name == "get_topology" && s.Status == agent.StepOK:
			haveTopology = true
			add(s.Ref)
		case !haveRestarts && s.Name == "get_restarts" && s.Status == agent.StepOK:
			haveRestarts = true
			add(s.Ref)
		}
	}
	steps = slices.Clone(steps)
	for i, s := range steps {
		if s.ID <= 0 || !wanted[s.Ref] && !wantedIDs[s.ID] {
			continue
		}
		needPresentation := isCandidatesCall(s) && len(s.Presentation) == 0
		needResult := s.FullResult == "" && (s.HasResultArchive() || s.Name == "query_promql" && !json.Valid([]byte(s.ResultContent())))
		if !needPresentation && !needResult {
			continue
		}
		if full, err := reader.Step(ctx, s.ID); err == nil {
			if needResult {
				steps[i].FullResult = full.FullResult
			}
			if needPresentation {
				steps[i].Presentation = full.Presentation
			}
		}
	}
	return steps
}

// BackfillPages projects retained v0.1.0 reports in bounded batches. The source row lock and a
// second existence check keep this idempotent with live completion and review.
func (m *Module) BackfillPages(ctx context.Context) error {
	if m.pages == nil {
		return nil
	}
	rows, err := m.pool.Query(ctx, `SELECT r.id FROM investigation_reports r
		WHERE r.status IN ('awaiting_review','confirmed','rejected','inconclusive') AND r.finished_at IS NOT NULL
		  AND (r.root_cause <> '' OR r.no_fault <> '' OR r.evidence <> '[]'::jsonb OR r.gaps <> '[]'::jsonb)
		  AND NOT EXISTS (SELECT 1 FROM pages p WHERE p.source_type = 'report' AND p.source_id = r.id)
		ORDER BY r.finished_at DESC, r.id DESC LIMIT 20`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	var failures error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return errors.Join(failures, err)
		}
		r, err := getReport(ctx, m.pool, id)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("read historical report %d: %w", id, err))
			continue
		}
		inputs, err := m.storedPageInputs(ctx, r)
		if err != nil {
			failures = errors.Join(failures, fmt.Errorf("read steps of historical report %d: %w", id, err))
			continue
		}
		if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			var locked int64
			if err := tx.QueryRow(ctx, `SELECT id FROM investigation_reports WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return err
			}
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pages WHERE source_type = 'report' AND source_id = $1)`, id).Scan(&exists); err != nil || exists {
				return err
			}
			report, err := getReport(ctx, tx, id)
			if err != nil {
				return err
			}
			return m.publishReportPage(ctx, tx, report, inputs, "finished", "system", nil, reportPageRule{})
		}); err != nil {
			failures = errors.Join(failures, fmt.Errorf("backfill historical report %d: %w", id, err))
		}
	}
	return failures
}
