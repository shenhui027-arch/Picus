package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/genui"
	"picus/internal/telemetry"
)

const (
	a2uiMaxSnapshotBytes = 256 << 10 // combined evidence in one step
	a2uiMaxSeries        = 8
)

type uiPresentation struct {
	uiBindings
	Failures       map[string]string           `json:"failures,omitempty"`
	ScopeConflicts []string                    `json:"scope_conflicts,omitempty"`
	Conflicts      []string                    `json:"ranking_conflicts,omitempty"`
	Rankings       map[string]uiServiceRanking `json:"service_rankings,omitempty"`
	Version        int                         `json:"version"`
	Snapshots      map[string]uiSnapshot       `json:"snapshots"`
}

type uiSnapshot struct {
	Denominator  *float64                `json:"denominator,omitempty"`
	BucketReduce string                  `json:"bucket_reduce,omitempty"`
	Start        int64                   `json:"start"`
	End          int64                   `json:"end"`
	Query        string                  `json:"query"`
	Source       string                  `json:"source"`
	Items        []telemetry.RangeSeries `json:"items"`
}

type uiWindow struct {
	query   string
	seconds int64
}

// Owned by one reply's showing, serialized by its budget lock. Only successfully
// published samples survive to the next panel. No cross-user or cross-turn cache.
type uiSnapshotTurn struct {
	user    auth.User
	read    telemetry.SnapshotReader
	end     int64
	windows map[uiWindow]uiSnapshot
	units   map[string]string
}

func (s *showing) snapshotUI(ctx context.Context, user auth.User, args showUIArgs) (json.RawMessage, []string, error) {
	turn := &s.metrics
	presentation := uiPresentation{Version: genui.PresentationVersion, uiBindings: args.bound, Rankings: args.rankings, Snapshots: make(map[string]uiSnapshot), Failures: make(map[string]string)}
	if len(presentation.Frozen) != 0 {
		presentation.Materialized = nil
	}
	readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	type result struct {
		snap uiSnapshot
		err  error
	}
	attempts := make(map[uiWindow]result)
	accepted := make(map[uiWindow]uiSnapshot)
	units := make(map[string]string)
	var firstFailure error
	var missing []string
	for i, component := range args.Components {
		var name, query, id, kind, span, legend, unit string
		_ = json.Unmarshal(component["query"], &query)
		query = strings.TrimSpace(query)
		if query == "" {
			continue
		}
		_ = json.Unmarshal(component["id"], &id)
		if !args.visible[id] {
			continue
		}
		_ = json.Unmarshal(component["component"], &name)
		_ = json.Unmarshal(component["kind"], &kind)
		_ = json.Unmarshal(component["range"], &span)
		_ = json.Unmarshal(component["legend"], &legend)
		_ = json.Unmarshal(component["unit"], &unit)
		unit = figureUnit(kind, unit)
		key := uiWindow{query, uiRangeSeconds(span)}
		if turn.read == nil {
			if s.module == nil || s.module.metrics == nil {
				return nil, nil, &agent.UserError{Message: "未连接指标数据源，请改用文字说明"}
			}
			read, err := s.module.metrics.SnapshotReader(user)
			if err != nil {
				return nil, nil, &agent.UserError{Message: err.Error()}
			}
			*turn = uiSnapshotTurn{user: user, read: read, end: time.Now().Unix(), windows: make(map[uiWindow]uiSnapshot), units: make(map[string]string)}
		}
		if turn.user != user {
			return nil, nil, &agent.UserError{Message: "访问身份已变更，请重新查询"}
		}
		snapshot, ok := turn.windows[key]
		var err error
		if !ok {
			attempt, tried := attempts[key]
			if !tried {
				start := turn.end - key.seconds
				items, readErr := turn.read(readCtx, query, start, turn.end, a2uiMaxSeries)
				if errors.Is(readErr, telemetry.ErrSensitiveSnapshot) {
					return nil, nil, &agent.UserError{Message: readErr.Error()}
				}
				attempt = result{uiSnapshot{Start: start, End: turn.end, Query: query, Source: "Prometheus", Items: items}, readErr}
				attempts[key] = attempt
			}
			snapshot, err = attempt.snap, attempt.err
		}
		// Availability and visual suitability are distinct. Recheck the series
		// contract for each use, including an endpoint read of a cached trend.
		code := "query_failed"
		if err == nil {
			code = "invalid_series"
			err = validateSnapshotSeries(name, kind, legend, snapshot)
		}
		if err == nil && unit != "" {
			previous := turn.units[query]
			if previous == "" {
				previous = units[query]
			}
			if previous != "" && previous != unit {
				code = "unit_conflict"
				err = errors.New("同一查询的单位不一致，请核对单位和换算公式")
			} else {
				units[query] = unit
			}
		}
		if err != nil {
			if firstFailure == nil {
				firstFailure = &agent.UserError{Message: fmt.Sprintf("界面未显示，components[%d]：%s", i, err)}
			}
			presentation.Failures[id] = code
			missing = append(missing, fmt.Sprintf("components[%d] (%s)", i, code))
			continue
		}
		accepted[key] = snapshot
		if kind == "heatmap" {
			// Rendering policy belongs to the figure, never to the cached raw series.
			snapshot.BucketReduce = "last"
		}
		if kind == "pie" || kind == "donut" {
			total := snapshotTotal(snapshot)
			snapshot.Denominator = &total
		}
		presentation.Snapshots[id] = snapshot
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if len(accepted) == 0 && len(args.rankings) == 0 && len(args.bound.Bindings) == 0 {
		return nil, nil, firstFailure
	}
	out, err := json.Marshal(presentation)
	if err != nil || len(out) > a2uiMaxSnapshotBytes {
		return nil, nil, &agent.UserError{Message: "界面快照过大，请减少组件或用聚合减少序列后重试"}
	}
	maps.Copy(turn.windows, accepted)
	maps.Copy(turn.units, units)
	return out, missing, nil
}

func figureUnit(kind, unit string) string {
	unit = strings.TrimSpace(unit)
	switch strings.ToLower(unit) {
	case "percent", "pct":
		unit = "%"
	case "ratio":
		unit = "ratio"
	case "sec", "seconds", "second":
		unit = "s"
	case "milliseconds":
		unit = "ms"
	case "":
		if kind == "gauge" || kind == "progress" {
			unit = "%"
		}
	}
	return unit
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
	}
	if pie {
		total := snapshotTotal(snap)
		if total <= 0 || math.IsInf(total, 0) || math.IsNaN(total) || snap.Denominator != nil && *snap.Denominator != total {
			return fmt.Errorf("各项总和无效，无法计算占比，请换用柱状图")
		}
	}
	return nil
}

// Only called after every series has a numeric observation at the same endpoint.
func snapshotTotal(snap uiSnapshot) float64 {
	var total float64
	for _, series := range snap.Items {
		total += series.Points[len(series.Points)-1][1].(float64)
	}
	return total
}
