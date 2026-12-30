package dslcopilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/llm"
)

// MCPTools exports the 3 strictly read-only DSL Copilot tools for agent and MCP server exposure.
func (s *Service) MCPTools() []agent.Tool {
	return []agent.Tool{
		s.simulateAlertPolicyTool(),
		s.testRedactionPatternTool(),
		s.translateObservabilityQueryTool(),
	}
}

func (s *Service) simulateAlertPolicyTool() agent.Tool {
	return agent.Tool{
		Name:        "simulate_alert_policy",
		Brief:       "在历史告警和合成告警上只读回放 Alertmanager 通知策略、抑制规则、静默或时间窗候选并检测 P1 漏报风险。",
		Category:    "dsl",
		Tags:        []string{"alertmanager", "policy", "inhibit", "silence", "interval", "simulation", "告警策略", "静默", "抑制"},
		MinRole:     "viewer",
		Source:      "builtin",
		ReadOnly:    true,
		Description: "只读模拟候选 Alertmanager 通知策略（policy）、抑制规则（inhibit）、静默（silence）或静默时间窗（interval）。报告 coverage 的可用性、时间窗、回放数与目标总量、目标及抑制源截断和影响未知数。history_available=false 时历史影响未知。interval_scope 区分全局静默假设与当前策略引用。channel_scope 与样例中的渠道状态只表示配置，未验证送达。samples 仅为明细样例，不能由覆盖不完整的样本推断全量安全。",
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"kind": {
					"type": "string",
					"enum": ["policy", "inhibit", "silence", "interval"],
					"description": "候选规则类型：policy、inhibit、silence 或 interval"
				},
				"candidate": {
					"type": "object",
					"description": "候选规则 JSON 对象（对应通知策略、抑制规则、静默或时间窗结构）"
				},
				"lookback_days": {
					"type": "integer",
					"minimum": 1,
					"maximum": 30,
					"description": "回放历史告警天数（1-30，默认 7）"
				},
				"synthetic_alerts": {
					"type": "array",
					"description": "可选的合成测试告警列表",
					"items": {
						"type": "object",
						"properties": {
							"alertname": {"type": "string"},
							"severity": {"type": "string"},
							"service": {"type": "string"},
							"instance": {"type": "string"},
							"labels": {"type": "object"},
							"fired_at": {"type": "string", "format": "date-time"},
							"ends_at": {"type": "string", "format": "date-time", "description": "恢复时刻，晚于 fired_at。省略时只确认触发时刻有效。"}
						}
					}
				}
			},
			"required": ["kind", "candidate"]
		}`),
		Run: func(ctx context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
			var req SimulatePolicyRequest
			if err := json.Unmarshal(args, &req); err != nil {
				return agent.ToolResult{}, &agent.UserError{Message: "参数 JSON 无效：" + err.Error()}
			}
			res, err := s.SimulatePolicy(ctx, req)
			if err != nil {
				return agent.ToolResult{}, toToolError(err)
			}
			raw, err := json.Marshal(res)
			if err != nil {
				return agent.ToolResult{}, err
			}
			if !res.Valid {
				return agent.ToolResult{Content: string(raw), Summary: "候选规则校验失败，未执行回放"}, nil
			}
			c := res.Coverage
			history := "告警历史不可用，历史影响未知"
			if c.HistoryAvailable {
				history = fmt.Sprintf("真实目标回放 %d/%d", res.RealAlertCount, c.RealAlertTotal)
			}
			summary := fmt.Sprintf("%s 至 %s，%s，合成 %d", c.WindowStart.Format(time.RFC3339Nano), c.WindowEnd.Format(time.RFC3339Nano), history, res.SyntheticCount)
			if scope := res.IntervalScope; scope != nil {
				if scope.Mode == "global_assumption" {
					summary += "，当前无策略引用，仅假设全局静默"
				} else {
					summary += fmt.Sprintf("，按当前 %d 条引用策略回放", len(scope.ReferencedPolicies))
				}
			}
			if res.TotalReplayed > 0 {
				summary += fmt.Sprintf("，样本风险 %s（路由变更 %d，新增静默 %d，新增抑制 %d，P1 受影响 %d，影响未知 %d）",
					res.RiskLevel, res.ReroutedCount, res.NewlySilencedCount, res.NewlyInhibitedCount, res.P1AffectedCount, res.UnknownCount)
			} else {
				summary += "，没有可回放的样本"
			}
			switch res.ChannelScope.Status {
			case "enabled":
				summary += fmt.Sprintf("，当前启用 %d 个渠道", *res.ChannelScope.EnabledCount)
			case "disabled":
				summary += "，渠道均已停用"
			case "empty":
				summary += "，未配置渠道"
			case "conclusions_only":
				summary += "，仅发送调查结论"
			default:
				summary += "，渠道状态未知"
			}
			if res.ChannelScope.Truncated {
				summary += "，渠道清单已截断"
			}
			summary += "，未验证送达"
			if c.TargetsTruncated {
				summary += "，仅回放最近的目标"
			}
			if c.SourcesTruncated {
				summary += "，抑制源已截断"
			}
			if !c.Complete {
				summary += "，证据不足，无法判断全量 P1 影响"
			}
			return agent.ToolResult{Content: string(raw), Summary: summary}, nil
		},
	}
}

func (s *Service) testRedactionPatternTool() agent.Tool {
	return agent.Tool{
		Name:        "test_redaction_pattern",
		Brief:       "使用 Go RE2 在正例与负例样本上只读验证脱敏正则，检测漏匹配、误杀与宽泛模式风险。",
		Category:    "dsl",
		Tags:        []string{"redaction", "regex", "re2", "secret", "mask", "脱敏", "正则"},
		MinRole:     "viewer",
		Source:      "builtin",
		ReadOnly:    true,
		Description: "只读测试一条 Go RE2 脱敏正则表达式：自动拦截退化/过于宽泛正则（如 .*）和不支持的 PCRE 语法，逐条验证正例样本命中情况与负例样本（如 trace_id、UUID、版本号）零误杀情况。不保存任何规则。",
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"name": {"type": "string", "description": "可选的候选规则名称"},
				"pattern": {"type": "string", "description": "Go RE2 脱敏正则表达式"},
				"positive_samples": {
					"type": "array",
					"items": {"type": "string"},
					"description": "应当命中并脱敏的正例样本列表"
				},
				"negative_samples": {
					"type": "array",
					"items": {"type": "string"},
					"description": "不应当命中的负例样本列表（如 trace_id、UUID、普通日志）"
				},
				"include_builtin": {
					"type": "boolean",
					"description": "是否同时叠加平台内置脱敏规则测试（默认 false）"
				}
			},
			"required": ["pattern"]
		}`),
		Run: func(ctx context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
			var req TestRedactionRequest
			if err := json.Unmarshal(args, &req); err != nil {
				return agent.ToolResult{}, &agent.UserError{Message: "脱敏测试参数 JSON 无效"}
			}
			res, err := s.TestRedaction(ctx, req)
			if err != nil {
				return agent.ToolResult{}, toToolError(err)
			}
			// Unlike the local HTTP preview, tool results can enter model history.
			// A miss or partial match can leave any part of a sample in the output.
			if res.Error != "" {
				res.Error = "正则未通过 Go RE2 编译或安全检查"
			}
			for i, p := range res.PositiveResults {
				res.PositiveResults[i] = PositiveSampleResult{Matched: p.Matched, Hits: p.Hits}
			}
			for i, n := range res.NegativeResults {
				res.NegativeResults[i] = NegativeSampleResult{FalsePositive: n.FalsePositive, Hits: n.Hits}
			}
			raw, err := json.Marshal(res)
			if err != nil {
				return agent.ToolResult{}, err
			}
			summary := fmt.Sprintf("正则校验 valid=%t，正例 %d/%d，负例 %d/%d，可保存=%t",
				res.Valid, res.PositivePassed, res.PositiveTotal, res.NegativePassed, res.NegativeTotal, res.ReadyToSave)
			return agent.ToolResult{Content: string(raw), Summary: summary}, nil
		},
	}
}

