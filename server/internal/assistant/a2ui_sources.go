package assistant

import (
	"cmp"
	"encoding/json"
	"fmt"

	"picus/internal/agent"
	"picus/internal/genui"
)

// Deliberately select fields by tool and dimension. A model cannot request
// arbitrary JSON paths, or mark a partial result as the full distribution.
func boundData(step agent.Step, metric string, component map[string]json.RawMessage) (genui.Dataset, error) {
	var d genui.Dataset
	result := []byte(step.ResultContent())
	switch step.Name {
	case "get_service_overview":
		var req struct {
			Top int `json:"top_error_rate"`
		}
		if json.Unmarshal(step.Arguments, &req) != nil || req.Top < 1 || req.Top > 20 || cmp.Or(metric, "error_rate") != "error_rate" {
			return d, fmt.Errorf("需要 get_service_overview(top_error_rate=N) 的错误率排行")
		}
		ranking, ok := latestRanking([]agent.Step{step}, req.Top)
		if !ok {
			return d, fmt.Errorf("缺少有效的服务错误率排行")
		}
		var check struct {
			Services []struct {
				Rate *float64 `json:"error_rate"`
			} `json:"services"`
		}
		if json.Unmarshal(result, &check) != nil || len(check.Services) != len(ranking.Rows) {
			return d, fmt.Errorf("服务数据不完整")
		}
		d = genui.Dataset{Metric: "error_rate", Unit: "%", Top: req.Top, Columns: []string{"Service", "Status", "RPS", "Error rate"}}
		for i, row := range ranking.Rows {
			if check.Services[i].Rate == nil || row.ErrorRate < 0 || row.ErrorRate > 1 || row.RPS <= 0 {
				return d, fmt.Errorf("服务错误率缺失或无效")
			}
			pct := row.ErrorRate * 100
			key := row.ServiceLabel
			if row.Name != "" {
				b, _ := json.Marshal([]string{row.Environment, row.Namespace, row.Name})
				key = string(b)
			}
			d.Rows = append(d.Rows, genui.Row{Key: key, Label: row.ServiceLabel, Value: pct, Cells: []any{row.ServiceLabel, row.Status, row.RPS, fmt.Sprintf("%.2f%%", pct)}})
		}
	case "log_stats":
		d.Metric = cmp.Or(metric, "services")
		if d.Metric != "services" && d.Metric != "levels" {
			return d, fmt.Errorf("日志统计 metric 仅支持 services 或 levels")
		}
		var data struct {
			Services []struct {
				Service string
				Count   *int64
			}
			Levels []struct {
				Level string
				Count *int64
			}
			Other struct {
				Services int
				Count    int64
			} `json:"other_services"`
		}
		if json.Unmarshal(result, &data) != nil {
			return d, fmt.Errorf("日志统计不可用")
		}
		add := func(label string, count *int64) error {
			if count == nil || *count < 0 || *count > 1<<53-1 {
				return fmt.Errorf("日志计数无效")
			}
			d.Rows = append(d.Rows, genui.Row{Key: label, Label: label, Value: float64(*count), Cells: []any{label, *count}})
			return nil
		}
		if d.Metric == "levels" {
			d.Columns = []string{"Level", "Count"}
			for _, r := range data.Levels {
				if err := add(r.Level, r.Count); err != nil {
					return d, err
				}
			}
		} else {
			if data.Other.Services != 0 || data.Other.Count != 0 {
				return d, fmt.Errorf("服务分布被截断，请缩小查询范围")
			}
			d.Columns = []string{"Service", "Count"}
			for _, r := range data.Services {
				if err := add(r.Service, r.Count); err != nil {
					return d, err
				}
			}
		}
	case "query_promql":
		var data struct {
			Mode, Query string
			Items       []struct {
				Labels map[string]string
				Value  *float64
			}
			Series []struct {
				Labels        map[string]string
				Avg, Min, Max *float64
			}
			Omitted       int
			OmittedSeries int `json:"omitted_series"`
		}
		if json.Unmarshal(result, &data) != nil || data.Query == "" || data.Omitted != 0 || data.OmittedSeries != 0 {
			return d, fmt.Errorf("需要完整的 PromQL 证据")
		}
		var title string
		_ = json.Unmarshal(component["title"], &title)
		if title == "" {
			_ = json.Unmarshal(component["caption"], &title)
		}
		if len(scopeConflicts([]map[string]any{{"id": "value", "title": title, "query": data.Query}})) != 0 {
			return d, fmt.Errorf("服务统计需限定入站请求口径")
		}
		add := func(labels map[string]string, v *float64) error {
			if v == nil {
				return fmt.Errorf("序列缺少有效观测值")
			}
			key, label := genui.Labels(labels)
			d.Rows = append(d.Rows, genui.Row{Key: key, Label: label, Value: *v, Cells: []any{label, *v}})
			return nil
		}
		switch data.Mode {
		case "instant":
			d.Metric = cmp.Or(metric, "value")
			if d.Metric != "value" {
				return d, fmt.Errorf("瞬时查询仅支持 value")
			}
			for _, item := range data.Items {
				if err := add(item.Labels, item.Value); err != nil {
					return d, err
				}
			}
		case "range":
			d.Metric = cmp.Or(metric, "avg")
			if d.Metric != "min" && d.Metric != "max" && d.Metric != "avg" {
				return d, fmt.Errorf("区间查询仅支持 min、max 或 avg")
			}
			for _, s := range data.Series {
				value := map[string]*float64{"min": s.Min, "max": s.Max, "avg": s.Avg}[d.Metric]
				if err := add(s.Labels, value); err != nil {
					return d, err
				}
			}
		default:
			return d, fmt.Errorf("未知的 PromQL 结果类型")
		}
		d.Columns = []string{"Series", d.Metric}
	default:
		return d, fmt.Errorf("该工具不支持表格或排行绑定")
	}
	return d, nil
}
