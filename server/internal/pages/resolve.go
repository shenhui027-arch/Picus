package pages

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"picus/internal/redact"
	"picus/internal/telemetry"
)

// Source is supplied by the publisher after checking access to the masked result. The snapshot
// keeps the fields needed to check a different reader, with the result removed.
type Source struct {
	Ref     string `json:"ref"`
	Kind    string `json:"kind"`
	MinRole string `json:"min_role"`
	// Meta is what the appendix shows about where the data came from (报告体系重设计 §8.2). It
	// passes the same masking and role filter as the block that cites the source.
	Meta              *SourceMeta                `json:"meta,omitempty"`
	SourceType        string                     `json:"source_type,omitempty"`
	SourceID          int64                      `json:"source_id,omitempty"`
	StepID            int64                      `json:"step_id,omitempty"`
	OwnerID           *int64                     `json:"owner_id,omitempty"`
	CandidateMessages map[string]json.RawMessage `json:"-"`
	Summary           string                     `json:"-"`
	State             string                     `json:"-"`
	Result            json.RawMessage            `json:"-"`
	Object            string                     `json:"-"`
	Metric            string                     `json:"-"`
	Unit              string                     `json:"-"`
	Observed          bool                       `json:"-"`
	Truncated         bool                       `json:"-"`
	Forbidden         bool                       `json:"-"`
	Expired           bool                       `json:"-"`
	figure            *frozenTableFigure
	nativeFigure      *frozenNativeFigure
}

type Snapshot struct {
	Timezone     string          `json:"timezone,omitempty"`
	Theme        string          `json:"theme,omitempty"`
	LayoutPreset string          `json:"layout_preset,omitempty"`
	Header       ResolvedHeader  `json:"header"`
	Blocks       []ResolvedBlock `json:"blocks"`
	Sources      []Source        `json:"sources"`
	Warnings     []Issue         `json:"warnings,omitempty"`
}

func snapshotTimestamp(raw string) string {
	if _, err := time.Parse(time.RFC3339Nano, raw); err != nil {
		return ""
	}
	return raw
}

// Legacy snapshots may lack a generation time or carry a non-date value.
// Preserve the original offset when present, otherwise let the reader use published_at.
type generationTime string

func (t *generationTime) UnmarshalJSON(raw []byte) error {
	var stamp string
	if json.Unmarshal(raw, &stamp) != nil {
		stamp = ""
	}
	*t = generationTime(snapshotTimestamp(stamp))
	return nil
}

type ResolvedHeader struct {
	Title          string          `json:"title"`
	TitleKey       string          `json:"title_key,omitempty"`
	Summary        string          `json:"summary,omitempty"`
	SummaryKey     string          `json:"summary_key,omitempty"`
	Verdict        string          `json:"verdict,omitempty"`
	GapCount       *int            `json:"gap_count,omitempty"`
	Points         []string        `json:"points,omitempty"`
	Tone           string          `json:"tone,omitempty"`
	Refs           []string        `json:"refs,omitempty"`
	Badges         []ResolvedField `json:"badges,omitempty"`
	Interpolations []Interpolation `json:"interpolations,omitempty"`

	// Executive summary and cover fields (报告体系重设计 §4, §8.2); all optional so old snapshots render.
	Impact          string           `json:"impact,omitempty"`
	Recommendations []Recommendation `json:"recommendations,omitempty"`
	Period          *Period          `json:"period,omitempty"`
	ReportNo        string           `json:"report_no,omitempty"`
	GeneratedAt     generationTime   `json:"generated_at,omitempty"`
	GeneratedBy     string           `json:"generated_by,omitempty"`
	ConfirmedBy     string           `json:"confirmed_by,omitempty"`
	ConfirmedAt     string           `json:"confirmed_at,omitempty"` // RFC 3339
	Classification  string           `json:"classification,omitempty"`
	// Review is the human review of a page Picus drafts and people confirm (§1.7 第 4 条, §7.1):
	// ReviewDraft or ReviewConfirmed; empty for pages without one. The cover shows it beside the
	// status; while draft, FooterKey words the mark every printed page's footer carries.
	Review    string        `json:"review,omitempty"`
	FooterKey string        `json:"footer_key,omitempty"`
	Related   []RelatedPage `json:"related,omitempty"` // the other report of the same incident
}

