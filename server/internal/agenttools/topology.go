package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

const topologySchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "node": {"type": "string", "description": "起点的名称或 ID；只查概览时可省略。"},
    "direction": {"type": "string", "enum": ["downstream", "upstream", "both"], "default": "both", "description": "下游是起点依赖的节点，上游是依赖起点、可能受它影响的节点。"},
    "relations": {"type": "array", "items": {"type": "string", "enum": ["calls", "depends_on", "talks_to", "runs_on", "belongs_to", "connects", "monitors"]}, "description": "只沿指定关系遍历；默认包含监控关系以外的连线。"},
    "kinds": {"type": "array", "items": {"type": "string", "enum": ["application", "service", "process", "workload", "middleware", "external", "cluster", "host", "container", "network_device", "interface"]}, "description": "只列出指定类型的节点和起点，遍历仍可经过其他类型。"},
    "hops": {"type": "integer", "minimum": 1, "maximum": 5, "default": 2, "description": "最多向外走几跳。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "最多列出几个节点；省略时使用平台配置。"},
    "detail": {"type": "boolean", "description": "返回数据来源和最后观测时间。"},
    "depth": {"type": "integer", "minimum": 1, "maximum": 5, "description": "兼容旧调用；未给 hops 时等同于 hops。"},
    "impact": {"type": "boolean", "description": "兼容旧调用；true 等同于 direction 为 upstream。"}
  }
}`

func (t *toolset) getTopology() agent.Tool {
	return tool("get_topology",
		brief("从指定节点按方向、关系、类型和跳数查拓扑，由近到远列出有限结果；省略节点可看概览。"),
		"从节点按方向和跳数遍历，可筛选关系与节点类型；不给 node 只返回数量、入口服务和异常节点等概览。"+
			"结果由近到远排列且有上限，省略的节点按类型计数，可用已列节点的 id 作为 node 继续展开。"+
			"presence 与 state：online 在线，disconnected 断开，unknown 无法确认，pending 待确认（一端重新上线后还没有新流量，单列在 pending_edges）；长期无流量的连线不返回。"+
			"查不到的依赖关系如实告诉用户，不要凭印象推测。",
		topologySchema, t.runTopology)
}

func (t *toolset) runTopology(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Node      string   `json:"node"`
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
		Node: strings.TrimSpace(a.Node), Direction: a.Direction, Relations: a.Relations,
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
		switch kind {
		case "application", "service", "process", "workload", "middleware", "external", "cluster", "host", "container", "network_device", "interface":
		default:
			return agent.ToolResult{}, userError("kinds 包含不支持的节点类型：%q", kind)
		}
	}
	if t.topology == nil {
		return agent.ToolResult{}, &agent.UserError{Message: "拓扑尚未可用：拓扑模块还没有接入，暂时无法查询依赖关系与影响面"}
	}
	out, err := t.topology.Query(ctx, user, q)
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
