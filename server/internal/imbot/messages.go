package imbot

import "fmt"

// Keep each translation beside its peers so a new message cannot miss a language.
var messages = map[string][3]string{
	"bind_guide":                         {"请私聊机器人发送「绑定」，连接你的 Picus 账号。", "請私訊機器人傳送「綁定」，連接你的 Picus 帳號。", "Send “bind” to the bot in a direct message to connect your Picus account."},
	"bind_private":                       {"请私聊机器人发送「绑定」。", "請私訊機器人傳送「綁定」。", "Please send “bind” to the bot in a direct message."},
	"bind_code":                          {"绑定码：%s（%d 分钟内有效）。请在控制台的 设置 → 账号 → 绑定 IM 中输入，并确认身份。", "綁定碼：%s（%d 分鐘內有效）。請在控制台的 設定 → 帳號 → 綁定 IM 中輸入，並確認身分。", "Binding code: %s (valid for %d minutes). Enter it in the console under Settings → Account → Bind IM, then confirm the identity."},
	"bind_link":                          {"打开绑定页面：%s", "開啟綁定頁面：%s", "Open the binding page: %s"},
	"already_bound":                      {"你已绑定 Picus 账号 %s。", "你已綁定 Picus 帳號 %s。", "You are already connected to the Picus account %s."},
	"bound":                              {"已绑定 Picus 账号 %s。", "已綁定 Picus 帳號 %s。", "Connected to the Picus account %s."},
	"help":                               {"发送问题可向 Picus 提问；事件卡片可认领或标记恢复，审批卡片可批准或拒绝。操作权限以你的 Picus 账号为准。发送「绑定」查看账号；填写拒绝理由时发送「取消」可取消。", "傳送問題可向 Picus 提問；事件卡片可認領或標記恢復，審批卡片可核准或拒絕。操作權限依你的 Picus 帳號而定。傳送「綁定」查看帳號；填寫拒絕理由時傳送「取消」可取消。", "Ask a question, acknowledge or resolve an incident, or approve or reject a request using its card. Your Picus account determines your permissions. Send “bind” to check your account, or “cancel” while entering a rejection reason."},
	"no_permission":                      {"你的账号没有操作权限。", "你的帳號沒有操作權限。", "Your account does not have permission to do this."},
	"not_bound_action":                   {"请先私聊机器人发送「绑定」，再操作卡片。", "請先私訊機器人傳送「綁定」，再操作卡片。", "Send “bind” to the bot in a direct message before using card actions."},
	"rate_limited":                       {"提问太频繁，请稍后再试。", "提問太頻繁，請稍後再試。", "Too many questions. Please try again shortly."},
	"too_long":                           {"问题请控制在 %d 字以内。", "問題請控制在 %d 字以內。", "Please keep your question within %d characters."},
	"busy":                               {"当前有问题正在处理，请稍后再试。", "目前有問題正在處理，請稍後再試。", "A question is being processed. Please try again shortly."},
	"no_model":                           {"尚未配置可用的 AI 模型，请联系管理员。", "尚未設定可用的 AI 模型，請聯絡管理員。", "No AI model is available. Please contact an administrator."},
	"ask_failed":                         {"这次回答未能完成，请稍后重试或打开控制台查看。", "這次回答未能完成，請稍後重試或開啟控制台查看。", "The answer could not be completed. Please retry or open the console."},
	"thinking":                           {"正在处理，请稍候。", "正在處理，請稍候。", "Working on your question."},
	"continue_in_console":                {"在控制台继续：%s", "在控制台繼續：%s", "Continue in the console: %s"},
	"answer_note":                        {"AI 生成，仅供参考，请以控制台为准。", "AI 產生，僅供參考，請以控制台為準。", "AI-generated guidance. Please verify it in the console."},
	"reject_ask_reason":                  {"请在私聊中回复审批单 #%d 的拒绝理由；发送「取消」可取消。", "請在私訊中回覆審批單 #%d 的拒絕理由；傳送「取消」可取消。", "Reply in a direct message with the reason for rejecting request #%d, or send “cancel”."},
	"reject_cancelled":                   {"已取消填写拒绝理由。", "已取消填寫拒絕理由。", "Rejection cancelled."},
	"done_acknowledged":                  {"已认领事件。", "已認領事件。", "Incident acknowledged."},
	"done_resolved":                      {"已标记恢复。", "已標記恢復。", "Incident marked resolved."},
	"done_approved":                      {"已批准。", "已核准。", "Request approved."},
	"done_rejected":                      {"已拒绝。", "已拒絕。", "Request rejected."},
	"not_found":                          {"内容不存在或已删除。", "內容不存在或已刪除。", "This item no longer exists."},
	"failed":                             {"操作未能完成，请稍后重试。", "操作未能完成，請稍後重試。", "The operation could not be completed. Please try again."},
	"conflict.assigned_to_other":         {"事件已由其他人认领。", "事件已由其他人認領。", "Someone else has already acknowledged this incident."},
	"conflict.already_assignee":          {"你已认领这个事件。", "你已認領這個事件。", "You have already acknowledged this incident."},
	"conflict.already_resolved":          {"事件已经恢复。", "事件已經恢復。", "This incident is already resolved."},
	"conflict.closed_cannot_acknowledge": {"事件已关闭，无法认领。", "事件已關閉，無法認領。", "A closed incident cannot be acknowledged."},
	"conflict.closed_cannot_resolve":     {"事件已关闭，无法标记恢复。", "事件已關閉，無法標記恢復。", "A closed incident cannot be resolved."},
	"refuse.not_pending":                 {"审批单已经处理。", "審批單已經處理。", "This request has already been decided."},
	"refuse.expired":                     {"审批单已过期。", "審批單已過期。", "This request has expired."},
	"refuse.self_approval":               {"不能审批自己发起或自己编写的工作流提出的请求。", "不能審批自己發起或自己編寫的工作流程提出的請求。", "You cannot decide a request you initiated or one proposed by a workflow you authored."},
	"refuse.note_required":               {"请填写拒绝理由。", "請填寫拒絕理由。", "Please provide a reason for rejecting this request."},
	"refuse.note_too_long":               {"拒绝理由最多 500 字，请缩短后重发。", "拒絕理由最多 500 字，請縮短後重傳。", "Keep the rejection reason within 500 characters and send it again."},
	"refuse.not_found":                   {"审批单不存在。", "審批單不存在。", "This request no longer exists."},
	"refuse.forbidden":                   {"你的账号没有审批权限。", "你的帳號沒有審批權限。", "Your account does not have permission to decide this request."},
	"card.incident.severity":             {"级别", "等級", "Severity"},
	"card.incident.status":               {"状态", "狀態", "Status"},
	"card.incident.service":              {"服务", "服務", "Service"},
	"card.incident.started":              {"开始时间", "開始時間", "Started"},
	"card.incident.alerts":               {"告警条数", "告警筆數", "Alerts"},
	"card.incident.assignee":             {"负责人", "負責人", "Assignee"},
	"card.incident.view":                 {"查看事件", "查看事件", "View incident"},
	"card.incident.btn_acknowledge":      {"认领", "認領", "Acknowledge"},
	"card.incident.btn_resolve":          {"标记恢复", "標記恢復", "Resolve"},
	"card.incident.firing":               {"进行中", "進行中", "Firing"},
	"card.incident.acknowledged":         {"已认领", "已認領", "Acknowledged"},
	"card.incident.resolved":             {"已恢复", "已恢復", "Resolved"},
	"card.incident.closed":               {"已关闭", "已關閉", "Closed"},
	"card.approval.title":                {"审批单 #%d", "審批單 #%d", "Approval request #%d"},
	"card.approval.action":               {"动作", "動作", "Action"},
	"card.approval.device":               {"目标设备", "目標設備", "Target device"},
	"card.approval.params":               {"完整参数", "完整參數", "All parameters"},
	"card.approval.reason":               {"原因", "原因", "Reason"},
	"card.approval.source":               {"来源", "來源", "Source"},
	"card.approval.requested_by":         {"发起人", "發起人", "Requested by"},
	"card.approval.expires":              {"过期时间", "到期時間", "Expires"},
	"card.approval.risk":                 {"风险", "風險", "Risk"},
	"card.approval.view":                 {"查看审批单", "查看審批單", "View request"},
	"card.approval.btn_approve":          {"批准", "核准", "Approve"},
	"card.approval.btn_reject":           {"拒绝", "拒絕", "Reject"},
	"card.approval.pending":              {"待审批", "待審批", "Pending"},
	"card.approval.approved":             {"已批准", "已核准", "Approved"},
	"card.approval.running":              {"执行中", "執行中", "Running"},
	"card.approval.succeeded":            {"执行成功", "執行成功", "Succeeded"},
	"card.approval.failed":               {"执行失败", "執行失敗", "Failed"},
	"card.approval.unknown":              {"结果未知", "結果未知", "Unknown result"},
	"card.approval.rejected":             {"已拒绝", "已拒絕", "Rejected"},
	"card.approval.expired":              {"已过期", "已過期", "Expired"},
	"card.approval.cancelled":            {"已撤回", "已撤回", "Cancelled"},
	"card.approval.decided_by":           {"由 %s 处理。%s", "由 %s 處理。%s", "Decided by %s. %s"},
	"source.manual":                      {"手动", "手動", "Manual"},
	"source.incident":                    {"事件", "事件", "Incident"},
	"source.ai":                          {"AI", "AI", "AI"},
	"source.workflow":                    {"工作流", "工作流程", "Workflow"},
}

func text(lang, key string, args ...any) string {
	translations, ok := messages[key]
	if !ok {
		return key
	}
	i := 0
	switch lang {
	case "zh-TW":
		i = 1
	case "en":
		i = 2
	}
	if len(args) == 0 {
		return translations[i]
	}
	return fmt.Sprintf(translations[i], args...)
}
