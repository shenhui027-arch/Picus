package alertrules

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
)

// AlertReadMCPTools returns the read-only alert discovery and backtest tools safe for all MCP tokens.
func (s *Service) AlertReadMCPTools() []agent.Tool {
	return []agent.Tool{
		{
			Name:        "discover_alert_metrics",
			Description: "查询 Prometheus 中真实存在的指标名称、类型、说明及示例标签，避免编写告警规则时编造指标。只读。",
			Brief:       "从 Prometheus 发现真实指标和标签用于编写告警规则。",
			Category:    "metrics",
			MinRole:     "viewer",
			ReadOnly:    true,
			Schema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"query": {"type": "string", "description": "关键词或指标名片段，例如 memory、http_requests、latency"},
					"limit": {"type": "integer", "minimum": 1, "maximum": 100, "description": "返回数量上限，默认 30"},
					"include_labels": {"type": "boolean", "description": "是否采样返回标签键与示例值"}
				}
			}`),
			Run: func(ctx context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
				var req DiscoverMetricsRequest
				if err := json.Unmarshal(args, &req); err != nil {
					return agent.ToolResult{}, &agent.UserError{Message: "参数解析失败：" + err.Error()}
				}
				res, err := s.DiscoverMetrics(ctx, req)
				if err != nil {
					return agent.ToolResult{}, err
				}
				data, _ := json.Marshal(res)
				return agent.ToolResult{Content: string(data)}, nil
			},
		},
		{
			Name:        "validate_and_backtest_alert_rule",
			Description: "校验自定义 PromQL 告警规则或动态基线/异常增长率规则（anomaly），并在 Prometheus 历史窗口内回测触发次数与噪声风险。只读，不保存规则。",
			Brief:       "校验并回测自定义 PromQL 或异常检测告警规则。",
			Category:    "metrics",
			MinRole:     "viewer",
			ReadOnly:    true,
			Schema: json.RawMessage(`{
				"type": "object",
				"required": ["kind", "rule"],
				"properties": {
					"kind": {"type": "string", "enum": ["custom", "anomaly"], "description": "规则类型：custom（自定义 PromQL）或 anomaly（基线/增长率异常检测）"},
					"window": {"type": "string", "enum": ["6h", "24h", "7d"], "description": "历史回测窗口，默认 24h"},
					"rule": {"type": "object", "description": "待校验与回测的规则候选对象"}
				}
			}`),
			Run: func(ctx context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
				var req BacktestRequest
				if err := json.Unmarshal(args, &req); err != nil {
					return agent.ToolResult{}, &agent.UserError{Message: "参数解析失败：" + err.Error()}
				}
				res := s.Backtest(ctx, req)
				data, _ := json.Marshal(res)
				return agent.ToolResult{Content: string(data)}, nil
			},
		},
	}
}

// AlertProposalMCPTools returns the controlled proposal tools that ONLY write pending config_proposals
// for human approval and NEVER mutate live Prometheus, Alertmanager, or Redaction configuration.
func (s *Service) AlertProposalMCPTools() []agent.Tool {
	return []agent.Tool{
		{
			Name:          "propose_alert_rule",
			Description:   "向 Picus 配置提案队列（config_proposals）提交一条自定义 PromQL 告警规则或异常检测规则变更提案。绝不直接修改 Prometheus 生效规则，必须等待人工审批。",
			Brief:         "提交待人工审批的告警规则或异常检测规则提案。",
			Category:      "metrics",
			MinRole:       "viewer",
			ReadOnly:      false,
			FilesApproval: true,
			Schema: json.RawMessage(`{
				"type": "object",
				"required": ["kind", "title", "rule"],
				"properties": {
					"kind": {"type": "string", "enum": ["custom", "anomaly"], "description": "custom 对应 alert_rule，anomaly 对应 anomaly_rule"},
					"title": {"type": "string", "description": "提案标题"},
					"summary": {"type": "string", "description": "变更背景与建议说明"},
					"window": {"type": "string", "enum": ["6h", "24h", "7d"], "description": "提交前可选回测窗口，默认 24h"},
					"rule": {"type": "object", "description": "完整的告警规则候选对象"}
				}
			}`),
			Run: func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
				var in struct {
					Kind    string          `json:"kind"`
					Title   string          `json:"title"`
					Summary string          `json:"summary"`
					Window  string          `json:"window"`
					Rule    json.RawMessage `json:"rule"`
				}
				if err := json.Unmarshal(args, &in); err != nil {
					return agent.ToolResult{}, &agent.UserError{Message: "参数解析失败：" + err.Error()}
				}
				domain := ProposalDomainAlertRule
				if strings.EqualFold(strings.TrimSpace(in.Kind), "anomaly") {
					domain = ProposalDomainAnomalyRule
					in.Kind = "anomaly"
				} else {
					in.Kind = "custom"
				}
				bt := s.Backtest(ctx, BacktestRequest{Kind: in.Kind, Window: in.Window, Rule: in.Rule})
				if !bt.Valid {
					return agent.ToolResult{}, &agent.UserError{Message: "规则校验未通过，无法创建提案：" + strings.Join(bt.Issues, "；")}
				}
				btJSON, _ := json.Marshal(bt)
				p, err := s.ProposeConfig(ctx, ProposeConfigRequest{
					Domain:     domain,
					Title:      in.Title,
					Summary:    in.Summary,
					Payload:    in.Rule,
					Backtest:   btJSON,
					Source:     ProposalSourceMCP,
					ProposedBy: user.Username,
				})
				if errors.Is(err, errProposalInvalid) {
					return agent.ToolResult{}, &agent.UserError{Message: err.Error()}
				}
				if err != nil {
					return agent.ToolResult{}, err
				}
				data, _ := json.Marshal(map[string]any{
					"proposal_id": p.ID,
					"status":      p.Status,
					"domain":      p.Domain,
					"entry_key":   p.EntryKey,
					"message":     "已创建待审批的告警规则提案，需经人工在 Picus 控制台审批后才会生效。",
				})
				return agent.ToolResult{Content: string(data)}, nil
			},
		},
		{
			Name:          "propose_alert_policy_change",
			Description:   "向 Picus 配置提案队列提交告警通知策略、抑制规则、静默时段或 Alertmanager 静默提案。绝不直接修改 Alertmanager，必须等待人工审批。",
			Brief:         "提交待人工审批的告警策略或静默配置提案。",
			Category:      "metrics",
			MinRole:       "viewer",
			ReadOnly:      false,
			FilesApproval: true,
			Schema: json.RawMessage(`{
				"type": "object",
				"required": ["domain", "title", "payload"],
				"properties": {
					"domain": {"type": "string", "enum": ["alert_policy", "silence"], "description": "alert_policy（通知路由/抑制/时段）或 silence（临时静默）"},
					"entry_key": {"type": "string", "description": "策略条目键名"},
					"title": {"type": "string", "description": "提案标题"},
					"summary": {"type": "string", "description": "变更背景与影响说明"},
					"payload": {"type": "object", "description": "策略或静默配置候选对象"}
				}
			}`),
			Run: func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
				var in struct {
					Domain   string          `json:"domain"`
					EntryKey string          `json:"entry_key"`
					Title    string          `json:"title"`
					Summary  string          `json:"summary"`
					Payload  json.RawMessage `json:"payload"`
				}
				if err := json.Unmarshal(args, &in); err != nil {
					return agent.ToolResult{}, &agent.UserError{Message: "参数解析失败：" + err.Error()}
				}
				if in.Domain != ProposalDomainAlertPolicy && in.Domain != ProposalDomainSilence {
					return agent.ToolResult{}, &agent.UserError{Message: "domain 必须是 alert_policy 或 silence"}
				}
				p, err := s.ProposeConfig(ctx, ProposeConfigRequest{
					Domain:     in.Domain,
					EntryKey:   in.EntryKey,
					Title:      in.Title,
					Summary:    in.Summary,
					Payload:    in.Payload,
					Source:     ProposalSourceMCP,
					ProposedBy: user.Username,
				})
				if errors.Is(err, errProposalInvalid) {
					return agent.ToolResult{}, &agent.UserError{Message: err.Error()}
				}
				if err != nil {
					return agent.ToolResult{}, err
				}
				data, _ := json.Marshal(map[string]any{
					"proposal_id": p.ID,
					"status":      p.Status,
					"domain":      p.Domain,
					"entry_key":   p.EntryKey,
					"message":     "已创建待审批的策略变更提案，需经人工在 Picus 控制台审批后才会生效。",
				})
				return agent.ToolResult{Content: string(data)}, nil
			},
		},
		{
			Name:          "propose_redaction_rule",
			Description:   "向 Picus 配置提案队列提交一条敏感信息脱敏正则规则提案（Go RE2 语法）。绝不直接修改脱敏配置，必须由管理员审批后生效。",
			Brief:         "提交待管理员审批的脱敏规则提案。",
			Category:      "security",
			MinRole:       "viewer",
			ReadOnly:      false,
			FilesApproval: true,
			Schema: json.RawMessage(`{
				"type": "object",
				"required": ["name", "pattern", "title"],
				"properties": {
					"name": {"type": "string", "description": "脱敏规则名称（字母数字下划线连字符）"},
					"pattern": {"type": "string", "description": "Go RE2 正则表达式"},
					"title": {"type": "string", "description": "提案标题"},
					"summary": {"type": "string", "description": "规则说明"},
					"samples": {"type": "array", "description": "可选校验样例列表 [{input, expect}]", "items": {"type": "object"}}
				}
			}`),
			Run: func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
				var in struct {
					Name    string            `json:"name"`
					Pattern string            `json:"pattern"`
					Title   string            `json:"title"`
					Summary string            `json:"summary"`
					Samples []json.RawMessage `json:"samples,omitempty"`
				}
				if err := json.Unmarshal(args, &in); err != nil {
					return agent.ToolResult{}, &agent.UserError{Message: "参数解析失败：" + err.Error()}
				}
				payloadMap := map[string]any{
					"name":    strings.TrimSpace(in.Name),
					"pattern": strings.TrimSpace(in.Pattern),
				}
				if len(in.Samples) > 0 {
					payloadMap["samples"] = in.Samples
				}
				payloadJSON, _ := json.Marshal(payloadMap)
				p, err := s.ProposeConfig(ctx, ProposeConfigRequest{
					Domain:     ProposalDomainRedaction,
					EntryKey:   strings.TrimSpace(in.Name),
					Title:      in.Title,
					Summary:    in.Summary,
					Payload:    payloadJSON,
					Source:     ProposalSourceMCP,
					ProposedBy: user.Username,
				})
				if errors.Is(err, errProposalInvalid) {
					return agent.ToolResult{}, &agent.UserError{Message: err.Error()}
				}
				if err != nil {
					return agent.ToolResult{}, err
				}
				data, _ := json.Marshal(map[string]any{
					"proposal_id": p.ID,
					"status":      p.Status,
					"domain":      p.Domain,
					"entry_key":   p.EntryKey,
					"message":     "已创建待管理员审批的脱敏规则提案，需管理员审批通过后才会生效。",
				})
				return agent.ToolResult{Content: string(data)}, nil
			},
		},
	}
}

// AlertMCPTools returns all 5 alert/proposal MCP tools (2 read-only + 3 controlled proposal tools).
func (s *Service) AlertMCPTools() []agent.Tool {
	return append(s.AlertReadMCPTools(), s.AlertProposalMCPTools()...)
}
