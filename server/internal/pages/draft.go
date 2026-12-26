package pages

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
)

type Draft struct {
	PageID         int64
	TemplateKey    string
	TemplatePinned bool
	Title          string
	Conclusion     string
	Points         []string
	Tone           string
	Bindings       map[string]TemplateBinding
	Refs           []string
	// Optional summary parts the publishing tool may write (报告体系重设计 §8.2).
	Impact          string
	Recommendations []Recommendation
	Takeaways       map[string]string // block key -> takeaway
}

const GeneralAnalysisKey = "general-analysis"
const MinimalDraftExample = `{"template_key":"general-analysis","refs":["E1"]}`
const (
	draftPointLimit  = 160
	draftImpactLimit = 80
	draftOwnerLimit  = 80
)

var draftDiagnostic = regexp.MustCompile(`(?i)\b(?:number_unverified|number_conflict|interpolation_invalid|template_data_missing|template_fallback|text_truncated|measurement could not be matched to unique evidence|written measurement conflicts with its source|kept up to \d+ characters|has no compatible data; used general-analysis)\b`)
var adjacentEvidenceRefs = regexp.MustCompile(`(?:\[(?:m[1-9][0-9]*:)?E[1-9][0-9]*\]){2,}`)

func separateEvidenceRefs(text string) string {
	return adjacentEvidenceRefs.ReplaceAllStringFunc(text, func(refs string) string {
		return strings.ReplaceAll(refs, "][", "], [")
	})
}

func DecodeDraft(raw json.RawMessage) (Draft, []Issue) {
	var input struct {
		PageID          json.RawMessage   `json:"page_id"`
		TemplateKey     string            `json:"template_key"`
		Title           string            `json:"title"`
		Conclusion      string            `json:"conclusion"`
		Points          []string          `json:"points"`
		Tone            string            `json:"tone"`
		Bindings        map[string]string `json:"bindings"`
		Refs            []string          `json:"refs"`
		Impact          string            `json:"impact"`
		Recommendations []Recommendation  `json:"recommendations"`
		Takeaways       map[string]string `json:"takeaways"`
	}
	if len(raw) > MaxDocumentBytes {
		return Draft{}, []Issue{{At: "$", Code: "schema_invalid", Hint: "submit at most 16 KiB"}}
	}
	if trimmed := bytes.TrimSpace(raw); !json.Valid(trimmed) || trimmed[0] != '{' {
		return Draft{}, []Issue{{At: "$", Code: "schema_invalid", Hint: "submit a JSON object"}}
	}
	err := strictJSON(raw, &input)
	d := Draft{TemplateKey: cmp.Or(strings.TrimSpace(input.TemplateKey), GeneralAnalysisKey),
		Title: input.Title, Conclusion: input.Conclusion, Points: input.Points, Tone: input.Tone, Refs: input.Refs,
		Impact: input.Impact, Recommendations: input.Recommendations, Takeaways: input.Takeaways}
	if err != nil {
		at, hint := "$", "use page_id, template_key, bindings, refs, title, conclusion, points, tone, impact, recommendations or takeaways"
		if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			at = strings.Trim(name, `"`)
			hint = "remove this field; the template defines all blocks and chart settings"
		} else if fieldErr, ok := err.(*json.UnmarshalTypeError); ok && fieldErr.Field != "" {
			at = fieldErr.Field
		}
		return d, []Issue{{At: at, Code: "schema_invalid", Hint: hint}}
	}
	if input.PageID != nil && (json.Unmarshal(input.PageID, &d.PageID) != nil || d.PageID <= 0) {
		return d, []Issue{{At: "page_id", Code: "schema_invalid", Hint: "use a positive page ID or omit it for a new page"}}
	}
	if t, ok := Template(d.TemplateKey); !(ok && t.AssistantEligible) && !IsSavedTemplate(d.TemplateKey) {
		return d, []Issue{{At: "template_key", Code: "template_not_found", Hint: "choose a conversation template in the tool description or use general-analysis"}}
	}
	if !validDraftText(d.Impact, draftImpactLimit) || len(d.Recommendations) > 8 || len(d.Takeaways) > 12 {
		return d, []Issue{{At: "impact", Code: "schema_invalid", Hint: fmt.Sprintf("use at most %d characters for impact, 8 recommendations and 12 takeaways", draftImpactLimit)}}
	}
	for i, rec := range d.Recommendations {
		_, dueError := time.Parse(time.DateOnly, rec.Due)
		if !present(rec.Text) || !validDraftText(rec.Text, headerSummaryLimit) || !validDraftText(rec.Owner, draftOwnerLimit) ||
			!oneOf(rec.Kind, "", "immediate", "follow_up", "prevent") || rec.Due != "" && dueError != nil {
			return d, []Issue{{At: fmt.Sprintf("recommendations[%d]", i), Code: "schema_invalid", Hint: "supply one line of text, an optional kind and owner, and a YYYY-MM-DD due date"}}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(d.Takeaways)) {
		if text := d.Takeaways[key]; !keyPattern.MatchString(key) || !present(text) || !validDraftText(text, headerSummaryLimit) {
			return d, []Issue{{At: "takeaways", Code: "schema_invalid", Hint: "map a block key to one line of prose up to 240 characters"}}
		}
	}
	for i, point := range d.Points {
		if !short(point, draftPointLimit) {
			return d, []Issue{{At: fmt.Sprintf("points[%d]", i), Code: "schema_invalid", Hint: fmt.Sprintf("use at most %d characters", draftPointLimit)}}
		}
	}
	if len(d.Refs)+len(input.Bindings) > 24 {
		return d, []Issue{{At: "refs", Code: "schema_invalid", Hint: "submit at most 24 references across refs and bindings"}}
	}
	for i, ref := range d.Refs {
		if !validRef(ref) {
			return d, []Issue{{At: fmt.Sprintf("refs[%d]", i), Code: "schema_invalid", Hint: "use an existing source reference such as E5 or m42:E5"}}
		}
	}
	d.Bindings = make(map[string]TemplateBinding, len(input.Bindings))
	for _, slot := range slices.Sorted(maps.Keys(input.Bindings)) {
		ref := input.Bindings[slot]
		if !validRef(ref) {
			return d, []Issue{{At: "bindings." + slot, Code: "schema_invalid", Hint: "use a source reference string such as E5 or m42:E5"}}
		}
		d.Bindings[slot] = TemplateBinding{Ref: ref}
	}
	return d, nil
}

