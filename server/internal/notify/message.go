package notify

import (
	"fmt"
	"strings"
	"time"

	"picus/internal/incidents"
)

// Message is the content of one notification, stored with its delivery so a retry sends exactly
// what the first attempt would have, however the incident changed meanwhile.
type Message struct {
	Event    string           `json:"event"` // created, reopened, resolved or test
	Title    string           `json:"title"`
	Text     string           `json:"text"`     // markdown body
	Color    string           `json:"color"`    // Feishu card header template
	Link     string           `json:"link"`     // console address of the incident; empty without a public URL
	Incident *incidentPayload `json:"incident"` // nil for a test message
}

// incidentPayload is the incident part of the generic webhook body.
type incidentPayload struct {
	ID          int64      `json:"id"`
	Title       string     `json:"title"`
	Severity    string     `json:"severity"`
	Status      string     `json:"status"`
	Service     string     `json:"service"`
	Description string     `json:"description"`
	GroupKey    string     `json:"group_key"`
	AlertCount  int        `json:"alert_count"`
	StartedAt   time.Time  `json:"started_at"`
	ResolvedAt  *time.Time `json:"resolved_at"`
}

const timeLayout = "2006-01-02 15:04:05"

var statusNames = map[string]string{
	incidents.StatusFiring:       "进行中",
	incidents.StatusAcknowledged: "已认领",
	incidents.StatusResolved:     "已恢复",
	incidents.StatusClosed:       "已关闭",
}

var severityColors = map[string]string{"P1": "red", "P2": "orange", "P3": "yellow", "P4": "blue"}

// buildMessage turns a change of an incident into a notification.
func buildMessage(change incidents.Change, loc *time.Location, publicURL string) Message {
	inc := change.Incident
	msg := Message{Event: string(change.Kind), Incident: &incidentPayload{
		ID: inc.ID, Title: inc.Title, Severity: inc.Severity, Status: inc.Status, Service: inc.Service,
		Description: inc.Description, GroupKey: inc.GroupKey, AlertCount: inc.AlertCount,
		StartedAt: inc.StartedAt, ResolvedAt: inc.ResolvedAt,
	}}
	switch change.Kind {
	case incidents.ChangeResolved:
		msg.Title, msg.Color = "【已恢复】"+inc.Title, "green"
	case incidents.ChangeReopened:
		msg.Title, msg.Color = "【再次触发】"+inc.Title, "orange"
	default:
		msg.Title, msg.Color = fmt.Sprintf("【%s 告警】%s", inc.Severity, inc.Title), severityColors[inc.Severity]
	}
	if msg.Color == "" {
		msg.Color = "red"
	}

	lines := []string{"**级别**：" + inc.Severity, "**状态**：" + statusNames[inc.Status]}
	if inc.Service != "" {
		lines = append(lines, "**服务**："+inc.Service)
	}
	lines = append(lines,
		"**开始时间**："+inc.StartedAt.In(loc).Format(timeLayout),
		fmt.Sprintf("**告警条数**：%d", inc.AlertCount))
	if change.Kind == incidents.ChangeResolved && inc.ResolvedAt != nil {
		lines = append(lines, "**持续时长**："+formatDuration(inc.ResolvedAt.Sub(inc.StartedAt)))
	}
	if inc.Description != "" {
		lines = append(lines, "**描述**："+inc.Description)
	}
	if publicURL != "" {
		msg.Link = fmt.Sprintf("%s/incidents/%d", publicURL, inc.ID)
		lines = append(lines, fmt.Sprintf("[查看事件](%s)", msg.Link))
	}
	// A blank line between lines: DingTalk and WeCom markdown only break paragraphs that way.
	msg.Text = strings.Join(lines, "\n\n")
	return msg
}

func testMessage() Message {
	return Message{
		Event: "test",
		Title: "【测试】Picus 通知渠道测试",
		Text:  "这是一条测试消息，说明这个渠道配置正确。收到它不需要做任何处理。",
		Color: "blue",
	}
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	case d < 24*time.Hour:
		return withRemainder(int(d.Hours()), "小时", int(d.Minutes())%60, "分钟")
	default:
		return withRemainder(int(d.Hours())/24, "天", int(d.Hours())%24, "小时")
	}
}

func withRemainder(major int, majorUnit string, minor int, minorUnit string) string {
	if minor == 0 {
		return fmt.Sprintf("%d %s", major, majorUnit)
	}
	return fmt.Sprintf("%d %s %d %s", major, majorUnit, minor, minorUnit)
}
