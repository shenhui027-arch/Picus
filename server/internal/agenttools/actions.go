package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
)

// MaxActionProposals is how many requests one run (one conversation turn, one investigation) may file.
const MaxActionProposals = 3

// ActionProposer files action requests for approval; *actions.Module satisfies it.
type ActionProposer interface {
	Catalog() []actioncatalog.Action
	ProposeFromAI(ctx context.Context, p actions.Proposal, o actions.Origin) (actions.Request, bool, error)
}

// ProposeAction is the one tool that is not a read: it files a request for a person to approve.
// It runs nothing itself, so it is the only way the model can ask for a change to a managed host.
// It is kept out of Builtin because those tools are also served to outside MCP clients.
//
// Build one per run: origin says which conversation or investigation the requests come from and
// for whom, and the tool stops filing after max requests, so a model in a loop cannot fill the
// approvers' queue.
func ProposeAction(proposer ActionProposer, origin actions.Origin, max int) agent.Tool {
	var ids []string
	var lines []string
	for _, a := range proposer.Catalog() {
		ids = append(ids, a.ID)
		var params []string
		for _, p := range a.Params {
			desc := p.Name + "（" + p.Kind
			if p.Kind == actioncatalog.KindInt {
				desc += fmt.Sprintf(" %d–%d", p.Min, p.Max)
			}
			params = append(params, desc+"）")
		}
		line := a.ID + "，风险 " + a.Risk
		if len(params) > 0 {
			line += "，参数：" + strings.Join(params, "、")
		} else {
			line += "，无参数"
		}
		lines = append(lines, line)
	}
	enum, _ := json.Marshal(ids)
	schema := `{
  "type": "object",
  "additionalProperties": false,
  "required": ["action", "device_id", "reason"],
  "properties": {
    "action": {"type": "string", "enum": ` + string(enum) + `, "description": "动作目录里的动作 ID。"},
    "params": {"type": "object", "additionalProperties": {"type": "string"}, "description": "动作的参数，值一律写成字符串。"},
    "device_id": {"type": "integer", "description": "在哪台设备上执行：query_devices 返回的 id。"},
    "reason": {"type": "string", "description": "为什么建议这样做，引用你查到的依据；审批人会读到它。最多 500 字。"},
    "incident_id": {"type": "integer", "description": "与之相关的事件 ID，没有就不填。"}
  }
}`
	var mu sync.Mutex
	filed := 0
	return agent.Tool{
		Name:          "propose_action",
		FilesApproval: true,
		Description: "提出一个处置动作的候选，交给人审批。这个工具只创建一张待审批单，不会执行任何东西：只有另一位有权限的人在审批页批准后，动作才经设备上的 Edge 执行。" +
			"只能从固定的动作目录里选，不能执行任意命令。目录：" + strings.Join(lines, "；") + "。" +
			"unit 是 systemd 服务名；dir 是绝对路径的目录，哪些目录可以清理由每台设备的 Edge 决定，不允许时会直接告诉你。" +
			fmt.Sprintf("何时用：证据已经指向明确的处置办法，而且它在目录里。每次最多提出 %d 个；同样的候选已在等待审批时会返回那一张，不要重复提出。", max) +
			"提出之后要告诉用户：这只是候选，等待审批，尚未执行。",
		Brief:   "证据已指向动作目录里的某个处置办法时用：提交一张待审批单，不执行任何东西。",
		Schema:  json.RawMessage(schema),
		MinRole: "viewer", Source: "builtin",
		Run: func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Action     string            `json:"action"`
				Params     map[string]string `json:"params"`
				DeviceID   int64             `json:"device_id"`
				Reason     string            `json:"reason"`
				IncidentID int64             `json:"incident_id"`
			}
			if err := decodeArgs(raw, &a); err != nil {
				return agent.ToolResult{}, err
			}
			// In a conversation the run's user is the person the request is for, and must be allowed
			// to start actions. An investigation runs as the synthetic viewer "picus-investigator";
			// whether it may propose is the allow_propose setting, so its role is not looked at.
			if origin.Kind == actions.OriginConversation && !user.Can("operator") {
				return agent.ToolResult{}, userError("当前用户没有发起动作的权限（需要 operator 以上）")
			}
			// Held for the whole call, so parallel calls cannot together pass the limit.
			mu.Lock()
			defer mu.Unlock()
			if filed >= max {
				return agent.ToolResult{}, userError("这次最多提出 %d 个动作候选，已经用完；请把已提出的候选告诉用户", max)
			}
			p := actions.Proposal{Action: a.Action, Params: a.Params, DeviceID: a.DeviceID, Reason: a.Reason, IncidentID: a.IncidentID}
			req, existing, err := proposer.ProposeFromAI(ctx, p, origin)
			var refusal *actions.Error
			if errors.As(err, &refusal) {
				msg := refusal.Message + "（actions." + refusal.Code
				if refusal.Param != "" {
					msg += "，参数 " + refusal.Param
				}
				if refusal.Reason != "" {
					msg += "，原因 " + refusal.Reason
				}
				return agent.ToolResult{}, &agent.UserError{Message: msg + "）"}
			}
			if err != nil {
				return agent.ToolResult{}, err
			}
			filed++
			note := "已创建待审批单，尚未执行；需要另一位 operator 在审批页批准。"
			summary := fmt.Sprintf("已提出动作候选 #%d，等待审批", req.ID)
			if existing {
				note = "同样的候选已经在等待审批，没有再建新的；它尚未执行。"
				summary = fmt.Sprintf("动作候选 #%d 已在等待审批", req.ID)
			}
			return result(map[string]any{
				"request_id": req.ID, "status": req.Status, "device": req.DeviceName, "steps": req.Steps,
				"expires_at": req.ExpiresAt, "existing": existing, "note": note,
			}, summary)
		},
	}
}