type ResolvedBlock struct {
	Type           string            `json:"type"`
	Key            string            `json:"key"`
	Title          string            `json:"title,omitempty"`
	TitleKey       string            `json:"title_key,omitempty"`
	TitleParams    map[string]string `json:"title_params,omitempty"`
	Width          string            `json:"width"`
	Fold           bool              `json:"fold,omitempty"`
	Cover          bool              `json:"cover,omitempty"`
	Hidden         bool              `json:"hidden,omitempty"`
	Section        string            `json:"section,omitempty"`
	Refs           []string          `json:"refs,omitempty"`
	Data           any               `json:"data,omitempty"`
	State          string            `json:"state"`
	Truncated      bool              `json:"truncated,omitempty"`
	Interpolations []Interpolation   `json:"interpolations,omitempty"`
	// Takeaway is the block's assertive caption ("P99 rose to 7.8 s after 15:22"); the model may
	// write it, otherwise the platform derives one by rule. Subject builds the sub-caption.
	Takeaway string        `json:"takeaway,omitempty"`
	Subject  *BlockSubject `json:"subject,omitempty"`
}

type ResolvedField struct {
	Label         string              `json:"label,omitempty"`
	LabelKey      string              `json:"label_key,omitempty"`
	LabelParams   map[string]string   `json:"label_params,omitempty"`
	Ref           string              `json:"ref"`
	Pick          string              `json:"pick"`
	OfRef         string              `json:"of_ref,omitempty"`
	Value         any                 `json:"value"`
	OriginalValue any                 `json:"original_value,omitempty"`
	Unit          string              `json:"unit,omitempty"`
	OriginalUnit  string              `json:"original_unit,omitempty"`
	Polarity      string              `json:"polarity,omitempty"`
	Compare       *ResolvedComparison `json:"compare,omitempty"`
	Labels        map[string]string   `json:"labels,omitempty"`
	State         string              `json:"state"`
	object        string
	metric        string
}

type ResolvedComparison struct {
	Kind      string  `json:"kind"`
	LabelKey  string  `json:"label_key"`
	Ref       string  `json:"ref"`
	Value     float64 `json:"value"`
	Unit      string  `json:"unit,omitempty"`
	Delta     float64 `json:"delta"`
	DeltaUnit string  `json:"delta_unit,omitempty"`
	Direction string  `json:"direction"`
	Tone      string  `json:"tone"`
}

var kpiCompareOrder = []string{"threshold", "baseline", "previous", "target"}

func (f *ResolvedField) setCompare(candidates map[string]ResolvedField) {
	value, ok := numberValue(f.Value)
	if f.State != "ok" || !ok {
		return
	}
	for _, kind := range kpiCompareOrder {
		ref := candidates[kind]
		other, ok := numberValue(ref.Value)
		if ref.State != "ok" || !ok {
			continue
		}
		other, ok = convertUnit(other, ref.Unit, f.Unit)
		delta := value - other
		if !ok || math.IsInf(delta, 0) {
			continue
		}
		compare := ResolvedComparison{Kind: kind, LabelKey: "kpiCompare." + kind, Ref: ref.Ref,
			Value: other, Unit: f.Unit, Delta: delta, DeltaUnit: f.Unit, Direction: "flat", Tone: "info"}
		if f.Unit == "%" {
			compare.DeltaUnit = "pp"
		}
		switch {
		case delta > 0:
			compare.Direction = "up"
		case delta < 0:
			compare.Direction = "down"
		}
		if delta != 0 && oneOf(f.Polarity, "lower_better", "higher_better") {
			compare.Tone = "bad"
			if (delta < 0) == (f.Polarity == "lower_better") {
				compare.Tone = "ok"
			}
		}
		f.Compare = &compare
		return
	}
}

type resolver struct {
	sources map[string]Source
	decoded map[string]map[string]any
}

func newResolver(sources map[string]Source) *resolver {
	return &resolver{sources: sources, decoded: make(map[string]map[string]any)}
}

func (r *resolver) source(ref string) (Source, error) {
	s, ok := r.sources[ref]
	switch {
	case !ok:
		return s, Issue{Code: "ref_not_found", Hint: ref}
	case s.Expired:
		return s, Issue{Code: "ref_expired", Hint: ref}
	case s.Forbidden || !oneOf(s.MinRole, "viewer", "operator", "admin"):
		return s, Issue{Code: "ref_forbidden", Hint: ref}
	}
	s.Ref = ref
	return s, nil
}