func validDraftText(text string, limit int) bool {
	return short(text, limit) && !strings.ContainsAny(text, "\r\n") && !IsProtocolText(text) &&
		safeMarkdown(separateEvidenceRefs(text)) && !draftDiagnostic.MatchString(text)
}

func draftHeader(d Draft, t PageTemplate) (Header, []Issue, []Issue) {
	h := Header{
		Title:   strings.Join(strings.Fields(d.Title), " "),
		Summary: strings.Join(strings.Fields(d.Conclusion), " "),
		Points:  slices.Clone(d.Points),
		Tone:    d.Tone,
	}
	var warnings []Issue
	for _, field := range []struct {
		text *string
		raw  string
		at   string
		max  int
	}{{&h.Title, d.Title, "title", headerTitleLimit}, {&h.Summary, d.Conclusion, "conclusion", headerSummaryLimit}} {
		if IsProtocolText(field.raw) || !safeMarkdown(separateEvidenceRefs(field.raw)) {
			return Header{}, nil, []Issue{{At: field.at, Code: "schema_invalid", Hint: "use one line of prose without HTML, tool calls or raw JSON"}}
		}
		*field.text = separateEvidenceRefs(*field.text)
		if draftDiagnostic.MatchString(*field.text) {
			return Header{}, nil, []Issue{{At: field.at, Code: "schema_invalid", Hint: "describe the findings without copying publication feedback"}}
		}
		if !short(*field.text, field.max) {
			clipped := clipDraftText(*field.text, field.max)
			if clipped == "" {
				return Header{}, nil, []Issue{{At: field.at, Code: "schema_invalid", Hint: fmt.Sprintf("rewrite as one complete sentence up to %d characters", field.max)}}
			}
			*field.text = clipped
			warnings = append(warnings, Issue{At: field.at, Code: "text_truncated", Hint: fmt.Sprintf("shortened at a sentence boundary within %d characters", field.max)})
		}
	}
	for i, point := range d.Points {
		if draftDiagnostic.MatchString(point) {
			return Header{}, nil, []Issue{{At: fmt.Sprintf("points[%d]", i), Code: "schema_invalid", Hint: "describe the findings without copying publication feedback"}}
		}
		h.Points[i] = separateEvidenceRefs(point)
	}
	if h.Title == "" {
		def := t.defaultHeader()
		h.Title, h.TitleKey = def.Title, def.TitleKey
	}
	if len(d.Bindings) > 0 {
		normalize := func(text string) string {
			return interpolationToken.ReplaceAllStringFunc(text, func(token string) string {
				inside := strings.TrimSpace(token[2 : len(token)-2])
				slot, ok := strings.CutPrefix(inside, "ref:")
				if binding, found := d.Bindings[strings.TrimSpace(slot)]; ok && found {
					return "{{" + binding.Ref + "}}"
				}
				return token
			})
		}
		h.Title, h.Summary = normalize(h.Title), normalize(h.Summary)
		for i, point := range h.Points {
			h.Points[i] = normalize(point)
		}
	}
	return h, warnings, nil
}

var draftAbbreviation = regexp.MustCompile(`(?i)(?:\b(?:e\.g|i\.e|mr|mrs|ms|dr|vs|etc)|\b[A-Z])$`)
var draftCode = regexp.MustCompile("\x60[^`]*\x60")

