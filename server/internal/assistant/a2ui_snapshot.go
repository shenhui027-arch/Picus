package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/telemetry"
)

const (
	a2uiMaxSnapshotBytes = 256 << 10 // combined evidence in one step
	a2uiMaxSeries        = 8
)

type uiPresentation struct {
	ScopeConflicts []string                    `json:"scope_conflicts,omitempty"`
	Conflicts      []string                    `json:"ranking_conflicts,omitempty"`
	Rankings       map[string]uiServiceRanking `json:"service_rankings,omitempty"`
	Version        int                         `json:"version"`
	Snapshots      map[string]uiSnapshot       `json:"snapshots"`
}

type uiSnapshot struct {
	Start  int64                   `json:"start"`
	End    int64                   `json:"end"`
	Query  string                  `json:"query"`
	Source string                  `json:"source"`
	Items  []telemetry.RangeSeries `json:"items"`
}

// snapshotUI runs after checkShowUI has validated the catalog, tree and query budget.
// Nothing is published until every requested figure can be reproduced from its own data.
func (m *Module) snapshotUI(ctx context.Context, user auth.User, args showUIArgs) (json.RawMessage, error) {
	type window struct {
		query string
		start int64
	}
	cache := make(map[window]uiSnapshot)
	presentation := uiPresentation{Version: 1, Rankings: args.rankings, Snapshots: make(map[string]uiSnapshot)}
	end := time.Now().Unix()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var read telemetry.SnapshotReader
	for i, component := range args.Components {
		var name, query, id, kind, span string
		_ = json.Unmarshal(component["component"], &name)
		if name != "Chart" && name != "Sparkline" && name != "BarList" {
			continue
		}
		_ = json.Unmarshal(component["query"], &query)
		query = strings.TrimSpace(query)
		if query == "" {
			continue
		}
		_ = json.Unmarshal(component["id"], &id)
		if !args.visible[id] {
			continue
		}
		_ = json.Unmarshal(component["kind"], &kind)
		_ = json.Unmarshal(component["range"], &span)
		seconds := uiRangeSeconds(span)
		key := window{query, end - seconds}
		if read == nil {
			if m.metrics == nil {
				return nil, &agent.UserError{Message: "未连接指标数据源，请改用文字说明"}
			}
			var err error
			read, err = m.metrics.SnapshotReader(user)
			if err != nil {
				return nil, &agent.UserError{Message: err.Error()}
			}
		}
		snapshot, ok := cache[key]
		if !ok {
			items, err := read(ctx, query, key.start, end, a2uiMaxSeries)
			if err != nil {
				return nil, &agent.UserError{Message: fmt.Sprintf("界面未显示，components[%d]：%s", i, err)}
			}
			snapshot = uiSnapshot{Start: key.start, End: end, Query: query, Source: "Prometheus", Items: items}
			cache[key] = snapshot
		}
		var legend string
		_ = json.Unmarshal(component["legend"], &legend)
		if err := validateSnapshotSeries(name, kind, legend, snapshot); err != nil {
			return nil, &agent.UserError{Message: fmt.Sprintf("界面未显示，components[%d]：%s", i, err)}
		}
		presentation.Snapshots[id] = snapshot
	}
	if len(cache) == 0 && len(args.rankings) == 0 {
		return nil, nil
	}
	out, err := json.Marshal(presentation)
	if err != nil || len(out) > a2uiMaxSnapshotBytes {
		return nil, &agent.UserError{Message: "界面快照过大，请减少组件或用聚合减少序列后重试"}
	}
	return out, nil
}

func uiRangeSeconds(span string) int64 {
	return map[string]int64{"": 3600, "15m": 900, "1h": 3600, "6h": 21600, "24h": 86400, "7d": 604800}[span]
}

// Trends can have gaps. A comparison or current reading must use the actual
// endpoint of this range, never the last available sample of each series.
func validateSnapshotSeries(name, kind, legend string, snap uiSnapshot) error {
	single := name == "Sparkline" || kind == "gauge" || kind == "progress"
	if len(snap.Items) == 0 || len(snap.Items) > a2uiMaxSeries || single && len(snap.Items) != 1 {
		return fmt.Errorf("序列数量不符合要求，请调整聚合或筛选条件")
	}
	pie := kind == "pie" || kind == "donut"
	current := pie || name == "BarList" || kind == "bar" || kind == "stacked_bar" || kind == "gauge" || kind == "progress"
	labels := map[string]bool{}
	positive := false
	for _, series := range snap.Items {
		label := displayLegend(legend, series.Labels)
		if labels[label] {
			return fmt.Errorf("产生同名序列，请调整图例或聚合查询")
		}
		labels[label] = true
		if !current {
			continue
		}
		if len(series.Points) == 0 {
			return fmt.Errorf("缺少采样数据")
		}
		last := series.Points[len(series.Points)-1]
		// The reader supplies int64, while persisted JSON decodes to float64.
		value, ok := last[1].(float64)
		if !ok || (last[0] != snap.End*1000 && last[0] != float64(snap.End*1000)) {
			return fmt.Errorf("时间窗口结束时缺少有效样本，请调整查询或改用趋势图")
		}
		if pie && value < 0 {
			return fmt.Errorf("饼图不能包含负数，请换用柱状图")
		}
		positive = positive || value > 0
	}
	if pie && !positive {
		return fmt.Errorf("各项均为零，无法计算占比，请换用柱状图")
	}
	return nil
}
