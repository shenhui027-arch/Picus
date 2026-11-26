package investigate

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/common/model"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/datasources"
	"picus/internal/incidents"
	"picus/internal/pages"
	"picus/internal/redact"
	"picus/internal/textutil"
)

func (m *Module) SetPages(service *pages.Service) { m.pages = service }

// SetPageVisualSources connects the report publisher to stored topology and live source settings.
func (m *Module) SetPageVisualSources(topology func(context.Context, pgx.Tx, incidents.Incident) (json.RawMessage, error), sources *datasources.Service) {
	m.pageTopology, m.pageSources = topology, sources
}

type reportEvent struct {
	At          time.Time      `json:"at"`
	Kind        string         `json:"kind"`
	Label       string         `json:"label,omitempty"`
	LabelKey    string         `json:"label_key,omitempty"`
	LabelParams map[string]any `json:"label_params,omitempty"`
}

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

func (m *Module) publishReportPage(ctx context.Context, tx pgx.Tx, r Report, steps []agent.Step, key, actor string, createdBy *int64, rule reportPageRule) error {
	if m.pages == nil || !reportPageStatus(r.Status) {
		return nil
	}
	inc := incidents.Incident{ID: r.IncidentID}
	var episodeStart, alertRecovery *time.Time
	err := tx.QueryRow(ctx, `SELECT i.title, i.service, i.object, i.object_kind, i.labels, i.group_key,
		i.started_at, i.resolved_at, e.started_at, CASE WHEN e.ended_by = 'alert' THEN e.ended_at END
		FROM incidents i LEFT JOIN LATERAL (
			SELECT started_at, ended_at, ended_by FROM incident_episodes
			WHERE incident_id = i.id AND started_at <= COALESCE($2::timestamptz, now()) ORDER BY id DESC LIMIT 1
		) e ON true WHERE i.id = $1`, r.IncidentID, r.FinishedAt).
		Scan(&inc.Title, &inc.Service, &inc.Object, &inc.ObjectKind, &inc.Labels, &inc.GroupKey,
			&inc.StartedAt, &inc.ResolvedAt, &episodeStart, &alertRecovery)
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
	p := pages.ReportPage{}
	if m.pageSources != nil {
		for _, source := range m.pageSources.Components() {
			switch source.Name {
			case "Grafana":
				p.GrafanaURL = source.PublicURL
			case "Prometheus":
				p.GrafanaSource = source.Explore
			}
		}
	}
	start := events[0].At
	if episodeStart != nil {
		start = *episodeStart
		events[0].At = start
	}
	var end time.Time
	for _, event := range events {
		if event.Kind == "recovery" && !event.At.Before(start) && event.At.After(end) {
			end = event.At
		}
	}
	switch {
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
	loadTopology := func() json.RawMessage {
		if m.pageTopology == nil {
			return nil
		}
		var raw json.RawMessage
		// Isolate an optional graph read from the transaction that publishes the report.
		if err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
			var err error
			raw, err = m.pageTopology(ctx, tx, inc)
			return err
		}); err != nil {
			m.log.Warn("read incident topology for report", "report", r.ID, "error", err)
			return nil
		}
		masked, _ := redact.String(string(raw))
		return json.RawMessage(masked)
	}
	doc, snapshot, err := buildReportPage(r, steps, inc.Title, object, language, events, p, peakIsWindowMaximum, loadTopology)
	if err != nil {
		return fmt.Errorf("resolve page for report %d: %w", r.ID, err)
	}
	return m.pages.Publish(ctx, tx, pages.Publication{
		Kind: "investigation", SourceType: "report", SourceID: r.ID, OwnerID: ownerID, Status: r.Status,
		Language: language, Object: object, TemplateKey: "rca-investigation", MinRole: "viewer",
		RunID: r.RunID, CreatedBy: createdBy, PublishKey: key, Actor: actor, Document: doc, Snapshot: snapshot,
	})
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
	if rule.name != "" && rule.expr != "" && alert.Rule == rule.name {
		scope := make(map[string]string)
		hasObject := false
		for key, val := range alert.Labels {
			if val == "" || key == "alertname" || key == "severity" || key == "__name__" {
				continue
			}
			object := incidents.IsObjectLabel(key)
			// Rule-added routing labels are not selectors on the measured series.
			if !object && !incidents.IsScopeLabel(key) && string(rule.labels[model.LabelName(key)]) == val {
				continue
			}
			scope[key] = val
			hasObject = hasObject || object
		}
		if hasObject {
			threshold.RuleExpr, threshold.Scope = rule.expr, scope
		}
	}
	return threshold
}

