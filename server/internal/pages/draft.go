package pages

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type Draft struct {
	PageID      int64                      `json:"page_id,omitempty"`
	TemplateKey string                     `json:"template_key,omitempty"`
	Bindings    map[string]TemplateBinding `json:"bindings,omitempty"`
	Document
}

func DecodeDraft(raw json.RawMessage) (Draft, []Issue) {
	var d Draft
	var input struct {
		PageID      int64                      `json:"page_id"`
		TemplateKey string                     `json:"template_key"`
		Bindings    map[string]TemplateBinding `json:"bindings"`
		Header      Header                     `json:"header"`
		Blocks      []json.RawMessage          `json:"blocks"`
	}
	if len(raw) > MaxDocumentBytes {
		return d, []Issue{{At: "$", Code: "schema_invalid", Hint: "submit at most 16 KiB"}}
	}
	if trimmed := bytes.TrimSpace(raw); !json.Valid(trimmed) || trimmed[0] != '{' {
		return d, []Issue{{At: "$", Code: "schema_invalid", Hint: "submit a JSON object"}}
	}
	if err := strictJSON(raw, &input); err != nil {
		return d, []Issue{atIssue("$", err).(Issue)}
	}
	d.PageID, d.TemplateKey, d.Bindings, d.Header = input.PageID, input.TemplateKey, input.Bindings, input.Header
	if d.PageID < 0 || len(d.Bindings) > 24 || !short(d.TemplateKey, 64) ||
		(d.TemplateKey != "" && input.Blocks != nil) || (d.TemplateKey == "" && input.Bindings != nil) {
		return d, []Issue{{At: "$", Code: "schema_invalid", Hint: "submit header and blocks, or template_key and bindings"}}
	}
	if len(input.Blocks) > 12 {
		return d, []Issue{{At: "blocks", Code: "schema_invalid", Hint: "submit at most 12 blocks"}}
	}
	var issues []Issue
	for i, rawBlock := range input.Blocks {
		var b Block
		if err := json.Unmarshal(rawBlock, &b); err != nil {
			issues = append(issues, atIssue(fmt.Sprintf("blocks[%d]", i), err).(Issue))
			if len(issues) == 5 {
				break
			}
			continue
		}
		d.Blocks = append(d.Blocks, b)
	}
	return d, issues
}

// ExpandTemplate uses the registered layout and permitted bindings. A conversion can preserve
// available blocks even when the conversation did not collect all required observations.
func ExpandTemplate(d Draft, sources map[string]Source, conversion bool) (Document, []string, []Issue) {
	t, ok := Template(d.TemplateKey)
	if !ok {
		return Document{}, nil, []Issue{{At: "template_key", Code: "template_not_found", Hint: "choose a registered page template"}}
	}
	layout, issues := t.bind(d.Bindings, sources, false, conversion)
	if len(issues) > 0 {
		return Document{}, nil, issues
	}
	doc := Document{Header: d.Header}
	doc.Header.Title = cmp.Or(doc.Header.Title, t.Title)
	labels := map[string]string{}
	for _, slot := range t.Slots {
		labels[slot.Key] = slot.Label
	}
	dropped := []string{}
	for _, tb := range t.Blocks {
		i := slices.IndexFunc(layout.Blocks, func(b TemplateBlock) bool { return tb.Key == b.Key })
		if i >= 0 {
			b := templateBlock(layout.Blocks[i], d.Bindings, sources, labels, doc.Header.Summary)
			if b.Type != "" {
				b.Cover = slices.Contains(layout.Cover, b.Key)
				doc.Blocks = append(doc.Blocks, b)
				continue
			}
		}
		dropped = append(dropped, tb.Key)
	}
	return doc, dropped, nil
}

