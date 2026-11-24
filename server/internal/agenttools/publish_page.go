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

type publishFeedback struct {
	OK       bool                          `json:"ok"`
	Errors   []pages.Issue                 `json:"errors"`
	Slots    map[string][]pages.SlotSource `json:"slots,omitempty"`
	Notes    string                        `json:"notes,omitempty"`
	Example  json.RawMessage               `json:"example,omitempty"`
	Fallback string                        `json:"fallback,omitempty"`
}

const maxPublishRejections = 3

// PublishPage builds a tool scoped to a conversation or other page publisher.
func PublishPage(publish func(context.Context, auth.User, pages.Draft, []agent.Step) (pages.Receipt, []pages.Issue, error)) agent.Tool {
	return agent.Tool{
		Name: PublishPageName, Source: "builtin", MinRole: "viewer",
		Brief:       "需要图表、对比或正式报告时，用已有依据发布报告卡片。",
		Description: "用已有依据发布固定模板。bindings 填槽位到引用号的映射，或给 refs 自动配位。省略模板时用通用分析。title、conclusion 各选填一句面向读者的文字，不复述校验码或工具反馈。缺数据的块省略，无依据时用文字。例 " + pages.MinimalDraftExample + "\n模板（键 用途 [槽位]）\n" + pages.DraftTemplateCatalog(),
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
					// Verification details live in the snapshot, outside the model's context.
					wire, err := json.Marshal(struct {
						PageID  int64  `json:"page_id"`
						Version int    `json:"version"`
						Path    string `json:"path"`
					}{receipt.PageID, receipt.Version, receipt.Path})
					return agent.ToolResult{Content: string(wire), Summary: "已发布报告"}, err
				}
				issues = problems
			}
			rejections := 1 // This rejected submission counts toward the limit.
			for _, step := range steps {
				if step.Name != PublishPageName || step.Status != agent.StepError {
					continue
				}
				var previous publishFeedback
				if json.Unmarshal([]byte(step.Result), &previous) == nil && !previous.OK && len(previous.Errors) > 0 {
					rejections++
				}
			}
			fallback := rejections >= maxPublishRejections || len(issues) == 1 && issues[0].Code == "template_data_missing"
			reply := publishFeedback{Errors: slices.Clone(issues[:min(len(issues), 5)]), Example: json.RawMessage(pages.MinimalDraftExample)}
			if template, ok := pages.Template(draft.TemplateKey); ok {
				reply.Notes = template.Notes
				reply.Slots = make(map[string][]pages.SlotSource, len(template.Slots))
				for _, slot := range template.Slots {
					reply.Slots[slot.Key] = slot.Sources
				}
			}
			if fallback {
				reply.Fallback = "text_only"
			}
			wire, err := json.Marshal(reply)
			return agent.ToolResult{Content: string(wire), Rejected: true, TextOnly: fallback}, err
		},
	}
}
