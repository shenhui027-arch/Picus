package assistant

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"

	"picus/internal/telemetry"
)

// Validate the original, masked UI tree, including its template expansion.
// Selecting by ID alone cannot distinguish two instances of a repeated node.
func (s uiSelection) resolve(panels []uiPanel) (json.RawMessage, error) {
	for _, p := range panels {
		if p.step.ID != s.StepID {
			continue
		}
		if _, failed := p.evidence.Failures[s.ComponentID]; failed {
			return nil, errSelectionInvalid
		}
		var raw bytes.Buffer
		if json.Compact(&raw, p.step.Arguments) != nil {
			break
		}
		var selected uiNode
		var base any
		count := 0
		args, problems := inspectUI(raw.Bytes(), true, func(id string, node uiNode, scope any) {
			if id == s.ComponentID {
				count++
				selected, base = node, scope
			}
		})
		if len(problems) != 0 || count != 1 {
			break
		}
		for i, component := range args.Components {
			var id string
			if json.Unmarshal(component["id"], &id) != nil || id != s.ComponentID {
				continue
			}
			if selected.name == "OpsView" {
				if s.Kind != "component" || s.Field != "" && s.Field != "items" {
					break
				}
				var op map[string]json.RawMessage
				var ref, kind, tool string
				binding := p.evidence.Bindings[id]
				if json.Unmarshal(p.evidence.Operations[id], &op) != nil ||
					json.Unmarshal(op["ref"], &ref) != nil || ref != selected.props["source"] || ref == "" || binding.Ref != ref ||
					json.Unmarshal(op["tool"], &tool) != nil || tool == "" || tool != binding.Tool ||
					json.Unmarshal(op["kind"], &kind) != nil || kind != selected.props["kind"] {
					break
				}
				rows := selectRows(op["items"], s.Rows)
				if len(rows) == 0 {
					break
				}
				op["items"], _ = json.Marshal(rows)
				return selectionJSON(op)
			}
			if selected.name == "Table" && (s.Kind == "table" || s.Kind == "component" && s.Field == "") {
				// A verified service ranking replaces a legacy ratio or rounded
				// cell with its displayed percentage. Preserve raw numbers elsewhere.
				for _, rank := range p.evidence.Rankings {
					if rank.TableID == id {
						component["rows"], _ = json.Marshal(p.args.Components[i]["rows"])
						break
					}
				}
				rows := selectRows(component["rows"], s.Rows)
				if len(rows) == 0 {
					break
				}
				return selectionJSON(map[string]any{"columns": selected.props["columns"], "rows": rows})
			}
			if s.Kind == "table" {
				break
			}
			// reportSnapshotMatches also checks cardinality and the last
			// sample for current-value displays using the component name.
			selected.props["component"] = selected.name
			var snap uiSnapshot
			if selected.props["query"] != nil {
				snap = p.evidence.Snapshots[id]
				if !reportSnapshotMatches(selected.props, snap) {
					break
				}
			}
			if s.Kind == "chart" {
				kind := selected.props["kind"]
				if len(snap.Items) == 0 || !(selected.name == "Sparkline" || selected.name == "Chart" && (kind == "line" || kind == "area" || kind == "heatmap")) {
					break
				}
				return selectionJSON(s.chart(selected.props, snap))
			}
			if s.Kind == "component" {
				if _, ranked := p.evidence.Rankings[id]; ranked && selected.name == "BarList" {
					// finalUIPanels already projects the verified service ranking
					// at full precision, replacing the model's rounded values.
					bar := p.args.Components[i]
					selected.props["items"], selected.props["limit"] = bar["items"], bar["limit"]
					component["items"], _ = json.Marshal(bar["items"])
					component["limit"], _ = json.Marshal(bar["limit"])
				}
				return selectionJSON(s.component(selected, component, p.args.Data, base, snap))
			}
		}
		break
	}
	return nil, errSelectionInvalid
}

// Read exact JSON numbers rather than converting table IDs and chart values
// through float64 or the console's display formatter.
func selectRows(raw json.RawMessage, indices rowIndices) []json.RawMessage {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil {
		return nil
	}
	if indices == nil {
		return rows
	}
	chosen := make([]json.RawMessage, 0, len(indices))
	seen := make(map[int]bool, len(indices))
	for _, index := range indices {
		if index < 0 || index >= len(rows) || seen[index] {
			return nil
		}
		seen[index] = true
		chosen = append(chosen, rows[index])
	}
	return chosen
}

