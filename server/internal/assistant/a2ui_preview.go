package assistant

import (
	"encoding/json"
	"io"
	"strings"

	"picus/internal/agent"
	"picus/internal/genui"
)

// A preview is disposable. Read only complete JSON objects reachable from
// root and re-run the normal display checks on that smaller tree. Never
// execute a query or publish a provisional step, action or evidence record.
func (s *showing) preview(prefix string, steps []agent.Step) json.RawMessage {
	if len(prefix) > a2uiMaxBytes || !s.mu.TryLock() {
		return nil
	}
	defer s.mu.Unlock()
	if s.shown >= a2uiMaxPerReply {
		return nil
	}
	parts := previewTree(prefix)
	if len(parts) == 0 {
		return nil
	}
	raw, err := json.Marshal(map[string]any{"components": parts})
	if err != nil {
		return nil
	}
	args, problems := bindDisplay(raw, steps)
	if len(problems) > 0 || bindServiceRankings(&args, steps) != nil {
		return nil
	}
	// bindDisplay already filled the cells from the caller's previous steps.
	// Keep their provenance without sending the source datasets themselves.
	if len(args.bound.Bindings) > 0 || len(args.rankings) > 0 {
		raw, err = json.Marshal(map[string]any{
			"components": args.Components,
			"presentation": uiPresentation{
				Version: genui.PresentationVersion, Snapshots: map[string]uiSnapshot{},
				uiBindings: uiBindings{Bindings: args.bound.Bindings}, Rankings: args.rankings,
			},
		})
		if err != nil || len(raw) > a2uiMaxBytes {
			return nil
		}
	}
	return raw
}

// Decode the components array with the JSON decoder, including when a token
// boundary falls inside a quoted brace, an escaped string or a nested table.
func previewTree(prefix string) []map[string]any {
	dec := json.NewDecoder(strings.NewReader(prefix))
	dec.UseNumber()
	if tok, _ := dec.Token(); tok != json.Delim('{') {
		return nil
	}
	for {
		key, _ := dec.Token()
		if key == "components" {
			break
		}
		if (key != "panel_id" && key != "data") || dec.Decode(new(json.RawMessage)) != nil {
			return nil
		}
	}
	if tok, _ := dec.Token(); tok != json.Delim('[') {
		return nil
	}
	nodes := map[string]map[string]any{}
	for dec.More() {
		// A chunk can end on the object boundary or its separator. There
		// is then no next value to decode, even on a still-open array.
		if rest := strings.TrimSpace(prefix[dec.InputOffset():]); rest == "" || rest == "," {
			break
		}
		var c map[string]any
		if err := dec.Decode(&c); err != nil {
			if err != io.ErrUnexpectedEOF && err != io.EOF {
				return nil
			}
			break // the unfinished tail will be retried on the next chunk
		}
		id, _ := c["id"].(string)
		if id == "" || nodes[id] != nil || len(nodes) >= genui.MaxComponents {
			return nil
		}
		nodes[id] = c
	}
	// The original child order wins even when the declarations arrive out of
	// order. Network-backed content, templates and controls wait for commit.
	var parts []map[string]any
	seen := map[string]bool{}
	invalid := false
	var visit func(string) bool
	visit = func(id string) bool {
		if seen[id] {
			invalid = true
			return false
		}
		seen[id] = true
		c := nodes[id]
		if c == nil || c["query"] != nil || c["incident"] != nil {
			return false
		}
		name, _ := c["component"].(string)
		switch name {
		case "Column", "Row", "Grid", "Section", "List", "Card", "Summary",
			"Text", "Badge", "Callout", "Stat", "KeyValue", "BarList", "Sparkline",
			"Chart", "Table", "CodeBlock", "Steps", "Timeline", "Diagram", "Divider", "Icon":
		default:
			return false
		}
		for _, v := range c {
			if obj, ok := v.(map[string]any); ok && obj["@path"] != nil {
				return false
			}
		}
		// Keep parent-first order even if declarations arrived out of order.
		start := len(parts)
		parts = append(parts, c)
		if name == "Card" {
			child, _ := c["child"].(string)
			if !visit(child) {
				parts = parts[:start]
				return false
			}
		}
		if kids, ok := c["children"].([]any); ok {
			var ready []string
			for _, k := range kids {
				child, ok := k.(string)
				if !ok {
					invalid = true
					return false
				}
				if visit(child) {
					ready = append(ready, child)
				}
			}
			if len(ready) > 0 {
				c["children"] = ready
			} else if name == "Summary" {
				delete(c, "children")
			} else {
				parts = parts[:start]
				return false
			}
		} else if c["children"] != nil {
			parts = parts[:start]
			return false
		}
		return true
	}
	if !visit("root") || invalid {
		return nil
	}
	return parts
}
