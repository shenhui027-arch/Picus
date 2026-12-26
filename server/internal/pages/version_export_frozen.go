package pages

import (
	"encoding/json"
	"math"
	"strings"

	"picus/internal/genui"
)

func frozenNativeBlock(blockType string, s Source) (any, bool, string, error) {
	if s.nativeFigure == nil || s.nativeFigure.blockType != blockType || s.nativeFigure.data == nil {
		return nil, false, "", Issue{Code: "source_invalid", Hint: "invalid frozen native figure"}
	}
	if blockType == "visual_canvas" {
		if !validateVisualCanvasPayload(s.nativeFigure.data) {
			return nil, false, "", Issue{Code: "source_invalid", Hint: "unsafe visual canvas payload"}
		}
	}
	return s.nativeFigure.data, false, "ok", nil
}

func frozenNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return editNumber(v)
	}
}

func validateVisualCanvasPayload(src map[string]any) bool {
	for _, k := range []string{"title", "subtitle", "caption", "html", "css", "script"} {
		if v, exists := src[k]; exists && v != nil {
			if _, ok := v.(string); !ok {
				return false
			}
		}
	}
	title := strings.TrimSpace(str(src["title"]))
	html := str(src["html"])
	if title == "" || strings.TrimSpace(html) == "" {
		return false
	}
	comp := map[string]any{"id": "root", "component": "VisualCanvas", "title": title, "html": html}
	if subtitle := strings.TrimSpace(str(src["subtitle"])); subtitle != "" {
		comp["subtitle"] = subtitle
	}
	if caption := strings.TrimSpace(str(src["caption"])); caption != "" {
		comp["caption"] = caption
	}
	if css := str(src["css"]); strings.TrimSpace(css) != "" {
		comp["css"] = css
	}
	if script := str(src["script"]); strings.TrimSpace(script) != "" {
		comp["script"] = script
	}
	if rawHeight, exists := src["height"]; exists && rawHeight != nil {
		h, ok := frozenNumber(rawHeight)
		if !ok || h < 120 || h > 640 || h != math.Trunc(h) {
			return false
		}
		comp["height"] = int(h)
	}
	wire, err := json.Marshal(map[string]any{"components": []any{comp}})
	if err != nil {
		return false
	}
	_, problems := genui.Inspect(wire, nil)
	return len(problems) == 0
}

func visibleNativeBlockData(blockType string, data any) map[string]any {
	var src map[string]any
	if !exportDecode(data, &src) || src == nil {
		return nil
	}
	p := newExportProjection(nil)
	switch blockType {
	case "visual_canvas":
		return p.projectVisualCanvas(src, true)
	case "compare_card":
		return p.projectCompareCard(src, true)
	case "what_if":
		return p.projectWhatIf(src, true)
	default:
		return nil
	}
}

func lookupVisualCanvasData(data any) map[string]any {
	var src map[string]any
	if !exportDecode(data, &src) || src == nil {
		return nil
	}
	p := newExportProjection(nil)
	view := p.projectVisualCanvas(src, false)
	delete(view, "figure")
	return view
}

func (p *exportProjection) projectVisualCanvas(src map[string]any, interactive bool) map[string]any {
	dst := map[string]any{"kind": "visual_canvas"}
	text := func(s string) string {
		if interactive {
			return s
		}
		return p.text(s)
	}
	for _, k := range []string{"title", "subtitle", "caption", "aspect_ratio"} {
		if v := strings.TrimSpace(str(src[k])); v != "" {
			dst[k] = text(v)
		}
	}
	if notes := list(src["summary_notes"]); len(notes) > 0 {
		outNotes := make([]any, 0, len(notes))
		for _, item := range notes {
			row := record(item)
			if row == nil {
				continue
			}
			field, val := strings.TrimSpace(str(row["field"])), strings.TrimSpace(str(row["value"]))
			if field == "" || val == "" {
				continue
			}
			outNotes = append(outNotes, map[string]any{"field": text(field), "value": text(val)})
		}
		if len(outNotes) > 0 {
			dst["summary_notes"] = outNotes
		}
	}
	if tbl := p.projectFallbackTable(src, interactive); tbl != nil {
		for _, k := range []string{"columns", "rows", "total"} {
			if v, ok := tbl[k]; ok {
				dst[k] = v
			}
		}
	}
	if !interactive {
		// Static exports (Markdown/HTML/Word/PPTX) stay strictly script-free and markup-free.
		dst["figure"] = map[string]any{"component": "VisualCanvas"}
		return dst
	}
	if !validateVisualCanvasPayload(src) {
		p.truncated = true
		return dst
	}
	dst["html"] = str(src["html"])
	if css := str(src["css"]); strings.TrimSpace(css) != "" {
		dst["css"] = css
	}
	if svg := str(src["svg"]); strings.TrimSpace(svg) != "" {
		dst["svg"] = svg
	}
	if script := str(src["script"]); strings.TrimSpace(script) != "" {
		dst["script"] = script
	}
	if h, ok := frozenNumber(src["height"]); ok && h >= 120 && h <= 640 && h == math.Trunc(h) {
		dst["height"] = int(h)
	}
	if binding := record(src["data_binding"]); binding != nil {
		cleanBinding := map[string]any{}
		for _, key := range []string{"ref", "tool", "metric", "captured_at", "window_start", "window_end"} {
			if s := strings.TrimSpace(str(binding[key])); s != "" {
				cleanBinding[key] = s
			}
		}
		if len(cleanBinding) > 0 {
			dst["data_binding"] = cleanBinding
		}
	}
	fig := map[string]any{"component": "VisualCanvas", "title": dst["title"], "html": dst["html"]}
	for _, k := range []string{"subtitle", "caption", "css", "script", "height", "aspect_ratio"} {
		if v, ok := dst[k]; ok {
			fig[k] = v
		}
	}
	dst["figure"] = fig
	return dst
}