// Only data components are eligible. Bindings are projected to the displayed
// scalar; no action, input state, child graph or backing data model is copied.
func (s uiSelection) component(node uiNode, raw map[string]json.RawMessage, root, base any, snap uiSnapshot) any {
	switch node.name {
	case "Chart", "Sparkline", "BarList", "Stat", "KeyValue", "Badge", "Topology", "Diagram", "Timeline", "IncidentCard",
		"Text", "Callout", "Summary", "Section", "Steps", "CodeBlock":
	default:
		return nil
	}
	field := s.Field
	if field == "events" && node.name == "Timeline" {
		field = "items"
	}
	if len(snap.Items) > 0 {
		raw["series"], _ = json.Marshal(snap.Items)
	}
	if field != "" && raw[field] == nil {
		return nil
	}
	out := map[string]any{"component": node.name}
	for key, value := range node.props {
		switch key {
		case "component", "children", "items", "points", "links", "nodes", "edges", "values":
			continue
		}
		if binding, ok := value.(map[string]any); ok {
			path, ok := binding["@path"].(string)
			if !ok {
				return nil
			}
			resolved, found := resolveUIPath(root, base, path)
			if !found || uiCell(key, resolved) != nil {
				return nil
			}
			out[key] = resolved
		} else {
			if node.name == "Stat" && key == "value" && uiCell(key, value) != nil {
				return nil
			}
			out[key] = raw[key]
		}
	}
	if len(snap.Items) > 0 {
		out["start_ms"], out["end_ms"] = snap.Start*1000, snap.End*1000
	}
	for _, key := range []string{"items", "points", "links", "nodes", "edges", "values", "series"} {
		if raw[key] == nil || field != "" && key != field {
			continue
		}
		indices := s.Rows
		if node.name == "BarList" {
			indices = visibleBars(node.props, snap, indices)
			if len(indices) == 0 {
				return nil
			}
		}
		if indices == nil {
			out[key] = raw[key]
		} else {
			rows := selectRows(raw[key], indices)
			if len(rows) == 0 {
				return nil
			}
			out[key] = rows
		}
	}
	return out
}

// The UI sorts bars by descending value, then applies the limit. Submitted
// indices remain relative to the original items/series, not the sorted list.
func visibleBars(props map[string]any, snap uiSnapshot, requested rowIndices) rowIndices {
	var values []float64
	if items, ok := props["items"].([]any); ok {
		for _, item := range items {
			values = append(values, item.(map[string]any)["value"].(float64))
		}
	} else {
		for _, item := range snap.Items {
			values = append(values, item.Points[len(item.Points)-1][1].(float64))
		}
	}
	indices := make(rowIndices, len(values))
	for i := range indices {
		indices[i] = i
	}
	slices.SortStableFunc(indices, func(i, j int) int { return cmp.Compare(values[j], values[i]) })
	limit, _ := props["limit"].(float64)
	indices = indices[:min(len(indices), cmp.Or(int(limit), 8))]
	if requested == nil {
		return indices
	}
	for _, index := range requested {
		if !slices.Contains(indices, index) {
			return nil
		}
	}
	return requested
}

func (s uiSelection) chart(props map[string]any, snap uiSnapshot) any {
	from, to := *s.FromMS, *s.ToMS
	var start, end, observed bool
	var series []telemetry.RangeSeries
	for _, src := range snap.Items {
		item := telemetry.RangeSeries{Labels: src.Labels, StepMS: src.StepMS}
		if src.Sampling == "irregular" {
			item.Sampling, item.StepMS = "irregular", 0
		}
		var times []float64
		for _, point := range src.Points {
			ms := int64(point[0].(float64))
			if ms < from || ms > to {
				continue
			}
			start = start || ms == from
			end = end || ms == to
			if point[1] != nil {
				observed = true
				times = append(times, float64(ms))
			}
			item.Points = append(item.Points, point)
		}
		if len(item.Points) != 0 {
			item.Coverage = telemetry.MeasureSeriesCoverage([2]float64{float64(from), float64(to)}, float64(item.StepMS), times)
			series = append(series, item)
		}
	}
	if !start || !end || !observed {
		return nil
	}
	return map[string]any{"query": snap.Query, "unit": props["unit"], "series": series}
}
