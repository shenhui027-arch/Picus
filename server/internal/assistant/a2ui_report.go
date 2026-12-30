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

	"picus/internal/genui"
	"picus/internal/pages"
)

// Report conversion consumes the selected turn's final, already masked display.
// Never refetch Prometheus, interpret actions, or recover missing history using now.
func hasFrozenFigures(panels []uiPanel) bool {
	for _, p := range panels {
		for _, c := range p.args.Components {
			if name, _ := c["component"].(string); freezeFigure(name, c) {
				return true
			}
		}
	}
	return false
}

func reportFigureLimit() pages.Issue {
	return pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "报告区块超出上限，请选择包含较少图表的回复"}
}

// Bind only one-to-one native figures. Ambiguous panels are still appended
// in display order without guessing a slot or copying any external values.
func bindStudioFigures(t pages.PageTemplate, bindings map[string]pages.TemplateBinding, figures []pages.Block) {
	uses := map[string]int{}
	slots := map[string][]string{}
	refs := map[string][]string{}
	for _, b := range t.Blocks {
		switch b.Type {
		case "visual_canvas", "compare_card", "what_if":
			if len(b.Slots) != 1 {
				continue
			}
			key := b.Slots[0]
			uses[key]++
			if _, bound := bindings[key]; bound {
				continue
			}
			if slices.ContainsFunc(t.Slots, func(s pages.TemplateSlot) bool {
				return s.Key == key && slices.Contains(s.Sources, pages.SlotSource{Kind: showUITool, Pick: "frozen"})
			}) {
				slots[b.Type] = append(slots[b.Type], key)
			}
		}
	}
	for _, b := range figures {
		refs[b.Type] = append(refs[b.Type], b.Ref)
	}
	for kind, keys := range slots {
		if len(keys) == 1 && uses[keys[0]] == 1 && len(refs[kind]) == 1 {
			bindings[keys[0]] = pages.TemplateBinding{Ref: refs[kind][0], Pick: "frozen"}
		}
	}
}

func (p pageRefs) appendFigures(doc *pages.Document, sources map[string]pages.Source) *pages.Issue {
	return p.appendFiguresWithOptions(doc, sources, "zh-CN", nil)
}

