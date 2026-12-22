package assistant

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/genui"
)

// Deliberately select fields by tool and dimension. A model cannot request
// arbitrary JSON paths, or mark a partial result as the full distribution.
func boundData(step agent.Step, metric string, component map[string]json.RawMessage) (genui.Dataset, error) {
	d := genui.Dataset{Tool: step.Name, Ref: step.Ref}
	result := []byte(step.ResultContent())
	span, err := boundSourceSpan(step, result)
	if err != nil {
		return d, err
	}
	if span != nil {
		d.Start, d.End = span.Start.Unix(), span.End.Unix()
	}
	switch step.Name {
	case "get_service_overview":
		return boundServiceData(d, step, metric)
	case "log_stats":
		return boundLogData(d, result, span, metric)
	case "query_promql":
		return boundPromQLData(d, result, span, metric, component)
	default:
		return d, fmt.Errorf("该工具不支持表格或排行绑定")
	}
}

func boundSourceSpan(step agent.Step, result []byte) (*agent.Span, error) {
	var header struct {
		Window             *agent.Span
		At                 *time.Time
		Partial, Truncated bool
		Warnings           []json.RawMessage
		HasMore            bool `json:"has_more"`
		SearchLimit        bool `json:"search_limit_reached"`
	}
	if len(result) > 8<<20 || json.Unmarshal(result, &header) != nil || step.Observation != "" || header.Partial ||
		header.Truncated || header.HasMore || header.SearchLimit || len(header.Warnings) != 0 {
		return nil, fmt.Errorf("证据不完整，请缩小查询范围或改用运维视图")
	}
	span := header.Window
	if header.At != nil {
		if span != nil || step.Name != "query_promql" {
			return nil, fmt.Errorf("证据时间窗冲突")
		}
		span = &agent.Span{Start: *header.At, End: *header.At}
	}
	if span == nil {
		span = step.Span
	}
	if span != nil {
		if span.Start.IsZero() || span.End.IsZero() || span.Start.After(span.End) ||
			(step.Span != nil && (!span.Start.Equal(step.Span.Start) || !span.End.Equal(step.Span.End))) {
			return nil, fmt.Errorf("证据时间窗无效或不匹配")
		}
	}
	return span, nil
}

func boundServiceData(d genui.Dataset, step agent.Step, metric string) (genui.Dataset, error) {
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
	d.Metric, d.Unit, d.Top = "error_rate", "%", req.Top
	d.Columns = []string{"Service", "Status", "RPS", "Error rate"}
	for _, row := range ranking.Rows {
		pct := row.ErrorRate * 100
		key := row.ServiceLabel
		if row.Name != "" {
			b, _ := json.Marshal([]string{row.Environment, row.Namespace, row.Name})
			key = string(b)
		}
		d.Rows = append(d.Rows, genui.Row{Key: key, Label: row.ServiceLabel, Value: pct, Cells: []any{row.ServiceLabel, row.Status, row.RPS, fmt.Sprintf("%.2f%%", pct)}})
	}
	return d, nil
}