func (r *resolver) object(s Source) (map[string]any, error) {
	if data, ok := r.decoded[s.Ref]; ok {
		return data, nil
	}
	var data map[string]any
	if len(s.Result) > 0 {
		if err := json.Unmarshal(s.Result, &data); err != nil {
			return nil, Issue{Code: "source_invalid", Hint: s.Ref}
		}
	}
	// Preserve the source and its observed findings for evidence rows. A
	// partial scan cannot supply exact totals, rankings or trend buckets.
	if s.Kind == "log_stats" && telemetry.IncompleteLogStats(s.Result) {
		data = choose(data, "selector", "window", "note", "source_kind", "status", "coverage")
	}
	r.decoded[s.Ref] = data
	return data, nil
}

func appendRef(refs []string, ref string) []string {
	if ref != "" && !slices.Contains(refs, ref) {
		return append(refs, ref)
	}
	return refs
}

func blockRefs(b Block) []string {
	var refs []string
	refs = appendRef(refs, b.Ref)
	for _, group := range [][]string{b.Refs, b.Sources} {
		for _, ref := range group {
			refs = appendRef(refs, ref)
		}
	}
	if b.ThresholdRef != nil {
		refs = appendRef(refs, b.ThresholdRef.Ref)
	}
	if b.SecondaryRef != nil {
		refs = appendRef(refs, b.SecondaryRef.Ref)
	}
	for _, item := range b.Items {
		for _, ref := range append(slices.Clone(item.Refs), item.Ref, item.BeforeRef, item.AfterRef) {
			refs = appendRef(refs, ref)
		}
		if item.Of != nil {
			refs = appendRef(refs, item.Of.Ref)
		}
		for _, kind := range kpiCompareOrder {
			refs = appendRef(refs, item.Compare[kind].Ref)
		}
	}
	for _, pair := range b.Pairs {
		refs = appendRef(refs, pair.Ref)
	}
	for _, row := range b.EvidenceRows {
		refs = appendRef(refs, row.Ref)
	}
	for _, v := range b.Verdicts {
		for _, ref := range v.Refs {
			refs = appendRef(refs, ref)
		}
	}
	return refs
}

// Resolve validates the document, then materializes only registered selectors. Source IDs and
// roles survive publication independently of the lifetime of individual run steps.
func Resolve(doc Document, language string, sources map[string]Source) (Snapshot, error) {
	checked, err := Validate(doc, language)
	if err != nil {
		return Snapshot{}, err
	}
	return ResolveValidated(checked, sources)
}

