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
func FromReport(r ReportPage, sources map[string]Source) Document {
	refs := append([]string{r.ReportRef, r.IncidentRef}, r.Refs...)
	refs = slices.DeleteFunc(refs, func(ref string) bool { return ref == "" })
	slices.Sort(refs)
	refs = slices.Compact(refs)
	dropped := false
	copy := func(s string, limit int, refs []string) string {
		s = strings.TrimSpace(SafeText(s))
		if len([]rune(s)) > limit {
			s = textutil.ClipRunes(s, limit-1)
		}
		if _, _, _, err := Interpolate(s, refs, sources); err != nil {
			dropped = true
			return ""
		}
		return s
	}
	title := copy(literalReportTitle(r.Title), headerTitleLimit, refs)
	header := Header{Title: title, Refs: refs}
	if title == "" {
		header.TitleKey = "pages.report.title"
	}
	summary := copy(r.Headline, 40, refs)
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
	blocks := []Block{callout, {
		Type: "stats", Key: "metrics", Width: "one-third", Cover: true,
		Items: []Item{
			{LabelKey: "pages.stats.evidence", Ref: r.ReportRef, Pick: "evidence_count"},
			{LabelKey: "pages.stats.gaps", Ref: r.ReportRef, Pick: "gap_count"},
			{LabelKey: "pages.stats.checks", Ref: r.ReportRef, Pick: "check_count"},
			{LabelKey: "pages.stats.duration", Ref: r.ReportRef, Pick: "duration_ms"},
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
			rows[i].Finding = copy(rows[i].Finding, 60, []string{rows[i].Ref})
		}
		blocks = append(blocks, Block{Type: "evidence", Key: "evidence", TitleKey: "pages.stats.evidence", Fold: true, EvidenceRows: rows})
	}
	body := copy(strings.TrimSpace(r.Conclusion+"\n"+r.LegacyRefutation), 196, refs)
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
	return Document{Header: header, Blocks: blocks}
}
