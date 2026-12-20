package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/redact"
)

// RangeSeries is the console's series format, with [Unix milliseconds, value or null] samples.
type RangeSeries struct {
	Labels map[string]string `json:"labels"`
	Points [][2]any          `json:"points"`
}

// ErrSensitiveSnapshot must abort the entire panel, even when another query succeeded.
// The panel itself contains the original query and cannot safely be published.
var ErrSensitiveSnapshot = errors.New("指标查询或标签含敏感内容，请去掉敏感条件或聚合去掉敏感标签")

// SnapshotReader reads one absolute window from the source pinned for this presentation.
// Only fixed messages can leave this boundary. In particular, source URLs, warnings and
// upstream error bodies can all carry credentials.
type SnapshotReader func(ctx context.Context, query string, start, end int64, seriesLimit int) ([]RangeSeries, error)

// SnapshotReader enforces the same signed-in user restrictions as metrics/query_range.
// The caller bounds the number of reads and the set of possible windows.
func (m *Module) SnapshotReader(user auth.User) (SnapshotReader, error) {
	if !user.Can("viewer") || user.MustChangePassword {
		return nil, errors.New("当前用户无权读取指标，请改用文字说明")
	}
	// Cap the upstream body before the Prometheus library buffers and decodes it.
	reader := Module{source: m.source, maxBody: min(m.maxBody, 1<<20), timeout: m.timeout}
	prom, base, err := reader.promAPI()
	if err != nil {
		return nil, errors.New("指标数据源不可用，请改用文字说明")
	}
	sensitive := func(s string) bool {
		return strings.Contains(s, base.URL) || redactAuth(s, base.AuthHeader) != s
	}
	return func(ctx context.Context, query string, start, end int64, seriesLimit int) ([]RangeSeries, error) {
		if _, count := redact.String(query); count > 0 || sensitive(query) {
			return nil, ErrSensitiveSnapshot
		}
		tr := timeRange{time.Unix(start, 0), time.Unix(end, 0)}
		step := defaultStep(tr.seconds())
		ctx, cancel := context.WithTimeout(ctx, reader.timeout)
		defer cancel()
		matrix, warnings, err := reader.rangeMatrix(ctx, prom, expandIntervals(query, step), tr, step)
		if err != nil || len(warnings) != 0 {
			return nil, errors.New("未取得完整指标，请检查 PromQL、缩小范围或改用文字说明")
		}
		if len(matrix) > seriesLimit {
			return nil, fmt.Errorf("最多可显示 %d 条序列，请用聚合或筛选减少序列", seriesLimit)
		}
		if len(matrix) == 0 {
			return nil, errors.New("没有匹配的序列，请核对指标名、筛选条件和时间范围")
		}
		items := make([]RangeSeries, 0, len(matrix))
		for _, series := range matrix {
			if series == nil || len(series.Histograms) > 0 || len(series.Values) > tr.seconds()/step+1 {
				return nil, errors.New("数据不符合采样要求，请改用返回数值的聚合查询")
			}
			item := RangeSeries{Labels: labelMap(series.Metric), Points: make([][2]any, 0, len(series.Values))}
			var previous int64
			hasValue := false
			for _, sample := range series.Values {
				ms := int64(sample.Timestamp)
				if ms < start*1000 || ms > end*1000 || ms <= previous {
					return nil, errors.New("样本时间异常，请核对时间范围或改用文字说明")
				}
				previous = ms
				value := nullable(float64(sample.Value))
				hasValue = hasValue || value != nil
				item.Points = append(item.Points, [2]any{ms, value})
			}
			if !hasValue {
				return nil, errors.New("序列没有有效样本，请核对查询和时间范围")
			}
			for name, value := range item.Labels {
				if sensitive(name) || sensitive(value) {
					return nil, ErrSensitiveSnapshot
				}
			}
			labels, _ := json.Marshal(item.Labels)
			if _, count := redact.String(string(labels)); count > 0 {
				return nil, ErrSensitiveSnapshot
			}
			items = append(items, item)
		}
		return items, nil
	}, nil
}
