package genui

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// Bind applies only exact dimension matches and closed arithmetic operations.
// The input is the trusted tool projection. Never accept model-supplied cells,
// subtotals, denominators, timestamps, units, or expressions as evidence.
func (d Dataset) Bind(name, kind, aggregate string, filter map[string]string) (map[string]any, Binding, error) {
	b := Binding{Ref: d.Ref, Tool: d.Tool, Metric: d.Metric, Unit: d.Unit, Start: d.Start, End: d.End,
		DatasourceID: d.DatasourceID, Filter: filter, Aggregate: aggregate, Origin: "source"}
	if d.Ref == "" || d.Tool == "" || d.Metric == "" || len(d.Columns) < 2 || len(d.Rows) == 0 || len(d.Rows) > 100 ||
		d.Start < 0 || d.End < d.Start || d.End > 8_640_000_000_000 || (d.Start == 0) != (d.End == 0) {
		return nil, b, fmt.Errorf("证据标识、时间窗或数据行不完整")
	}
	pie := name == "Chart" && (kind == "pie" || kind == "donut")
	if (pie || aggregate != "" || len(filter) != 0) && d.Start == 0 {
		return nil, b, fmt.Errorf("证据缺少查询时间，无法核验筛选或聚合范围")
	}
	if d.Top > 0 && (len(filter) != 0 || aggregate != "" || pie) {
		return nil, b, fmt.Errorf("已截取的服务排行不能再次筛选、聚合或计算占比")
	}
	if len(filter) > 8 {
		return nil, b, fmt.Errorf("最多筛选 8 个维度")
	}
	for key := range filter {
		if strings.TrimSpace(key) == "" || uiReserved(key) {
			return nil, b, fmt.Errorf("筛选字段无效")
		}
	}
	var rows []Row
	seen := make(map[string]bool, len(d.Rows))
	for _, row := range d.Rows {
		if row.Key == "" || seen[row.Key] || strings.TrimSpace(row.Label) == "" || len(row.Cells) != len(d.Columns) ||
			math.IsNaN(row.Value) || math.IsInf(row.Value, 0) {
			return nil, b, fmt.Errorf("证据的行标识缺失、重复或记录不完整")
		}
		seen[row.Key] = true
		match := true
		for key, expected := range filter {
			if v, ok := row.Labels[key]; !ok || v != expected {
				match = false
				break
			}
		}
		if match {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, b, fmt.Errorf("筛选后没有匹配的证据，请核对维度和值")
	}
	d.Rows = rows
	b.Inputs = len(rows)
	if len(filter) != 0 || aggregate != "" || pie {
		b.Origin = "derived"
	}
	if pie && aggregate != "" && aggregate != "share" {
		return nil, b, fmt.Errorf("饼图需要完整的各分类数据")
	}
	if aggregate != "" || pie {
		if err := d.reduce(&b, pie); err != nil {
			return nil, b, err
		}
	}
	props, keys, err := d.project(name, kind)
	b.Unit, b.RowKeys = d.Unit, keys
	return props, b, err
}

func (d *Dataset) reduce(b *Binding, pie bool) error {
	if (pie || b.Aggregate == "sum" || b.Aggregate == "share") && (d.Unit == "%" || d.Unit == "ratio") {
		return fmt.Errorf("比例不是可加的计数，请改用原始分子和分母")
	}
	sum, lo, hi := 0.0, d.Rows[0].Value, d.Rows[0].Value
	for _, row := range d.Rows {
		if (pie || b.Aggregate == "share") && row.Value < 0 {
			return fmt.Errorf("占比不能使用负数")
		}
		sum += row.Value
		lo, hi = min(lo, row.Value), max(hi, row.Value)
	}
	if pie || b.Aggregate == "share" || b.Aggregate == "sum" || b.Aggregate == "avg" {
		if math.IsInf(sum, 0) || math.IsNaN(sum) || d.Unit == "lines" && sum > 1<<53-1 {
			return fmt.Errorf("聚合结果超出可准确表示的范围")
		}
	}
	if pie || b.Aggregate == "share" {
		if sum <= 0 {
			return fmt.Errorf("分母必须大于零")
		}
		b.Denominator = &sum
		if b.Aggregate == "share" {
			d.Unit = "%"
			d.Columns = []string{d.Columns[0], "Share (%)"}
			for i, row := range d.Rows {
				v := row.Value / sum * 100
				d.Rows[i].Value, d.Rows[i].Cells = v, []any{row.Label, v}
			}
		}
		return nil
	}
	var value float64
	switch b.Aggregate {
	case "sum":
		value = sum
	case "avg":
		n := float64(len(d.Rows))
		value, b.Denominator = sum/n, &n
	case "min":
		value = lo
	case "max":
		value = hi
	case "count":
		value, d.Unit = float64(len(d.Rows)), "rows"
	default:
		return fmt.Errorf("aggregate 仅支持 sum、avg、min、max、count、share")
	}
	label := b.Aggregate + "(" + d.Metric + ")"
	key, _ := json.Marshal([]any{d.Metric, b.Aggregate, b.Filter})
	d.Columns = []string{"Metric", cmp.Or(d.Unit, "Value")}
	d.Rows = []Row{{Key: string(key), Label: label, Value: value, Cells: []any{label, value}}}
	return nil
}