func clipDraftText(text string, limit int) string {
	if short(text, limit) {
		return text
	}
	protected := markdownLink.FindAllStringIndex(text, -1)
	protected = append(protected, interpolationToken.FindAllStringIndex(text, -1)...)
	protected = append(protected, draftCode.FindAllStringIndex(text, -1)...)
	cut, seen := 0, 0
	for i, ch := range text {
		seen++
		if seen >= limit {
			break // reserve one character for the ellipsis
		}
		if !strings.ContainsRune("。！？.!?", ch) || slices.ContainsFunc(protected, func(span []int) bool {
			return span[0] <= i && i < span[1]
		}) {
			continue
		}
		end, length := i+utf8.RuneLen(ch), seen
		for end < len(text) {
			closing, size := utf8.DecodeRuneInString(text[end:])
			if !strings.ContainsRune("\"'”’」』）)]", closing) {
				break
			}
			end += size
			length++
		}
		next, _ := utf8.DecodeRuneInString(text[end:])
		if length >= limit || ch <= unicode.MaxASCII && end < len(text) && !unicode.IsSpace(next) ||
			ch == '.' && draftAbbreviation.MatchString(text[:i]) {
			continue
		}
		cut = end
	}
	if cut == 0 {
		return ""
	}
	return text[:cut] + "…"
}

// ExpandDraft assembles only blocks declared by the selected template. A model draft
// without compatible data tries the general template with the same authorized refs.
func ExpandDraft(d Draft, sources map[string]Source, conversion bool) (string, Document, []string, []Issue, []Issue) {
	key, doc, _, dropped, warnings, issues := ExpandDraftBindings(d, sources, conversion)
	return key, doc, dropped, warnings, issues
}

// ExpandDraftBindings also returns the effective slot bindings for publication deduplication.
func ExpandDraftBindings(d Draft, sources map[string]Source, conversion bool) (string, Document, map[string]TemplateBinding, []string, []Issue, []Issue) {
	t, ok := Template(d.TemplateKey)
	if !ok {
		return "", Document{}, nil, nil, nil, []Issue{{At: "template_key", Code: "template_not_found", Hint: "choose a registered page template"}}
	}
	return ExpandTemplateDraft(t, d, sources, conversion)
}

func ExpandTemplateDraft(t PageTemplate, d Draft, sources map[string]Source, conversion bool) (string, Document, map[string]TemplateBinding, []string, []Issue, []Issue) {
	r := newResolver(sources)
	if !conversion && !d.TemplatePinned && d.PageID == 0 && t.Key == GeneralAnalysisKey &&
		len(d.Bindings) == 0 && len(d.Refs) >= 2 {
		health, _ := Template("service-health")
		bindings := map[string]TemplateBinding{}
		bindArtifactRefs(health, d.Refs, bindings, r)
		errorRate, latency := bindings["error_rate"].Ref, bindings["latency"].Ref
		if errorRate != "" && latency != "" && errorRate != latency {
			t, d.Bindings = health, bindings
		}
	}
	doc, bindings, dropped, warnings, issues := expandDraft(t, d, r, conversion)
	if len(issues) == 0 && len(doc.Blocks) == 0 && !conversion && t.Key != GeneralAnalysisKey && !IsSavedTemplate(d.TemplateKey) {
		original := t.Key
		t, _ = Template(GeneralAnalysisKey)
		d.Refs = draftRefs(d)
		d.Bindings = nil
		doc, bindings, dropped, warnings, issues = expandDraft(t, d, r, false)
		warnings = append(warnings, Issue{At: "template_key", Code: "template_fallback", Hint: original + " has no compatible data; used general-analysis"})
	}
	if len(issues) == 0 && len(doc.Blocks) == 0 && !conversion {
		issues = []Issue{{At: "refs", Code: "template_data_missing", Hint: "no usable observations; answer in text and explain what data is missing"}}
	}
	if len(doc.Blocks) > 0 && IsCustomTemplate(t.Key) {
		if issue := doc.blockLimitIssue(); issue != nil {
			issues = []Issue{*issue}
		}
	}
	return t.Key, doc, bindings, dropped, warnings, issues
}

