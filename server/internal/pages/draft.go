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
	"unicode"
)

type Draft struct {
	PageID      int64
	TemplateKey string
	Title       string
	Conclusion  string
	Bindings    map[string]TemplateBinding
	Refs        []string
}

const GeneralAnalysisKey = "general-analysis"
const MinimalDraftExample = `{"template_key":"general-analysis","refs":["E1"]}`

var draftDiagnostic = regexp.MustCompile(`(?i)\b(?:number_unverified|number_conflict|interpolation_invalid|template_data_missing|template_fallback|text_truncated|measurement could not be matched to unique evidence|written measurement conflicts with its source|kept up to \d+ characters|has no compatible data; used general-analysis)\b`)

func DecodeDraft(raw json.RawMessage) (Draft, []Issue) {
	var input struct {
		PageID      json.RawMessage   `json:"page_id"`
		TemplateKey string            `json:"template_key"`
		Title       string            `json:"title"`
		Conclusion  string            `json:"conclusion"`
		Bindings    map[string]string `json:"bindings"`
		Refs        []string          `json:"refs"`
	}
	if len(raw) > MaxDocumentBytes {
		return Draft{}, []Issue{{At: "$", Code: "schema_invalid", Hint: "submit at most 16 KiB"}}
	}
	if trimmed := bytes.TrimSpace(raw); !json.Valid(trimmed) || trimmed[0] != '{' {
		return Draft{}, []Issue{{At: "$", Code: "schema_invalid", Hint: "submit a JSON object"}}
	}
	err := strictJSON(raw, &input)
	d := Draft{TemplateKey: cmp.Or(strings.TrimSpace(input.TemplateKey), GeneralAnalysisKey),
		Title: input.Title, Conclusion: input.Conclusion, Refs: input.Refs}
	if err != nil {
		at, hint := "$", "use page_id, template_key, bindings (slot to reference string), refs, title or conclusion"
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
	if _, ok := Template(d.TemplateKey); !ok && !IsPersonalTemplate(d.TemplateKey) {
		return d, []Issue{{At: "template_key", Code: "template_not_found", Hint: "choose a template in the tool description or use general-analysis"}}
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

func draftHeader(d Draft, t PageTemplate) (Header, []Issue, []Issue) {
	h := Header{
		Title:   strings.Join(strings.Fields(d.Title), " "),
		Summary: strings.Join(strings.Fields(d.Conclusion), " "),
	}
	var warnings []Issue
	for _, field := range []struct {
		text *string
		raw  string
		at   string
		max  int
	}{{&h.Title, d.Title, "title", headerTitleLimit}, {&h.Summary, d.Conclusion, "conclusion", headerSummaryLimit}} {
		if IsProtocolText(field.raw) || !safeMarkdown(field.raw) {
			return Header{}, nil, []Issue{{At: field.at, Code: "schema_invalid", Hint: "use one line of prose without HTML, tool calls or raw JSON"}}
		}
		if draftDiagnostic.MatchString(*field.text) {
			return Header{}, nil, []Issue{{At: field.at, Code: "schema_invalid", Hint: "describe the findings without copying publication feedback"}}
		}
		if !short(*field.text, field.max) {
			*field.text = clipDraftText(*field.text, len(string([]rune(*field.text)[:field.max])))
			warnings = append(warnings, Issue{At: field.at, Code: "text_truncated", Hint: fmt.Sprintf("kept up to %d characters", field.max)})
		}
	}
	if h.Title == "" {
		h.TitleKey = t.titleKey()
	}
	return h, warnings, nil
}

func clipDraftText(text string, cut int) string {
	for _, span := range markdownLink.FindAllStringIndex(text, -1) {
		if span[0] < cut && cut < span[1] {
			cut = span[0]
		}
	}
	for _, span := range interpolationToken.FindAllStringIndex(text, -1) {
		if span[0] < cut && cut < span[1] {
			cut = span[0]
		}
	}
	for _, span := range numberToken.FindAllStringIndex(text, -1) {
		unit := unitsAtStart.FindStringIndex(text[span[1]:])
		if unit != nil {
			span[1] += unit[1]
		}
		if span[0] < cut && cut < span[1] {
			cut = span[0]
		}
	}
	return strings.TrimSpace(text[:cut])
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
	doc, bindings, dropped, warnings, issues := expandDraft(t, d, r, conversion)
	if len(issues) == 0 && len(doc.Blocks) == 0 && !conversion && t.Key != GeneralAnalysisKey && !IsPersonalTemplate(d.TemplateKey) {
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
				if pick, ok := draftPick(t, slot, source, r, explicit); ok {
					binding.Pick = pick
				} else {
					return Document{}, nil, nil, []Issue{{At: "bindings." + name, Code: "template_slot_mismatch", Hint: slotSources(slot)}}
				}
			}
		}
		resolved[name] = binding
	}
	layout, issues := t.Bind(resolved, sources, false)
	if len(issues) > 0 {
		return Document{}, nil, nil, issues
	}
	doc := Document{Header: Header{TitleKey: t.titleKey()}}
	var dropped []string
	if t.ObservationLayout {
		doc.Blocks, dropped = artifactBlocks(t, Draft{Bindings: resolved}, resolved, r, &doc.Header)
	} else {
		labels := make(map[string]string, len(t.Slots))
		for _, slot := range t.Slots {
			labels[slot.Key] = slot.Label
		}
		for _, tb := range layout.Blocks {
			if tb.Type == "callout" {
				continue // a workflow publication has no authored conclusion
			}
			block := templateBlock(tb, resolved, r, labels, "")
			if block.Type == "" {
				continue
			}
			block.Cover = slices.Contains(layout.Cover, block.Key)
			block.ChartStats = oneOf(block.Type, "chart", "sparkline") && block.Kind == "line"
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
	return doc, resolved, dropped, nil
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
	doc := Document{Header: header}
	var dropped []string
	if t.ObservationLayout {
		doc.Blocks, dropped = artifactBlocks(t, d, bindings, r, &doc.Header)
		return doc, bindings, dropped, warnings, nil
	}
	layout, issues := t.bind(bindings, r.sources, false, true)
	if len(issues) > 0 {
		return Document{}, nil, nil, nil, issues
	}
	labels := map[string]string{}
	for _, slot := range t.Slots {
		labels[slot.Key] = slot.Label
	}
	for _, tb := range t.Blocks {
		if tb.Type == "callout" && header.Summary == "" {
			continue
		}
		i := slices.IndexFunc(layout.Blocks, func(b TemplateBlock) bool { return tb.Key == b.Key })
		if i >= 0 {
			b := templateBlock(layout.Blocks[i], bindings, r, labels, header.Summary)
			if b.Type != "" && (conversion || slices.ContainsFunc(blockRefs(b), func(ref string) bool { return artifactUsable(r, ref) })) {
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
	if evidence := chartEvidence(doc.Blocks); len(evidence) > 0 {
		doc.Blocks = append(doc.Blocks, Block{Key: "chart-evidence", Type: "evidence", TitleKey: "blocks.defaultTitle.evidence", Width: "full", EvidenceRows: evidence})
	}
	// The optional header conclusion is checked against the observations used on the page.
	if header.Summary != "" {
		doc.Header.Refs = References(doc)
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
		if conversion {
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
	}
	return bindings, nil
}

func bindUnambiguousRefs(t PageTemplate, refs []string, bindings map[string]TemplateBinding, r *resolver) {
	candidates := map[string][]TemplateBinding{}
	for _, ref := range slices.Compact(slices.Clone(refs)) {
		s := r.sources[ref]
		// The older templates name specific metrics which a query shape cannot identify.
		if s.Kind == "query_promql" {
			continue
		}
		var matches []string
		var pick string
		for _, slot := range t.Slots {
			if _, bound := bindings[slot.Key]; bound {
				continue
			}
			if candidate, ok := templatePick(slot, s, "", nil); ok {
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
	var match string
	found := false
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
		if found {
			return "", false
		}
		match, found = choice.Pick, true
	}
	return match, found
}

func templateBlock(t TemplateBlock, bindings map[string]TemplateBinding, r *resolver, labels map[string]string, summary string) Block {
	sources := r.sources
	b := Block{Type: t.Type, Key: t.Key, Kind: t.Kind, Width: t.Width, Fold: t.Fold,
		Title: t.Title, TitleKey: t.TitleKey, Unit: t.Unit, Orientation: t.Orientation, Palette: t.Palette}
	var refs []string
	for _, key := range append(slices.Clone(t.Slots), t.OptionalSlots...) {
		refs = appendRef(refs, bindings[key].Ref)
	}
	main := bindings[t.Slots[0]]
	s := sources[main.Ref]
	switch b.Type {
	case "timeline":
		b.Sources = slices.DeleteFunc(refs, func(ref string) bool { return !Registered("timeline", sources[ref].Kind, "events") })
		if len(b.Sources) == 0 {
			return Block{}
		}
	case "callout":
		b.Refs, b.TitleKey, b.Points = refs, "blocks.defaultTitle.callout", []string{summary}
	case "text":
		body := cmp.Or(summary, s.Summary)
		if IsProtocolText(body) {
			body = ""
		}
		b.Refs, b.Body = refs, SafeText(truncate(cmp.Or(body, labels[t.Slots[0]]), 200))
	case "evidence":
		for _, ref := range refs {
			b.EvidenceRows = append(b.EvidenceRows, EvidenceRow{Ref: ref})
		}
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
			labelKey := "pages.slots." + key
			if b.Type == "kv" {
				b.Pairs = append(b.Pairs, Pair{LabelKey: labelKey, Ref: binding.Ref, Pick: pick})
			} else if len(b.Items) < 4 {
				item := Item{LabelKey: labelKey, Ref: binding.Ref, Pick: pick}
				if source.Kind == "brief_activity" || source.Kind == "brief_security" {
					item.Unit = "count"
				}
				b.Items = append(b.Items, item)
			}
		}
		if b.Type == "stats" && len(b.Items) < 2 || b.Type == "kv" && len(b.Pairs) == 0 {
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
	for _, t := range pageTemplates {
		keys := make([]string, 0, len(t.Slots))
		for _, slot := range t.Slots {
			keys = append(keys, slot.Key)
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
			"page_id":  schema{"type": "integer", "minimum": 1, "description": "Existing page ID to revise in this conversation. Omit for a new page."},
			"refs":     schema{"type": "array", "maxItems": 24, "items": str},
			"bindings": schema{"type": "object", "maxProperties": 24, "additionalProperties": str},
		},
	})
	return raw
}
