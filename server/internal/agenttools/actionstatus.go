package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
)

// ActionReader reads action requests; *actions.Module satisfies it.
type ActionReader interface {
	Request(ctx context.Context, id int64) (actions.Request, error)
	ForOrigin(ctx context.Context, kind string, id int64, limit int) ([]actions.Request, error)
	RecentForIncident(ctx context.Context, incidentID int64, limit int) ([]actions.Request, error)
}

const (
	actionStatusOne  = 2 << 10 // bytes of output shown for one request asked for by id
	actionStatusEach = 512     // and for each of a list
	actionStatusMax  = 10
)

const actionStatusSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "action_id": {"type": "integer", "minimum": 1, "description": "审批单号（propose_action 返回的 request_id，或结果通知里的 #号）。不填就列出最近的。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 10, "description": "不填 action_id 时列出几张，默认 5。"}
  }
}`

// ActionStatus is the read-only tool that tells the model what became of the actions proposed where
// it runs (the conversation, or the investigation and its incident): status, reason, exit code and,
// in a conversation, the end of the output, so it can check that a fix took. It reads requests of
// that origin (and, for an investigation, of its incident) only. incidentID is 0 outside an
// investigation.
//
// An investigation never gets the output: it runs as a stand-in user and reads requests others filed
// for the incident (in their conversations, by hand, from workflows), and its steps are open to any
// viewer, who may not read action output on the console.
func ActionStatus(reader ActionReader, origin actions.Origin, incidentID int64) agent.Tool {
	where := "本对话"
	shows, cut := "退出码和输出的末尾。", "输出过长时只给末尾。"
	if origin.Kind == actions.OriginInvestigation {
		where = "本次调查和它的事件"
		shows, cut = "退出码（不含输出）。", ""
	}
	return agent.Tool{
		Name:     "get_action_status",
		Category: "处置",
		Tags:     []string{"审批状态", "执行结果", "approval", "remediation"},
		Description: "查询" + where + "里提出的处置动作（审批单）现在怎样了：是否批准、是否执行、成功或失败、失败原因（设备离线、超时、退出码非零等）、" + shows +
			"何时用：动作执行完、收到结果通知后，或用户问处置有没有生效时；查到执行成功后，还要再查相关指标或日志核实问题是否真的解决；结果未知时不能当作成功或失败，要先查证。参数：action_id 查一张；不填列出最近几张。" + cut,
		Brief:    "查询本对话或本次调查提出的处置动作的审批与执行结果。",
		Schema:   json.RawMessage(actionStatusSchema),
		MinRole:  "viewer",
		Source:   "builtin",
		ReadOnly: true,
		Run: func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				ActionID int64 `json:"action_id"`
				Limit    int   `json:"limit"`
			}
			if err := decodeArgs(raw, &a); err != nil {
				return agent.ToolResult{}, err
			}
			// Below operator a person may not read action output on the console; nor through the model.
			// An investigation never reads it (see above).
			hideOutput := origin.Kind != actions.OriginConversation || !user.Can("operator")
			mine := func(r actions.Request) bool {
				return r.OriginKind == origin.Kind && r.OriginID != nil && *r.OriginID == origin.ID ||
					incidentID > 0 && r.IncidentID != nil && *r.IncidentID == incidentID
			}
			show := func(r actions.Request, limit int) actions.Outcome {
				o := actions.OutcomeOf(r, limit)
				if hideOutput {
					o.Output, o.OutputCut, o.ErrorText = "", false, ""
				}
				return o
			}
			if a.ActionID > 0 {
				r, err := reader.Request(ctx, a.ActionID)
				if errors.Is(err, actions.ErrNotFound) || err == nil && !mine(r) {
					return agent.ToolResult{}, userError("审批单 #%d 不存在，或不是%s提出的", a.ActionID, where)
				}
				if err != nil {
					return agent.ToolResult{}, err
				}
				o := show(r, actionStatusOne)
				return result(o, fmt.Sprintf("#%d %s", o.ID, o.StatusText))
			}
			limit := a.Limit
			if limit <= 0 {
				limit = 5
			}
			limit = min(limit, actionStatusMax)
			items, err := reader.ForOrigin(ctx, origin.Kind, origin.ID, limit)
			if err != nil {
				return agent.ToolResult{}, err
			}
			if incidentID > 0 {
				more, err := reader.RecentForIncident(ctx, incidentID, limit)
				if err != nil {
					return agent.ToolResult{}, err
				}
				for _, r := range more {
					if !slices.ContainsFunc(items, func(x actions.Request) bool { return x.ID == r.ID }) {
						items = append(items, r)
					}
				}
				slices.SortFunc(items, func(x, y actions.Request) int { return y.CreatedAt.Compare(x.CreatedAt) })
				items = items[:min(len(items), limit)]
			}
			out := struct {
				Items []actions.Outcome `json:"items"`
				Note  string            `json:"note,omitempty"`
			}{Items: []actions.Outcome{}}
			for _, r := range items {
				out.Items = append(out.Items, show(r, actionStatusEach))
			}
			if len(out.Items) == 0 {
				out.Note = where + "还没有提出过处置动作。"
				return result(out, "没有处置动作")
			}
			return result(out, fmt.Sprintf("%d 张审批单，最新 #%d %s", len(out.Items), out.Items[0].ID, out.Items[0].StatusText))
		},
	}
}