// ExpandWorkflowTemplate uses the saved choices and the same renderers as conversation pages.
// A successful upstream query can return no samples. That leaves a missing panel in the brief.
func ExpandWorkflowTemplate(t PageTemplate, bindings map[string]TemplateBinding, sources map[string]Source) (Document, map[string]TemplateBinding, []string, []Issue) {
	r := newResolver(sources)
	resolved := make(map[string]TemplateBinding, len(bindings))
	for _, name := range slices.Sorted(maps.Keys(bindings)) {
		binding := bindings[name]
		if slot, ok := templateSlot(t, name); ok {
			if source, err := r.source(binding.Ref); err == nil {
				var explicit *string
				if binding.Pick != "" {
					explicit = &binding.Pick
				}
				pick, ok := draftPick(t, slot, source, r, explicit)
				if !ok {
					// A nonempty pick means the source matched, but its observations did not.
					if !slot.Required && pick != "" && missingWorkflowObservation(r, source, pick) {
						continue
					}
					return Document{}, nil, nil, []Issue{{At: "bindings." + name, Code: "template_slot_mismatch", Hint: slotSources(slot)}}
				}
				binding.Pick = pick
			}
		}
		resolved[name] = binding
	}
	if t.Key == "monthly-ops-review" {
		// Workflows saved before the compression metric already bind the same query for incidents.
		ref := resolved["incidents"].Ref
		if source, err := r.source(ref); err == nil && source.Kind == "brief_month" {
			data, _ := r.object(source)
			for key, pick := range map[string]string{"compression": "compression_ratio", "previous_compression": "previous_compression_ratio"} {
				_, bound := resolved[key]
				if _, available := data[pick]; available && !bound {
					resolved[key] = TemplateBinding{Ref: ref, Pick: pick}
				}
			}
		}
	}
	layout, issues := t.Bind(resolved, sources, false)
	if len(issues) > 0 {
		return Document{}, nil, nil, issues
	}
	doc := Document{Header: t.defaultHeader(), Theme: t.Theme, LayoutPreset: t.LayoutPreset}
	var dropped []string
	if t.ObservationLayout {
		doc.Blocks, dropped = artifactBlocks(t, workflowObservationDraft(t, resolved, sources), resolved, r, &doc.Header)
	} else {
		for _, tb := range layout.Blocks {
			if tb.Type == "callout" {
				continue // a workflow publication has no authored conclusion
			}
			block := templateBlock(tb, resolved, r, t, "")
			if block.Type == "" || block.Type == "evidence" && len(block.EvidenceRows) == 0 {
				continue
			}
			block.Cover = slices.Contains(layout.Cover, block.Key)
			block.ChartStats = block.ChartStats || oneOf(block.Type, "chart", "sparkline") && block.Kind == "line"
			doc.Blocks = append(doc.Blocks, block)
		}
		for _, tb := range t.Blocks {
			if !slices.ContainsFunc(doc.Blocks, func(b Block) bool { return b.Key == tb.Key }) {
				dropped = append(dropped, tb.Key)
			}
		}
	}
	if len(doc.Blocks) == 0 {
		return Document{}, nil, dropped, []Issue{{At: "bindings", Code: "template_data_missing", Hint: "provide observations for at least one template panel"}}
	}
	if issue := doc.blockLimitIssue(); issue != nil {
		return Document{}, nil, dropped, []Issue{*issue}
	}
	return doc, resolved, dropped, nil
}

func missingWorkflowObservation(r *resolver, source Source, pick string) bool {
	if Registered("stats", source.Kind, pick) {
		field, err := r.field("stats", Field{Ref: source.Ref, Pick: pick})
		return err == nil && field.State == "missing"
	}
	if pick == "histogram" {
		data, err := r.object(source)
		series, ok := data["series"].([]any)
		return err == nil && (data["series"] == nil || ok && len(series) == 0)
	}
	return source.State == "empty"
}

func draftRefs(d Draft) []string {
	var refs []string
	for _, ref := range d.Refs {
		refs = appendRef(refs, ref)
	}
	for _, key := range slices.Sorted(maps.Keys(d.Bindings)) {
		refs = appendRef(refs, d.Bindings[key].Ref)
	}
	return refs
}

