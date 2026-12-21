package investigate

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/pages"
	"picus/internal/textutil"
)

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
	return resolveReportPage(r, p, sources, language, peakIsWindowMaximum, gapCount)
}

func resolveReportPage(r Report, p pages.ReportPage, sources map[string]pages.Source, language string, peakIsWindowMaximum bool, gapCount int) (pages.Document, pages.Snapshot, error) {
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
