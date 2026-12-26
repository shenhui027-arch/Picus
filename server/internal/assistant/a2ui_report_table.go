package assistant

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/genui"
	"picus/internal/pages"
)

// Freeze display values, never a JSON selector. Opaque positional keys prevent
// duplicate or model-supplied labels from being read as report field names.
func (p uiPanel) frozenTable(c map[string]any, meta *pages.SourceMeta) (map[string]any, []pages.Column, map[string]any) {
	var labels []string
	var rows [][]any
	var partial bool
	figure := map[string]any{"component": c["component"]}
	switch c["component"] {
	case "Table":
		figure = nil
		cols, _ := c["columns"].([]any)
		for _, v := range cols {
			label, _ := v.(string)
			labels = append(labels, label)
		}
		values, _ := c["rows"].([]any)
		for _, v := range values {
			cells, _ := v.([]any)
			rows = append(rows, cells)
		}
	case "OpsView":
		id, _ := c["id"].(string)
		binding := p.evidence.Bindings[id]
		var op genui.Operation
		decoder := json.NewDecoder(bytes.NewReader(p.evidence.Operations[id]))
		decoder.UseNumber()
		if decoder.Decode(&op) != nil || op.Kind != c["kind"] || op.Ref != c["source"] || op.Ref == "" || binding.Ref != op.Ref || binding.Tool != op.Tool {
			return nil, nil, nil
		}
		op, ok := genui.ReprojectOperation(op)
		if !ok {
			return nil, nil, nil
		}
		// A report never opens the live trace. Keep the public evidence number
		// and its captured time, without the tool's private lookup parameter.
		op.TraceID = ""
		figure["operation"] = op
		meta.CapturedAt = op.Captured.UTC().Format(time.RFC3339Nano)
		if op.Unit != "" {
			meta.Title = strings.TrimSpace(meta.Title + " (" + op.Unit + ")")
		}
		partial = op.Partial
		labels, rows = operationTable(op)
	case "Topology", "Diagram":
		labels = []string{"type", "id", "label", "from", "to", "details"}
		nodes, _ := c["nodes"].([]any)
		edges, _ := c["edges"].([]any)
		if len(nodes) > 0 {
			// Inspect already checked every node, edge, endpoint and optional field.
			figure["nodes"], figure["edges"] = nodes, edges
			if direction, ok := c["direction"].(string); ok {
				figure["direction"] = direction
			}
			rows = diagramTable(nodes, edges)
		}
	case "Stat":
		labels = []string{"label", "value", "unit", "tone"}
		if uiCell("value", c["value"]) != nil {
			return nil, nil, nil
		}
		rows = append(rows, []any{c["label"], c["value"], c["unit"], c["tone"]})
	case "CompareCard":
		labels, rows = compareCardTable(c)
		if len(rows) == 0 {
			return nil, nil, nil
		}
	case "WhatIf":
		labels, rows = whatIfTable(c)
		if len(rows) == 0 {
			return nil, nil, nil
		}
	case "VisualCanvas":
		labels, rows = visualCanvasTable(c, figure)
		if len(rows) == 0 {
			return nil, nil, nil
		}
	default:
		switch c["component"] {
		case "Timeline":
			labels = []string{"time", "title", "detail", "tone"}
		case "Steps":
			labels = []string{"state", "title", "detail"}
		case "KeyValue":
			labels = []string{"label", "value"}
		default:
			return nil, nil, nil
		}
		items, _ := c["items"].([]any)
		if len(items) == 0 {
			return nil, nil, nil
		}
		for _, v := range items {
			m, _ := v.(map[string]any)
			var row []any
			for _, k := range labels {
				row = append(row, m[k])
			}
			rows = append(rows, row)
		}
	}
	if len(labels) == 0 || len(labels) > 6 {
		return nil, nil, nil
	}
	columns := make([]pages.Column, len(labels))
	for i, label := range labels {
		clean := literalPageText(label, 32)
		if clean == "" {
			return nil, nil, nil
		}
		columns[i] = pages.Column{Key: fmt.Sprintf("c%d", i+1), Label: clean}
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if len(row) != len(columns) {
			return nil, nil, nil
		}
		item := make(map[string]any, len(row))
		for j, v := range row {
			item[columns[j].Key] = v
		}
		items = append(items, item)
	}
	meta.Samples = len(rows)
	return map[string]any{"kind": "table", "rows": items, "partial": partial}, columns, figure
}