func expandDraft(t PageTemplate, d Draft, r *resolver, conversion bool) (Document, map[string]TemplateBinding, []string, []Issue, []Issue) {
	header, warnings, issues := draftHeader(d, t)
	if len(issues) > 0 {
		return Document{}, nil, nil, nil, issues
	}
	bindings, issues := conversationBindings(t, d, r, conversion)
	if len(issues) > 0 {
		return Document{}, nil, nil, nil, issues
	}
	doc := Document{Header: header, Theme: t.Theme, LayoutPreset: t.LayoutPreset}
	var dropped []string
	if t.ObservationLayout {
		doc.Blocks, dropped = artifactBlocks(t, d, bindings, r, &doc.Header)
		if d.Impact != "" || len(d.Recommendations) > 0 {
			doc.Header.Refs = draftRefs(d)
		}
		return doc, bindings, dropped, warnings, nil
	}
	layout, issues := t.bind(bindings, r.sources, false, true)
	if len(issues) > 0 {
		return Document{}, nil, nil, nil, issues
	}
	for _, tb := range t.Blocks {
		if tb.Type == "callout" && header.Summary == "" {
			continue
		}
		i := slices.IndexFunc(layout.Blocks, func(b TemplateBlock) bool { return tb.Key == b.Key })
		if i >= 0 {
			b := templateBlock(layout.Blocks[i], bindings, r, t, header.Summary)
			if t.Key == "service-health" && b.Key == "error_rate" && slices.ContainsFunc(doc.Blocks, func(chart Block) bool {
				return chart.Key == "signals" && slices.Contains(blockRefs(chart), b.Ref)
			}) {
				continue
			}
			if t.Key == "post-release-verify" && b.Key == "evidence" {
				slot, _ := templateSlot(t, "before")
				b.EvidenceRows = comparisonEvidence(t, slot, draftRefs(d), r)
			}
			if b.Type != "" && (b.Type != "evidence" || len(b.EvidenceRows) > 0) &&
				(conversion || slices.ContainsFunc(blockRefs(b), func(ref string) bool { return artifactUsable(r, ref) })) {
				if b.Type == "callout" {
					b.Tone = header.Tone
					b.Refs = draftRefs(d)
				}
				b.Cover = slices.Contains(layout.Cover, b.Key)
				b.ChartStats = oneOf(b.Type, "chart", "sparkline")
				if b.ChartStats {
					if _, _, state, err := r.fetch(b, nil); err != nil || state != "ok" {
						dropped = append(dropped, tb.Key)
						continue
					}
				}
				doc.Blocks = append(doc.Blocks, b)
				continue
			}
		}
		dropped = append(dropped, tb.Key)
	}
	key := "chart-evidence"
	if oneOf(t.Key, "service-health", "capacity-forecast") {
		key = "evidence"
	}
	doc.Blocks = appendChartEvidence(doc.Blocks, key)
	// The optional header conclusion is checked against the observations used on the page.
	if header.Title != "" || header.Summary != "" || len(header.Points) > 0 || d.Impact != "" || len(d.Recommendations) > 0 {
		doc.Header.Refs = draftRefs(d)
	}
	return doc, bindings, dropped, warnings, nil
}

func conversationBindings(t PageTemplate, d Draft, r *resolver, conversion bool) (map[string]TemplateBinding, []Issue) {
	bindings := make(map[string]TemplateBinding, len(d.Bindings))
	keys := map[string]bool{}
	var issues []Issue
	for _, name := range slices.Sorted(maps.Keys(d.Bindings)) {
		binding := d.Bindings[name]
		at := "bindings." + name
		s, err := r.source(binding.Ref)
		if err != nil {
			issues = append(issues, atIssue(at, err).(Issue))
			continue
		}
		slot, ok := templateSlot(t, name)
		if !ok {
			issues = append(issues, Issue{At: at, Code: "template_slot_unknown", Hint: "use a registered slot or put the reference in refs"})
			continue
		}
		if keys[slot.Key] {
			issues = append(issues, Issue{At: at, Code: "template_slot_duplicate", Hint: "use only one binding for " + slot.Key})
			continue
		}
		keys[slot.Key] = true
		var explicit *string
		if conversion && binding.Pick != "" {
			explicit = &binding.Pick
		}
		pick, ok := draftPick(t, slot, s, r, explicit)
		if !ok {
			issues = append(issues, Issue{At: at, Code: "template_slot_mismatch",
				Hint: fmt.Sprintf("expected %s; %s provides %s %s; use refs for automatic matching", slotSources(slot), binding.Ref, s.Kind, promMode(r, s, s.Ref))})
			continue
		}
		bindings[slot.Key] = TemplateBinding{Ref: s.Ref, Pick: pick}
	}
	for i, ref := range d.Refs {
		if _, err := r.source(ref); err != nil {
			issues = append(issues, atIssue(fmt.Sprintf("refs[%d]", i), err).(Issue))
		}
	}
	if len(issues) > 0 {
		return nil, issues
	}
	if t.ObservationLayout {
		bindArtifactRefs(t, d.Refs, bindings, r)
	} else {
		bindUnambiguousRefs(t, d.Refs, bindings, r)
		switch t.Key {
		case "service-health", "capacity-forecast":
			bindArtifactRefs(t, d.Refs, bindings, r)
		case "post-release-verify":
			slot, _ := templateSlot(t, "before")
			bindComparison(slot, d.Refs, bindings, r)
		}
	}
	return bindings, nil
}

func bindUnambiguousRefs(t PageTemplate, refs []string, bindings map[string]TemplateBinding, r *resolver) {
	candidates := map[string][]TemplateBinding{}
	for _, ref := range slices.Compact(slices.Clone(refs)) {
		s := r.sources[ref]
		s.Ref = ref
		var matches []string
		var pick string
		for _, slot := range t.Slots {
			if _, bound := bindings[slot.Key]; bound {
				continue
			}
			if s.Kind == "query_promql" && !matchesPromSlot(slot.Key, s, r) {
				continue
			}
			if t.Key == "service-health" && slot.Key == "latency" {
				continue // the signal chart matches ranges by observed signal and unit
			}
			if candidate, ok := draftPick(t, slot, s, r, nil); ok {
				matches, pick = append(matches, slot.Key), candidate
			}
		}
		if len(matches) == 1 {
			candidates[matches[0]] = append(candidates[matches[0]], TemplateBinding{Ref: ref, Pick: pick})
		}
	}
	for key, matches := range candidates {
		if len(matches) == 1 {
			bindings[key] = matches[0]
		}
	}
}

