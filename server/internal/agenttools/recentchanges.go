package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
)

const RecentChangesName = "recent_changes"

const recentChangesSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "object": {"type": "string", "description": "主机、服务或组件的名称，或拓扑节点 ID。"},
    "kind": {"type": "string", "description": "可选的拓扑节点类型，用于区分同名对象。"},
    "start": {"type": "string", "description": "查询开始时间，RFC3339。"},
    "end": {"type": "string", "description": "查询结束时间，RFC3339。"}
  },
  "required": ["object", "start", "end"]
}`

type ChangeReader func(context.Context, []string, time.Time, time.Time, int) ([]json.RawMessage, error)

type ChangeReaders struct {
	Runs, Records, Sessions, Deliveries, Actions ChangeReader
}

// RecentChanges gives investigations a summary of Picus operations without exposing their payloads.
func RecentChanges(graph Topology, hops int, readers ChangeReaders) agent.Tool {
	return tool(RecentChangesName, "变更", []string{"变更记录", "变更运行", "终端会话", "配置下发"},
		brief("按对象、拓扑上下游和时间查询 Picus 平台变更。"),
		"查看对象、它依赖的对象（如承载主机和数据库）及依赖它的对象的变更运行、变更记录、终端会话、托管下发和已执行的动作。只覆盖通过 Picus 平台进行并留有记录的操作。变更在时间上相关不等于导致了故障。",
		recentChangesSchema, func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				Object string    `json:"object"`
				Kind   string    `json:"kind"`
				Start  time.Time `json:"start"`
				End    time.Time `json:"end"`
			}
			if err := decodeArgs(raw, &args); err != nil {
				return agent.ToolResult{}, err
			}
			args.Object = strings.TrimSpace(args.Object)
			if args.Object == "" || strings.ContainsRune(args.Object, 0) || args.Start.IsZero() || !args.End.After(args.Start) {
				return agent.ToolResult{}, userError("请提供对象与有效的 RFC3339 开始、结束时间")
			}
			if args.Kind != "" && !topologyNodeKind(args.Kind) {
				return agent.ToolResult{}, userError("不支持的拓扑节点类型：%q", args.Kind)
			}

			names, topologyGap := changeScope(ctx, graph, user, args.Object, args.Kind, hops)
			gaps := []string{}
			if topologyGap != "" {
				gaps = append(gaps, topologyGap)
			}
			out := map[string]any{"object": args.Object, "matched_names": names, "start": args.Start, "end": args.End, "topology_hops": hops}
			const limit = 15
			count := 0
			for _, source := range []struct {
				name string
				read ChangeReader
			}{
				{"change_runs", readers.Runs}, {"change_records", readers.Records}, {"terminal_sessions", readers.Sessions},
				{"managed_deliveries", readers.Deliveries}, {"executed_actions", readers.Actions},
			} {
				items, err := source.read(ctx, names, args.Start, args.End, limit+1)
				switch {
				case err != nil:
					gaps = append(gaps, source.name+" 读取失败")
					continue
				case len(items) > limit:
					gaps = append(gaps, source.name+" 仅显示最近 15 条")
					items = items[:limit]
				case items == nil:
					items = []json.RawMessage{}
				}
				out[source.name] = items
				count += len(items)
			}
			out["gaps"] = gaps
			summary := fmt.Sprintf("找到 %d 条相关的 Picus 平台操作记录", count)
			if count == 0 {
				summary = "查询时间窗内相关对象没有 Picus 平台变更记录"
			}
			if len(gaps) > 0 {
				summary = fmt.Sprintf("找到 %d 条 Picus 平台操作记录，部分范围未查全", count)
			}
			res, err := result(out, summary)
			res.Span = &agent.Span{Start: args.Start, End: args.End}
			if count == 0 {
				res.Observation = agent.ObservationNoData
				if len(gaps) > 0 {
					res.Observation = agent.ObservationPartialScan
				}
				res.Conclusion = fmt.Sprintf("%s（%s 至 %s）。", summary, args.Start.Format(time.RFC3339), args.End.Format(time.RFC3339))
				res.ArchiveOnly = true
			}
			return res, err
		})
}

func changeScope(ctx context.Context, graph Topology, user auth.User, object, kind string, hops int) ([]string, string) {
	names := []string{strings.ToLower(object)}
	if graph == nil {
		return names, "拓扑不可用，未查上下游"
	}
	raw, err := graph.Query(ctx, user, agent.TopologyQuery{Node: object, NodeKind: kind, Direction: "both", Hops: hops, Limit: 100})
	if err != nil {
		return names, "未能定位拓扑起点，未查上下游"
	}
	var scope struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
		Omitted struct {
			Nodes map[string]int `json:"nodes"`
		} `json:"omitted"`
		Warnings []json.RawMessage `json:"warnings"`
	}
	if json.Unmarshal(raw, &scope) != nil || len(scope.Nodes) == 0 {
		return names, "拓扑未返回节点，未查上下游"
	}
	for _, node := range scope.Nodes {
		if node.Name != "" {
			names = append(names, strings.ToLower(node.Name))
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(scope.Omitted.Nodes) > 0 || len(scope.Warnings) > 0 {
		return names, "上下游拓扑未查全"
	}
	return names, ""
}
