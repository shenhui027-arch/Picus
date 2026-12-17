package assistant

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"picus/internal/pages"
)

// Report conversion consumes the selected turn's final, already masked display.
// Never refetch Prometheus, interpret actions, or recover missing history using now.
func hasFrozenFigures(panels []uiPanel) bool {
	for _, p := range panels {
		for _, c := range p.args.Components {
			if c["component"] == "Chart" || c["component"] == "BarList" || c["component"] == "Sparkline" {
				return true
			}
		}
	}
	return false
}

func (p pageRefs) appendFigures(doc *pages.Document, sources map[string]pages.Source) *pages.Issue {
	for _, panel := range p.panels {
		for i, c := range panel.args.Components {
			name, _ := c["component"].(string)
			if name != "Chart" && name != "Sparkline" && name != "BarList" {
				continue
			}
			id, _ := c["id"].(string)
			query, _ := c["query"].(string)
			snap := panel.evidence.Snapshots[id]
			rank, ranked := panel.evidence.Rankings[id]
			ranked = ranked && name == "BarList"
			if ranked {
				// The source projection has already materialized static items.
				snap = uiSnapshot{}
			}
			if query != "" && (snap.Query != strings.TrimSpace(query) || snap.End <= snap.Start || len(snap.Items) == 0) {
				return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "历史图表缺少原始查询快照，请重新生成回复后再转换"}
			}
			if len(doc.Blocks) >= 12 {
				return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "报告区块超出上限，请选择包含较少图表的回复"}
			}
			key := fmt.Sprintf("ui-%d-%d", panel.step.ID, i)
			ref := "display:" + key
			title, _ := c["title"].(string)
			if title == "" {
				title, _ = c["label"].(string)
			}
			title = literalPageText(title, 32)
			data := frozenChart(c, snap, ref)
			if data == nil {
				return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "图表原始数据不完整，无法转换为报告"}
			}
			if ranking, ok := panel.rankings[id]; ok {
				items, _ := data["categories"].([]figureValue)
				if !ranking.matches(items) {
					return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "历史服务错误率排行与明细表不一致，请重新生成回复后再转换"}
				}
			}
			raw, err := json.Marshal(data)
			if err != nil {
				return &pages.Issue{At: "message_id", Code: "source_invalid", Hint: "图表数据无效"}
			}
			meta := &pages.SourceMeta{Kind: showUITool, Title: title, Query: snap.Query, Datasource: snap.Source, CapturedAt: panel.step.StartedAt.UTC().Format(time.RFC3339)}
			if ranked {
				meta.Datasource = "get_service_overview"
				meta.WindowStart = stamp(rank.End - int64(rank.Seconds))
				meta.WindowEnd = stamp(rank.End)
				meta.CapturedAt = meta.WindowEnd
				meta.Samples = len(rank.Rows)
			} else if query != "" {
				meta.WindowStart = stamp(snap.Start)
				meta.WindowEnd = stamp(snap.End)
				for _, s := range snap.Items {
					meta.Samples += len(s.Points)
				}
			}
			sources[ref] = pages.Source{Ref: ref, Kind: showUITool, MinRole: p.user.Role, OwnerID: &p.user.ID, SourceType: "conversation", SourceID: p.conversation, StepID: panel.step.ID, Meta: meta, Result: raw}
			doc.Blocks = append(doc.Blocks, pages.Block{Key: key, Title: title, Type: "chart", Ref: ref, Pick: "frozen", Kind: data["kind"].(string)})
		}
	}
	return nil
}

func stamp(sec int64) string { return time.Unix(sec, 0).UTC().Format(time.RFC3339) }

var legendSlot = regexp.MustCompile(`\{\{\s*([\w.]+)\s*\}\}`)

func displayLegend(pattern string, labels map[string]string) string {
	name := legendSlot.ReplaceAllStringFunc(pattern, func(slot string) string { return labels[legendSlot.FindStringSubmatch(slot)[1]] })
	if strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	var pairs []string
	for _, key := range slices.Sorted(maps.Keys(labels)) {
		pairs = append(pairs, key+"=\""+labels[key]+"\"")
	}
	return "{" + strings.Join(pairs, ", ") + "}"
}

type figureValue struct {
	Label  string  `json:"label"`
	Value  float64 `json:"value"`
	Unit   string  `json:"unit,omitempty"`
	Series string  `json:"series,omitempty"`
}

