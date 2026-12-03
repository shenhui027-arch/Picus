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
	"picus/internal/topology"
	"picus/internal/topology/discover"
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

type changeItem = struct {
	Item    json.RawMessage
	Matched bool
}

type ChangeReader func(ctx context.Context, deviceIDs []int64, hostNames, componentNames []string, componentsResolved bool, start, end time.Time, limit int) ([]changeItem, error)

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

			scope, gaps := changeScope(ctx, graph, user, args.Object, args.Kind, hops)
			out := map[string]any{"object": args.Object, "matched_nodes": scope.nodes, "start": args.Start, "end": args.End, "topology_hops": hops}
			unknown := map[string][]json.RawMessage{}
			out["scope_unknown"] = unknown
			const limit = 15
			count, unknownCount := 0, 0
			for _, source := range []struct {
				name string
				read ChangeReader
			}{
				{"change_runs", readers.Runs}, {"change_records", readers.Records}, {"terminal_sessions", readers.Sessions},
				{"managed_deliveries", readers.Deliveries}, {"executed_actions", readers.Actions},
			} {
				items, err := source.read(ctx, scope.deviceIDs, scope.hostNames, scope.componentNames, len(scope.nodes) > 0, args.Start, args.End, limit+1)
				if err != nil {
					gaps = append(gaps, source.name+" 读取失败")
					continue
				}
				matched, uncertain := []json.RawMessage{}, []json.RawMessage{}
				for _, item := range items {
					if item.Matched {
						matched = append(matched, item.Item)
					} else {
						uncertain = append(uncertain, item.Item)
					}
				}
				if len(matched) > limit {
					gaps = append(gaps, source.name+" 仅显示最近 15 条")
					matched = matched[:limit]
				}
				if len(uncertain) > limit {
					gaps = append(gaps, source.name+" 范围不明的记录仅显示最近 15 条")
					uncertain = uncertain[:limit]
				}
				if len(uncertain) > 0 {
					unknown[source.name] = uncertain
					unknownCount += len(uncertain)
				}
				out[source.name] = matched
				count += len(matched)
			}
			out["gaps"] = gaps
			summary := fmt.Sprintf("找到 %d 条相关的 Picus 平台操作记录", count)
			if count == 0 && unknownCount == 0 {
				summary = "查询时间窗内相关对象没有 Picus 平台变更记录"
			}
			if len(gaps) > 0 {
				summary = fmt.Sprintf("找到 %d 条相关的 Picus 平台操作记录，部分范围未查全（%s）", count, strings.Join(gaps, "、"))
			}
			if unknownCount > 0 {
				note := fmt.Sprintf("另有 %d 条记录范围不明，未计入相关操作，不可作为已匹配证据", unknownCount)
				out["scope_unknown_note"] = note
				summary += "。" + note
			}
			res, err := result(out, summary)
			res.Span = &agent.Span{Start: args.Start, End: args.End}
			if count == 0 {
				res.Observation = agent.ObservationNoData
				if len(gaps) > 0 || unknownCount > 0 {
					res.Observation = agent.ObservationPartialScan
				}
				res.Conclusion = fmt.Sprintf("%s（%s 至 %s）。", summary, args.Start.Format(time.RFC3339), args.End.Format(time.RFC3339))
				res.ArchiveOnly = unknownCount == 0
			}
			return res, err
		})
}

type changeNode struct {
	ID        int64   `json:"id"`
	Kind      string  `json:"kind"`
	Name      string  `json:"name"`
	HostIDs   []int64 `json:"host_ids,omitempty"`
	DeviceIDs []int64 `json:"device_ids,omitempty"`
}

type changeSearchScope struct {
	nodes          []changeNode
	deviceIDs      []int64
	hostNames      []string
	componentNames []string
}

func changeScope(ctx context.Context, graph Topology, user auth.User, object, kind string, hops int) (changeSearchScope, []string) {
	var scope changeSearchScope
	scope.nodes = []changeNode{}
	// If the start cannot be resolved, its name can only locate unconfirmed candidates.
	name := strings.ToLower(object)
	if kind == "" || kind == string(discover.KindHost) {
		scope.hostNames = []string{name}
	}
	if kind != string(discover.KindHost) {
		scope.componentNames = []string{name}
	}
	if graph == nil {
		return scope, []string{"拓扑不可用，未查上下游"}
	}
	raw, err := graph.Query(ctx, user, agent.TopologyQuery{Node: object, NodeKind: kind, Direction: "both", Hops: hops, Limit: 100, Detail: true})
	if err != nil {
		return scope, []string{"未能定位拓扑起点，未查上下游"}
	}
	type edge struct {
		From     int64  `json:"from_id"`
		To       int64  `json:"to_id"`
		Relation string `json:"relation"`
	}
	var walk struct {
		Nodes        []changeNode `json:"nodes"`
		Edges        []edge       `json:"edges"`
		PendingEdges []edge       `json:"pending_edges"`
		Omitted      struct {
			Nodes map[string]int `json:"nodes"`
			Edges int            `json:"edges"`
		} `json:"omitted"`
		Warnings []json.RawMessage `json:"warnings"`
	}
	if json.Unmarshal(raw, &walk) != nil || len(walk.Nodes) == 0 {
		return scope, []string{"拓扑未返回节点，未查上下游"}
	}
	scope = changeSearchScope{nodes: walk.Nodes}
	nodesByID := make(map[int64]*changeNode, len(walk.Nodes))
	var newestHostID int64
	for i := range scope.nodes {
		node := &scope.nodes[i]
		nodesByID[node.ID] = node
		if node.Kind == string(discover.KindHost) {
			newestHostID = max(newestHostID, node.ID)
			scope.hostNames = append(scope.hostNames, strings.ToLower(node.Name))
		} else if node.Kind != "" {
			scope.componentNames = append(scope.componentNames, strings.ToLower(node.Name))
		}
	}
	// The agent's walk has topology IDs. The asset view provides their device IDs.
	if source, ok := graph.(interface {
		AssetsHaving(context.Context, int64) (*topology.Assets, error)
	}); ok && newestHostID > 0 {
		assets, err := source.AssetsHaving(ctx, newestHostID)
		if err == nil {
			for i := range scope.nodes {
				node := &scope.nodes[i]
				if node.Kind != string(discover.KindHost) {
					continue
				}
				asset, ok := assets.Node(node.ID)
				if ok && asset.ID == node.ID && asset.Kind == node.Kind && asset.DeviceID > 0 {
					node.DeviceIDs = []int64{asset.DeviceID}
					scope.deviceIDs = append(scope.deviceIDs, asset.DeviceID)
				}
			}
		}
	}
	for _, e := range slices.Concat(walk.Edges, walk.PendingEdges) {
		from, to := nodesByID[e.From], nodesByID[e.To]
		if e.Relation == string(discover.RunsOn) && from != nil && to != nil && to.Kind == string(discover.KindHost) {
			from.HostIDs = append(from.HostIDs, to.ID)
			from.DeviceIDs = append(from.DeviceIDs, to.DeviceIDs...)
		}
	}
	gaps := []string{}
	if len(scope.deviceIDs) < len(scope.hostNames) {
		gaps = append(gaps, "无法确定主机标识")
	}
	if len(walk.Omitted.Nodes) > 0 || walk.Omitted.Edges > 0 || len(walk.Warnings) > 0 {
		gaps = append(gaps, "上下游拓扑未查全")
	}
	return scope, gaps
}
