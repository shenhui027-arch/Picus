package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/topology"
)

const topologySchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "node": {"type": "string", "description": "起点的名称或 ID；同名时可写「名称@主机」，也可用 kind 指定起点类型。仍有多个候选时，使用返回的 ID；只查概览时可省略。"},
    "kind": {"type": "string", "enum": ["application", "service", "process", "workload", "middleware", "external", "cluster", "host", "container", "network_device", "interface"], "description": "起点的节点类型，用于区分同名节点，例如同一主机上的 service 和 container。需同时提供 node。"},
    "direction": {"type": "string", "enum": ["downstream", "upstream", "both"], "default": "both", "description": "上游按当前有效依赖推算潜在影响，冗余路径不继续传播。下游和双向查询可查看原始观测，只有 TCP 连接或监控记录不能判定业务依赖。"},
    "relations": {"type": "array", "items": {"type": "string", "enum": ["calls", "depends_on", "talks_to", "runs_on", "belongs_to", "connects", "monitors"]}, "description": "只沿指定关系遍历；上游排除纯 TCP、监控和待确认关系。查看原始连接用 both，查看监控还需显式指定 monitors。"},
    "kinds": {"type": "array", "items": {"type": "string", "enum": ["application", "service", "process", "workload", "middleware", "external", "cluster", "host", "container", "network_device", "interface"]}, "description": "只列出指定类型的节点和起点，遍历仍可经过其他类型。"},
    "hops": {"type": "integer", "minimum": 1, "maximum": 5, "default": 2, "description": "最多向外走几跳。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "最多列出几个节点；省略时使用平台配置。"},
    "detail": {"type": "boolean", "description": "返回数据来源和最后观测时间。"},
    "depth": {"type": "integer", "minimum": 1, "maximum": 5, "description": "兼容旧调用；未给 hops 时等同于 hops。"},
    "impact": {"type": "boolean", "description": "兼容旧调用；true 等同于 direction 为 upstream。"}
  }
}`

type topologyDigest struct {
	Node struct {
		Name     string `json:"name"`
		Presence string `json:"presence"`
	} `json:"node"`
	Direction    string            `json:"direction"`
	Hops         int               `json:"hops"`
	Nodes        []json.RawMessage `json:"nodes"`
	Edges        []json.RawMessage `json:"edges"`
	PendingEdges []json.RawMessage `json:"pending_edges"`
	Omitted      json.RawMessage   `json:"omitted"`
	Warnings     []json.RawMessage `json:"warnings"`
}

func (t *toolset) getTopology() agent.Tool {
	out := tool("get_topology", "拓扑", []string{"依赖图", "影响范围", "dependency", "service map"},
		brief("从指定节点按方向、关系、类型和跳数查拓扑，由近到远列出有限结果；省略节点可看概览。"),
		"从节点按方向和跳数遍历，可筛选关系与节点类型；不给 node 只返回数量、入口服务和异常节点等概览。"+
			"结果由近到远排列且有上限，省略的节点按类型计数，可用已列节点的 id 作为 node 继续展开。"+
			"presence 与 state：online 在线，disconnected 断开，unknown 无法确认，pending 待确认（一端重新上线后还没有新流量，单列在 pending_edges）；长期无流量的连线不返回。"+
			"查不到的依赖关系如实告诉用户，不要凭印象推测。",
		topologySchema, t.runTopology)
	out.Digest = digestOf(t.verdicts, func(v *topologyDigest) (any, string) {
		// Only a walk that reached nothing beyond its start is a no-data result; an overview, a
		// truncated walk, a node that cannot be confirmed or any warning keeps the full result.
		if v.Node.Name == "" || v.Node.Presence == "unknown" || v.Hops < 1 || len(v.Nodes) != 1 ||
			len(v.Edges) != 0 || len(v.PendingEdges) != 0 || len(v.Omitted) != 0 || len(v.Warnings) != 0 {
			return nil, ""
		}
		side := map[string]string{"downstream": "下游", "upstream": "上游"}[v.Direction]
		if side == "" {
			side = "上下游"
		}
		return nil, noDataConclusion("get_topology", fmt.Sprintf("节点「%s」", v.Node.Name), "本次查询中",
			fmt.Sprintf("拓扑%s，向外 %d 跳", side, v.Hops), "没有发现符合条件的相连节点", "这里只检查平台当前记录的拓扑关系。")
	})
	return out
}

func (t *toolset) runTopology(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Node      string   `json:"node"`
		Kind      string   `json:"kind"`
		Direction string   `json:"direction"`
		Relations []string `json:"relations"`
		Kinds     []string `json:"kinds"`
		Hops      *int     `json:"hops"`
		Limit     *int     `json:"limit"`
		Detail    bool     `json:"detail"`
		Depth     *int     `json:"depth"`
		Impact    bool     `json:"impact"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	q := agent.TopologyQuery{
		Node: strings.TrimSpace(a.Node), NodeKind: a.Kind, Direction: a.Direction, Relations: a.Relations,
		Kinds: a.Kinds, Hops: 2, Detail: a.Detail,
	}
	if q.Direction == "" {
		q.Direction = "both"
	}
	if a.Impact {
		q.Direction = "upstream"
	}
	switch q.Direction {
	case "downstream", "upstream", "both":
	default:
		return agent.ToolResult{}, userError("direction 只能是 downstream、upstream 或 both：%q", q.Direction)
	}
	if q.Direction != "both" && q.Node == "" {
		return agent.ToolResult{}, userError("查遍历需要用 node 指明起点")
	}
	if q.NodeKind != "" {
		if q.Node == "" {
			return agent.ToolResult{}, userError("kind 需与 node 一起提供")
		}
		if !topologyNodeKind(q.NodeKind) {
			return agent.ToolResult{}, userError("kind 不支持此节点类型：%q", q.NodeKind)
		}
	}
	if a.Hops != nil {
		q.Hops = *a.Hops
	} else if a.Depth != nil {
		q.Hops = *a.Depth
	}
	if q.Hops < 1 || q.Hops > 5 {
		return agent.ToolResult{}, userError("hops 需要在 1 到 5 之间")
	}
	if a.Limit != nil {
		q.Limit = *a.Limit
		if q.Limit < 1 || q.Limit > 100 {
			return agent.ToolResult{}, userError("limit 需要在 1 到 100 之间")
		}
	}
	for _, relation := range q.Relations {
		switch relation {
		case "calls", "depends_on", "talks_to", "runs_on", "belongs_to", "connects", "monitors":
		default:
			return agent.ToolResult{}, userError("relations 包含不支持的关系：%q", relation)
		}
	}
	for _, kind := range q.Kinds {
		if !topologyNodeKind(kind) {
			return agent.ToolResult{}, userError("kinds 包含不支持的节点类型：%q", kind)
		}
	}
	if t.topology == nil {
		return agent.ToolResult{}, &agent.UserError{Message: "拓扑尚未可用：拓扑模块还没有接入，暂时无法查询依赖关系与影响面"}
	}
	out, err := t.topology.Query(ctx, user, q)
	var missing *topology.NodeNotFoundError
	if errors.As(err, &missing) {
		res, err := result(map[string]any{"node": missing.Name, "found": false, "note": "平台拓扑里" + missing.Error()}, "拓扑里没有这个节点")
		if q.NodeKind != "" {
			// A typed miss says nothing about a node of the same name and a different kind.
			return res, err
		}
		res.Observation = agent.ObservationNotFound
		// ExactObjectNames uses instance for a generic name and also extracts the host from host:port.
		res.Targets = []agent.Target{{Labels: map[string]string{"instance": missing.Name}}}
		return res, err
	}
	var hostUnknown *topology.NodeHostUnknownError
	if errors.As(err, &hostUnknown) {
		res, err := result(map[string]any{"node": q.Node, "host_known": false, "note": hostUnknown.Error()}, "同名节点归属未知")
		// The node may be on that host: this observes nothing of it and must not read as not_found.
		res.Observation = agent.ObservationAmbiguousScope
		return res, err
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, out); err != nil {
		return agent.ToolResult{}, err
	}
	summary := "拓扑概览"
	if q.Node != "" {
		switch q.Direction {
		case "upstream":
			summary = "「" + q.Node + "」的上游"
		case "downstream":
			summary = "「" + q.Node + "」的下游"
		case "both":
			summary = "「" + q.Node + "」周围的拓扑"
		}
	}
	return agent.ToolResult{Content: compact.String(), Summary: summary}, nil
}

func topologyNodeKind(kind string) bool {
	switch kind {
	case "application", "service", "process", "workload", "middleware", "external", "cluster", "host", "container", "network_device", "interface":
		return true
	}
	return false
}