// ResolveValidated materializes a document already normalized by Validate.
func ResolveValidated(checked Document, sources map[string]Source, drafts ...Draft) (Snapshot, error) {
	r := newResolver(sources)
	var draft Draft
	if len(drafts) > 0 {
		draft = drafts[0]
	}
	out := Snapshot{Theme: checked.Theme, LayoutPreset: checked.LayoutPreset, Blocks: make([]ResolvedBlock, 0, len(checked.Blocks)), Sources: []Source{}}
	allRefs := map[string]bool{}
	keys := make(map[string]bool, len(checked.Blocks))
	for _, b := range checked.Blocks {
		keys[b.Key] = true
	}
	remainingCards := pageBlockLimit - len(checked.Blocks)
	var cards, charts []ResolvedBlock
	flushCharts := func() {
		out.Blocks = append(out.Blocks, cards...)
		out.Blocks = append(out.Blocks, charts...)
		cards, charts = cards[:0], charts[:0]
	}
	for i, block := range checked.Blocks {
		at := fmt.Sprintf("blocks[%d]", i)
		var metrics []chartMetricGroup
		b, issues, err := r.block(block, &metrics)
		if err != nil {
			return Snapshot{}, atIssue(at, err)
		}
		reportChartMetadata(block, &b, checked.language)
		r.chartContext(block, &b)
		if takeaway := draft.Takeaways[block.Key]; takeaway != "" {
			masked, _ := redact.String(separateEvidenceRefs(takeaway))
			text, values, warnings, err := r.interpolate(masked, b.Refs)
			if err != nil {
				return Snapshot{}, atIssue("takeaways."+block.Key, err)
			}
			b.Takeaway = text
			b.Interpolations = append(b.Interpolations, locatedValues("takeaway", values)...)
			issues = append(issues, warnings...)
		}
		for _, ref := range b.Refs {
			allRefs[ref] = true
		}
		if block.ChartStats {
			if b.State == "ok" && len(metrics) > 0 && remainingCards > 0 {
				group := chartMetricBlocks(b, metrics[:min(len(metrics), remainingCards)])
				for _, card := range group {
					if !keys[card.Key] {
						keys[card.Key] = true
						cards = append(cards, card)
						remainingCards--
					}
				}
			}
			charts = append(charts, b)
		} else {
			flushCharts()
			out.Blocks = append(out.Blocks, b)
		}
		for _, issue := range issues {
			out.Warnings = append(out.Warnings, atIssue(at, issue).(Issue))
		}
	}
	flushCharts()
	for i := range out.Blocks {
		b := &out.Blocks[i]
		if b.Takeaway == "" {
			b.Takeaway = ruleTakeaway(*b, checked.language, checked.reportLocation)
		}
	}
	header := checked.Header
	out.Header.TitleKey, out.Header.SummaryKey = header.TitleKey, header.SummaryKey
	for _, ref := range header.Refs {
		if !validRef(ref) {
			return Snapshot{}, Issue{At: "header.refs", Code: "schema_invalid", Hint: "invalid source reference"}
		}
		if _, err := r.source(ref); err != nil {
			return Snapshot{}, atIssue("header.refs", err)
		}
		allRefs[ref] = true
		out.Header.Refs = appendRef(out.Header.Refs, ref)
	}
	for i, badge := range header.Badges {
		if !allRefs[badge.Ref] {
			return Snapshot{}, Issue{At: fmt.Sprintf("header.badges[%d]", i), Code: "ref_not_found", Hint: badge.Ref}
		}
		f, err := r.field("stats", badge)
		if err != nil {
			return Snapshot{}, atIssue(fmt.Sprintf("header.badges[%d]", i), err)
		}
		out.Header.Badges = append(out.Header.Badges, f)
	}
	out.Header.Points = make([]string, len(header.Points))
	if header.Tone != "" {
		out.Header.Tone = r.tone(Block{Refs: header.Refs, Tone: header.Tone})
	}
	type headerText struct {
		key, in string
		out     *string
	}
	fields := []headerText{{"title", header.Title, &out.Header.Title}, {"summary", header.Summary, &out.Header.Summary}}
	out.Header.Recommendations = slices.Clone(draft.Recommendations)
	impact, _ := redact.String(separateEvidenceRefs(draft.Impact))
	fields = append(fields, headerText{"impact", impact, &out.Header.Impact})
	for i := range out.Header.Recommendations {
		rec := &out.Header.Recommendations[i]
		rec.Text, _ = redact.String(separateEvidenceRefs(rec.Text))
		rec.Owner, _ = redact.String(rec.Owner)
		fields = append(fields, headerText{fmt.Sprintf("recommendations[%d].text", i), rec.Text, &rec.Text})
	}
	for i, point := range header.Points {
		fields = append(fields, headerText{fmt.Sprintf("points[%d]", i), point, &out.Header.Points[i]})
	}
	for _, item := range fields {
		text, values, warnings, err := r.interpolate(item.in, out.Header.Refs)
		at := "header." + item.key
		if err != nil {
			return Snapshot{}, atIssue(at, err)
		}
		*item.out = text
		out.Header.Interpolations = append(out.Header.Interpolations, locatedValues(at, values)...)
		for _, issue := range warnings {
			out.Warnings = append(out.Warnings, atIssue(at, issue).(Issue))
		}
	}
	var refs []string
	for ref := range allRefs {
		refs = append(refs, ref)
	}
	slices.Sort(refs)
	var start, end float64
	var hasPeriod bool
	for _, ref := range refs {
		s, _ := r.source(ref) // successful block resolution already checked this ref
		meta := r.sourceMeta(s)
		out.Sources = append(out.Sources, Source{
			Ref: s.Ref, Kind: s.Kind, MinRole: s.MinRole, SourceType: s.SourceType, SourceID: s.SourceID, StepID: s.StepID, OwnerID: s.OwnerID,
			Meta: meta,
		})
		a, aOK := timestamp(meta.WindowStart)
		z, zOK := timestamp(meta.WindowEnd)
		if aOK && zOK && a <= z {
			if hasPeriod {
				start, end = min(start, a), max(end, z)
			} else {
				start, end, hasPeriod = a, z, true
			}
		}
	}
	if hasPeriod {
		out.Header.Period = &Period{Start: chartTime(start), End: chartTime(end)}
	}
	wire, err := json.Marshal(out)
	if err != nil {
		return Snapshot{}, err
	}
	if len(wire) > MaxSnapshotBytes {
		return Snapshot{}, Issue{Code: "snapshot_too_large", Hint: "resolved snapshot exceeds 256 KiB"}
	}
	return out, nil
}