// Convert only the fields understood by the native read-only report renderer.
// Arbitrary model properties (URLs, actions and bindings) must never be forwarded.
func frozenChart(c map[string]any, snap uiSnapshot, ref string) map[string]any {
	kind, _ := c["kind"].(string)
	unit, _ := c["unit"].(string)
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "percent", "pct":
		unit = "%"
	case "sec", "seconds", "second":
		unit = "s"
	case "milliseconds":
		unit = "ms"
	case "":
		if kind == "gauge" || kind == "progress" {
			unit = "%"
		}
	}
	legend, _ := c["legend"].(string)
	if c["component"] == "BarList" {
		kind = "bar"
	}
	if c["component"] == "Sparkline" {
		kind = "line"
	}
	out := map[string]any{"kind": kind, "unit": unit}
	if len(snap.Items) > 0 {
		out["window"] = pages.ChartWindow{Start: stamp(snap.Start), End: stamp(snap.End)}
	}
	switch kind {
	case "line", "area":
		var series []map[string]any
		for _, s := range snap.Items {
			series = append(series, map[string]any{"label": displayLegend(legend, s.Labels), "unit": unit, "points": s.Points})
		}
		if len(series) == 0 {
			values, _ := c["values"].([]any)
			if len(values) == 0 {
				return nil
			}
			var points [][2]any
			for i, x := range values {
				points = append(points, [2]any{i, x})
			}
			series = append(series, map[string]any{"points": points, "label": c["label"], "unit": unit})
		} else {
			out["time_x"] = true
		}
		out["series"] = series
	case "heatmap", "scatter", "sankey":
		key := "points"
		if kind == "sankey" {
			key = "links"
		}
		if kind == "heatmap" && len(snap.Items) > 0 {
			out["points"] = frozenHeat(snap, legend)
			out["time_x"] = true
			break
		}
		points, _ := c[key].([]any)
		if len(points) == 0 {
			return nil
		}
		var clean []map[string]any
		for _, v := range points {
			row, _ := v.(map[string]any)
			item := map[string]any{}
			for _, k := range []string{"label", "series", "value", "x", "y", "from", "to"} {
				switch row[k].(type) {
				case string, float64:
					item[k] = row[k]
				}
			}
			clean = append(clean, item)
		}
		out[key] = clean
	case "gauge", "progress", "bar", "stacked_bar", "pie", "donut":
		var items []figureValue
		if value, ok := c["value"].(float64); ok {
			items = append(items, figureValue{Value: value})
		}
		if rows, ok := c["items"].([]any); ok {
			for _, raw := range rows {
				row, _ := raw.(map[string]any)
				value, valid := row["value"].(float64)
				if !valid {
					return nil
				}
				label, _ := row["label"].(string)
				series, _ := row["series"].(string)
				items = append(items, figureValue{label, value, unit, series})
			}
		}
		for _, s := range snap.Items {
			for j := len(s.Points) - 1; j >= 0; j-- {
				if value, ok := s.Points[j][1].(float64); ok {
					items = append(items, figureValue{Label: displayLegend(legend, s.Labels), Value: value, Unit: unit})
					break
				}
			}
		}
		if len(items) == 0 {
			return nil
		}
		if c["component"] == "BarList" {
			slices.SortStableFunc(items, func(a, b figureValue) int { return cmp.Compare(b.Value, a.Value) })
			limit := 8
			if n, ok := c["limit"].(float64); ok {
				limit = min(20, max(1, int(n)))
			}
			items = items[:min(len(items), limit)]
		}
		switch kind {
		case "gauge", "progress":
			out["field"] = map[string]any{"ref": ref, "pick": "value", "value": items[0].Value, "unit": unit, "state": "ok", "label": c["title"]}
		case "pie", "donut":
			out["slices"] = items
		default:
			out["categories"] = items
			out["stack"] = kind == "stacked_bar"
		}
	default:
		return nil
	}
	return out
}

// Match ChartView's clock-aligned heatmap, averaging only observed values.
func frozenHeat(snap uiSnapshot, legend string) []map[string]any {
	first, last := math.Inf(1), math.Inf(-1)
	for _, s := range snap.Items {
		for _, p := range s.Points {
			if t, ok := p[0].(float64); ok {
				first = min(first, t)
				last = max(last, t)
			}
		}
	}
	width := 1440. * 60000
	for _, m := range []float64{1, 2, 5, 10, 15, 30, 60, 120, 180, 360, 720, 1440} {
		if (last-first)/(m*60000) <= 18 {
			width = m * 60000
			break
		}
	}
	var out []map[string]any
	for _, s := range snap.Items {
		label := displayLegend(legend, s.Labels)
		type bucket struct{ sum, count float64 }
		cells := map[float64]bucket{}
		for _, p := range s.Points {
			t, ok := p[0].(float64)
			v, valid := p[1].(float64)
			if !ok || !valid {
				continue
			}
			start := math.Floor(t/width) * width
			b := cells[start]
			b.sum += v
			b.count++
			cells[start] = b
		}
		for _, ts := range slices.Sorted(maps.Keys(cells)) {
			b := cells[ts]
			out = append(out, map[string]any{"x": ts, "y": label, "value": b.sum / b.count})
		}
	}
	return out
}
