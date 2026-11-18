package postmortem

import (
	"fmt"
	"strings"
	"time"

	"picus/internal/incidents"
)

const missing = "缺失"

// caseDocument renders a confirmed postmortem as the Markdown the knowledge base stores as a case.
func caseDocument(p Postmortem, inc incidents.Incident, impact Impact, d Disposal, loc *time.Location) (title, markdown string) {
	at := func(t time.Time) string { return t.In(loc).Format("2006-01-02 15:04:05") }
	orMissing := func(s string) string {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
		return missing
	}
	// One line per item: a line break would start another block of the document.
	line := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	services := make([]string, len(p.Services))
	for i, service := range p.Services {
		services[i] = line(service)
	}

	title = inc.Title + " · " + inc.StartedAt.In(loc).Format("2006-01-02")
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n## 摘要\n\n%s\n\n## 影响\n\n", line(inc.Title), orMissing(p.Summary))
	fmt.Fprintf(&b, "- 服务：%s\n", orMissing(strings.Join(services, "、")))
	ended, duration := missing, missing
	if impact.EndedAt != nil {
		ended = at(*impact.EndedAt)
	}
	if impact.DurationSeconds != nil {
		duration = spell(*impact.DurationSeconds)
	}
	fmt.Fprintf(&b, "- 开始：%s\n- 结束：%s\n- 持续：%s\n", at(impact.StartedAt), ended, duration)
	fmt.Fprintf(&b, "- 级别：%s\n- 告警名：%s\n", orMissing(line(inc.Severity)), orMissing(line(inc.Labels["alertname"])))
	fmt.Fprintf(&b, "\n## 根因\n\n%s\n\n## 处置\n\n", orMissing(p.RootCause))
	if len(d.Actions)+len(d.WorkflowRuns) == 0 {
		b.WriteString("没有审批单或工作流运行\n")
	}
	for _, a := range d.Actions {
		fmt.Fprintf(&b, "- 动作 %s（%s）· %s\n", line(a.Title), orMissing(line(a.DeviceName)), a.Status)
	}
	for _, r := range d.WorkflowRuns {
		fmt.Fprintf(&b, "- 工作流 %s · %s\n", line(r.WorkflowName), r.Status)
	}
	b.WriteString("\n## 时间线\n\n")
	if len(p.Timeline) == 0 {
		b.WriteString(missing + "\n")
	}
	for _, t := range p.Timeline {
		if t.Omitted > 0 {
			fmt.Fprintf(&b, "- %s （省略 %d 条）\n", at(t.At), t.Omitted)
			continue
		}
		text := line(t.Text)
		if t.Actor != "" {
			text = line(t.Actor) + "：" + text
		}
		if t.Truncated {
			text += "…（已截断）"
		}
		fmt.Fprintf(&b, "- %s %s\n", at(t.At), text)
	}
	b.WriteString("\n## 后续改进\n\n")
	if len(p.ActionItems) == 0 {
		b.WriteString("没有记录\n")
	}
	for _, a := range p.ActionItems {
		state := "待办"
		if a.Status == "done" {
			state = "已完成"
		}
		owner := ""
		if a.Owner != "" {
			owner = "（" + line(a.Owner) + "）"
		}
		fmt.Fprintf(&b, "- %s%s · %s\n", line(a.Text), owner, state)
	}
	fmt.Fprintf(&b, "\n## 经验\n\n%s\n\n来源：事件 #%d 的复盘，确认人 %s\n", orMissing(p.Lessons), p.IncidentID, orMissing(line(p.ConfirmedByName)))
	return title, b.String()
}

// spell writes a length of time the way the case reads: "1 小时 3 分钟", "13 分钟", "40 秒".
func spell(seconds int64) string {
	switch h, m := seconds/3600, seconds%3600/60; {
	case h > 0:
		return fmt.Sprintf("%d 小时 %d 分钟", h, m)
	case m > 0:
		return fmt.Sprintf("%d 分钟", m)
	default:
		return fmt.Sprintf("%d 秒", seconds)
	}
}