func (r *resolver) block(b Block, metrics *[]chartMetricGroup) (ResolvedBlock, []Issue, error) {
	out := ResolvedBlock{Type: b.Type, Key: b.Key, TitleKey: b.TitleKey, Width: b.Width, Fold: b.Fold, Cover: b.Cover, Refs: blockRefs(b), State: "ok"}
	// A trusted platform topology loader supplies the publication-time topology under topology:current.
	if b.Type == "topology" && b.Ref == "" {
		b.Ref = "topology:current"
		out.Refs = appendRef(out.Refs, b.Ref)
	}
	for _, ref := range out.Refs {
		if !validRef(ref) {
			return out, nil, Issue{At: "refs", Code: "schema_invalid", Hint: "invalid source reference"}
		}
		if _, err := r.source(ref); err != nil {
			return out, nil, err
		}
	}
	var warnings []Issue
	resolveText := func(text, at string, refs []string) (string, error) {
		resolved, values, issues, err := r.interpolate(text, refs)
		for _, issue := range issues {
			warnings = append(warnings, atIssue(at, issue).(Issue))
		}
		out.Interpolations = append(out.Interpolations, locatedValues(at, values)...)
		if err != nil {
			return "", atIssue(at, err)
		}
		return resolved, nil
	}
	var err error
	out.Title, err = resolveText(b.Title, "title", out.Refs)
	if err != nil {
		return out, nil, err
	}
	switch b.Type {
	case "stats":
		items := make([]ResolvedField, 0, len(b.Items))
		for _, item := range b.Items {
			f, err := r.field("stats", Field{Label: item.Label, LabelKey: item.LabelKey, Ref: item.Ref, Pick: item.Pick, Series: item.Series, Unit: item.Unit, Of: item.Of})
			if err != nil {
				return out, nil, err
			}
			if len(item.Compare) > 0 {
				candidates := make(map[string]ResolvedField, len(item.Compare))
				for _, kind := range kpiCompareOrder {
					if ref, ok := item.Compare[kind]; ok {
						candidate, err := r.field("stats", ref)
						if err == nil {
							candidates[kind] = candidate
						}
					}
				}
				f.setCompare(candidates)
			}
			items = append(items, f)
		}
		out.Data = map[string]any{"items": items}
		if !slices.ContainsFunc(items, func(f ResolvedField) bool { return f.State == "ok" }) {
			out.State = "missing"
		}
	case "kv":
		pairs := make([]map[string]any, 0, len(b.Pairs))
		for i, p := range b.Pairs {
			entry := map[string]any{"key": p.Key}
			if p.LabelKey != "" {
				entry = map[string]any{"label_key": p.LabelKey}
			}
			if p.Ref != "" {
				f, err := r.field("kv", Field{Ref: p.Ref, Pick: p.Pick})
				if err != nil {
					return out, nil, err
				}
				entry["field"] = f
			} else {
				entry["text"], err = resolveText(p.Text, fmt.Sprintf("pairs[%d].text", i), out.Refs)
				if err != nil {
					return out, nil, err
				}
			}
			pairs = append(pairs, entry)
		}
		out.Data = map[string]any{"pairs": pairs}
	case "comparison":
		out.Data, out.State, err = r.compare(b.Items)
	case "text":
		var body string
		body, err = resolveText(b.Body, "body", b.Refs)
		out.Data = map[string]any{"body": body}
	case "callout":
		points := make([]string, 0, len(b.Points))
		for i, p := range b.Points {
			point, err := resolveText(p, fmt.Sprintf("points[%d]", i), b.Refs)
			if err != nil {
				return out, nil, err
			}
			points = append(points, point)
		}
		out.Data = map[string]any{"points": points, "tone": r.tone(b)}
	case "evidence":
		stateCounts := map[string]int{"normal": 0, "empty": 0, "abnormal": 0, "unknown": 0}
		rows := make([]map[string]any, 0, len(b.EvidenceRows))
		type groupKey struct{ tool, state string }
		type evidenceEntry struct {
			s       Source
			state   string
			finding string
			refs    []string
		}
		entries := make([]evidenceEntry, 0, len(b.EvidenceRows))
		groups := map[groupKey]int{}
		seen := map[EvidenceRow]bool{}
		total := 0
		for _, row := range b.EvidenceRows {
			if seen[row] {
				continue
			}
			seen[row] = true
			s, _ := r.source(row.Ref)
			state := s.State
			if !oneOf(state, "ok", "normal", "empty", "abnormal", "unknown", "error") {
				state = "unknown"
			}
			out.Truncated = out.Truncated || s.Truncated || !short(s.Summary, 360)
			if state == "normal" || state == "empty" {
				key := groupKey{s.Kind, state}
				if index, ok := groups[key]; ok {
					entries[index].refs = appendRef(entries[index].refs, row.Ref)
					continue
				}
				groups[key] = len(entries)
			}
			entries = append(entries, evidenceEntry{s, state, row.Finding, []string{row.Ref}})
		}
		for i, e := range entries {
			n := len(e.refs)
			stateCounts[e.state] += n
			total += n
			entry := map[string]any{"ref": e.refs[0], "tool": e.s.Kind, "state": e.state}
			if n > 1 {
				label := "pages.evidence.group_checks"
				if oneOf(e.s.Kind, "search_traces", "query_traces") {
					label = "pages.evidence.group_windows"
				}
				entry["refs"], entry["count"] = e.refs, n
				entry["finding_key"], entry["finding_params"] = label, map[string]int{"count": n}
				rows = append(rows, entry)
				continue
			}
			finding, err := resolveText(e.finding, fmt.Sprintf("rows[%d].finding", i), e.refs)
			if err != nil {
				return out, nil, err
			}
			entry["finding"], entry["summary"] = finding, truncate(e.s.Summary, 360)
			if finding == "" && e.state != "empty" && e.state != "error" {
				r.evidenceObservation(e.s, entry)
			}
			rows = append(rows, entry)
		}
		out.Data = map[string]any{"rows": rows, "counts": stateCounts, "total": total}
	case "checklist":
		type checklistItem struct {
			Item
			LabelParams map[string]any `json:"label_params,omitempty"`
		}
		items := make([]checklistItem, 0, len(b.Items))
		for i, item := range b.Items {
			item.Text, err = resolveText(item.Text, fmt.Sprintf("items[%d].text", i), item.Refs)
			if err != nil {
				return out, nil, err
			}
			if item.Result != "unknown" && !slices.ContainsFunc(item.Refs, func(ref string) bool {
				s, _ := r.source(ref)
				return s.Observed || !oneOf(s.State, "empty", "error") && (len(s.Result) > 0 || oneOf(s.State, "ok", "normal", "abnormal"))
			}) {
				item.Result = "unknown"
			}
			resolved := checklistItem{Item: item}
			if item.LabelKey != "" {
				for _, ref := range item.Refs {
					s, _ := r.source(ref)
					if s.Kind != "report" {
						continue
					}
					data, err := r.object(s)
					if err != nil {
						return out, nil, err
					}
					resolved.LabelParams = record(record(data["system_gap_params"])[item.LabelKey])
					break
				}
			}
			items = append(items, resolved)
		}
		out.Data = map[string]any{"items": items}
	case "action_list":
		var items []map[string]any
		for i, item := range b.Items {
			item.Title, err = resolveText(item.Title, fmt.Sprintf("items[%d].title", i), item.Refs)
			if err != nil {
				return out, nil, err
			}
			entry, err := r.action(item)
			if err != nil {
				return out, nil, err
			}
			items = append(items, entry)
		}
		out.Data = map[string]any{"items": items}
	case "timeline":
		out.Data, out.Truncated, out.State, err = r.timeline(b)
	default:
		for i := range b.Verdicts {
			v := &b.Verdicts[i]
			v.Reason, err = resolveText(v.Reason, fmt.Sprintf("verdicts[%d].reason", i), v.Refs)
			if err != nil {
				return out, nil, err
			}
		}
		if !b.ChartStats {
			metrics = nil
		}
		out.Data, out.Truncated, out.State, err = r.fetch(b, metrics)
	}
	for _, ref := range out.Refs {
		out.Truncated = out.Truncated || r.sources[ref].Truncated
	}
	return out, warnings, err
}

