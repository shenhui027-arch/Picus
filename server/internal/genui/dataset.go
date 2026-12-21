package genui

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Binding ties row positions to identities within one evidence source, even
// after client-side reordering. A key never acts as authority for a lookup.
type Binding struct {
	Ref          string            `json:"ref"`
	Tool         string            `json:"tool"`
	Metric       string            `json:"metric,omitempty"`
	RowKeys      []string          `json:"row_keys,omitempty"`
	Unit         string            `json:"unit,omitempty"`
	Start        int64             `json:"start,omitempty"`
	End          int64             `json:"end,omitempty"`
	DatasourceID string            `json:"datasource_id,omitempty"`
	Filter       map[string]string `json:"filter,omitempty"`
	Aggregate    string            `json:"aggregate,omitempty"`
	Inputs       int               `json:"inputs,omitempty"`
	Denominator  *float64          `json:"denominator,omitempty"`
	Origin       string            `json:"origin,omitempty"`
}

// Dataset is built by a trusted source adapter, never decoded from a panel.
// Values use the display unit at source precision. Cells use the same order.
type Dataset struct {
	Tool, Ref    string
	Start, End   int64
	DatasourceID string
	Metric       string
	Unit         string
	Columns      []string
	Rows         []Row
	// Top is the requested size of an already-ranked result (ties retain order).
	Top int
}

type Row struct {
	Key    string
	Label  string
	Value  float64
	Cells  []any
	Labels map[string]string `json:",omitempty"`
}

func (d Dataset) project(name, kind string) (map[string]any, []string, error) {
	if len(d.Rows) == 0 || len(d.Rows) > 20 {
		return nil, nil, fmt.Errorf("展示需要 1–20 条完整记录，请缩小查询范围")
	}
	if d.Top == 0 {
		slices.SortStableFunc(d.Rows, func(a, b Row) int { return cmp.Compare(b.Value, a.Value) })
	}
	keys := make([]string, 0, len(d.Rows))
	for _, row := range d.Rows {
		keys = append(keys, row.Key)
	}
	fields := map[string]any{}
	switch name {
	case "Table":
		rows := make([][]any, 0, len(d.Rows))
		for _, row := range d.Rows {
			rows = append(rows, row.Cells)
		}
		fields["columns"], fields["rows"] = d.Columns, rows
	case "BarList", "Chart":
		if name == "Chart" && (kind == "gauge" || kind == "progress") {
			if len(d.Rows) != 1 || d.Unit != "%" || d.Rows[0].Value < 0 || d.Rows[0].Value > 100 {
				return nil, nil, fmt.Errorf("仪表和进度图需要单行 0–100 的百分数证据")
			}
			fields["value"], fields["unit"] = d.Rows[0].Value, d.Unit
			break
		}
		if name == "Chart" && !slices.Contains([]string{"bar", "stacked_bar", "pie", "donut"}, kind) {
			return nil, nil, fmt.Errorf("此图形无法从该证据还原，请使用 query 或改用表格")
		}
		items := make([]map[string]any, 0, len(d.Rows))
		for _, row := range d.Rows {
			items = append(items, map[string]any{"label": row.Label, "value": row.Value})
		}
		fields["items"] = items
		if d.Unit != "" {
			fields["unit"] = d.Unit
		}
		if name == "BarList" {
			fields["limit"] = cmp.Or(d.Top, len(items))
		}
	case "Stat":
		if len(d.Rows) != 1 {
			return nil, nil, fmt.Errorf("Stat 只能绑定一个值，请筛选或聚合")
		}
		fields["value"] = d.Rows[0].Value
		if d.Unit != "" {
			fields["unit"] = d.Unit
		}
	case "KeyValue":
		items := make([]map[string]any, 0, len(d.Rows))
		for _, row := range d.Rows {
			items = append(items, map[string]any{"label": row.Label, "value": strings.TrimSpace(fmt.Sprint(row.Value, " ", d.Unit))})
		}
		fields["items"] = items
	default:
		return nil, nil, fmt.Errorf("此组件不支持证据绑定")
	}
	return fields, keys, nil
}

// Labels joins the full label set in stable order. Keep enough context to
// disambiguate equal names in separate clusters and namespaces.
func Labels(labels map[string]string) (string, string) {
	key, _ := json.Marshal(labels)
	if len(labels) == 0 {
		return "{}", "{}"
	}
	var parts []string
	for k, v := range labels {
		parts = append(parts, fmt.Sprintf("%s=%q", k, v))
	}
	slices.Sort(parts)
	return string(key), strings.Join(parts, ", ")
}
