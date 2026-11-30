package notify

import (
	"fmt"
	"html/template"
	"strings"
	"time"

	"picus/internal/incidents"
	"picus/internal/redact"
)

var emailWords = map[string][3]string{
	"created":        {"告警触发", "告警觸發", "Alert triggered"},
	"updated":        {"触发次数更新", "觸發次數更新", "Trigger count updated"},
	"resolved":       {"告警已修复", "告警已修復", "Alert resolved"},
	"conclusion":     {"调查结论", "調查結論", "Investigation conclusion"},
	"digest":         {"%d 条告警通知已合并", "已合併 %d 則告警通知", "%d alert notifications combined"},
	"digest_subject": {"告警通知汇总", "告警通知彙總", "Alert notification digest"},
	"test":           {"Picus 邮件通道测试", "Picus 郵件通道測試", "Picus email channel test"},
	"test_body":      {"这是一封测试邮件，说明邮件通道配置正确。", "這是一封測試郵件，表示郵件通道設定正確。", "This test message confirms that your email channel is configured correctly."},
	"workflow":       {"工作流通知", "工作流程通知", "Workflow notification"},
	"no_fault":       {"未发现故障", "未發現故障", "No fault found"},
	"inconclusive":   {"证据不足，未能确定根因", "證據不足，無法確認根因", "Not enough evidence to determine the root cause"},
	"severity":       {"级别", "等級", "Severity"},
	"object":         {"对象", "對象", "Object"},
	"service":        {"服务", "服務", "Service"},
	"alert":          {"告警名", "告警名稱", "Alert name"},
	"status":         {"状态", "狀態", "Status"},
	"firing":         {"告警中", "告警中", "Firing"},
	"resolving":      {"恢复中", "恢復中", "Recovering"},
	"recovered":      {"已修复", "已修復", "Resolved"},
	"trigger_count":  {"触发次数", "觸發次數", "Trigger count"},
	"opened_at":      {"首次触发", "首次觸發", "First triggered"},
	"last_at":        {"最近触发", "最近觸發", "Most recent trigger"},
	"fault":          {"所属故障组", "所屬故障群組", "Fault group"},
	"analysis":       {"查看分析", "查看分析", "View analysis"},
	"runbook":        {"Runbook", "Runbook", "Runbook"},
	"console":        {"查看事件", "查看事件", "View incident"},
	"description":    {"描述", "描述", "Description"},
	"root_cause":     {"根因", "根因", "Root cause"},
	"footer":         {"同一告警的后续更新会回复在这封邮件下 · 由 Picus 发送", "同一告警的後續更新會回覆在這封郵件下 · 由 Picus 發送", "Later updates on this alert reply to this email · Sent by Picus"},
	"digest_footer":  {"这一小时发给你的告警邮件已达上限，以上通知合并发送 · 由 Picus 发送", "這一小時寄給你的告警郵件已達上限，以上通知合併寄送 · 由 Picus 發送", "You reached this hour's limit of alert emails, so these were combined · Sent by Picus"},

	"root_cause_review":    {"根因（待人工复核）", "根因（待人工複核）", "Root cause (needs review)"},
	"unverified_top":       {"排除第一候选 %s 的依据未核验", "排除第一候選 %s 的依據未核驗", "The evidence for ruling out the top candidate %s is not verified"},
	"unverified_top_any":   {"排除第一候选的依据未核验", "排除第一候選的依據未核驗", "The evidence for ruling out the top candidate is not verified"},
	"unverified_other":     {"有校验项未满足", "有校驗項未滿足", "Some checks were not met"},
	"unverified_separator": {"；", "；", "; "},
}

// Colours of the email's top bar: the severity while an alert fires, then what the email is about.
var emailTones = map[string]string{
	"P1": "#c62828", "P2": "#d9480f", "P3": "#b7791f", "P4": "#1e6bb8",
	"resolved": "#2e7d32", "conclusion": "#4c3fb0", "plain": "#37474f",
}

