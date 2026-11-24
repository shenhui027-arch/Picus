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
		Description: "用已有数据发布报告。优先填 template_key 和 bindings，引用本轮 E5 或历史 m42:E5。无合适模板时填 header.title 和 blocks：text 填 body 和 refs，chart 填 kind、ref、pick（趋势用 line 和 series）。发布后简答，校验失败按提示修正。",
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