func compareCardTable(c map[string]any) ([]string, [][]any) {
	items, _ := c["items"].([]any)
	if len(items) == 0 {
		return nil, nil
	}
	leftLabel, _ := c["leftLabel"].(string)
	rightLabel, _ := c["rightLabel"].(string)
	hasDelta := false
	for _, v := range items {
		m, _ := v.(map[string]any)
		if d, _ := m["delta"].(string); strings.TrimSpace(d) != "" {
			hasDelta = true
			break
		}
	}
	labels := []string{"metric", leftLabel, rightLabel}
	if hasDelta {
		labels = append(labels, "delta")
	}
	rows := make([][]any, 0, len(items))
	for _, v := range items {
		m, _ := v.(map[string]any)
		if m == nil || uiCell("left", m["left"]) != nil || uiCell("right", m["right"]) != nil {
			return nil, nil
		}
		unit, _ := m["unit"].(string)
		unit = strings.TrimSpace(unit)
		row := []any{m["label"], compareCardCell(m["left"], unit), compareCardCell(m["right"], unit)}
		if hasDelta {
			if d, _ := m["delta"].(string); strings.TrimSpace(d) != "" {
				row = append(row, strings.TrimSpace(d))
			} else {
				row = append(row, nil)
			}
		}
		rows = append(rows, row)
	}
	return labels, rows
}

func visualCanvasTable(c, figure map[string]any) ([]string, [][]any) {
	title := strings.TrimSpace(stringField(c["title"]))
	html, _ := c["html"].(string)
	if title == "" || strings.TrimSpace(html) == "" {
		return nil, nil
	}
	figure["title"] = title
	figure["html"] = html
	rows := [][]any{{"title", title}}
	if subtitle := strings.TrimSpace(stringField(c["subtitle"])); subtitle != "" {
		figure["subtitle"] = subtitle
		rows = append(rows, []any{"subtitle", subtitle})
	}
	if caption := strings.TrimSpace(stringField(c["caption"])); caption != "" {
		figure["caption"] = caption
		rows = append(rows, []any{"caption", caption})
	}
	if css, ok := c["css"].(string); ok && strings.TrimSpace(css) != "" {
		figure["css"] = css
	}
	if script, ok := c["script"].(string); ok && strings.TrimSpace(script) != "" {
		figure["script"] = script
	}
	if height, ok := c["height"].(float64); ok && isFiniteNumber(height) && height >= 120 && height <= 640 && height == math.Trunc(height) {
		figure["height"] = int(height)
	}
	return []string{"field", "value"}, rows
}

func frozenCompareCardBlock(c map[string]any) (map[string]any, int) {
	labels, rawRows := compareCardTable(c)
	if len(labels) == 0 || len(rawRows) == 0 {
		return nil, 0
	}
	cols := make([]pages.Column, len(labels))
	for i, label := range labels {
		clean := literalPageText(label, 32)
		if clean == "" {
			return nil, 0
		}
		cols[i] = pages.Column{Key: fmt.Sprintf("c%d", i+1), Label: clean}
	}
	tableRows := make([]map[string]any, 0, len(rawRows))
	for _, r := range rawRows {
		row := make(map[string]any, len(cols))
		for j, v := range r {
			row[cols[j].Key] = v
		}
		tableRows = append(tableRows, row)
	}
	rawItems, _ := c["items"].([]any)
	items := make([]map[string]any, 0, len(rawItems))
	for _, v := range rawItems {
		m, _ := v.(map[string]any)
		if m == nil {
			continue
		}
		unit := strings.TrimSpace(stringField(m["unit"]))
		item := map[string]any{
			"label":         stringField(m["label"]),
			"left":          m["left"],
			"right":         m["right"],
			"left_display":  compareCardCell(m["left"], unit),
			"right_display": compareCardCell(m["right"], unit),
		}
		if unit != "" {
			item["unit"] = unit
		}
		if d := strings.TrimSpace(stringField(m["delta"])); d != "" {
			item["delta"] = d
		}
		if tone := strings.TrimSpace(stringField(m["tone"])); tone != "" {
			item["tone"] = tone
		}
		items = append(items, item)
	}
	out := map[string]any{
		"kind":        "compare_card",
		"left_label":  strings.TrimSpace(stringField(c["leftLabel"])),
		"right_label": strings.TrimSpace(stringField(c["rightLabel"])),
		"items":       items,
		"columns":     cols,
		"rows":        tableRows,
		"total":       len(tableRows),
		"figure":      map[string]any{"component": "CompareCard"},
	}
	if title := strings.TrimSpace(stringField(c["title"])); title != "" {
		out["title"] = title
	}
	if subtitle := strings.TrimSpace(stringField(c["subtitle"])); subtitle != "" {
		out["subtitle"] = subtitle
	}
	if summary := strings.TrimSpace(stringField(c["summary"])); summary != "" {
		out["summary"] = summary
	}
	return out, len(tableRows)
}