func matchesPromSlot(slot string, source Source, r *resolver) bool {
	data, _ := r.object(source)
	query := str(data["query"])
	identity := promChartIdentity(query)
	switch slot {
	case "error_rate":
		return identity.labelKey == "errorRate"
	case "latency":
		return oneOf(identity.labelKey, "latency", "quantileLatency")
	case "p50", "p95", "p99":
		return strings.EqualFold(identity.quantile, slot) ||
			identity.labelKey == "latency" && slices.Contains(strings.FieldsFunc(identity.metric, func(ch rune) bool { return ch == '_' || ch == ':' }), slot)
	case "distribution":
		return strings.HasSuffix(identity.metric, "_bucket") && latencyMetric(identity.metric, identity.unit)
	case "memory", "memory_limit":
		return strings.Contains(identity.metric, "_memory_") && identity.unit == "bytes" &&
			(strings.Contains(identity.metric, "_limit") == (slot == "memory_limit"))
	case "qps", "error_groups":
		expr, err := parser.ParseExpr(query)
		if err != nil {
			return false
		}
		selector := rateSelector(expr)
		if selector == nil || !requestCountMetric(selector.Name) {
			return false
		}
		if slot == "error_groups" {
			return slices.ContainsFunc(selector.LabelMatchers, func(m *labels.Matcher) bool { return failureMatcher(selector.Name, m) })
		}
		return !slices.ContainsFunc(selector.LabelMatchers, func(m *labels.Matcher) bool {
			return httpStatusLabel(m.Name)
		})
	}
	return false
}

func templateSlot(t PageTemplate, name string) (TemplateSlot, bool) {
	normalize := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == '_' || r == '-' || unicode.IsSpace(r) {
				return -1
			}
			return unicode.ToLower(r)
		}, s)
	}
	key := normalize(name)
	for _, slot := range t.Slots {
		if key == normalize(slot.Key) || slot.Label != "" && key == normalize(slot.Label) {
			return slot, true
		}
	}
	aliases := map[string]string{
		"rps": "qps", "requestrate": "qps", "errorratio": "error_rate", "errorratepercent": "error_rate",
		"latencyp50": "p50", "latencyp95": "p95", "latencyp99": "p99", "traces": "trace", "log": "logs", "logsamples": "logs",
	}
	for _, slot := range t.Slots {
		if slot.Key == aliases[key] {
			return slot, true
		}
	}
	return TemplateSlot{}, false
}

func slotSources(slot TemplateSlot) string {
	var choices []string
	for _, source := range slot.Sources {
		choices = append(choices, fmt.Sprintf("%s (pick=%q)", source.Kind, source.Pick))
	}
	return strings.Join(choices, " or ")
}

func promMode(r *resolver, source Source, ref string) string {
	if source.Kind != "query_promql" {
		return ""
	}
	source.Ref = ref
	data, _ := r.object(source)
	return str(data["mode"])
}

func templatePick(slot TemplateSlot, source Source, mode string, explicit *string) (string, bool) {
	var match SlotSource
	for _, choice := range slot.Sources {
		if choice.Kind != source.Kind && choice.Kind != "*" || explicit != nil && choice.Pick != *explicit {
			continue
		}
		if source.Kind == "query_promql" && choice.Pick != "" {
			rangePick := oneOf(choice.Pick, "series", "histogram") || strings.HasPrefix(choice.Pick, "series.")
			if rangePick && mode != "range" || !rangePick && mode != "instant" {
				continue
			}
		}
		// Older Studio evidence slots list a catch-all alongside typed picks.
		if choice.Kind == "*" && match.Kind == source.Kind {
			continue
		}
		if match.Kind == choice.Kind {
			return "", false
		}
		match = choice
	}
	return match.Pick, match.Kind != ""
}

func (t TemplateBlock) baseBlock() Block {
	b := Block{Type: t.Type, Key: t.Key, Kind: t.Kind, Width: t.Width,
		Title: t.Title, TitleKey: t.TitleKey, Orientation: t.Orientation, Palette: t.Palette}
	if b.Title != "" {
		b.TitleKey = ""
		b.Title = truncate(b.Title, blockTitleLimit(b.Type, "zh-CN"))
	} else if b.TitleKey == "" {
		b.TitleKey = "blocks.defaultTitle." + b.Type
	}
	return b
}