func templateBlock(t TemplateBlock, bindings map[string]TemplateBinding, sources map[string]Source, labels map[string]string, summary string) Block {
	b := Block{Type: t.Type, Key: t.Key, Kind: t.Kind, Width: t.Width, Fold: t.Fold}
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
		b.Refs, b.Title = refs, truncate(cmp.Or(summary, labels[t.Slots[0]]), 30)
	case "text":
		b.Refs, b.Body = refs, SafeText(truncate(cmp.Or(summary, s.Summary, labels[t.Slots[0]]), 200))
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
			label := truncate(labels[key], 32)
			if b.Type == "kv" {
				b.Pairs = append(b.Pairs, Pair{Key: label, Ref: binding.Ref, Pick: pick})
			} else if len(b.Items) < 4 {
				b.Items = append(b.Items, Item{Label: label, Ref: binding.Ref, Pick: pick})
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
			columns := tableColumns[s.Kind]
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

// DraftSchema advertises the same field whitelist enforced by Document and validateBlock.
func DraftSchema() json.RawMessage {
	type schema = map[string]any
	obj := func(properties schema, required ...string) schema {
		out := schema{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) > 0 {
			out["required"] = required
		}
		return out
	}
	arr := func(items schema) schema { return schema{"type": "array", "items": items} }
	stringsOnly, integer, boolean := schema{"type": "string"}, schema{"type": "integer"}, schema{"type": "boolean"}
	selector := schema{"type": "object", "additionalProperties": stringsOnly}
	field := obj(schema{"label": stringsOnly, "ref": stringsOnly, "pick": stringsOnly, "series": selector, "unit": stringsOnly}, "ref", "pick")
	item := func(kind string) schema {
		p := schema{}
		for _, key := range strings.Fields(itemFields[kind]) {
			switch key {
			case "of":
				p[key] = field
			case "refs":
				p[key] = arr(stringsOnly)
			case "series":
				p[key] = selector
			case "request_id":
				p[key] = integer
			case "label_key":
			default:
				p[key] = stringsOnly
			}
		}
		return obj(p)
	}
	blocks := []schema{}
	for _, kind := range slices.Sorted(maps.Keys(blockFields)) {
		p := schema{"type": schema{"type": "string", "enum": []string{kind}}, "key": stringsOnly, "title": stringsOnly,
			"width": schema{"type": "string", "enum": []string{"full", "half", "two-thirds", "one-third"}}, "fold": boolean, "cover": boolean}
		required := []string{"type"}
		for _, key := range strings.Fields(blockFields[kind]) {
			switch key {
			case "refs", "sources", "points":
				p[key] = arr(stringsOnly)
			case "series":
				p[key] = arr(selector)
				if kind == "chart" {
					p[key] = schema{"type": "array", "maxItems": 1, "items": obj(schema{"by": stringsOnly}, "by")}
				}
			case "kind":
				p[key] = schema{"type": "string", "enum": []string{"line", "area", "bar", "stacked_bar", "pie", "donut", "heatmap", "gauge", "progress", "scatter", "sankey"}}
			case "orientation":
				p[key] = schema{"type": "string", "enum": []string{"horizontal", "vertical"}}
			case "threshold_ref":
				p[key] = field
			case "stack":
				p[key] = boolean
			case "limit", "depth":
				p[key] = integer
			case "items":
				p[key] = arr(item(kind))
			case "pairs":
				p[key] = arr(obj(schema{"key": stringsOnly, "text": stringsOnly, "ref": stringsOnly, "pick": stringsOnly}, "key"))
			case "rows":
				p[key] = arr(integer)
				if kind == "evidence" {
					p[key] = arr(obj(schema{"ref": stringsOnly, "finding": stringsOnly}, "ref"))
				}
			case "columns":
				p[key] = arr(obj(schema{"key": stringsOnly, "label": stringsOnly}, "key"))
			case "sort":
				p[key] = obj(schema{"key": stringsOnly, "direction": stringsOnly}, "key", "direction")
			case "verdicts":
				p[key] = arr(obj(schema{"id": stringsOnly, "status": stringsOnly, "reason": stringsOnly, "refs": arr(stringsOnly)}, "id", "status"))
			case "marks":
				p[key] = arr(obj(schema{"ref": stringsOnly, "index": integer, "label": stringsOnly}, "ref", "index"))
			case "highlight":
				p[key] = schema{"anyOf": []schema{stringsOnly, arr(stringsOnly), obj(schema{
					"ids": arr(stringsOnly), "text": stringsOnly, "start": schema{"type": []string{"integer", "string"}}, "end": schema{"type": []string{"integer", "string"}},
				})}}
			default:
				p[key] = stringsOnly
			}
		}
		if kind == "chart" {
			required = append(required, "kind", "ref", "pick")
		}
		blocks = append(blocks, obj(p, required...))
	}
	header := obj(schema{"title": stringsOnly, "summary": stringsOnly, "refs": arr(stringsOnly), "badges": arr(field)})
	templateKeys := make([]string, 0, len(pageTemplates))
	templateSlots := make([]string, 0, len(pageTemplates))
	for _, template := range pageTemplates {
		templateKeys = append(templateKeys, template.Key)
		slots := make([]string, 0, len(template.Slots))
		for _, slot := range template.Slots {
			if slot.Required {
				slots = append(slots, slot.Key)
			} else {
				slots = append(slots, slot.Key+"?")
			}
		}
		templateSlots = append(templateSlots, template.Key+": "+strings.Join(slots, ", "))
	}
	root := obj(schema{
		"page_id": integer, "header": header, "blocks": schema{"type": "array", "maxItems": 12, "items": schema{"oneOf": blocks}},
		"template_key": schema{"type": "string", "enum": templateKeys, "description": strings.Join(templateSlots, "; ")},
		"bindings":     schema{"type": "object", "additionalProperties": obj(schema{"ref": stringsOnly, "pick": stringsOnly}, "ref")},
	})
	root["oneOf"] = []schema{{"required": []string{"header", "blocks"}}, {"required": []string{"template_key", "bindings"}}}
	raw, _ := json.Marshal(root)
	return raw
}