func (s *Service) translateObservabilityQueryTool() agent.Tool {
	return agent.Tool{
		Name:        "translate_observability_query",
		Brief:       "在自然语言与 PromQL/LogQL/TraceQL 之间双向翻译，并进行语法校验与高基数/全量扫描风险分析。",
		Category:    "dsl",
		Tags:        []string{"promql", "logql", "traceql", "translate", "query", "observability", "翻译", "解释"},
		MinRole:     "viewer",
		Source:      "builtin",
		ReadOnly:    true,
		Description: "双向翻译与静态审计可观测性查询语言（PromQL / LogQL / TraceQL）：支持自然语言转查询（结合实时指标/标签元数据与语法校验）以及查询转自然语言解释（含子句拆解与高基数/无界正则/长窗口风险提示）。",
		Schema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"dialect": {
					"type": "string",
					"enum": ["promql", "logql", "traceql"],
					"description": "查询方言：promql、logql 或 traceql"
				},
				"direction": {
					"type": "string",
					"enum": ["nl_to_query", "query_to_nl"],
					"description": "翻译方向：nl_to_query（自然语言转查询）或 query_to_nl（查询转自然语言解释）"
				},
				"input": {
					"type": "string",
					"description": "自然语言需求或待解释的查询语句"
				},
				"language": {
					"type": "string",
					"description": "输出语言（如 zh-CN、en）"
				}
			},
			"required": ["dialect", "direction", "input"]
		}`),
		Run: func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
			var req TranslateQueryRequest
			if err := json.Unmarshal(args, &req); err != nil {
				return agent.ToolResult{}, &agent.UserError{Message: "参数 JSON 无效：" + err.Error()}
			}
			res, err := s.TranslateQuery(ctx, user, req)
			if err != nil {
				return agent.ToolResult{}, toToolError(err)
			}
			raw, err := json.Marshal(res)
			if err != nil {
				return agent.ToolResult{}, err
			}
			summary := fmt.Sprintf("%s %s：valid=%t，风险警告 %d 条",
				res.Dialect, res.Direction, res.Valid, len(res.RiskWarnings))
			return agent.ToolResult{Content: string(raw), Summary: summary}, nil
		},
	}
}

func toToolError(err error) error {
	var bie *badInputError
	if errors.As(err, &bie) {
		return &agent.UserError{Message: bie.message}
	}
	if errors.Is(err, llm.ErrNoModel) {
		return &agent.UserError{Message: "未配置可用的默认大模型，无法执行 AI 翻译或生成"}
	}
	return err
}