func (p pageRefs) appendFiguresWithOptions(doc *pages.Document, sources map[string]pages.Source, language string, whatIfOverrides map[whatIfTarget]map[string]float64) *pages.Issue {
	for _, panel := range p.panels {
		if len(panel.evidence.Failures) > 0 {
			return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "部分图表缺少有效指标，请重新查询后再转换"}
		}
		if len(panel.evidence.ScopeConflicts) > 0 {
			return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "历史指标未区分入站请求与其他 Span，请核对统计口径后重新生成"}
		}
		if len(panel.conflicts) > 0 {
			return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "历史服务错误率排行与明细表不一致，请重新生成回复后再转换"}
		}
		for i, c := range panel.args.Components {
			name, _ := c["component"].(string)
			if !freezeFigure(name, c) {
				continue
			}
			id, _ := c["id"].(string)
			query, _ := c["query"].(string)
			var snap uiSnapshot
			if query != "" {
				snap = panel.evidence.Snapshots[id]
				if !reportSnapshotMatches(c, snap) {
					return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "历史图表缺少有效查询快照，请重新生成回复后再转换"}
				}
			}
			if len(doc.Blocks) >= pages.MaxPageBlocks {
				issue := reportFigureLimit()
				return &issue
			}
			key := pages.UniqueBlockKey(doc.Blocks, fmt.Sprintf("ui-%d-%d", panel.step.ID, i))
			ref := "display:" + key
			title, _ := c["title"].(string)
			if title == "" {
				title, _ = c["label"].(string)
			}
			if title == "" {
				title, _ = c["caption"].(string)
			}
			if title == "" && name == "Topology" {
				title, _ = c["focus"].(string)
			}
			title = literalPageText(title, 32)
			meta := &pages.SourceMeta{Kind: showUITool, Title: title, Query: snap.Query, Datasource: snap.Source, CapturedAt: panel.step.StartedAt.UTC().Format(time.RFC3339)}
			block := pages.Block{Key: key, Title: title, Ref: ref, Pick: "frozen"}
			var data, figure, link map[string]any
			nativeBlock := false
			switch name {
			case "Chart", "Sparkline", "BarList":
				data = frozenChart(c, snap, ref)
				if data != nil {
					block.Type = "chart"
					block.Kind, _ = data["kind"].(string)
				}
			case "VisualCanvas":
				block.Type = "visual_canvas"
				nativeBlock = true
				var canvasBinding map[string]any
				if b, ok := panel.evidence.Bindings[id]; ok {
					canvasBinding = map[string]any{
						"ref": b.Ref, "tool": b.Tool, "metric": b.Metric,
						"captured_at": meta.CapturedAt,
					}
					if b.Start > 0 && b.End >= b.Start {
						canvasBinding["window_start"], canvasBinding["window_end"] = stamp(b.Start), stamp(b.End)
					}
				}
				var samples int
				data, samples = frozenVisualCanvasBlock(c, canvasBinding)
				meta.Samples = samples
			case "CompareCard":
				block.Type = "compare_card"
				nativeBlock = true
				var samples int
				data, samples = frozenCompareCardBlock(c)
				meta.Samples = samples
			case "WhatIf":
				block.Type = "what_if"
				nativeBlock = true
				override := whatIfOverrides[whatIfTarget{stepID: panel.step.ID, componentID: id}]
				var samples int
				data, samples = frozenWhatIfBlock(panel.step.ID, c, override, language)
				meta.Samples = samples
			default:
				block.Type = "table"
				block.Title = literalPageText(title, 16)
				data, block.Columns, figure = panel.frozenTable(c, meta)
			}
			if data == nil {
				return &pages.Issue{At: "message_id", Code: "template_data_missing", Hint: "图表原始数据不完整或超出报告限制，请缩小范围后重试"}
			}
			provenance := frozenProvenance(c, data, snap, meta.Samples)
			meta.Provenance = &provenance
			if binding, ok := panel.evidence.Bindings[id]; ok {
				if op, ok := figure["operation"].(genui.Operation); ok {
					binding.Unit = op.Unit
				}
				link = reportBinding(binding, c, data)
				// Current bindings have been replayed against the saved dataset.
				// A legacy materialized value alone cannot establish verification.
				switch {
				case name == "OpsView":
					provenance.Origin, provenance.Verification, provenance.EvidenceRef = "operation", "verified", binding.Ref
				case (binding.Origin == "source" || binding.Origin == "derived") && binding.Start > 0 && link["row_keys"] != nil:
					provenance.Origin, provenance.Verification, provenance.EvidenceRef = binding.Origin, "verified", binding.Ref
				default:
					provenance.Origin, provenance.Verification, provenance.EvidenceRef = "unknown", "unknown", binding.Ref
				}
				if block.Type == "chart" {
					data["binding"] = link
				}
				meta.Datasource = binding.Tool
				meta.Title = strings.TrimSpace(meta.Title + " [" + binding.Ref + "]")
				if binding.Start > 0 && binding.End >= binding.Start {
					meta.WindowStart, meta.WindowEnd = stamp(binding.Start), stamp(binding.End)
				}
				if len(binding.RowKeys) > 0 {
					meta.Samples = len(binding.RowKeys)
				}
			}
			rank, ranked := panel.evidence.Rankings[id]
			if name == "Table" {
				for _, r := range panel.evidence.Rankings {
					if r.TableID == id {
						rank, ranked = r, true
						break
					}
				}
			}
			if ranked {
				provenance.Origin, provenance.Verification, provenance.EvidenceRef = "ranking", "verified", rank.Ref
				meta.Datasource = "get_service_overview"
				meta.WindowStart = stamp(rank.End - int64(rank.Seconds))
				meta.WindowEnd = stamp(rank.End)
				meta.CapturedAt = meta.WindowEnd
				meta.Samples = len(rank.Rows)
			} else if query != "" {
				meta.WindowStart = stamp(snap.Start)
				meta.WindowEnd = stamp(snap.End)
				step := snap.Items[0].StepMS
				for _, s := range snap.Items {
					meta.Samples += len(s.Points)
					if s.StepMS != step || s.Sampling == "irregular" {
						step = 0
					}
				}
				if step > 0 && step%1000 == 0 {
					meta.StepSeconds = int(step / 1000)
				}
			}
			if panel.messageID > 0 && provenance.EvidenceRef != "" {
				provenance.EvidenceRef = fmt.Sprintf("m%d:%s", panel.messageID, provenance.EvidenceRef)
			}
			raw, err := json.Marshal(data)
			if err != nil {
				return &pages.Issue{At: "message_id", Code: "source_invalid", Hint: "图表数据无效"}
			}
			source := pages.Source{Ref: ref, Kind: showUITool, MinRole: p.user.Role, OwnerID: &p.user.ID, SourceType: "conversation", SourceID: p.conversation, StepID: panel.step.ID, Meta: meta, Result: raw}
			if nativeBlock {
				source.SetFrozenNativeFigure(block.Type, data)
			} else if rows, ok := data["rows"].([]map[string]any); ok {
				source.SetFrozenTableFigure(block.Columns, len(rows), figure, link)
			}
			sources[ref] = source
			doc.Blocks = append(doc.Blocks, block)
		}
	}
	return nil
}

