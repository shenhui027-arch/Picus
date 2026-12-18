package notify

import (
	"fmt"
	"strings"
	"time"

	"picus/internal/incidents"
	"picus/internal/redact"
)

func redactText(s string) string {
	out, _ := redact.String(s)
	return out
}

// Message is the content stored with a delivery. Threaded email refreshes the cycle at send time.
type Message struct {
	Event    string           `json:"event"`
	Title    string           `json:"title"`
	Text     string           `json:"text"`     // markdown body
	Color    string           `json:"color"`    // Feishu card header template
	Link     string           `json:"link"`     // console address of the incident; empty without a public URL
	Incident *incidentPayload `json:"incident"` // nil for workflow and test messages

	Object         string            `json:"object,omitempty"`
	Rule           string            `json:"rule,omitempty"`
	GroupID        int64             `json:"group_id,omitempty"`
	Conclusion     string            `json:"conclusion,omitempty"`
	ConclusionKind string            `json:"conclusion_kind,omitempty"`
	Review         bool              `json:"review,omitempty"`
	Unverified     []unverifiedCheck `json:"unverified,omitempty"`
	Digest         []Message         `json:"digest,omitempty"`
}

type unverifiedCheck struct {
	Code      string `json:"code"`
	TopObject string `json:"top_object"`
}

// incidentPayload is the incident part of the generic webhook body.
type incidentPayload struct {
	ID           int64                   `json:"id"`
	Title        string                  `json:"title"`
	Severity     string                  `json:"severity"`
	Status       string                  `json:"status"`
	Service      string                  `json:"service"`
	Description  string                  `json:"description"`
	GroupKey     string                  `json:"group_key"`
	AlertCount   int                     `json:"alert_count"`
	StartedAt    time.Time               `json:"started_at"`
	ResolvedAt   *time.Time              `json:"resolved_at"`
	Activity     *incidents.AlertCycle   `json:"activity,omitempty"`
	RelatedFault *incidents.RelatedFault `json:"related_fault,omitempty"`
	RunbookURL   string                  `json:"runbook_url,omitempty"`
}

const timeLayout = "2006-01-02 15:04:05"

var severityColors = map[string]string{"P1": "red", "P2": "orange", "P3": "yellow", "P4": "blue"}

// buildMessage turns the start or end of an alert cycle into a notification.
func buildMessage(change incidents.Change, loc *time.Location, publicURL string) Message {
	inc, cycle := change.Incident, change.Cycle
	title := redactText(inc.Title)
	severity := redactText(inc.Severity)
	service := redactText(inc.Service)
	description := redactText(inc.Description)
	runbookURL := redactText(incidents.SafeLink(inc.RunbookURL))
	msg := Message{Event: "created", Object: redactText(inc.Object), Rule: redactText(inc.Rule), GroupID: inc.GroupID, Incident: &incidentPayload{
		ID: inc.ID, Title: title, Severity: severity, Status: inc.Status, Service: service,
		Description: description, GroupKey: inc.GroupKey, AlertCount: inc.AlertCount,
		StartedAt: inc.StartedAt, ResolvedAt: inc.ResolvedAt, Activity: cycle, RelatedFault: inc.RelatedFault, RunbookURL: runbookURL,
	}}
	if msg.Incident.RelatedFault != nil {
		faultCopy := *msg.Incident.RelatedFault
		faultCopy.Title = redactText(faultCopy.Title)
		msg.Incident.RelatedFault = &faultCopy
	}
	publicURL = strings.TrimRight(publicURL, "/")
	if publicURL != "" {
		msg.Link = fmt.Sprintf("%s/incidents/%d", publicURL, inc.ID)
	}
	openedAt := cycle.OpenedAt.In(loc).Format(timeLayout)
	if change.Kind == incidents.ChangeCycleSettled {
		msg.Event, msg.Title, msg.Color = "resolved", "已修复："+title, "green"
		lines := []string{"首次触发时间：" + openedAt, fmt.Sprintf("共触发 %d 次", cycle.TriggerCount)}
		if cycle.ManualResolveWhileFiring {
			lines = append(lines, manualResolveWarning("zh-CN"))
		}
		if msg.Link != "" {
			lines = append(lines, "查看事件："+msg.Link)
		}
		msg.Text = strings.Join(lines, "\n\n")
		return msg
	}

	msg.Title, msg.Color = fmt.Sprintf("【%s 告警】%s", severity, title), severityColors[inc.Severity]
	if msg.Color == "" {
		msg.Color = "red"
	}
	lines := []string{"**级别**：" + severity, "**状态**：告警中"}
	if service != "" {
		lines = append(lines, "**服务**："+service)
	}
	lines = append(lines, "**开始时间**："+openedAt, fmt.Sprintf("已触发 %d 次", cycle.TriggerCount))
	if description != "" {
		lines = append(lines, "**描述**："+description)
	}
	if link := msg.Incident.RunbookURL; link != "" {
		address := strings.NewReplacer("(", "%28", ")", "%29", "\\", "%5C", "\n", "%0A", "\r", "%0D", " ", "%20").Replace(link)
		lines = append(lines, "[Runbook]("+address+")")
	}
	if fault := msg.Incident.RelatedFault; fault != nil {
		line := "所属故障：" + fault.Title
		if publicURL != "" {
			line += fmt.Sprintf("，[查看分析](%s/incidents/%d?report=%d#investigation)", publicURL, fault.ReportIncidentID, fault.ReportID)
		}
		lines = append(lines, line)
	}
	if msg.Link != "" {
		lines = append(lines, fmt.Sprintf("[查看事件](%s)", msg.Link))
	}
	// A blank line between lines: DingTalk and WeCom markdown only break paragraphs that way.
	msg.Text = strings.Join(lines, "\n\n")
	return msg
}

func manualResolveWarning(language string) string {
	switch language {
	case "en":
		return "Manually marked resolved while alerts were still firing."
	case "zh-TW":
		return "人工標記恢復，告警仍在觸發"
	default:
		return "人工标记恢复，告警仍在触发"
	}
}

func testMessage() Message {
	return Message{
		Event: "test",
		Title: "【测试】Picus 通知渠道测试",
		Text:  "这是一条测试消息，说明这个渠道配置正确。收到它不需要做任何处理。",
		Color: "blue",
	}
}