func buildReportPage(r Report, steps []agent.Step, title, object, language string, incidentEvents []reportEvent, p pages.ReportPage, peakIsWindowMaximum bool, loadTopology func() json.RawMessage) (pages.Document, pages.Snapshot, error) {
	reportRef := fmt.Sprintf("report:%d", r.ID)
	incidentRef := fmt.Sprintf("incident:%d", r.IncidentID)
	p.Title, p.Headline, p.Conclusion = title, r.Headline, cmp.Or(r.RootCause, r.NoFault)
	p.Status, p.LegacyRefutation, p.ReportRef, p.IncidentRef = r.Status, r.Refutation, reportRef, incidentRef
	p.HasObject, p.HasAgreement = object != "", r.Agreement != ""
	if p.Period == nil && r.WindowStart != nil && r.WindowEnd != nil {
		p.Period = &pages.Period{Start: r.WindowStart.UTC().Format(time.RFC3339Nano), End: r.WindowEnd.UTC().Format(time.RFC3339Nano)}
	}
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
	for _, evidence := range r.Evidence {
		if !add(evidence.Ref) {
			if evidence.Ref == "" {
				continue
			}
			index := slices.IndexFunc(steps, func(s agent.Step) bool {
				return s.Ref == evidence.Ref && s.Kind == agent.StepTool && (s.Status == agent.StepError || s.Status == agent.StepDenied)
			})
			if index >= 0 {
				sources[evidence.Ref] = pageStep(evidence.Ref, steps[index], r.ID)
			} else if evidence.Tool != "" {
				// Historical reports keep their original citation, finding and tool after steps expire.
				sources[evidence.Ref] = pages.Source{Ref: evidence.Ref, Kind: evidence.Tool, State: "unknown", MinRole: "viewer", SourceType: "report", SourceID: r.ID}
			} else {
				continue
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
		if r.Status != StatusInconclusive && r.RootCause != "" && slices.Contains(candidates, r.Candidate) {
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
		raw := loadTopology()
		if stored, centre := readReportTopology(raw); centre != "" {
			ref := fmt.Sprintf("topology:incident-%d", r.IncidentID)
			sources[ref] = pages.Source{Ref: ref, Kind: "topology", MinRole: "viewer",
				SourceType: "incident", SourceID: r.IncidentID, Result: raw}
			p.TopologyRef, p.TopologyCenter, graph = ref, centre, stored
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
	if p.TopologyRef == "" && object != "" {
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
	rows, err := tx.Query(ctx, `SELECT id, at, kind, actor, code, params, text FROM incident_timeline
		WHERE incident_id = $1 AND ($2::timestamptz IS NULL OR at <= $2)
		ORDER BY id DESC LIMIT 120`, r.IncidentID, r.FinishedAt)
	if err != nil {
		return nil, err
	}
	timeline, err := pgx.CollectRows(rows, pgx.RowToStructByName[incidents.TimelineEntry])
	if err != nil {
		return nil, err
	}
	episode := incidents.CurrentEpisodeTimeline(timeline)
	events := []reportEvent{{At: anchor(inc, episode), Kind: "alert"}}
	codes := incidents.TimelineCodes()
	for _, t := range episode {
		kind := cmp.Or(t.Code, t.Kind)
		switch kind {
		case incidents.TimelineAutoResolved, incidents.TimelineMarkedResolved:
			kind = "recovery"
		}
		event := reportEvent{At: t.At, Kind: kind, Label: t.Text}
		if slices.Contains(codes, t.Code) {
			event.LabelKey = "incidents.detail.timeline.code." + t.Code
			event.LabelParams = t.Params
		}
		events = append(events, event)
	}
	return events, nil
}

// reviewPageSteps gathers retained material for a legacy report before a review takes a pooled
// transaction. Most reviews already have a frozen page and do no step reads.
func (m *Module) reviewPageSteps(ctx context.Context, id int64) []agent.Step {
	if m.pages == nil {
		return nil
	}
	r, err := scanReport(m.pool.QueryRow(ctx, `SELECT `+reportColumns+` FROM investigation_reports
		WHERE id = $1 AND run_id IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM pages WHERE source_type = 'report' AND source_id = $1)`, id))
	if errors.Is(err, errNotFound) {
		return nil
	}
	var steps []agent.Step
	if err == nil {
		steps, err = m.storedPageSteps(ctx, r)
	}
	if err != nil {
		m.log.Warn("read retained steps for legacy report page", "report", id, "error", err)
	}
	return steps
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

func (m *Module) reviewPage(ctx context.Context, tx pgx.Tx, r Report, user auth.User, steps []agent.Step) error {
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
	return m.publishReportPage(ctx, tx, r, steps, key, user.Username, &user.ID, reportPageRule{})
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
	for _, e := range out.evidence {
		add(e.Ref)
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
		if wanted[s.Ref] && s.ID > 0 && (s.Truncated || s.Concluded) && s.FullResult == "" {
			if full, err := reader.Step(ctx, s.ID); err == nil {
				steps[i].FullResult = full.FullResult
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
		steps, err := m.storedPageSteps(ctx, r)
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
			return m.publishReportPage(ctx, tx, report, steps, "finished", "system", nil, reportPageRule{})
		}); err != nil {
			failures = errors.Join(failures, fmt.Errorf("backfill historical report %d: %w", id, err))
		}
	}
	return failures
}