func templateBlock(t TemplateBlock, bindings map[string]TemplateBinding, r *resolver, tpl PageTemplate, summary string) Block {
	slots := tpl.Slots
	sources := r.sources
	b := t.baseBlock()
	b.Fold, b.Unit = t.Fold, t.Unit
	var refs []string
	for _, key := range append(slices.Clone(t.Slots), t.OptionalSlots...) {
		refs = appendRef(refs, bindings[key].Ref)
	}
	var main TemplateBinding
	if len(t.Slots) > 0 {
		main = bindings[t.Slots[0]]
	}
	s := sources[main.Ref]
	switch b.Type {
	case "timeline":
		b.Sources = slices.DeleteFunc(refs, func(ref string) bool { return !Registered("timeline", sources[ref].Kind, "events") })
		if len(b.Sources) == 0 {
			return Block{}
		}
	case "callout":
		if len(refs) == 0 {
			return Block{}
		}
		b.Refs, b.Points = refs, []string{summary}
	case "text":
		if len(t.Slots) == 0 {
			return Block{}
		}
		body := cmp.Or(summary, s.Summary)
		if IsProtocolText(body) {
			body = ""
		}
		label := t.Slots[0]
		if i := slices.IndexFunc(slots, func(s TemplateSlot) bool { return s.Key == label }); i >= 0 {
			label = cmp.Or(slots[i].Label, label)
		}
		b.Refs, b.Body = refs, SafeText(truncate(cmp.Or(body, label), 200))
	case "evidence":
		for _, ref := range refs {
			b.EvidenceRows = append(b.EvidenceRows, EvidenceRow{Ref: ref})
		}
	case "checklist":
		for _, ref := range refs {
			source := sources[ref]
			// A successful query alone says nothing about the check's outcome.
			result := "unknown"
			switch source.State {
			case "normal":
				result = "pass"
			case "abnormal":
				result = "fail"
			}
			text := strings.TrimSpace(source.Summary)
			if text == "" || IsProtocolText(text) {
				text = cmp.Or(b.Title, source.Kind)
			}
			b.Items = append(b.Items, Item{Text: prepareReportCopy(literalReportTitle(text), 60), Result: result, Refs: []string{ref}})
		}
		if len(b.Items) == 0 {
			return Block{}
		}
	case "comparison":
		if len(t.Slots) < 2 {
			return Block{}
		}
		before, after := bindings[t.Slots[0]], bindings[t.Slots[1]]
		field, ok := comparableFields(r, before, after)
		if !ok {
			return Block{}
		}
		b.Items = []Item{{LabelKey: "pages.metrics.observed", BeforeRef: before.Ref, AfterRef: after.Ref, Pick: before.Pick, Unit: field.OriginalUnit, Direction: metricPolarity(field.metric, "")}}
	case "stats", "kv":
		for _, key := range append(slices.Clone(t.Slots), t.OptionalSlots...) {
			binding := bindings[key]
			source := sources[binding.Ref]
			pick := binding.Pick
			switch pick {
			case "series":
				pick = "series.last"
			case "patterns":
				pick = "pattern_count"
			case "events":
				if source.Kind == "get_restarts" {
					pick = "count"
				}
			}
			if !Registered(b.Type, source.Kind, pick) {
				continue
			}
			if source.Kind == "query_promql" {
				if _, err := r.field(b.Type, Field{Ref: binding.Ref, Pick: pick}); err != nil {
					if issue, ok := err.(Issue); ok && issue.Code == "pick_ambiguous" {
						continue
					}
				}
			}
			label, labelKey := "", "pages.slots."+key
			if i := slices.IndexFunc(slots, func(s TemplateSlot) bool { return s.Key == key }); i >= 0 {
				slot := slots[i]
				if slot.LabelKey != "" {
					labelKey = slot.LabelKey
				} else if IsCustomTemplate(tpl.Key) && slot.Label != "" {
					// Studio slot IDs are user-defined and have no translation catalog.
					label, labelKey = truncate(slot.Label, 32), ""
				}
			}
			if b.Type == "kv" {
				b.Pairs = append(b.Pairs, Pair{Key: label, LabelKey: labelKey, Ref: binding.Ref, Pick: pick})
			} else if len(b.Items) < 4 {
				item := Item{Label: label, LabelKey: labelKey, Ref: binding.Ref, Pick: pick}
				if source.Kind == "brief_activity" || source.Kind == "brief_security" {
					item.Unit = "count"
				}
				if key == "memory" && bindings["memory_limit"].Ref != "" {
					limit := bindings["memory_limit"]
					item.Compare = map[string]Field{"threshold": {Ref: limit.Ref, Pick: limit.Pick}}
				}
				if oneOf(key, "window", "p99") && bindings["baseline"].Ref != "" {
					baseline := bindings["baseline"]
					item.Compare = map[string]Field{"baseline": {Ref: baseline.Ref, Pick: baseline.Pick}}
				}
				if source.Kind == "brief_month" {
					item.Unit = unitOf(source, pick, pick)
					item.Compare = map[string]Field{"previous": {Ref: binding.Ref, Pick: "previous_" + pick}}
				}
				b.Items = append(b.Items, item)
			}
		}
		if b.Type == "stats" && len(b.Items) < 2 || b.Type == "kv" && len(b.Pairs) == 0 {
			return Block{}
		}
	case "action_list":
		source, err := r.source(main.Ref)
		if err != nil {
			return Block{}
		}
		data, err := r.object(source)
		if err != nil {
			return Block{}
		}
		for _, action := range list(data[main.Pick]) {
			title := SafeText(truncate(str(record(action)["title"]), 24))
			if title != "" && !IsProtocolText(title) {
				b.Items = append(b.Items, Item{Kind: "manual", Title: title, Refs: refs})
			}
			if len(b.Items) == 8 {
				break
			}
		}
		if len(b.Items) == 0 {
			return Block{}
		}
	default:
		b.Ref, b.Pick = main.Ref, main.Pick
		switch b.Type {
		case "ranking":
			b.Limit = 10
		case "sparkline":
			b.Series = []map[string]string{{}}
			b.Pick = "series"
			if limit := bindings["memory_limit"]; t.Key == "memory" && limit.Ref != "" {
				b.ThresholdRef = &Field{Ref: limit.Ref, Pick: limit.Pick}
			}
		case "table":
			if main.Pick == "inspection" {
				b.Pick = "rows"
			}
			columns := t.Columns
			if len(columns) == 0 {
				columns = tableColumns[s.Kind]
			}
			for _, key := range columns[:min(6, len(columns))] {
				b.Columns = append(b.Columns, Column{Key: key})
			}
		case "chart":
			if b.Palette == "signals" || b.Palette == "capacity" {
				if chart, ok := artifactChart(b, t, bindings, r); ok {
					return chart
				}
				return Block{}
			}
			if s.Kind == "inspection_run" {
				b.Pick = "slices"
			}
		case "topology":
			var data map[string]any
			_ = json.Unmarshal(s.Result, &data)
			b.Center = cmp.Or(s.Object, str(data["center"]), str(data["object"]))
			b.Depth = 1
			if b.Center == "" {
				return Block{}
			}
		case "visual_canvas", "compare_card", "what_if":
			if s.nativeFigure == nil || s.nativeFigure.blockType != b.Type {
				return Block{}
			}
		case "scorecard", "waterfall", "log_excerpt":
		default:
			return Block{}
		}
		if !Registered(b.Type, s.Kind, b.Pick) {
			return Block{}
		}
		if b.Type == "sparkline" || b.Type == "topology" {
			b.Pick = ""
		}
	}
	return b
}

