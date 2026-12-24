package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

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
func ProposeAction(proposer ActionProposer, origin actions.Origin, max int, incidentID int64) agent.Tool {
	approver := "另一位"
	eligibility := "operator 以上、已启用、不是请求人本人"
	if settings, ok := proposer.(interface{ SelfApprovalAllowed() bool }); ok && settings.SelfApprovalAllowed() {
		approver = "一位"
		eligibility = "operator 以上、已启用"
	}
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
	incidentProperty := ""
	if origin.Kind != actions.OriginInvestigation || incidentID == 0 {
		desc := "与之相关的事件 ID，没有就不填。"
		if incidentID != 0 {
			desc = fmt.Sprintf("与之相关的事件 ID；不填时默认关联当前页面事件 #%d。", incidentID)
		}
		incidentProperty = `,
    "incident_id": {"type": "integer", "description": "` + desc + `"}`
	}
	schema := `{
  "type": "object",
  "additionalProperties": false,
  "required": ["action", "device_id", "reason"],
  "properties": {
    "action": {"type": "string", "enum": ` + string(enum) + `, "description": "动作目录里的动作 ID。"},
    "params": {"type": "object", "additionalProperties": {"type": "string"}, "description": "动作的参数，值一律写成字符串。"},
    "device_id": {"type": "integer", "description": "在哪台设备上执行：query_devices 返回的 id。"},
    "reason": {"type": "string", "maxLength": ` + fmt.Sprint(actions.MaxReason) + `, "description": "为什么建议这样做，引用你查到的依据或用户的原话；审批人会读到它。` +
		fmt.Sprintf("写在 %d 字以内：超出的部分审批单上只显示前 %d 字，全文附在审批单详情里；详细的依据写在给用户的回答里。", actions.MaxReason, actions.MaxReason) + `"}` + incidentProperty + `
  }
}`
	var mu sync.Mutex
	filed := 0
	return agent.Tool{
		Name:          "propose_action",
		Category:      "处置",
		Tags:          []string{"审批单", "处置候选", "approval", "remediation"},
		FilesApproval: true,
		Description: "提出一个处置动作的候选，交给人审批。这个工具只创建一张待审批单，不会执行任何东西：只有" + approver + "有权限的人在审批页批准后，动作才经设备上的 Edge 执行。" +
			"这就是你在平台上做处置的方式：你不能直接改动主机，但可以用它提出动作，不要说自己没有这个能力。" +
			"只能从固定的动作目录里选，不能执行任意命令。目录：" + strings.Join(lines, "；") + "。" +
			"unit 是 systemd 服务名；container 是 Docker 容器名；dir 是绝对路径的目录，哪些服务、容器或目录可以操作由每台设备的 Edge 决定，不允许时会直接告诉你。" +
			"何时用：用户明确要求处置（重启服务、清理旧文件等），或证据已经指向明确的处置办法，而且目录里有对应的动作。" +
			"这时优先用它提出，不要只给手工执行的命令；目录里没有对应动作时，才给出建议的手工步骤，并说明需要人工执行。" +
			"用户已经说清楚目标（哪台主机、哪个服务或目录、多久以前）时直接提出，不要先用 ask_user 反问确认：审批就是确认；只有缺少必需的参数、又查不到时才问。主机先用 query_devices 查到 device_id。" +
			fmt.Sprintf("每次最多提出 %d 个；同样的候选已在等待审批时会返回那一张，不要重复提出。", max) +
			"提出之后要告诉用户：这只是候选，等待审批，尚未执行；结果里 note 说当前没有可用的审批人时，要如实转告。",
		Brief:   "用户要求处置（重启服务、清理旧文件等）或证据已指向动作目录里的处置办法时用：提交一张待审批单，批准后由 Edge 执行。",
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
			if incidentID != 0 && (origin.Kind == actions.OriginInvestigation || a.IncidentID == 0) {
				a.IncidentID = incidentID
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
			note := "已创建待审批单，尚未执行；需要" + approver + " operator 在审批页批准。"
			summary := fmt.Sprintf("已提出动作候选 #%d，等待审批", req.ID)
			if existing {
				note = "同样的候选已经在等待审批，没有再建新的；它尚未执行。"
				summary = fmt.Sprintf("动作候选 #%d 已在等待审批", req.ID)
			}
			if req.NoApprover {
				note += "需要" + approver + "审批人（" + eligibility + "），但当前没有可用的审批人：在管理员添加或启用这样的账号之前，" +
					"这张单不会被批准、也不会执行，到期后自动过期。请如实告诉用户：需要" + approver + "审批人，当前没有，可以请管理员添加或启用一个 operator 账号来审批。"
				summary += "（当前没有可用的审批人）"
			}
			out := map[string]any{
				"request_id": req.ID, "status": req.Status, "device": req.DeviceName, "steps": req.Steps,
				"expires_at": req.ExpiresAt, "existing": existing, "approver_available": !req.NoApprover, "note": note,
			}
			if req.ReasonFull != "" {
				out["reason_shortened"] = true
				if utf8.RuneCountInString(a.Reason) > actions.MaxReasonFull {
					out["reason_full_cut"] = true
					out["reason_note"] = fmt.Sprintf("原因超过 %d 字，审批单上显示前 %d 字，详情里也只保留前 %d 字；完整依据请写在给用户的回答里。", actions.MaxReason, actions.MaxReason, actions.MaxReasonFull)
				} else {
					out["reason_note"] = fmt.Sprintf("原因超过 %d 字，审批单上显示前 %d 字，全文附在审批单详情里。", actions.MaxReason, actions.MaxReason)
				}
			}
			return result(out, summary)
		},
	}
}
