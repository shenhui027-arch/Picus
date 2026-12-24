package pages

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"picus/internal/genui"
)

// Both projections must verify the same archived figure against its visible
// cells. Only a downloadable file needs the additional export redactions.
type tableProjection struct {
	*exportProjection
	interactive bool
}

func (p *exportProjection) table(src map[string]any) map[string]any {
	return tableProjection{exportProjection: p}.project(src)
}

func visibleTableData(data any) map[string]any {
	var src map[string]any
	if !exportDecode(data, &src) || src == nil {
		return nil
	}
	p := newExportProjection(nil)
	return tableProjection{exportProjection: &p, interactive: true}.project(src)
}

func (p tableProjection) project(src map[string]any) map[string]any {
	dst := p.fields(src, "total")
	var keys, labels, nameKeys, valueKeys []string
	columns := make([]any, 0, len(list(src["columns"])))
	for _, raw := range list(src["columns"]) {
		column := record(raw)
		key, label := str(column["key"]), str(column["label"])
		if !keyPattern.MatchString(key) || slices.Contains(keys, key) || oneOf(key, "__proto__", "constructor", "prototype") ||
			!p.interactive && (isPrivateExportField(key) || isPrivateExportField(label)) {
			p.truncated = true
			continue
		}
		columnLabel := label
		if !p.interactive {
			columnLabel = p.text(label)
			// Old reports use named keys, frozen tables use c1, c2… with labels.
			k, l := strings.ToLower(key), strings.ToLower(strings.TrimSpace(label))
			if oneOf(k, "key", "name", "label") || oneOf(l, "key", "name", "label", "名称", "名稱", "键", "鍵", "标签", "標籤") {
				nameKeys = append(nameKeys, key)
			}
			if k == "value" || oneOf(l, "value", "值", "数值", "數值") {
				valueKeys = append(valueKeys, key)
			}
		}
		columns = append(columns, Column{Key: key, Label: columnLabel})
		keys, labels = append(keys, key), append(labels, label)
	}
	if p.interactive && len(keys) == 0 {
		return nil
	}
	dst["columns"] = columns
	figure := record(src["figure"])
	fields := strings.Join(keys, " ")
	maskedPair := false
	rows := make([]any, 0, len(list(src["rows"])))
	for _, item := range list(src["rows"]) {
		row := record(item)
		if p.interactive {
			view := make(map[string]any, len(keys))
			for i, key := range keys {
				// Do not copy arbitrary subtrees, even below a declared column.
				// Rebuild packed figure details only after verifying each field.
				if figure != nil && labels[i] == "details" {
					view[key] = nil
					continue
				}
				switch v := row[key].(type) {
				case string, bool, json.Number:
					view[key] = v
				default:
					view[key] = nil
				}
			}
			rows = append(rows, view)
			continue
		}
		view := p.fields(row, fields)
		for i, key := range keys {
			// Historical Ops tables can outlive their figure. Never fall
			// back to packed tool details if the richer projection fails.
			if oneOf(labels[i], "line", "trace_id", "span_id", "parent_id", "object_key", "labels", "attributes", "details") {
				view[key] = nil
			}
			if _, ok := view[key]; !ok && row[key] != nil {
				p.truncated = true
			}
		}
		if len(valueKeys) > 0 && slices.ContainsFunc(nameKeys, func(key string) bool {
			return isPrivateExportField(str(row[key]))
		}) {
			for _, key := range valueKeys {
				view[key] = nil
			}
			maskedPair, p.truncated = true, true
		}
		rows = append(rows, view)
	}
	dst["rows"] = rows
	complete := !maskedPair && len(keys) > 0 && len(keys) == len(list(src["columns"])) && len(rows) > 0
	if total, ok := src["total"].(json.Number); ok {
		count, err := total.Int64()
		complete = complete && err == nil && count == int64(len(rows))
		if p.interactive && (err != nil || count < 0) {
			delete(dst, "total")
		}
		if count > int64(len(rows)) {
			p.truncated = true
		}
	} else if p.interactive && src["total"] != nil {
		delete(dst, "total")
		complete = false
	}
	if figure != nil {
		for i, k := range keys {
			complete = complete && k == fmt.Sprintf("c%d", i+1)
		}
		if complete {
			if display := p.figure(figure, labels, rows, list(src["rows"])); display != nil {
				dst["figure"] = display
				return dst
			}
		}
		p.truncated = true
	}
	if len(keys) == 0 && len(rows) > 0 {
		p.truncated = true
	}
	return dst
}

