package imbot

import "fmt"

// Keep each translation beside its peers so a new message cannot miss a language.
var messages = map[string][3]string{
	"bind_guide":                           {"请私聊机器人发送「绑定」，连接你的 Picus 账号。", "請私訊機器人傳送「綁定」，連接你的 Picus 帳號。", "Send “bind” to the bot in a direct message to connect your Picus account."},
	"bind_private":                         {"请私聊机器人发送「绑定」。", "請私訊機器人傳送「綁定」。", "Please send “bind” to the bot in a direct message."},
	"bind_code":                            {"绑定码：%s（%d 分钟内有效）。请在控制台的 设置 → 账号 → 绑定 IM 中输入，并确认身份。", "綁定碼：%s（%d 分鐘內有效）。請在控制台的 設定 → 帳號 → 綁定 IM 中輸入，並確認身分。", "Binding code: %s (valid for %d minutes). Enter it in the console under Settings → Account → Bind IM, then confirm the identity."},
	"bind_link":                            {"打开绑定页面：%s", "開啟綁定頁面：%s", "Open the binding page: %s"},
	"already_bound":                        {"你已绑定 Picus 账号 %s。", "你已綁定 Picus 帳號 %s。", "You are already connected to the Picus account %s."},
	"bound":                                {"已绑定 Picus 账号 %s。", "已綁定 Picus 帳號 %s。", "Connected to the Picus account %s."},
	"help":                                 {"发送问题可向 Picus 提问；事件卡片可认领或标记恢复，审批卡片可批准。要拒绝审批单，请私聊发送「拒绝 单号 理由」。操作权限以你的 Picus 账号为准；群聊提问按只读角色查询。发送「绑定」查看账号。", "傳送問題可向 Picus 提問；事件卡片可認領或標記恢復，審批卡片可核准。要拒絕審批單，請私訊傳送「拒絕 單號 理由」。操作權限依你的 Picus 帳號而定；群聊提問按唯讀角色查詢。傳送「綁定」查看帳號。", "Ask a question, acknowledge or resolve an incident, or approve a request using its card. To reject a request, send “reject <id> <reason>” in a direct message. Your Picus account determines your permissions; group questions use the viewer role. Send “bind” to check your account."},
	"no_permission":                        {"你的账号没有操作权限。", "你的帳號沒有操作權限。", "Your account does not have permission to do this."},
	"password_change_required":             {"请先在 Picus 控制台修改密码，再使用机器人。", "請先在 Picus 控制台修改密碼，再使用機器人。", "Change your password in the Picus console before using the bot."},
	"not_bound_action":                     {"请先私聊机器人发送「绑定」，再操作卡片。", "請先私訊機器人傳送「綁定」，再操作卡片。", "Send “bind” to the bot in a direct message before using card actions."},
	"rate_limited":                         {"提问太频繁，请稍后再试。", "提問太頻繁，請稍後再試。", "Too many questions. Please try again shortly."},
	"too_long":                             {"问题请控制在 %d 字以内。", "問題請控制在 %d 字以內。", "Please keep your question within %d characters."},
	"busy":                                 {"当前有问题正在处理，请稍后再试。", "目前有問題正在處理，請稍後再試。", "A question is being processed. Please try again shortly."},
	"no_model":                             {"尚未配置可用的 AI 模型，请联系管理员。", "尚未設定可用的 AI 模型，請聯絡管理員。", "No AI model is available. Please contact an administrator."},
	"ask_failed":                           {"这次回答未能完成，请稍后重试或打开控制台查看。", "這次回答未能完成，請稍後重試或開啟控制台查看。", "The answer could not be completed. Please retry or open the console."},
	"continue_in_console":                  {"在控制台继续：%s", "在控制台繼續：%s", "Continue in the console: %s"},
	"answer_note":                          {"AI 生成，仅供参考，请以控制台为准。", "AI 產生，僅供參考，請以控制台為準。", "AI-generated guidance. Please verify it in the console."},
	"reject_how":                           {"要拒绝审批单 #%[1]d，请回复：拒绝 %[1]d 理由", "要拒絕審批單 #%[1]d，請回覆：拒絕 %[1]d 理由", "To reject request #%[1]d, reply: reject %[1]d <reason>"},
	"done_acknowledged":                    {"已认领事件。", "已認領事件。", "Incident acknowledged."},
	"done_resolved":                        {"已标记恢复。", "已標記恢復。", "Incident marked resolved."},
	"done_approved":                        {"已批准。", "已核准。", "Request approved."},
	"done_rejected":                        {"已拒绝。", "已拒絕。", "Request rejected."},
	"not_found":                            {"内容不存在或已删除。", "內容不存在或已刪除。", "This item no longer exists."},
	"failed":                               {"操作未能完成，请稍后重试。", "操作未能完成，請稍後重試。", "The operation could not be completed. Please try again."},
	"conflict.assigned_to_other":           {"事件已由其他人认领。", "事件已由其他人認領。", "Someone else has already acknowledged this incident."},
	"conflict.already_assignee":            {"你已认领这个事件。", "你已認領這個事件。", "You have already acknowledged this incident."},
	"conflict.already_resolved":            {"事件已经恢复。", "事件已經恢復。", "This incident is already resolved."},
	"conflict.alerts_still_firing":         {"告警仍在触发，请到控制台确认恢复。", "告警仍在觸發，請到控制台確認恢復。", "Alerts are still firing. Confirm resolution in the console."},
	"conflict.closed_cannot_acknowledge":   {"事件已关闭，无法认领。", "事件已關閉，無法認領。", "A closed incident cannot be acknowledged."},
	"conflict.closed_cannot_resolve":       {"事件已关闭，无法标记恢复。", "事件已關閉，無法標記恢復。", "A closed incident cannot be resolved."},
	"refuse.not_pending":                   {"审批单已经处理。", "審批單已經處理。", "This request has already been decided."},
	"refuse.expired":                       {"审批单已过期。", "審批單已過期。", "This request has expired."},
	"refuse.self_approval":                 {"不能审批自己发起或自己编写的工作流提出的请求。", "不能審批自己發起或自己編寫的工作流程提出的請求。", "You cannot decide a request you initiated or one proposed by a workflow you authored."},
	"refuse.note_required":                 {"请填写拒绝理由。", "請填寫拒絕理由。", "Please provide a reason for rejecting this request."},
	"refuse.note_too_long":                 {"拒绝理由最多 500 字，请缩短后重发。", "拒絕理由最多 500 字，請縮短後重傳。", "Keep the rejection reason within 500 characters and send it again."},
	"refuse.not_found":                     {"审批单不存在。", "審批單不存在。", "This request no longer exists."},
	"refuse.console_only":                  {"这类申请只能在控制台处理。", "這類申請只能在控制台處理。", "This type of request can only be handled in the console."},
	"refuse.forbidden":                     {"你的账号没有审批权限。", "你的帳號沒有審批權限。", "Your account does not have permission to decide this request."},
	"card.incident.status":                 {"状态", "狀態", "Status"},
	"card.incident.service":                {"服务", "服務", "Service"},
	"card.incident.started":                {"开始时间", "開始時間", "Started"},
	"card.incident.triggers":               {"触发记录", "觸發記錄", "Triggers"},
	"card.incident.trigger_summary":        {"已触发 %d 次，最近一次 %s", "已觸發 %d 次，最近一次 %s", "Triggered %d times, last at %s"},
	"card.incident.related_fault":          {"所属故障：%s", "所屬故障：%s", "Related fault: %s"},
	"card.incident.runbook":                {"Runbook", "Runbook", "Runbook"},
	"card.incident.view_analysis":          {"查看分析", "查看分析", "View analysis"},
	"card.incident.assignee":               {"负责人", "負責人", "Assignee"},
	"card.incident.view":                   {"查看事件", "查看事件", "View incident"},
	"card.incident.btn_acknowledge":        {"认领", "認領", "Acknowledge"},
	"card.incident.btn_resolve":            {"标记恢复", "標記恢復", "Resolve"},
	"card.incident.status.firing":          {"告警中", "告警中", "Firing"},
	"card.incident.status.resolving":       {"已恢复·观察中", "已恢復·觀察中", "Recovered · Monitoring"},
	"card.incident.status.resolved":        {"已修复", "已修復", "Fixed"},
	"card.incident.manual_resolved_firing": {"人工标记恢复，告警仍在触发", "人工標記恢復，告警仍在觸發", "Manually marked resolved while alerts were still firing."},
	"card.incident.status.closed":          {"已关闭", "已關閉", "Closed"},
	"card.approval.title":                  {"审批单 #%d", "審批單 #%d", "Approval request #%d"},
	"card.approval.action":                 {"动作", "動作", "Action"},
	"card.approval.device":                 {"目标设备", "目標設備", "Target device"},
	"card.approval.params":                 {"完整参数", "完整參數", "All parameters"},
	"card.approval.reason":                 {"原因", "原因", "Reason"},
	"card.approval.source":                 {"来源", "來源", "Source"},
	"card.approval.requested_by":           {"发起人", "發起人", "Requested by"},
	"card.approval.expires":                {"过期时间", "到期時間", "Expires"},
	"card.approval.risk":                   {"风险", "風險", "Risk"},
	"card.approval.view":                   {"查看审批单", "查看審批單", "View request"},
	"card.approval.btn_approve":            {"批准", "核准", "Approve"},
	"card.approval.btn_reject":             {"拒绝", "拒絕", "Reject"},
	"card.approval.status.pending":         {"待审批", "待審批", "Pending"},
	"card.approval.status.approved":        {"已批准，等待执行", "已核准，等待執行", "Approved, waiting to run"},
	"card.approval.status.running":         {"执行中", "執行中", "Running"},
	"card.approval.status.succeeded":       {"执行成功", "執行成功", "Succeeded"},
	"card.approval.status.failed":          {"执行失败", "執行失敗", "Failed"},
	"card.approval.status.unknown":         {"结果未知", "結果未知", "Unknown result"},
	"card.approval.status.rejected":        {"已拒绝", "已拒絕", "Rejected"},
	"card.approval.status.expired":         {"已过期", "已過期", "Expired"},
	"card.approval.status.cancelled":       {"已撤回", "已撤回", "Cancelled"},
	"card.approval.decided_by":             {"由 %s 处理。%s", "由 %s 處理。%s", "Decided by %s. %s"},
	"card.approval.action.service.restart": {"重启服务", "重新啟動服務", "Restart service"},
	"card.approval.action.files.cleanup":   {"清理文件", "清理檔案", "Clean up files"},
	"card.approval.action.diag.collect":    {"采集诊断信息", "收集診斷資訊", "Collect diagnostics"},

	"card.approval.action.managed.alertmanager":     {"下发 Alertmanager 配置", "下發 Alertmanager 設定", "Deploy Alertmanager configuration"},
	"card.approval.action.managed.prometheus_rules": {"下发 Prometheus 规则", "下發 Prometheus 規則", "Deploy Prometheus rules"},
	"card.approval.managed.trigger.change":          {"配置变更", "設定變更", "Configuration change"},
	"card.approval.managed.trigger.manual":          {"手动发起", "手動發起", "Requested manually"},

	"card.approval.source.manual":        {"手动", "手動", "Manual"},
	"card.approval.source.incident":      {"事件", "事件", "Incident"},
	"card.approval.source.ai":            {"AI", "AI", "AI"},
	"card.approval.source.workflow":      {"工作流", "工作流程", "Workflow"},
	"card.approval.source.managed":       {"托管下发", "託管下發", "Managed delivery"},
	"card.approval.risk.low":             {"低", "低", "Low"},
	"card.approval.risk.medium":          {"中", "中", "Medium"},
	"card.approval.risk.high":            {"高", "高", "High"},
	"card.approval.origin.conversation":  {"对话", "對話", "Conversation"},
	"card.approval.origin.investigation": {"调查", "調查", "Investigation"},
	"card.approval.origin.workflow":      {"工作流", "工作流程", "Workflow"},
}

func text(lang, key string, args ...any) string {
	translations, ok := messages[key]
	if !ok {
		translations = messages["failed"]
		args = nil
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