func (r *resolver) compare(items []Item) (any, string, error) {
	result := make([]map[string]any, 0, len(items))
	state := "missing"
	for _, item := range items {
		before, err := r.field("comparison", Field{Ref: item.BeforeRef, Pick: item.Pick, Unit: item.Unit})
		if err != nil {
			return nil, "", err
		}
		after, err := r.field("comparison", Field{Ref: item.AfterRef, Pick: item.Pick, Unit: item.Unit})
		if err != nil {
			return nil, "", err
		}
		entry := map[string]any{"label": item.Label, "direction": item.Direction, "before": before, "after": after, "state": "missing"}
		if item.LabelKey != "" {
			entry["label_key"] = item.LabelKey
		}
		a, aOK := numberValue(before.Value)
		b, bOK := numberValue(after.Value)
		if aOK && bOK {
			if before.OriginalUnit != after.OriginalUnit || before.object != after.object || before.metric != after.metric {
				return nil, "", Issue{Code: "pick_incompatible", Hint: "comparison requires the same object, metric and unit"}
			}
			delta := b - a
			if !math.IsInf(delta, 0) {
				entry["delta"], entry["state"] = delta, "ok"
				state = "ok"
				if a != 0 {
					if relative := delta / math.Abs(a); !math.IsInf(relative, 0) {
						entry["change"] = relative
					}
				}
				switch {
				case delta == 0 || item.Direction == "neutral":
					entry["tone"] = "info"
				case (delta < 0) == (item.Direction == "lower_better"):
					entry["tone"] = "ok"
				default:
					entry["tone"] = "bad"
				}
			}
		}
		result = append(result, entry)
	}
	return map[string]any{"items": result}, state, nil
}

