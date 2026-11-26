package pages

import (
	"encoding/json"
	"slices"
	"strings"

	"picus/internal/textutil"
)

// ReportPage supplies saved report fields and the references that were available at publication.
// It is assembled by the investigation service, with no model-authored page structure.
type ReportPage struct {
	Title, Headline, Conclusion, Status, LegacyRefutation              string
	ReportRef, IncidentRef, CandidatesRef, TopologyRef, TopologyCenter string
	Refs                                                               []string
	TimelineRefs                                                       []string
	TopologyHighlight                                                  []string
	HasObject                                                          bool
	HasAgreement                                                       bool
	Verdicts                                                           []Verdict
	Checks                                                             []Item
	Evidence                                                           []EvidenceRow
	Gaps                                                               []Item
	// Incident framing (报告体系重设计 §8.2): the page title is Headline, the KPIs are the incident's.
	Impact          string
	Actions         []Recommendation // the report's proposed actions, as the actions block and header recommendations
	DurationSeconds *int64
	Peak            *IncidentPeak
	AffectedCount   *int
	Period          *Period
	ConfirmedBy     string
	ConfirmedAt     string
	Process         *ProcessFacts // evidence, gaps, checks and run time: moved out of the KPIs into the process block
}

// InvestigationVerdict classifies saved conclusions independently of their wording or review state.
func InvestigationVerdict(status string, rootCause, noFault bool) string {
	switch {
	case status == "inconclusive":
		return "inconclusive"
	case rootCause:
		return "root_cause"
	case noFault:
		return "no_fault"
	default:
		return "inconclusive"
	}
}

func highlightIDs(ids []string) json.RawMessage {
	if len(ids) == 0 {
		return nil
	}
	raw, _ := json.Marshal(ids)
	return raw
}

func literalReportTitle(title string) string {
	return strings.NewReplacer("{{", "｛｛", "}}", "｝｝").Replace(title)
}