var emailTemplate = template.Must(template.New("email").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"></head>
<body style="margin:0;padding:0;background:#f2f4f7;color:#1f2933;font-family:-apple-system,'Segoe UI','PingFang SC','Hiragino Sans GB','Microsoft YaHei','Noto Sans CJK SC',Arial,sans-serif">
<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="background:#f2f4f7"><tr><td align="center" style="padding:24px 12px">
<table role="presentation" width="600" cellspacing="0" cellpadding="0" style="width:100%;max-width:600px;background:#ffffff;border:1px solid #e3e7ed;border-radius:8px;border-collapse:separate;overflow:hidden">
<tr><td style="height:4px;background:{{.Tone}};font-size:0;line-height:0">&nbsp;</td></tr>
<tr><td style="padding:20px 24px 4px;font-size:13px;line-height:18px;color:{{.Tone}};font-weight:600">{{.Heading}}</td></tr>
{{if .Title}}<tr><td style="padding:0 24px 12px;font-size:20px;line-height:28px;font-weight:700;color:#111827">{{.Title}}</td></tr>{{end}}
{{if .Conclusion}}<tr><td style="padding:8px 24px">
<div style="padding:12px 14px;border-left:3px solid {{.ConclusionTone}};background:#f6f5fd;font-size:14px;line-height:22px;color:#1f2933"><div style="font-size:12px;color:#6b7280;margin-bottom:4px">{{.ConclusionLabel}}</div>{{.Conclusion}}{{if .Caveat}}<div style="color:{{.ConclusionTone}};margin-top:4px">{{.Caveat}}</div>{{end}}</div></td></tr>{{end}}
{{if .Facts}}<tr><td style="padding:4px 24px 8px">
<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="font-size:14px;line-height:22px">
{{range .Facts}}<tr><td valign="top" style="width:96px;padding:5px 12px 5px 0;color:#6b7280;white-space:nowrap">{{.Label}}</td><td valign="top" style="padding:5px 0;color:#111827">{{if .Strong}}<span style="display:inline-block;padding:0 8px;border-radius:10px;background:{{.Strong}};color:#ffffff;font-size:12px;line-height:20px;font-weight:600">{{.Value}}</span>{{else}}{{.Value}}{{end}}</td></tr>{{end}}
</table></td></tr>{{end}}
{{if .Note}}<tr><td style="padding:8px 24px">
<div style="padding:12px 14px;background:#f7f8fa;border-radius:6px;font-size:14px;line-height:22px;color:#374151;white-space:pre-wrap">{{.Note}}</div></td></tr>{{end}}

{{if .Items}}<tr><td style="padding:4px 24px 8px">
<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="font-size:14px;line-height:22px">
{{range .Items}}<tr><td style="padding:9px 0;border-bottom:1px solid #eef0f3"><div style="font-size:12px;color:#6b7280">{{.Label}}</div>{{if .Link}}<a href="{{.Link}}" style="color:#1d4ed8;text-decoration:none">{{.Value}}</a>{{else}}{{.Value}}{{end}}</td></tr>{{end}}
</table></td></tr>{{end}}
{{if or .Primary .Links}}<tr><td style="padding:12px 24px 4px">
{{if .Primary}}<a href="{{.Primary.Link}}" style="display:inline-block;padding:9px 18px;margin:0 8px 8px 0;background:{{.Tone}};color:#ffffff;border-radius:6px;font-size:14px;font-weight:600;text-decoration:none">{{.Primary.Value}}</a>{{end}}
{{range .Links}}<a href="{{.Link}}" style="display:inline-block;padding:8px 14px;margin:0 8px 8px 0;border:1px solid #d5dae1;color:#1f2933;border-radius:6px;font-size:14px;text-decoration:none">{{.Value}}</a>{{end}}
</td></tr>{{end}}
<tr><td style="padding:12px 24px 20px;font-size:12px;line-height:18px;color:#9aa3af">{{.Footer}}</td></tr>
</table></td></tr></table></body></html>`))

// emailRow is one line of an email: a fact (label and value; Strong colours the value as a badge) or a link.
type emailRow struct{ Label, Value, Link, Strong string }

// emailBody is what one email says, in the reader's language; the text and HTML versions are both made from it.
type emailBody struct {
	Heading, Tone, Title, Note, Conclusion, ConclusionLabel, Footer string
	ConclusionTone, Caveat                                          string
	Facts, Items, Links                                             []emailRow
	Primary                                                         *emailRow
}

func renderEmail(msg Message, lang string, loc *time.Location) (subject, text, html string) {
	index := map[string]int{"zh-TW": 1, "en": 2}[lang]
	word := func(key string) string { return emailWords[key][index] }
	clean := func(s string) string {
		safe, _ := redact.String(s)
		return safe
	}
	safeLink := func(link string) string {
		if safe, n := redact.String(incidents.SafeLink(link)); n == 0 {
			return safe
		}
		return ""
	}
	statusLabel := func(status string) string {
		switch status {
		case "firing", "acknowledged":
			return word("firing")
		case "resolving":
			return word("resolving")
		case "resolved", "closed":
			return word("recovered")
		default:
			return ""
		}
	}
	body := emailBody{Heading: word(msg.Event), Tone: emailTones["plain"], Footer: word("footer")}
	fact := func(label, value, strong string) {
		if value != "" {
			body.Facts = append(body.Facts, emailRow{Label: label, Value: value, Strong: strong})
		}
	}
	link := func(label, target string) {
		if target != "" {
			body.Links = append(body.Links, emailRow{Value: label, Link: target})
		}
	}
	switch msg.Event {
	case "test":
		subject = "[Picus] " + body.Heading
		body.Note, body.Footer = word("test_body"), "Picus"
	case "digest":
		body.Heading = fmt.Sprintf(body.Heading, len(msg.Digest))
		body.Footer = word("digest_footer")
		subject = "[Picus] " + word("digest_subject")
		for _, item := range msg.Digest {
			label := word(item.Event)
			value := clean(item.Title)
			if item.Incident != nil {
				status := item.Incident.Status
				if cycle := item.Incident.Activity; cycle != nil {
					status = cycle.Status
					if item.Event == "resolved" && cycle.ManualResolveWhileFiring {
						value += " · " + manualResolveWarning(lang)
					}
				}
				if s := statusLabel(status); s != "" {
					label += " · " + s
				}
			}
			body.Items = append(body.Items, emailRow{Label: label, Value: value, Link: safeLink(item.Link)})
		}
	default:
		body.Title = clean(msg.Title)
		severity := ""
		if inc := msg.Incident; inc != nil {
			body.Title, severity = clean(inc.Title), clean(inc.Severity)
			status := inc.Status
			if cycle := inc.Activity; cycle != nil {
				status = cycle.Status
			}
			if msg.Event == "resolved" {
				status = "resolved"
			}
			switch {
			case msg.Event == "conclusion":
				body.Tone = emailTones["conclusion"]
			case status == "resolved" || status == "closed":
				body.Tone = emailTones["resolved"]
			case emailTones[severity] != "":
				body.Tone = emailTones[severity]
			}
			if severity != "" {
				body.Heading += " · " + severity
			}
			statusTone := emailTones[severity]
			if status == "resolved" || status == "closed" {
				statusTone = emailTones["resolved"]
			} else if status == "resolving" || statusTone == "" {
				statusTone = emailTones["plain"]
			}
			fact(word("status"), statusLabel(status), statusTone)
			fact(word("object"), clean(msg.Object), "")
			fact(word("service"), clean(inc.Service), "")
			fact(word("alert"), clean(msg.Rule), "")
			if cycle := inc.Activity; cycle != nil {
				fact(word("trigger_count"), fmt.Sprint(cycle.TriggerCount), "")
				fact(word("opened_at"), cycle.OpenedAt.In(loc).Format(timeLayout), "")
				fact(word("last_at"), cycle.LastTriggeredAt.In(loc).Format(timeLayout), "")
			}
			body.Note = clean(inc.Description)
			if msg.Event == "resolved" && inc.Activity != nil && inc.Activity.ManualResolveWhileFiring {
				body.Note = strings.TrimSpace(manualResolveWarning(lang) + "\n\n" + body.Note)
			}

			consoleLink, _, _ := strings.Cut(msg.Link, "?report=")
			if fault := inc.RelatedFault; fault != nil {
				fact(word("fault"), clean(fault.Title), "")
				baseURL := strings.TrimSuffix(consoleLink, fmt.Sprintf("/incidents/%d", inc.ID))
				if baseURL != consoleLink && fault.ReportID > 0 && msg.Event != "conclusion" {
					link(word("analysis"), safeLink(fmt.Sprintf("%s/incidents/%d?report=%d#investigation", baseURL, fault.ReportIncidentID, fault.ReportID)))
				}
			} else if msg.GroupID != 0 {
				fact(word("fault"), fmt.Sprintf("#%d", msg.GroupID), "")
			}
			if msg.Event == "conclusion" {
				body.ConclusionTone = body.Tone
				switch msg.ConclusionKind {
				case "root_cause":
					body.ConclusionLabel, body.Conclusion = word("root_cause"), clean(msg.Conclusion)
					if msg.Review {
						body.ConclusionLabel = word("root_cause_review")
						body.ConclusionTone = "#b7791f"
						body.Caveat = unverifiedText(msg.Unverified, word, clean)
					}
				case "no_fault":
					body.ConclusionLabel, body.Conclusion = word("no_fault"), clean(msg.Conclusion)
				default:
					body.ConclusionLabel, body.Conclusion = word("conclusion"), word("inconclusive")
				}
				if target := safeLink(msg.Link); target != "" && msg.Link != consoleLink {
					body.Primary = &emailRow{Value: word("analysis"), Link: target}
				}
			}
			if target := safeLink(consoleLink); target != "" {
				if body.Primary == nil {
					body.Primary = &emailRow{Value: word("console"), Link: target}
				} else {
					link(word("console"), target)
				}
			}
			link(word("runbook"), safeLink(inc.RunbookURL))
		} else {
			body.Note = clean(msg.Text)
		}
		subject = "[Picus]"
		if severity != "" {
			subject += "[" + strings.Join(strings.Fields(severity), " ") + "]"
		}
		subject += " " + cutRunes(strings.Join(strings.Fields(body.Title), " "), 120)
	}
	var plain, rich strings.Builder
	plain.WriteString(body.Heading)
	if body.Title != "" {
		fmt.Fprintf(&plain, "\n%s\n", body.Title)
	}
	for _, row := range body.Facts {
		fmt.Fprintf(&plain, "\n%s: %s", row.Label, row.Value)
	}
	if body.Note != "" {
		fmt.Fprintf(&plain, "\n\n%s", body.Note)
	}
	if body.Conclusion != "" {
		fmt.Fprintf(&plain, "\n\n%s: %s", body.ConclusionLabel, body.Conclusion)
		if body.Caveat != "" {
			fmt.Fprintf(&plain, "\n%s", body.Caveat)
		}
	}
	for _, row := range body.Items {
		fmt.Fprintf(&plain, "\n\n%s\n%s", row.Label, row.Value)
		if row.Link != "" {
			fmt.Fprintf(&plain, "\n%s", row.Link)
		}
	}
	links := body.Links
	if body.Primary != nil {
		links = append([]emailRow{*body.Primary}, links...)
	}
	if len(links) > 0 {
		plain.WriteString("\n")
	}
	for _, row := range links {
		fmt.Fprintf(&plain, "\n%s: %s", row.Value, row.Link)
	}
	fmt.Fprintf(&plain, "\n\n-- \n%s\n", body.Footer)
	// Every interpolated value is plain text or a URL checked by both SafeLink and the template.
	_ = emailTemplate.Execute(&rich, body)
	return subject, plain.String(), rich.String()
}
