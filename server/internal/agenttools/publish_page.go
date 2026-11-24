package agenttools

import (
	"context"
	"encoding/json"
	"slices"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/pages"
	"picus/internal/redact"
)

const PublishPageName = "publish_page"

// PublishPage builds a tool scoped to a conversation or other page publisher.
func PublishPage(publish func(context.Context, auth.User, pages.Draft, []agent.Step) (pages.Receipt, []pages.Issue, error)) agent.Tool {
	return agent.Tool{
		Name: PublishPageName, Source: "builtin", MinRole: "viewer",
		Brief:       "需要图表、对比或正式报告时，用已有依据发布报告卡片。",
		Description: "用已有工具数据发布页面。自定义填 header 和 blocks；用模板填 template_key 和 bindings。图表只填平台字段，数字用注册 pick。E5 指本轮结果，m42:E5 指本会话历史结果。发布后给简短结论；校验失败按提示修改，达到上限后直接回答。",
		Schema:      pages.DraftSchema(),
		RunWithSteps: func(ctx context.Context, user auth.User, args json.RawMessage, steps []agent.Step) (agent.ToolResult, error) {
			masked, _ := redact.String(string(args))
			draft, issues := pages.DecodeDraft(json.RawMessage(masked))
			if len(issues) == 0 {
				receipt, problems, err := publish(ctx, user, draft, steps)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if len(problems) == 0 {
					wire, err := json.Marshal(receipt)
					return agent.ToolResult{Content: string(wire), Summary: "已发布报告"}, err
				}
				issues = problems
			}
			rejections := 0
			for _, step := range steps {
				if step.Name == PublishPageName && step.Status == agent.StepError && json.Valid([]byte(step.Result)) {
					rejections++
				}
			}
			fallback := rejections >= 3
			reply := struct {
				OK       bool          `json:"ok"`
				Errors   []pages.Issue `json:"errors"`
				Fallback string        `json:"fallback,omitempty"`
			}{Errors: slices.Clone(issues[:min(len(issues), 5)])}
			if fallback {
				reply.Fallback = "text_only"
			}
			wire, err := json.Marshal(reply)
			return agent.ToolResult{Content: string(wire), Rejected: true, TextOnly: fallback}, err
		},
	}
}