func (p *exportProjection) projectCompareCard(src map[string]any, interactive bool) map[string]any {
	dst := map[string]any{"kind": "compare_card"}
	text := func(s string) string {
		if interactive {
			return s
		}
		return p.text(s)
	}
	for _, k := range []string{"title", "subtitle", "summary", "left_label", "right_label"} {
		if v := strings.TrimSpace(str(src[k])); v != "" {
			dst[k] = text(v)
		}
	}
	if rawItems := list(src["items"]); len(rawItems) > 0 {
		items := make([]any, 0, len(rawItems))
		for _, raw := range rawItems {
			row := record(raw)
			if row == nil {
				continue
			}
			item := map[string]any{
				"label": text(str(row["label"])),
				"left":  projectFrozenScalar(row["left"], interactive, p),
				"right": projectFrozenScalar(row["right"], interactive, p),
			}
			for _, k := range []string{"left_display", "right_display", "delta", "unit", "tone"} {
				if v, exists := row[k]; exists && v != nil {
					item[k] = projectFrozenScalar(v, interactive, p)
				}
			}
			items = append(items, item)
		}
		dst["items"] = items
	}
	if tbl := p.projectFallbackTable(src, interactive); tbl != nil {
		for _, k := range []string{"columns", "rows", "total"} {
			if v, ok := tbl[k]; ok {
				dst[k] = v
			}
		}
	}
	dst["figure"] = map[string]any{"component": "CompareCard"}
	return dst
}

func (p *exportProjection) projectWhatIf(src map[string]any, interactive bool) map[string]any {
	dst := map[string]any{"kind": "what_if"}
	if v, ok := frozenNumber(src["formula_version"]); ok && v > 0 && v == math.Trunc(v) {
		dst["formula_version"] = v
	}
	text := func(s string) string {
		if interactive {
			return s
		}
		return p.text(s)
	}
	for _, k := range []string{"title", "subtitle", "note", "assumption_source", "assumption_note", "assumption_note_key"} {
		if v := strings.TrimSpace(str(src[k])); v != "" {
			dst[k] = text(v)
		}
	}
	if interactive {
		if v, ok := frozenNumber(src["step_id"]); ok && v > 0 {
			dst["step_id"] = int64(v)
		}
		if cid := strings.TrimSpace(str(src["component_id"])); cid != "" {
			dst["component_id"] = cid
		}
	}
	if base := record(src["baseline"]); base != nil {
		dst["baseline"] = p.projectWhatIfScenario(base, interactive)
	}
	if adj := record(src["adjusted"]); adj != nil {
		dst["adjusted"] = p.projectWhatIfScenario(adj, interactive)
	}
	if tbl := p.projectFallbackTable(src, interactive); tbl != nil {
		for _, k := range []string{"columns", "rows", "total"} {
			if v, ok := tbl[k]; ok {
				dst[k] = v
			}
		}
	}
	fig := map[string]any{"component": "WhatIf"}
	if s := str(dst["assumption_source"]); s != "" {
		fig["assumption_source"] = s
	}
	if n := str(dst["assumption_note"]); n != "" {
		fig["assumption_note"] = n
	}
	dst["figure"] = fig
	return dst
}

func (p *exportProjection) projectWhatIfScenario(src map[string]any, interactive bool) map[string]any {
	text := func(s string) string {
		if interactive {
			return s
		}
		return p.text(s)
	}
	out := map[string]any{}
	if ctrls := list(src["controls"]); len(ctrls) > 0 {
		items := make([]any, 0, len(ctrls))
		for _, raw := range ctrls {
			row := record(raw)
			if row == nil {
				continue
			}
			item := map[string]any{
				"key":   str(row["key"]),
				"label": text(str(row["label"])),
				"value": projectFrozenScalar(row["value"], interactive, p),
			}
			for _, k := range []string{"display", "unit", "min", "max", "step", "changed", "baseline_value", "baseline_display"} {
				if v, exists := row[k]; exists {
					item[k] = projectFrozenScalar(v, interactive, p)
				}
			}
			items = append(items, item)
		}
		out["controls"] = items
	}
	if metrics := list(src["metrics"]); len(metrics) > 0 {
		items := make([]any, 0, len(metrics))
		for _, raw := range metrics {
			row := record(raw)
			if row == nil {
				continue
			}
			item := map[string]any{
				"label": text(str(row["label"])),
				"expr":  text(str(row["expr"])),
				"value": projectFrozenScalar(row["value"], interactive, p),
			}
			for _, k := range []string{"display", "unit", "warn_at", "bad_at", "max", "invert_tone", "baseline_value", "baseline_display"} {
				if v, exists := row[k]; exists {
					item[k] = projectFrozenScalar(v, interactive, p)
				}
			}
			items = append(items, item)
		}
		out["metrics"] = items
	}
	return out
}

func (p *exportProjection) projectFallbackTable(src map[string]any, interactive bool) map[string]any {
	if list(src["columns"]) == nil {
		return nil
	}
	tableSrc := map[string]any{"columns": src["columns"], "rows": src["rows"]}
	if total, ok := src["total"]; ok {
		tableSrc["total"] = total
	}
	return tableProjection{exportProjection: p, interactive: interactive}.project(tableSrc)
}

func projectFrozenScalar(v any, interactive bool, p *exportProjection) any {
	switch x := v.(type) {
	case nil:
		return nil
	case bool, json.Number, float64:
		return x
	case string:
		if interactive {
			return x
		}
		return p.text(x)
	default:
		return nil
	}
}