// Count the items given to the display, after any explicit transform but before
// its presentation limit. A time-series sample count is a separate measurement.
func frozenProvenance(c, data map[string]any, snap uiSnapshot, samples int) pages.FigureProvenance {
	p := pages.FigureProvenance{Origin: "model", Verification: "unverified", OriginalCount: samples}
	if len(snap.Items) > 0 {
		p.Origin, p.Verification = "query", "verified"
		p.UnitUnverified = strings.TrimSpace(stringField(c["unit"])) != ""
		p.OriginalCount = len(snap.Items)
	} else if c["component"] == "Chart" || c["component"] == "BarList" || c["component"] == "Sparkline" {
		p.OriginalCount = 1 // gauge or progress
		for _, key := range []string{"items", "values", "points", "links"} {
			if rows, ok := c[key].([]any); ok {
				p.OriginalCount = len(rows)
				break
			}
		}
	}
	p.DisplayedCount = p.OriginalCount
	switch c["component"] {
	case "BarList":
		items, _ := data["categories"].([]figureValue)
		p.DisplayedCount = len(items)
	case "Table":
		p.DisplayedCount = min(p.OriginalCount, pages.DefaultTableLimit)
	case "VisualCanvas":
		// Its fallback table describes title and caption fields, not plotted rows.
		p.OriginalCount, p.DisplayedCount = 0, 0
	case "WhatIf":
		p.Origin = "scenario"
	}
	return p
}

// Check historical evidence against the same request and point bounds as readSnapshot.
// Stored JSON numbers in RangeSeries.Points decode as float64, including Unix milliseconds.
func reportSnapshotMatches(c map[string]any, snap uiSnapshot) bool {
	query, _ := c["query"].(string)
	span, _ := c["range"].(string)
	if strings.TrimSpace(snap.Query) != strings.TrimSpace(query) || strings.TrimSpace(snap.Source) == "" ||
		snap.Start < 0 || snap.End <= snap.Start || snap.End > 8_640_000_000_000 ||
		snap.End-snap.Start != uiRangeSeconds(span) || len(snap.Items) == 0 {
		return false
	}
	for _, s := range snap.Items {
		if s.Labels == nil || len(s.Points) == 0 || len(s.Points) > 241 {
			return false
		}
		previous := -1.0
		observed := false
		for _, p := range s.Points {
			ms, ok := p[0].(float64)
			if !ok || ms != math.Trunc(ms) || ms <= previous || ms < float64(snap.Start*1000) || ms > float64(snap.End*1000) {
				return false
			}
			previous = ms
			if p[1] != nil {
				if _, ok := p[1].(float64); !ok {
					return false
				}
				observed = true
			}
		}
		if !observed {
			return false
		}
	}
	name, _ := c["component"].(string)
	kind, _ := c["kind"].(string)
	legend, _ := c["legend"].(string)
	return validateSnapshotSeries(name, kind, legend, snap) == nil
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
	unit = figureUnit(kind, unit)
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
			line := map[string]any{"label": displayLegend(legend, s.Labels), "unit": unit, "points": s.Points}
			if s.Sampling == "irregular" {
				line["sampling"] = "irregular"
			} else if s.StepMS > 0 {
				line["step_ms"] = s.StepMS
			}
			if s.Coverage != nil {
				line["coverage"] = s.Coverage
			}
			if identity := reportSeriesIdentity(s.Labels); identity != "" {
				line["labels"] = map[string]string{"picus_identity": identity}
			}
			series = append(series, line)
		}
		if len(series) == 0 {
			values, _ := c["values"].([]any)
			if len(values) == 0 {
				return nil
			}
			out["time_x"] = false // Static Sparkline values have ordinal positions, not timestamps.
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
			if len(s.Points) == 0 {
				return nil
			}
			value, ok := s.Points[len(s.Points)-1][1].(float64)
			if !ok {
				return nil
			}
			items = append(items, figureValue{Label: displayLegend(legend, s.Labels), Value: value, Unit: unit})
		}
		if len(items) == 0 {
			return nil
		}
		if c["component"] == "BarList" {
			out["orientation"] = "horizontal"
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

// Match the console clock buckets. Older snapshots used the observed mean.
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
			if snap.BucketReduce == "last" {
				// reportSnapshotMatches verified ascending sample times.
				cells[start] = bucket{sum: v, count: 1}
				continue
			}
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
