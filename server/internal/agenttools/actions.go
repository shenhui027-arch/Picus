package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
)

// ActionProposer files action requests for approval; *actions.Module satisfies it.
type ActionProposer interface {
	Catalog() []actioncatalog.Action
	ProposeFromAI(ctx context.Context, p actions.Proposal) (actions.Request, error)
}

// ProposeAction is the one tool that is not a read: it files a request for a person to approve.
// It runs nothing itself, so it is the only way the model can ask for a change to a managed host.
// It is kept out of Builtin because those tools are also served to outside MCP clients.
func ProposeAction(proposer ActionProposer) agent.Tool {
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
	return agent.Tool{
		Name: "propose_action",
		Description: "提出一个处置动作的候选，交给人审批。这个工具只创建一张待审批单，不会执行任何东西：只有另一位有权限的人在审批页批准后，动作才经设备上的 Edge 执行。" +
			"只能从固定的动作目录里选，不能执行任意命令。目录：" + strings.Join(lines, "；") + "。" +
			"unit 是 systemd 服务名；path 只能是 /tmp、/var/tmp、/var/log、/var/cache 之下的目录。" +
			"何时用：证据已经指向明确的处置办法，而且它在目录里。提出之后要告诉用户：这只是候选，等待审批，尚未执行。不要为同一件事重复提出。",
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
			p := actions.Proposal{Action: a.Action, Params: a.Params, DeviceID: a.DeviceID, Reason: a.Reason, IncidentID: a.IncidentID}
			// A signed-in person has an ID; an automatic investigation runs as a synthetic user without one.
			if user.ID != 0 {
				if !user.Can("operator") {
					return agent.ToolResult{}, userError("当前用户没有发起动作的权限（需要 operator 以上）")
				}
				p.OnBehalfOf = user.Username
			}
			req, err := proposer.ProposeFromAI(ctx, p)
			var refusal *actions.Error
			if errors.As(err, &refusal) {
				return agent.ToolResult{}, &agent.UserError{Message: refusal.Message}
			}
			if err != nil {
				return agent.ToolResult{}, err
			}
			return result(map[string]any{
				"request_id": req.ID, "status": req.Status, "device": req.DeviceName, "commands": req.Commands,
				"expires_at": req.ExpiresAt, "note": "已创建待审批单，尚未执行；需要另一位 operator 在审批页批准。",
			}, fmt.Sprintf("已提出动作候选 #%d，等待审批", req.ID))
		},
	}
}
