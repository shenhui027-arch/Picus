package assistant

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"picus/internal/genui"
	"picus/internal/pages"
)

// Freeze display values, never a JSON selector. Opaque positional keys prevent
// duplicate or model-supplied labels from being read as report field names.
func (p uiPanel) frozenTable(c map[string]any, meta *pages.SourceMeta) (map[string]any, []pages.Column) {
	var labels []string
	var rows [][]any
	var partial bool
	switch c["component"] {
	case "Table":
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
		if decoder.Decode(&op) != nil || op.Kind != c["kind"] || op.Ref != c["source"] || op.Ref == "" || binding.Ref != op.Ref || binding.Tool != op.Tool || len(op.Items) == 0 {
			return nil, nil
		}
		if !op.Captured.IsZero() {
			meta.CapturedAt = op.Captured.UTC().Format(time.RFC3339)
		}
		if op.TraceID != "" {
			meta.Title = strings.TrimSpace(meta.Title + " " + op.TraceID)
		}
		if op.Unit != "" {
			meta.Title = strings.TrimSpace(meta.Title + " (" + op.Unit + ")")
		}
		partial = op.Partial
		labels, rows = operationTable(op)
	default:
		switch c["component"] {
		case "Timeline":
			labels = []string{"time", "title", "detail", "tone"}
		case "Steps":
			labels = []string{"state", "title", "detail"}
		case "KeyValue":
			labels = []string{"label", "value"}
		default:
			return nil, nil
		}
		items, _ := c["items"].([]any)
		if len(items) == 0 {
			return nil, nil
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
		return nil, nil
	}
	columns := make([]pages.Column, len(labels))
	for i, label := range labels {
		clean := literalPageText(label, 32)
		if clean == "" {
			return nil, nil
		}
		columns[i] = pages.Column{Key: fmt.Sprintf("c%d", i+1), Label: clean}
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if len(row) != len(columns) {
			return nil, nil
		}
		item := make(map[string]any, len(row))
		for j, v := range row {
			item[columns[j].Key] = v
		}
		items = append(items, item)
	}
	meta.Samples = len(rows)
	return map[string]any{"kind": "table", "rows": items, "partial": partial}, columns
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
			case []any, map[string]any:
				b, _ := json.Marshal(x)
				v = string(b)
			case json.Number:
				if n, err := x.Float64(); err != nil || math.Abs(n) >= 1<<53 {
					v = x.String()
				}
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