func (p tableProjection) figure(raw map[string]any, labels []string, rows, originals []any) map[string]any {
	component := str(raw["component"])
	dst := map[string]any{"component": component}
	switch component {
	case "Steps", "Timeline", "KeyValue", "Stat":
		schema := map[string][]string{
			"Steps": {"state", "title", "detail"}, "Timeline": {"time", "title", "detail", "tone"},
			"KeyValue": {"label", "value"}, "Stat": {"label", "value", "unit", "tone"},
		}
		if !slices.Equal(labels, schema[component]) || component == "Stat" && len(rows) != 1 {
			return nil
		}
		return dst
	case "CompareCard":
		if len(labels) < 3 || len(labels) > 4 || labels[0] != "metric" || (len(labels) == 4 && labels[3] != "delta") {
			return nil
		}
		return dst
	case "WhatIf":
		if !slices.Equal(labels, []string{"item", "kind", "value", "detail"}) {
			return nil
		}
		return dst
	case "VisualCanvas":
		return p.visualCanvasFigure(raw, labels, rows, originals)
	case "Diagram", "Topology":
		if !slices.Equal(labels, []string{"type", "id", "label", "from", "to", "details"}) {
			return nil
		}
		if direction := str(raw["direction"]); oneOf(direction, "LR", "TB") {
			dst["direction"] = direction
		}
		p.rows(dst, raw, "nodes", "id label kind group status sub", nil)
		p.rows(dst, raw, "edges", "from to label dashed status", nil)
		nodes, edges := list(dst["nodes"]), list(dst["edges"])
		if len(nodes) == 0 || len(nodes)+len(edges) != len(rows) {
			return nil
		}
		names := map[string]string{}
		for i, value := range nodes {
			node, row := record(value), record(rows[i])
			id := str(node["id"])
			if row["c1"] != "node" || id == "" || names[id] != "" || id != row["c2"] || str(node["label"]) == "" || node["label"] != row["c3"] ||
				!p.graphDetails(row, record(originals[i]), node, "", "kind sub group status") {
				return nil
			}
			names[id] = str(node["label"])
		}
		for i, value := range edges {
			edge, row := record(value), record(rows[len(nodes)+i])
			from, to := names[str(edge["from"])], names[str(edge["to"])]
			if row["c1"] != "edge" || edge["from"] != row["c4"] || edge["to"] != row["c5"] || str(edge["label"]) != str(row["c3"]) ||
				from == "" || to == "" || !p.graphDetails(row, record(originals[len(nodes)+i]), edge, from+" → "+to, "dashed status") {
				return nil
			}
		}
	case "OpsView":
		var saved genui.Operation
		if !exportDecode(raw["operation"], &saved) {
			return nil
		}
		op, ok := genui.ReprojectOperation(saved)
		if !ok || len(op.Items) != len(rows) || !validRef(op.Ref) {
			return nil
		}
		op.TraceID, op.Unit = "", p.text(op.Unit)
		for i, item := range op.Items {
			op.Items[i] = p.operationItem(item, labels, record(rows[i]), record(originals[i]))
			if len(op.Items[i]) == 0 {
				return nil
			}
		}
		dst["operation"] = op
	default:
		return nil
	}
	return dst
}

func (p tableProjection) visualCanvasFigure(raw map[string]any, labels []string, rows, originals []any) map[string]any {
	if !slices.Equal(labels, []string{"field", "value"}) {
		return nil
	}
	for _, k := range []string{"title", "subtitle", "caption", "html", "css", "script"} {
		if v, exists := raw[k]; exists && v != nil {
			if _, ok := v.(string); !ok {
				return nil
			}
		}
	}
	title := strings.TrimSpace(str(raw["title"]))
	html := str(raw["html"])
	if title == "" || strings.TrimSpace(html) == "" {
		return nil
	}
	subtitle := strings.TrimSpace(str(raw["subtitle"]))
	caption := strings.TrimSpace(str(raw["caption"]))
	expected := [][2]string{{"title", title}}
	if subtitle != "" {
		expected = append(expected, [2]string{"subtitle", subtitle})
	}
	if caption != "" {
		expected = append(expected, [2]string{"caption", caption})
	}
	if len(rows) != len(expected) || len(originals) != len(expected) {
		return nil
	}
	for i, pair := range expected {
		orig, row := record(originals[i]), record(rows[i])
		if str(orig["c1"]) != pair[0] || str(orig["c2"]) != pair[1] || row["c1"] != pair[0] || row["c2"] == nil {
			return nil
		}
	}
	comp := map[string]any{"id": "root", "component": "VisualCanvas", "title": title, "html": html}
	if subtitle != "" {
		comp["subtitle"] = subtitle
	}
	if caption != "" {
		comp["caption"] = caption
	}
	css := str(raw["css"])
	if strings.TrimSpace(css) != "" {
		comp["css"] = css
	}
	script := str(raw["script"])
	if strings.TrimSpace(script) != "" {
		comp["script"] = script
	}
	var height int
	if rawHeight, exists := raw["height"]; exists && rawHeight != nil {
		var h float64
		switch v := rawHeight.(type) {
		case json.Number:
			n, err := v.Float64()
			if err != nil {
				return nil
			}
			h = n
		case float64:
			h = v
		default:
			return nil
		}
		if math.IsNaN(h) || math.IsInf(h, 0) || h < 120 || h > 640 || h != math.Trunc(h) {
			return nil
		}
		height = int(h)
		comp["height"] = height
	}
	wire, err := json.Marshal(map[string]any{"components": []any{comp}})
	if err != nil {
		return nil
	}
	if _, problems := genui.Inspect(wire, nil); len(problems) != 0 {
		return nil
	}
	dst := map[string]any{"component": "VisualCanvas"}
	if !p.interactive {
		// Downloadable exports (HTML/PDF/DOCX/PPTX) stay script-free and render the verified summary table.
		return dst
	}
	dst["title"] = title
	dst["html"] = html
	if subtitle != "" {
		dst["subtitle"] = subtitle
	}
	if caption != "" {
		dst["caption"] = caption
	}
	if strings.TrimSpace(css) != "" {
		dst["css"] = css
	}
	if strings.TrimSpace(script) != "" {
		dst["script"] = script
	}
	if height > 0 {
		dst["height"] = height
	}
	return dst
}

