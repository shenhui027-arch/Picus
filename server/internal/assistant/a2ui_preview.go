package assistant

import (
	"encoding/json"
	"io"
	"math/bits"
	"slices"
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
	parts, pending := previewTree(prefix)
	if pending != "" && !slices.Contains(genui.ComponentNames(), pending) {
		pending = ""
	}
	if len(parts) == 0 {
		// A shape alone can reserve the right space before a query,
		// input, template or media object is safe to mount. No IDs, data,
		// URLs, tool arguments or executable controls cross this boundary.
		if pending != "" {
			frame, _ := json.Marshal(map[string]string{"pending": pending})
			return frame
		}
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
	if len(args.bound.Bindings) > 0 || len(args.rankings) > 0 || pending != "" {
		payload := map[string]any{"components": args.Components}
		if len(args.bound.Bindings) > 0 || len(args.rankings) > 0 {
			payload["presentation"] = uiPresentation{
				Version: genui.PresentationVersion, Snapshots: map[string]uiSnapshot{},
				uiBindings: uiBindings{Bindings: args.bound.Bindings, Operations: args.bound.Operations}, Rankings: args.rankings,
			}
		}
		if pending != "" {
			payload["pending"] = pending
		}
		raw, err = json.Marshal(payload)
		if err != nil || len(raw) > a2uiMaxBytes {
			return nil
		}
	}
	return raw
}

// Decode the components array with the JSON decoder, including when a token
// boundary falls inside a quoted brace, an escaped string or a nested table.
func previewTree(prefix string) ([]map[string]any, string) {
	dec := json.NewDecoder(strings.NewReader(prefix))
	dec.UseNumber()
	if tok, _ := dec.Token(); tok != json.Delim('{') {
		return nil, ""
	}
	for {
		key, _ := dec.Token()
		if key == "components" {
			break
		}
		if (key != "panel_id" && key != "data") || dec.Decode(new(json.RawMessage)) != nil {
			return nil, ""
		}
	}
	if tok, _ := dec.Token(); tok != json.Delim('[') {
		return nil, ""
	}
	nodes := map[string]map[string]any{}
	var pending string
	for dec.More() {
		// A chunk can end on the object boundary or its separator. There
		// is then no next value to decode, even on a still-open array.
		rest := strings.TrimSpace(prefix[dec.InputOffset():])
		if rest == "" || rest == "," {
			break
		}
		var c map[string]any
		err := dec.Decode(&c)
		if err != nil {
			if err != io.ErrUnexpectedEOF && err != io.EOF {
				return nil, ""
			}
			c, pending = partialRows(strings.TrimPrefix(rest, ","))
			if c == nil {
				break
			}
		}
		id, _ := c["id"].(string)
		if id == "" || nodes[id] != nil || len(nodes) >= genui.MaxComponents {
			return nil, ""
		}
		nodes[id] = c
		if err != nil {
			break
		}
	}
	// The original child order wins even when the declarations arrive out of
	// order. Network-backed content, templates and controls wait for commit,
	// while still advertising the next gated shape for tailored skeletons.
	var parts []map[string]any
	var gatedPending string
	markPending := func(name string) {
		if gatedPending == "" && name != "" {
			gatedPending = name
		}
	}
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
		if c == nil {
			return false
		}
		name, _ := c["component"].(string)
		if c["query"] != nil || c["incident"] != nil {
			markPending(name)
			return false
		}
		switch name {
		case "Column", "Row", "Grid", "Section", "List", "Card", "Summary", "Tabs", "ViewSwitch",
			"Text", "Badge", "Callout", "Stat", "KeyValue", "CompareCard", "WhatIf", "BarList", "Sparkline",
			"Chart", "Table", "CodeBlock", "Steps", "Timeline", "Diagram", "Divider", "Icon", "OpsView":
		case "Topology":
			if c["nodes"] == nil || c["edges"] == nil {
				markPending(name)
				return false
			}
		default:
			markPending(name)
			return false
		}
		for _, v := range c {
			if obj, ok := v.(map[string]any); ok && obj["@path"] != nil {
				markPending(name)
				return false
			}
		}
		// Keep parent-first order even if declarations arrived out of order.
		start := len(parts)
		parts = append(parts, c)
		ok, bad := previewChildLinks(name, c, visit)
		if bad {
			invalid = true
			return false
		}
		if !ok {
			parts = parts[:start]
			markPending(name)
			return false
		}
		return true
	}
	ready := visit("root")
	if invalid {
		return nil, ""
	}
	if !ready {
		if root := nodes["root"]; root != nil {
			pending, _ = root["component"].(string)
		}
		if pending == "" {
			pending = gatedPending
		}
		return nil, pending
	}
	if pending == "" {
		pending = gatedPending
	}
	return parts, pending
}

