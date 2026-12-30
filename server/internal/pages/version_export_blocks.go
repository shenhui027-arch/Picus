package pages

import "encoding/json"

func (p *exportProjection) block(kind string, src map[string]any) any {
	dst := map[string]any{}
	switch kind {
	case "text":
		return p.fields(src, "body")
	case "callout":
		dst = p.fields(src, "tone")
		p.strings(dst, src, "points")
	case "stats":
		p.rows(dst, src, "items", exportFieldKeys, p.fieldDetails)
	case "comparison":
		p.rows(dst, src, "items", "label label_key direction delta change tone state", func(view, row map[string]any) {
			for _, key := range []string{"before", "after"} {
				view[key] = p.field(record(row[key]))
			}
		})
	case "kv":
		p.rows(dst, src, "pairs", "key label_key", func(view, row map[string]any) {
			if isPrivateExportField(str(row["key"])) {
				p.truncated = true
				return
			}
			if field := record(row["field"]); field != nil {
				view["field"] = p.field(field)
			} else {
				view["text"] = p.text(str(row["text"]))
			}
		})
	case "action_list":
		p.rows(dst, src, "items", "kind title", func(view, row map[string]any) {
			p.strings(view, row, "refs")
		})
	case "checklist":
		p.rows(dst, src, "items", "text label_key result", func(view, row map[string]any) {
			p.strings(view, row, "refs")
			if params := record(row["label_params"]); params != nil {
				view["label_params"] = p.fields(params, "count metric minutes")
			}
		})
	case "evidence":
		dst = p.fields(src, "total")
		if counts := record(src["counts"]); counts != nil {
			dst["counts"] = p.fields(counts, "normal empty abnormal unknown")
		}
		p.rows(dst, src, "rows", "ref count finding finding_key state", func(view, row map[string]any) {
			view["tool"] = exportSourceKind(str(row["tool"]))
			p.strings(view, row, "refs")
			if params := record(row["finding_params"]); params != nil {
				view["finding_params"] = p.fields(params, "count")
			}
			if observation := record(row["observation"]); observation != nil {
				view["observation"] = p.field(observation)
			}
			if counts := record(row["observed_counts"]); counts != nil {
				view["observed_counts"] = p.fields(counts, "series logLines errorLines traces errorTraces restarts")
			}
		})
	case "scorecard":
		dst = p.fields(src, "score")
		dst["coverage"] = p.fields(record(src["coverage"]), "passed judged unknown scanned devices covered_devices")
		p.rows(dst, src, "dimensions", "key passed judged unknown score", nil)
		p.rows(dst, src, "deductions", "key count", nil)
	case "timeline":
		dst = p.fields(src, "total omitted")
		p.rows(dst, src, "events", "at kind phase label label_key ref index", func(view, row map[string]any) {
			if params := record(row["label_params"]); params != nil {
				view["label_params"] = p.fields(params, "count alert severity minutes object service name status")
			}
		})
	case "topology":
		dst = p.fields(src, "center")
		p.rows(dst, src, "nodes", "id name kind status subtype hops highlight", nil)
		p.rows(dst, src, "edges", "from to relation state", nil)
	case "waterfall":
		dst = p.fields(src, "pick start duration_ms partial total")
		p.rows(dst, src, "rows", "span_id parent_id service operation kind offset_ms duration_ms clock_skew_ms status highlight id label start end", nil)
	case "log_excerpt":
		dst = p.fields(src, "total")
		p.rows(dst, src, "lines", "index at level line", func(view, row map[string]any) {
			if service := str(row["service"]); service != "" {
				view["service"] = p.text(service)
			} else if host := str(row["host"]); host != "" {
				view["host"] = p.text(host)
			}
		})
	case "ranking":
		return p.ranking(src)
	case "chart", "sparkline":
		return p.chart(src)
	case "table":
		return p.table(src)
	case "visual_canvas":
		return p.projectVisualCanvas(src, false)
	case "compare_card":
		return p.projectCompareCard(src, false)
	case "what_if":
		return p.projectWhatIf(src, false)
	default:
		return nil
	}
	return dst
}

