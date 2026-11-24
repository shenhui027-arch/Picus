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
	refOnly map[string]bool
}

func DecodeDraft(raw json.RawMessage) (Draft, []Issue) {
	var d Draft
	var input struct {
		PageID      int64                      `json:"page_id"`
		TemplateKey string                     `json:"template_key"`
		Bindings    map[string]json.RawMessage `json:"bindings"`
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
	d.PageID, d.TemplateKey, d.Header = input.PageID, input.TemplateKey, input.Header
	if d.PageID < 0 || len(input.Bindings) > 24 || !short(d.TemplateKey, 64) ||
		(d.TemplateKey != "" && input.Blocks != nil) || (d.TemplateKey == "" && input.Bindings != nil) {
		return d, []Issue{{At: "$", Code: "schema_invalid", Hint: "submit header and blocks, or template_key and bindings"}}
	}
	if len(input.Blocks) > 12 {
		return d, []Issue{{At: "blocks", Code: "schema_invalid", Hint: "submit at most 12 blocks"}}
	}
	if input.Bindings != nil {
		d.Bindings = make(map[string]TemplateBinding, len(input.Bindings))
		d.refOnly = make(map[string]bool, len(input.Bindings))
		for _, slot := range slices.Sorted(maps.Keys(input.Bindings)) {
			raw := bytes.TrimSpace(input.Bindings[slot])
			var binding TemplateBinding
			switch raw[0] {
			case '"':
				_ = json.Unmarshal(raw, &binding.Ref)
				d.refOnly[slot] = true
			case '{':
				if err := strictJSON(raw, &binding); err != nil {
					return d, []Issue{atIssue("bindings."+slot, err).(Issue)}
				}
			}
			if !validRef(binding.Ref) {
				return d, []Issue{{At: "bindings." + slot, Code: "schema_invalid", Hint: "use a source reference such as E5 or m42:E5"}}
			}
			d.Bindings[slot] = binding
		}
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
	if len(d.refOnly) > 0 {
		d.Bindings = maps.Clone(d.Bindings)
		for _, slot := range t.Slots {
			if d.refOnly[slot.Key] {
				binding := d.Bindings[slot.Key]
				binding.Pick = templatePick(slot, sources[binding.Ref])
				d.Bindings[slot.Key] = binding
			}
		}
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

func templatePick(slot TemplateSlot, source Source) string {
	var picks []string
	for _, choice := range slot.Sources {
		if choice.Kind == source.Kind {
			picks = append(picks, choice.Pick)
		}
	}
	if len(picks) == 1 {
		return picks[0]
	}
	if len(picks) > 1 && source.Kind == "query_promql" {
		var query struct{ Mode string }
		_ = json.Unmarshal(source.Result, &query)
		for _, pick := range picks {
			if query.Mode == "range" && strings.HasPrefix(pick, "series.") || query.Mode == "instant" && pick == "value" {
				return pick
			}
		}
	}
	return ""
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

// DraftSchema is the compact model-facing shape. DecodeDraft also accepts older drafts.
func DraftSchema() json.RawMessage {
	type schema = map[string]any
	obj := func(properties schema, required ...string) schema {
		out := schema{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) > 0 {
			out["required"] = required
		}
		return out
	}
	str := schema{"type": "string"}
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
	block := obj(schema{
		"type":  schema{"type": "string", "enum": []string{"text", "chart"}},
		"title": str, "body": str, "refs": schema{"type": "array", "items": str},
		"kind": schema{"type": "string", "description": "图形，如 line、bar、area"},
		"ref":  str, "pick": str,
	}, "type")
	root := obj(schema{
		"template_key": schema{"type": "string", "enum": templateKeys, "description": "槽位（? 为选填）：" + strings.Join(templateSlots, "; ")},
		"bindings":     schema{"type": "object", "additionalProperties": str, "description": "槽名到引用号，例如 {\"memory\":\"m2:E17\"}"},
		"page_id":      schema{"type": "integer"},
		"header":       obj(schema{"title": str, "summary": str}),
		"blocks":       schema{"type": "array", "maxItems": 12, "items": block},
	})
	raw, _ := json.Marshal(root)
	return raw
}
