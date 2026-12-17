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
	Conflicts []string                    `json:"ranking_conflicts,omitempty"`
	Rankings  map[string]uiServiceRanking `json:"service_rankings,omitempty"`
	Version   int                         `json:"version"`
	Snapshots map[string]uiSnapshot       `json:"snapshots"`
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
		seconds := map[string]int64{"": 3600, "15m": 900, "1h": 3600, "6h": 21600, "24h": 86400, "7d": 604800}[span]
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
		if len(snapshot.Items) > 1 && (name == "Sparkline" || kind == "gauge" || kind == "progress") {
			return nil, &agent.UserError{Message: fmt.Sprintf("界面未显示，components[%d] 只能显示一条序列，请用聚合或筛选减少序列", i)}
		}
		if kind == "bar" || kind == "stacked_bar" || kind == "pie" || kind == "donut" {
			var legend string
			_ = json.Unmarshal(component["legend"], &legend)
			labels := map[string]bool{}
			positive := false
			for _, series := range snapshot.Items {
				label := displayLegend(legend, series.Labels)
				if labels[label] {
					return nil, &agent.UserError{Message: fmt.Sprintf("components[%d] 产生同名序列，请调整图例或聚合查询", i)}
				}
				labels[label] = true
				if kind == "pie" || kind == "donut" {
					for j := len(series.Points) - 1; j >= 0; j-- {
						if value, ok := series.Points[j][1].(float64); ok {
							if value < 0 {
								return nil, &agent.UserError{Message: "饼图不能包含负数，请换用柱状图"}
							}
							positive = positive || value > 0
							break
						}
					}
				}
			}
			if (kind == "pie" || kind == "donut") && !positive {
				return nil, &agent.UserError{Message: "各项均为零，无法计算占比，请换用柱状图"}
			}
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