func previewChildLinks(name string, c map[string]any, visit func(string) bool) (bool, bool) {
	if name == "Tabs" {
		tabs, _ := c["tabs"].([]any)
		var ready []any
		for _, entry := range tabs {
			tab, _ := entry.(map[string]any)
			child, _ := tab["child"].(string)
			if child == "" || !visit(child) {
				break
			}
			ready = append(ready, entry)
		}
		if len(ready) == 0 {
			return false, false
		}
		c["tabs"] = ready
	}
	if name == "ViewSwitch" {
		options, _ := c["options"].([]any)
		var ready []any
		hasDefault := c["defaultValue"] == nil
		def, _ := c["defaultValue"].(string)
		for _, entry := range options {
			opt, _ := entry.(map[string]any)
			child, _ := opt["child"].(string)
			if child == "" || !visit(child) {
				break
			}
			if val, _ := opt["value"].(string); !hasDefault && val == def {
				hasDefault = true
			}
			ready = append(ready, entry)
		}
		if len(ready) < 2 || !hasDefault {
			return false, false
		}
		c["options"] = ready
	}
	if name == "Card" {
		child, _ := c["child"].(string)
		if !visit(child) {
			return false, false
		}
	}
	if kids, ok := c["children"].([]any); ok {
		var ready []string
		for _, k := range kids {
			child, ok := k.(string)
			if !ok {
				return false, true
			}
			// Never insert a newly checked control or live query before
			// content already on screen. Unresolved children reserve their
			// place in the reading order until they can be admitted.
			if !visit(child) {
				break
			}
			ready = append(ready, child)
		}
		if len(ready) > 0 {
			c["children"] = ready
		} else if name == "Summary" {
			delete(c, "children")
		} else {
			return false, false
		}
	} else if c["children"] != nil {
		return false, false
	}
	return true, false
}

// An open object may expose whole, independently meaningful records. Never
// repair JSON by appending delimiters: a truncated number, escaped string or
// half row must not become a measurement. Plots need their complete domain.
func partialRows(tail string) (map[string]any, string) {
	dec := json.NewDecoder(strings.NewReader(tail))
	dec.UseNumber()
	if tok, _ := dec.Token(); tok != json.Delim('{') {
		return nil, ""
	}
	c := map[string]any{}
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		if err != nil || !ok {
			break
		}
		name, _ := c["component"].(string)
		if (key == "rows" && name == "Table") ||
			(key == "items" && (name == "KeyValue" || name == "Steps" || name == "Timeline" || name == "CompareCard")) {
			if tok, _ := dec.Token(); tok != json.Delim('[') {
				break
			}
			var rows []any
			for dec.More() {
				var record any
				if dec.Decode(&record) != nil {
					break
				}
				switch record.(type) {
				case []any, map[string]any:
					rows = append(rows, record)
				default:
					return nil, ""
				}
			}
			// Bound cumulative snapshots on large answers. The complete
			// node always replaces the preview, including its last batch.
			if n := len(rows); n > 0 && c["id"] != nil {
				if n > 4 {
					rows = rows[:1<<(bits.Len(uint(n))-1)]
				}
				c[key] = rows
				return c, ""
			}
			break
		}
		var v any
		if dec.Decode(&v) != nil {
			break
		}
		c[key] = v
	}
	if name, _ := c["component"].(string); name != "" {
		return nil, name
	}
	return nil, ""
}