func (p *exportProjection) ranking(src map[string]any) map[string]any {
	dst := p.fields(src, "verdict alert_metric baseline_minutes baseline_required_minutes tentative note total scope_unverified")
	for _, key := range []string{"requested_scope", "scoped"} {
		if scope := record(src[key]); scope != nil {
			dst[key] = p.fields(scope, "namespace environment")
		}
	}
	p.strings(dst, src, "observed_metrics missing_metrics blind_spots affected")
	p.rows(dst, src, "ambiguous_scope", "service", func(view, row map[string]any) {
		p.rows(view, row, "scopes", "namespace environment", nil)
	})
	p.rows(dst, src, "items", "label value unit id service level object kind coverage bar status reason", func(view, row map[string]any) {
		p.strings(view, row, "refs neutral_signals")
		if ranks := record(row["ranks"]); ranks != nil {
			view["ranks"] = p.fields(ranks, "strength trace order change log")
		}
		if onset := record(row["onset"]); onset != nil {
			view["onset"] = p.fields(onset, "start end metric")
		}
		if first := record(row["first_failure"]); first != nil {
			view["first_failure"] = p.fields(first, "service operation peer")
		}
		for _, key := range []string{"supports", "against"} {
			var reasons []any
			for _, raw := range list(row[key]) {
				if text, ok := raw.(string); ok {
					reasons = append(reasons, p.text(text))
				} else if item := p.fields(record(raw), "signal text"); len(item) != 0 {
					reasons = append(reasons, item)
				}
			}
			if len(reasons) > 0 {
				view[key] = reasons
			}
		}
	})
	return dst
}

// A malformed numeric pair is never flattened or coerced to a zero-valued
// sample. Preserve explicitly missing values and the original time spacing.
func (p *exportProjection) pair(raw any, nullable bool) []any {
	values := list(raw)
	if len(values) >= 2 {
		_, x := values[0].(json.Number)
		_, y := values[1].(json.Number)
		if x && (y || nullable && values[1] == nil) {
			return values[:2:2]
		}
		if x && nullable {
			p.truncated = true
			return []any{values[0], nil}
		}
	}
	p.truncated = true
	return nil
}

func (p *exportProjection) coverage(dst, src map[string]any) {
	if c := record(src["coverage"]); c != nil {
		out := p.fields(c, "partial total")
		for _, k := range []string{"observed", "queried"} {
			if c[k] != nil {
				out[k] = p.pair(c[k], false)
			}
		}
		if gaps := list(c["gaps"]); gaps != nil {
			clean := make([]any, 0, len(gaps))
			for _, raw := range gaps {
				pair := p.pair(raw, false)
				if pair == nil {
					break
				}
				clean = append(clean, pair)
			}
			if len(clean) == len(gaps) {
				out["gaps"] = clean
			}
		}
		dst["coverage"] = out
	}
}

func (p *exportProjection) chart(src map[string]any) map[string]any {
	dst := p.fields(src, "kind unit scale orientation palette time_x stack")
	p.coverage(dst, src)
	if w := record(src["window"]); w != nil {
		dst["window"] = p.fields(w, "start end")
	} else if src["window"] != nil {
		dst["window"] = p.pair(src["window"], false)
	}
	if h := record(src["highlight"]); h != nil {
		highlight := p.fields(h, "start end text")
		if oneOf(str(src["kind"]), "bar", "stacked_bar") {
			visible := map[string]bool{}
			for _, raw := range list(src["categories"]) {
				category := record(raw)
				visible[str(category["label"])] = true
				visible[str(category["key"])] = true
			}
			var ids []string
			for _, raw := range list(h["ids"]) {
				if id := str(raw); id != "" && visible[id] {
					ids = append(ids, p.text(id))
				}
			}
			if len(ids) > 0 {
				highlight["ids"] = ids
			}
		}
		if len(highlight) > 0 {
			dst["highlight"] = highlight
		}
	}
	if field := record(src["threshold"]); field != nil {
		dst["threshold"] = p.field(field)
	}
	p.rows(dst, src, "annotations", "at kind label", nil)
	p.rows(dst, src, "thresholds", "value unit tone", nil)
	switch str(src["kind"]) {
	case "", "line", "area":
		p.strings(dst, src, "axis_units")
		p.rows(dst, src, "series", "label label_key unit axis role semantic polarity", func(view, row map[string]any) {
			if row["sampling"] == "irregular" {
				view["sampling"] = "irregular"
			} else if step, ok := editNumber(row["step_ms"]); ok && step > 0 {
				view["step_ms"] = row["step_ms"]
			}
			if params := record(row["label_params"]); params != nil {
				view["label_params"] = p.fields(params, exportMetricParams)
			}
			p.coverage(view, row)
			points := make([]any, 0, len(list(row["points"])))
			for _, raw := range list(row["points"]) {
				pair := p.pair(raw, true)
				if pair == nil {
					// A broken point could straddle a gap. Never bridge it.
					points = points[:0]
					break
				}
				points = append(points, pair)
			}
			view["points"] = points
		})
	case "bar", "stacked_bar":
		p.rows(dst, src, "categories", "label key series at value unit semantic", nil)
	case "pie", "donut":
		p.rows(dst, src, "slices", "label key value unit", nil)
	case "gauge", "progress":
		dst["field"] = p.field(record(src["field"]))
	case "heatmap", "scatter":
		p.rows(dst, src, "points", "x y value series label", nil)
	case "sankey":
		p.strings(dst, src, "nodes")
		p.rows(dst, src, "links", "from to value", nil)
	}
	return dst
}