// FromReport uses the stable block keys of rca-investigation. Missing source material is recorded
// in gaps; it cannot silently become a positive finding.
func FromReport(r ReportPage, sources map[string]Source, lang string, peakIsWindowMaximum bool) Document {
	refs := append([]string{r.ReportRef, r.IncidentRef}, r.Refs...)
	refs = slices.DeleteFunc(refs, func(ref string) bool { return ref == "" })
	slices.Sort(refs)
	refs = slices.Compact(refs)
	dropped := false
	copy := func(s string, limit int, refs []string) string {
		s = strings.TrimSpace(SafeText(s))
		if limit > 0 && !short(s, limit) {
			s = textutil.ClipRunes(s, limit-1)
		}
		if IsProtocolText(s) || !safeMarkdown(s) {
			dropped = true
			return ""
		}
		if _, _, _, err := Interpolate(s, refs, sources); err != nil {
			dropped = true
			return ""
		}
		return s
	}
	summary := copy(r.Headline, headerTitleLimit, refs)
	title := summary
	if title == "" {
		title = copy(literalReportTitle(r.Conclusion), headerTitleLimit, refs)
	}
	if title == "" && r.ReportRef == "" {
		title = copy(literalReportTitle(r.Title), headerTitleLimit, refs)
	}
	header := Header{Title: title, Refs: refs}
	if title == "" {
		header.TitleKey = "pages.report.title"
	}
	if summary == "" {
		summary = copy(r.Conclusion, 40, refs)
	}
	header.Summary = summary
	titleKey := "pages.conclusion.title"
	tone := "info"
	if r.Status == "inconclusive" {
		titleKey = "pages.conclusion.insufficient_evidence"
		tone = "warn"
	}
	callout := Block{Type: "callout", Key: "conclusion", TitleKey: titleKey, Width: "two-thirds", Refs: refs, Tone: tone}
	if summary != "" && len([]rune(summary)) <= 30 {
		callout.Title = summary
		callout.TitleKey = ""
	} else if summary != "" {
		callout.Points = []string{summary}
	}
	peak := Item{LabelKey: "pages.metrics.observed", Ref: r.ReportRef, Pick: "metric_peak"}
	if r.Peak != nil {
		peak.Unit = r.Peak.Unit
		if r.Peak.Threshold != nil {
			peak.Compare = map[string]Field{"threshold": {Ref: r.ReportRef, Pick: "metric_threshold", Unit: peak.Unit}}
		}
		peak.LabelKey = "pages.metrics.latest_alert_value"
		if peakIsWindowMaximum {
			peak.LabelKey = "pages.metrics.incident_peak"
		}
	}
	blocks := []Block{callout, {
		Type: "stats", Key: "metrics", Width: "one-third", Cover: true,
		Items: []Item{
			{Label: reportText(lang, "事件时长", "事件時長", "Incident duration"), Ref: r.ReportRef, Pick: "incident_duration_seconds", Unit: "s"},
			peak,
			{Label: reportText(lang, "告警阈值", "告警門檻", "Alert threshold"), Ref: r.ReportRef, Pick: "metric_threshold", Unit: peak.Unit},
			{Label: reportText(lang, "受影响服务", "受影響服務", "Affected services"), Ref: r.ReportRef, Pick: "affected_service_count"},
		},
	}}
	if r.CandidatesRef != "" {
		verdicts := slices.Clone(r.Verdicts)
		for i := range verdicts {
			verdicts[i].Reason = copy(verdicts[i].Reason, 60, verdicts[i].Refs)
		}
		blocks = append(blocks, Block{Type: "ranking", Key: "candidates", Width: "two-thirds", Cover: true,
			Ref: r.CandidatesRef, Pick: "candidates", Limit: 20, Verdicts: verdicts})
	}
	timeline := []string{r.ReportRef}
	if r.IncidentRef != "" {
		timeline = append(timeline, r.IncidentRef)
	}
	if r.CandidatesRef != "" {
		timeline = append(timeline, r.CandidatesRef)
	}
	timeline = append(timeline, r.TimelineRefs...)
	blocks = append(blocks, Block{Type: "timeline", Key: "timeline", Width: "one-third", Cover: true, Sources: timeline})
	if r.TopologyRef != "" && r.TopologyCenter != "" {
		blocks = append(blocks, Block{Type: "topology", Key: "topology", Width: "two-thirds",
			Ref: r.TopologyRef, Center: r.TopologyCenter, Depth: 2, Highlight: highlightIDs(r.TopologyHighlight)})
	}
	var pairs []Pair
	if r.HasObject {
		pairs = append(pairs, Pair{LabelKey: "pages.impact.object", Ref: r.ReportRef, Pick: "object"})
	}
	if r.HasAgreement {
		pairs = append(pairs, Pair{LabelKey: "pages.impact.agreement", Ref: r.ReportRef, Pick: "agreement"})
	}
	if len(pairs) > 0 {
		blocks = append(blocks, Block{Type: "kv", Key: "impact", Width: "one-third", Pairs: pairs})
	}
	var checks []Item
	for _, check := range r.Checks {
		if check.Text = copy(check.Text, 40, check.Refs); check.Text != "" {
			checks = append(checks, check)
		}
	}
	if len(checks) > 0 {
		blocks = append(blocks, Block{Type: "checklist", Key: "verification", TitleKey: "pages.report.refutation_checks", Items: checks})
	}
	if len(r.Evidence) > 0 {
		rows := slices.Clone(r.Evidence[:min(len(r.Evidence), 20)])
		for i := range rows {
			rows[i].Finding = copy(rows[i].Finding, reportFindingLimit, []string{rows[i].Ref})
		}
		blocks = append(blocks, Block{Type: "evidence", Key: "evidence", TitleKey: "pages.stats.evidence", Fold: true, EvidenceRows: rows})
	}
	body := copy(strings.TrimSpace(r.Conclusion+"\n"+r.LegacyRefutation), 0, refs)
	if body != "" && body != summary {
		blocks = append(blocks, Block{Type: "text", Key: "context", TitleKey: "pages.report.conclusion_details", Body: body, Fold: true, Refs: refs})
	}
	gaps := make([]Item, 0, 8)
	for _, gap := range r.Gaps[:min(len(r.Gaps), 7)] {
		gap.Text = copy(gap.Text, 60, refs)
		if gap.Text != "" || gap.LabelKey != "" {
			gap.Result, gap.Refs = "unknown", refs
			gaps = append(gaps, gap)
		}
	}
	if dropped {
		gaps = append(gaps, Item{LabelKey: "pages.gaps.unverified_text", Result: "unknown"})
	}
	if len(gaps) > 0 {
		blocks = append(blocks, Block{Type: "checklist", Key: "gaps", TitleKey: "pages.stats.gaps", Fold: true, Items: gaps})
	}
	if len(r.Actions) > 0 {
		var items []Item
		for _, rec := range r.Actions[:min(8, len(r.Actions))] {
			if title := copy(literalReportTitle(rec.Text), reportActionLimit, refs); title != "" {
				items = append(items, Item{Kind: "manual", Title: title, Refs: []string{r.ReportRef}})
			}
		}
		if len(items) > 0 {
			blocks = append(blocks, Block{Type: "action_list", Key: "actions", Items: items})
		}
	}
	if r.Process != nil {
		blocks = append(blocks, Block{Type: "stats", Key: "process", Title: reportText(lang, "调查过程", "調查過程", "Investigation process"), Fold: true, Items: []Item{
			{LabelKey: "pages.stats.evidence", Ref: r.ReportRef, Pick: "evidence_count"},
			{LabelKey: "pages.stats.gaps", Ref: r.ReportRef, Pick: "gap_count"},
			{LabelKey: "pages.stats.checks", Ref: r.ReportRef, Pick: "check_count"},
			{LabelKey: "pages.stats.duration", Ref: r.ReportRef, Pick: "duration_ms"},
		}})
	}
	return Document{Header: header, Blocks: blocks}
}
