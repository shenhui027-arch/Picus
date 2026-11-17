package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

const (
	defaultTopologyDepth = 2
	maxTopologyDepth     = 5
)

const topologySchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "node": {"type": "string", "description": "节点名称或 ID（服务、主机、数据库等）。查子图时不填则返回整张图的概览；impact 为 true 时必填。"},
    "depth": {"type": "integer", "minimum": 1, "maximum": 5, "description": "子图向外展开几跳，默认 2。只在查子图时有用。"},
    "impact": {"type": "boolean", "description": "true 表示查影响面：这个节点出问题会波及哪些依赖它的上游；false 或省略表示查它周围的子图（节点和连线）。"}
  }
}`

func (t *toolset) getTopology() agent.Tool {
	return tool("get_topology",
		brief("要看组件之间的依赖关系或故障会波及谁时用：返回节点周围的子图，或依赖它的上游。"),
		"查询拓扑：服务、主机、数据库等节点之间的依赖关系。默认返回某个节点周围的子图（节点与连线，depth 控制向外几跳，不给 node 则返回整张图的概览）；"+
			"impact=true 时返回影响面，即哪些节点依赖它，离它最近的上游在前。"+
			"何时用：判断故障可能从哪个下游传来、一个组件出问题会波及谁。"+
			"返回里 presence 表示现在是否还看得到：online 在线；disconnected 已断开（来源仍在工作但不再看到它）；unknown 未知（来源本身看不了，如 Edge 离线）；known_offline 已被人确认下线。"+
			"edges 只列在线的关系，inactive_edges 是断开或未知的关系，不能当成现在的依赖；discovered 表示被发现但未纳管的机器；"+
			"影响面不在网络设备之间传递。查不到的依赖关系如实告诉用户，不要凭印象推测。",
		topologySchema, t.runTopology)
}

func (t *toolset) runTopology(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Node   string `json:"node"`
		Depth  *int   `json:"depth"`
		Impact bool   `json:"impact"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	node := strings.TrimSpace(a.Node)
	depth := defaultTopologyDepth
	if a.Depth != nil {
		depth = *a.Depth
	}
	if depth < 1 || depth > maxTopologyDepth {
		return agent.ToolResult{}, userError("depth 需要在 1 到 %d 之间", maxTopologyDepth)
	}
	if a.Impact && node == "" {
		return agent.ToolResult{}, userError("查影响面需要用 node 指明是哪个节点")
	}
	if t.topology == nil {
		return agent.ToolResult{}, &agent.UserError{Message: "拓扑尚未可用：拓扑模块还没有接入，暂时无法查询依赖关系与影响面"}
	}
	var (
		raw2    json.RawMessage
		err     error
		summary string
	)
	if a.Impact {
		raw2, err = t.topology.Impact(ctx, user, node)
		summary = "「" + node + "」的影响面"
	} else {
		raw2, err = t.topology.Subgraph(ctx, user, node, depth)
		summary = "拓扑概览"
		if node != "" {
			summary = "「" + node + "」周围的拓扑子图"
		}
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw2); err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: compact.String(), Summary: summary}, nil
}