func frozenVisualCanvasBlock(c map[string]any, binding map[string]any) (map[string]any, int) {
	figure := map[string]any{"component": "VisualCanvas"}
	labels, rawRows := visualCanvasTable(c, figure)
	if len(labels) == 0 || len(rawRows) == 0 {
		return nil, 0
	}
	comp := map[string]any{
		"id": "root", "component": "VisualCanvas",
		"title": figure["title"], "html": figure["html"],
	}
	for _, k := range []string{"subtitle", "caption", "css", "script", "height"} {
		if v, ok := figure[k]; ok {
			comp[k] = v
		}
	}
	wire, err := json.Marshal(map[string]any{"components": []any{comp}})
	if err != nil {
		return nil, 0
	}
	if _, problems := genui.Inspect(wire, nil); len(problems) != 0 {
		return nil, 0
	}

	cols := []pages.Column{{Key: "c1", Label: "field"}, {Key: "c2", Label: "value"}}
	tableRows := make([]map[string]any, 0, len(rawRows))
	notes := make([]map[string]any, 0, len(rawRows))
	for _, r := range rawRows {
		tableRows = append(tableRows, map[string]any{"c1": r[0], "c2": r[1]})
		notes = append(notes, map[string]any{"field": r[0], "value": r[1]})
	}
	out := map[string]any{
		"kind":          "visual_canvas",
		"title":         figure["title"],
		"html":          figure["html"],
		"summary_notes": notes,
		"columns":       cols,
		"rows":          tableRows,
		"total":         len(tableRows),
		"figure":        figure,
	}
	for _, k := range []string{"subtitle", "caption", "css", "script", "height"} {
		if v, ok := figure[k]; ok {
			out[k] = v
		}
	}
	trimmedHTML := strings.TrimSpace(stringField(figure["html"]))
	if strings.HasPrefix(strings.ToLower(trimmedHTML), "<svg") && strings.HasSuffix(strings.ToLower(trimmedHTML), "</svg>") {
		out["svg"] = trimmedHTML
	}
	if ar := strings.TrimSpace(stringField(c["aspect_ratio"])); ar != "" {
		out["aspect_ratio"] = ar
		figure["aspect_ratio"] = ar
	} else {
		out["aspect_ratio"] = "auto"
	}
	if len(binding) > 0 {
		clean := map[string]any{}
		for _, key := range []string{"ref", "tool", "metric", "captured_at", "window_start", "window_end"} {
			if s := strings.TrimSpace(stringField(binding[key])); s != "" {
				clean[key] = s
			}
		}
		if len(clean) > 0 {
			out["data_binding"] = clean
		}
	}
	return out, len(tableRows)
}

func compareCardCell(value any, unit string) any {
	if value == nil || unit == "" {
		return value
	}
	var raw string
	switch x := value.(type) {
	case string:
		raw = strings.TrimSpace(x)
		if raw == "" {
			return value
		}
	case float64:
		raw = strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		raw = x.String()
	default:
		return value
	}
	if strings.HasSuffix(raw, unit) {
		return raw
	}
	if unit == "%" {
		return raw + unit
	}
	return raw + " " + unit
}

// The same ordering is used by the graph, exact report selections and all table exports.
func diagramTable(nodes, edges []any) [][]any {
	rows := make([][]any, 0, len(nodes)+len(edges))
	names := make(map[string]string, len(nodes))
	details := func(row map[string]any, keys ...string) string {
		var fields []string
		for _, key := range keys {
			if value, ok := row[key]; ok {
				fields = append(fields, fmt.Sprintf("%s=%v", key, value))
			}
		}
		return strings.Join(fields, " · ")
	}
	for _, v := range nodes {
		n := v.(map[string]any)
		names[n["id"].(string)] = n["label"].(string)
		rows = append(rows, []any{"node", n["id"], n["label"], nil, nil, details(n, "kind", "sub", "group", "status")})
	}
	for _, v := range edges {
		e := v.(map[string]any)
		path := names[e["from"].(string)] + " → " + names[e["to"].(string)]
		if info := details(e, "dashed", "status"); info != "" {
			path += " · " + info
		}
		rows = append(rows, []any{"edge", nil, e["label"], e["from"], e["to"], path})
	}
	return rows
}

// Preserve operational identity first. Wide records retain their remaining
// fields together in the final column. The report renderer flags clipped data.
func operationTable(op genui.Operation) ([]string, [][]any) {
	fields := map[string]bool{}
	for _, row := range op.Items {
		for k := range row {
			fields[k] = true
		}
	}
	var keys []string
	for _, k := range strings.Fields("time at started_at type level service_label service operation duration_ms status line labels name object from to relation state metric value min avg max") {
		if fields[k] {
			keys = append(keys, k)
			delete(fields, k)
		}
	}
	keys = append(keys, slices.Sorted(maps.Keys(fields))...)
	labels := keys
	if len(keys) > 6 {
		labels = append(slices.Clone(keys[:5]), "details")
	}
	var rows [][]any
	for _, item := range op.Items {
		row := make([]any, len(labels))
		var details []string
		for i, k := range keys {
			v, ok := item[k]
			if !ok {
				continue
			}
			switch x := v.(type) {
			case nil, string, bool, float64:
			case json.Number:
				if n, err := x.Float64(); err != nil || math.Abs(n) >= 1<<53 {
					v = x.String()
				}
			default:
				b, _ := json.Marshal(x)
				v = string(b)
			}
			if len(keys) > 6 && i >= 5 {
				details = append(details, fmt.Sprintf("%s=%v", k, v))
			} else {
				row[i] = v
			}
		}
		if len(details) > 0 {
			row[5] = strings.Join(details, " · ")
		}
		rows = append(rows, row)
	}
	return labels, rows
}