func (p *exportProjection) graphDetails(row, original, item map[string]any, path, keys string) bool {
	details := strings.Split(p.text(str(original["c6"])), " · ")
	var visible []string
	if path != "" {
		visible = append(visible, path)
	}
	for _, key := range strings.Fields(keys) {
		if value, ok := item[key]; ok {
			part := key + "=" + exportCell(value)
			if !slices.Contains(details, part) {
				return false
			}
			visible = append(visible, part)
		}
	}
	row["c6"] = strings.Join(visible, " · ")
	return true
}

func (p *exportProjection) staticOperationFields(item map[string]any) map[string]any {
	view := p.fields(item, "time at started_at created_at ended_at finished_at type level service_label service operation duration_ms offset_ms "+
		"status name title object component from to relation state metric value min avg max last first unit error_rate current self total "+
		"downtime_seconds rps baseline p99_seconds instances lower upper upper_ms namespace environment deployment_environment outcome from_version to_version")
	// These arrays have already passed the operation point and gap schema.
	for _, key := range []string{"samples", "data_gaps", "points"} {
		if value, ok := item[key]; ok {
			view[key] = value
		}
	}
	if labels, ok := item["labels"].(map[string]string); ok {
		scope := map[string]string{}
		for _, key := range strings.Fields("service service_name namespace environment deployment_environment cluster pod instance job") {
			if v, ok := labels[key]; ok {
				scope[key] = p.text(v)
			}
		}
		if len(scope) != 0 {
			view["labels"] = scope
		}
	}
	return view
}

// ReprojectOperation has already validated the tool-specific fields. Both
// modes additionally require an exact cell or packed detail for every value.
func (p tableProjection) operationItem(item map[string]any, labels []string, row, original map[string]any) map[string]any {
	view := item
	if !p.interactive {
		view = p.staticOperationFields(item)
	}
	var details []string
	rawDetails := strings.Split(str(original["c6"]), " · ")
	for _, key := range slices.Sorted(maps.Keys(view)) {
		if index := slices.Index(labels, key); index >= 0 {
			cell := fmt.Sprintf("c%d", index+1)
			raw, ok := original[cell]
			if !ok || exportCell(raw) != exportCell(item[key]) {
				return nil
			}
			if p.interactive {
				// An explicit null upper_ms is the unbounded latency bucket.
				// A missing cell was already rejected by the presence check.
				if row[cell] == nil && item[key] != nil {
					return nil
				}
				continue
			}
			if oneOf(key, "samples", "data_gaps", "labels") || key == "points" && list(item[key]) != nil {
				row[cell] = exportCell(view[key])
			} else if exportCell(row[cell]) != exportCell(view[key]) {
				return nil
			}
			continue
		}
		if len(labels) != 6 || labels[5] != "details" || !slices.Contains(rawDetails, key+"="+exportCell(item[key])) {
			delete(view, key)
			continue
		}
		details = append(details, key+"="+exportCell(view[key]))
	}
	for i, label := range labels {
		key := fmt.Sprintf("c%d", i+1)
		if label == "details" {
			row[key] = strings.Join(details, " · ")
		} else if _, ok := view[label]; !ok {
			row[key] = nil
		}
	}
	return view
}

func exportCell(v any) string {
	if text, ok := v.(string); ok {
		return text
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}