func boundLogData(d genui.Dataset, result []byte, span *agent.Span, metric string) (genui.Dataset, error) {
	d.Metric = cmp.Or(metric, "services")
	d.Unit = "lines"
	if d.Metric != "services" && d.Metric != "levels" {
		return d, fmt.Errorf("日志统计 metric 仅支持 services 或 levels")
	}
	var data struct {
		Total    *int64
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
	if json.Unmarshal(result, &data) != nil || span != nil && span.Instant() {
		return d, fmt.Errorf("日志统计不可用")
	}
	var total int64
	add := func(label string, count *int64) error {
		if count == nil || *count < 0 || *count > 1<<53-1-total {
			return fmt.Errorf("日志计数无效")
		}
		total += *count
		key := strings.TrimSuffix(d.Metric, "s")
		d.Rows = append(d.Rows, genui.Row{Key: label, Label: label, Value: float64(*count), Cells: []any{label, *count}, Labels: map[string]string{key: label}})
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
	if data.Total != nil && total != *data.Total {
		return d, fmt.Errorf("日志分布与同次查询总数不符")
	}
	return d, nil
}

func boundPromQLData(d genui.Dataset, result []byte, span *agent.Span, metric string, component map[string]json.RawMessage) (genui.Dataset, error) {
	var data struct {
		Mode, Query, Unit, Source string
		Items                     []struct {
			Labels map[string]string
			Value  *float64
			Unit   string
			Time   *time.Time
		}
		Series []struct {
			Labels        map[string]string
			Avg, Min, Max *float64
			Unit          string
			Points        *int
			Nulls         int               `json:"null_points"`
			Gaps          []json.RawMessage `json:"data_gaps"`
			OmittedGaps   int               `json:"omitted_data_gaps"`
		}
		Total, Shown  *int
		SeriesTotal   *int `json:"series_total"`
		SeriesShown   *int `json:"series_shown"`
		Omitted       int
		OmittedSeries int `json:"omitted_series"`
	}
	if json.Unmarshal(result, &data) != nil || strings.TrimSpace(data.Query) == "" || data.Omitted != 0 || data.OmittedSeries != 0 {
		return d, fmt.Errorf("需要完整的 PromQL 证据")
	}
	if source := strings.TrimSpace(data.Source); source != "" {
		d.DatasourceID = fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
	}
	for _, key := range []string{"title", "caption", "label"} {
		var title string
		if json.Unmarshal(component[key], &title) == nil && len(scopeConflicts([]map[string]any{{"id": "value", "title": title, "query": data.Query}})) != 0 {
			return d, fmt.Errorf("服务统计需限定入站请求口径")
		}
	}
	add := func(labels map[string]string, v *float64, unit string) error {
		if v == nil || labels == nil {
			return fmt.Errorf("序列缺少有效观测值")
		}
		unit = figureUnit("", cmp.Or(unit, data.Unit))
		if len(d.Rows) != 0 && unit != d.Unit || data.Unit != "" && unit != figureUnit("", data.Unit) {
			return fmt.Errorf("不同单位的序列不能共用同一指标列")
		}
		d.Unit = unit
		key, label := genui.Labels(labels)
		d.Rows = append(d.Rows, genui.Row{Key: key, Label: label, Value: *v, Cells: []any{label, *v}, Labels: labels})
		return nil
	}
	switch data.Mode {
	case "instant":
		if (span != nil && !span.Instant()) || data.Total != nil && *data.Total != len(data.Items) || data.Shown != nil && *data.Shown != len(data.Items) {
			return d, fmt.Errorf("瞬时查询的样本数量或时间不匹配")
		}
		d.Metric = cmp.Or(metric, "value")
		if d.Metric != "value" {
			return d, fmt.Errorf("瞬时查询仅支持 value")
		}
		for _, item := range data.Items {
			if item.Time != nil && (span == nil || !item.Time.Equal(span.End)) {
				return d, fmt.Errorf("瞬时样本与查询时刻不一致")
			}
			if err := add(item.Labels, item.Value, item.Unit); err != nil {
				return d, err
			}
		}
	case "range":
		if span != nil && span.Instant() || data.SeriesTotal != nil && *data.SeriesTotal != len(data.Series) || data.SeriesShown != nil && *data.SeriesShown != len(data.Series) {
			return d, fmt.Errorf("区间查询的序列数量或窗口不匹配")
		}
		d.Metric = cmp.Or(metric, "avg")
		if d.Metric != "min" && d.Metric != "max" && d.Metric != "avg" {
			return d, fmt.Errorf("区间查询仅支持 min、max 或 avg")
		}
		for _, s := range data.Series {
			if s.Points != nil && *s.Points <= 0 || s.Nulls != 0 || len(s.Gaps) != 0 || s.OmittedGaps != 0 {
				return d, fmt.Errorf("区间内有缺测，请使用保留缺口的趋势图")
			}
			value := map[string]*float64{"min": s.Min, "max": s.Max, "avg": s.Avg}[d.Metric]
			if err := add(s.Labels, value, s.Unit); err != nil {
				return d, err
			}
		}
	default:
		return d, fmt.Errorf("未知的 PromQL 结果类型")
	}
	d.Columns = []string{"Series", d.Metric}
	if d.Unit != "" {
		d.Columns[1] += " (" + d.Unit + ")"
	}
	return d, nil
}