// Picks lists the registered selectors for the history context. It excludes duplicates.
func Picks(kind string) []string {
	picks := slices.Clone(scalarPicks[kind])
	for _, byKind := range blockPicks {
		picks = append(picks, byKind[kind]...)
	}
	slices.Sort(picks)
	return slices.Compact(picks)
}

// DraftTemplateCatalog is kept beside the registry so the tool exposes the actual slots.
func DraftTemplateCatalog() string {
	lines := make([]string, 0, len(pageTemplates))
	for _, t := range Templates() {
		if !t.AssistantEligible {
			continue
		}
		keys := make([]string, 0, len(t.Slots))
		for _, slot := range t.Slots {
			if slices.ContainsFunc(slot.Sources, func(s SlotSource) bool { return s.Kind != "platform" }) {
				keys = append(keys, slot.Key)
			}
		}
		lines = append(lines, t.Key+" "+cmp.Or(t.Purpose, t.Title)+" ["+strings.Join(keys, ",")+"]")
	}
	return strings.Join(lines, "\n")
}

func DraftSchema() json.RawMessage {
	type schema = map[string]any
	str := schema{"type": "string"}
	raw, _ := json.Marshal(schema{
		"type": "object", "additionalProperties": false,
		"properties": schema{
			"template_key": str, "title": str, "conclusion": str,
			"points": schema{"type": "array", "maxItems": headerPointsLimit, "items": schema{"type": "string", "maxLength": draftPointLimit}},
			"impact": schema{"type": "string", "maxLength": draftImpactLimit},
			"recommendations": schema{"type": "array", "maxItems": 8, "items": schema{
				"type": "object", "additionalProperties": false, "required": []string{"text"},
				"properties": schema{"text": schema{"type": "string", "maxLength": headerSummaryLimit},
					"kind":  schema{"type": "string", "enum": []string{"immediate", "follow_up", "prevent"}},
					"owner": schema{"type": "string", "maxLength": draftOwnerLimit}, "due": schema{"type": "string", "format": "date"}},
			}},
			"takeaways": schema{"type": "object", "maxProperties": 12, "additionalProperties": schema{"type": "string", "maxLength": headerSummaryLimit}},
			"tone":      schema{"type": "string", "enum": []string{"ok", "warn", "bad", "info"}},
			"page_id":   schema{"type": "integer", "minimum": 1, "description": "Existing page ID to revise in this conversation. Omit for a new page."},
			"refs":      schema{"type": "array", "maxItems": 24, "items": str},
			"bindings":  schema{"type": "object", "maxProperties": 24, "additionalProperties": str},
		},
	})
	return raw
}
