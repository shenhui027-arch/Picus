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
	Language, Title, Headline, Conclusion, Status, LegacyRefutation    string
	ReportRef, IncidentRef, CandidatesRef, TopologyRef, TopologyCenter string
	Refs                                                               []string
	TimelineRefs                                                       []string
	TopologyHighlight                                                  []string
	HasObject                                                          bool
	HasAgreement                                                       bool
	Verdicts                                                           []Verdict
	Checks                                                             []Item
	Evidence                                                           []EvidenceRow
	Gaps                                                               []string
}

func highlightIDs(ids []string) json.RawMessage {
	if len(ids) == 0 {
		return nil
	}
	raw, _ := json.Marshal(ids)
	return raw
}

// FromReport uses the stable block keys of rca-investigation. Missing source material is recorded
// in gaps; it cannot silently become a positive finding.
func FromReport(r ReportPage, sources map[string]Source) Document {
	words := func(cn, tw, en string) string {
		switch r.Language {
		case "en":
			return en
		case "zh-TW":
			return tw
		default:
			return cn
		}
	}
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
	title := copy(strings.NewReplacer("{{", "｛｛", "}}", "｝｝").Replace(r.Title), 30, refs)
	if title == "" {
		title = words("调查报告", "調查報告", "Investigation report")
	}
	summary := copy(r.Headline, 40, refs)
	if summary == "" {
		summary = copy(r.Conclusion, 40, refs)
	}
	state := words("调查结论", "調查結論", "Investigation conclusion")
	tone := "info"
	if r.Status == "inconclusive" {
		state = words("证据不足", "證據不足", "Insufficient evidence")
		tone = "warn"
	}
	callout := Block{Type: "callout", Key: "conclusion", Title: state, Width: "two-thirds", Refs: refs, Tone: tone}
	if summary != "" && len([]rune(summary)) <= 30 {
		callout.Title = summary
	} else if summary != "" {
		callout.Points = []string{summary}
	}
	blocks := []Block{callout, {
		Type: "stats", Key: "metrics", Width: "one-third", Cover: true,
		Items: []Item{
			{Label: words("依据", "依據", "Evidence"), Ref: r.ReportRef, Pick: "evidence_count"},
			{Label: words("缺口", "缺口", "Gaps"), Ref: r.ReportRef, Pick: "gap_count"},
			{Label: words("核验", "核驗", "Checks"), Ref: r.ReportRef, Pick: "check_count"},
			{Label: words("用时", "耗時", "Duration"), Ref: r.ReportRef, Pick: "duration_ms"},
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
		pairs = append(pairs, Pair{Key: words("影响对象", "影響對象", "Affected object"), Ref: r.ReportRef, Pick: "object"})
	}
	if r.HasAgreement {
		pairs = append(pairs, Pair{Key: words("算法一致性", "演算法一致性", "Algorithm agreement"), Ref: r.ReportRef, Pick: "agreement"})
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
		blocks = append(blocks, Block{Type: "checklist", Key: "verification", Title: words("推翻核验", "推翻核驗", "Refutation checks"), Items: checks})
	}
	if len(r.Evidence) > 0 {
		rows := slices.Clone(r.Evidence[:min(len(r.Evidence), 20)])
		for i := range rows {
			rows[i].Finding = copy(rows[i].Finding, 60, []string{rows[i].Ref})
		}
		blocks = append(blocks, Block{Type: "evidence", Key: "evidence", Title: words("依据", "依據", "Evidence"), Fold: true, EvidenceRows: rows})
	}
	body := copy(strings.TrimSpace(r.Conclusion+"\n"+r.LegacyRefutation), 196, refs)
	if body != "" && body != summary {
		blocks = append(blocks, Block{Type: "text", Key: "context", Title: words("结论原文", "結論原文", "Conclusion details"), Body: body, Fold: true, Refs: refs})
	}
	gaps := make([]Item, 0, 8)
	for _, gap := range r.Gaps[:min(len(r.Gaps), 7)] {
		if s := copy(gap, 60, refs); s != "" {
			gaps = append(gaps, Item{Text: s, Result: "unknown", Refs: refs})
		}
	}
	if dropped {
		gaps = append(gaps, Item{Text: words("部分原文仍需核对依据，请查看调查详情。", "部分原文仍需核對依據，請查看調查詳情。", "Some text needs verification. See investigation details."), Result: "unknown"})
	}
	if len(gaps) > 0 {
		blocks = append(blocks, Block{Type: "checklist", Key: "gaps", Title: words("缺口", "缺口", "Gaps"), Fold: true, Items: gaps})
	}
	return Document{Header: Header{Title: title, Summary: summary, Refs: refs}, Blocks: blocks}
}