func (r *resolver) tone(b Block) string {
	tone := "info"
	for _, ref := range b.Refs {
		s, _ := r.source(ref)
		switch s.State {
		case "abnormal", "error":
			return "bad"
		case "empty":
			tone = "warn"
		case "normal":
			if tone == "info" {
				tone = "ok"
			}
		}
	}
	if tone == "info" && len(b.Refs) > 0 && b.Tone != "" {
		return b.Tone
	}
	return tone
}

func (r *resolver) action(item Item) (map[string]any, error) {
	entry := map[string]any{"kind": item.Kind, "title": item.Title, "refs": item.Refs}
	if item.Kind == "manual" {
		return entry, nil
	}
	for _, ref := range item.Refs {
		s, _ := r.source(ref)
		data, err := r.object(s)
		if err != nil {
			return nil, err
		}
		switch {
		case item.Kind == "approval" && oneOf(s.Kind, "propose_action", "approval"):
			id, ok := numberValue(data["request_id"])
			if ok && id > 0 && id == float64(int64(id)) && (item.RequestID == 0 || int64(id) == item.RequestID) {
				entry["request_id"], entry["path"] = int64(id), fmt.Sprintf("/approvals?scope=all&id=%d", int64(id))
				if status := str(data["status"]); status != "" {
					entry["status"] = status
				}
				return entry, nil
			}
		case item.Kind == "read_only" && s.Kind == "read_only_action":
			if command, ok := data["command"].(string); ok && command != "" && (item.Command == "" || item.Command == command) {
				entry["command"] = command
				return entry, nil
			}
		}
	}
	if item.Kind == "read_only" && item.Command == "" {
		// A recommendation can stay textual when there is no registered command.
		return entry, nil
	}
	return nil, Issue{Code: "pick_invalid", Hint: "action parameters have no registered source"}
}

func truncate(s string, n int) string {
	if short(s, n) {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}
