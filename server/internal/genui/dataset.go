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
	Ref     string   `json:"ref"`
	Tool    string   `json:"tool"`
	Metric  string   `json:"metric,omitempty"`
	RowKeys []string `json:"row_keys,omitempty"`
}

// Dataset is built by a trusted source adapter, never decoded from a panel.
// Values use the display unit at source precision. Cells use the same order.
type Dataset struct {
	Metric  string
	Unit    string
	Columns []string
	Rows    []Row
	// Top is the requested size of an already-ranked result (ties retain order).
	Top int
}

type Row struct {
	Key   string
	Label string
	Value float64
	Cells []any
}

func (d Dataset) Project(name, kind string) (map[string]any, []string, error) {
	if len(d.Rows) == 0 || len(d.Rows) > 20 {
		return nil, nil, fmt.Errorf("展示需要 1–20 条完整记录，请缩小查询范围")
	}
	if d.Top == 0 {
		slices.SortStableFunc(d.Rows, func(a, b Row) int { return cmp.Compare(b.Value, a.Value) })
	}
	keys := make([]string, 0, len(d.Rows))
	seen := map[string]bool{}
	for _, row := range d.Rows {
		if row.Key == "" || seen[row.Key] || strings.TrimSpace(row.Label) == "" || len(row.Cells) != len(d.Columns) {
			return nil, nil, fmt.Errorf("证据的行标识缺失、重复或记录不完整")
		}
		seen[row.Key] = true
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
		if name == "Chart" && kind != "bar" {
			return nil, nil, fmt.Errorf("引用数据集的 Chart 仅支持 bar")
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
