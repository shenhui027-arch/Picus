package incidents

import (
	"fmt"
	"math"
	"strconv"
)

// The codes of the lines the platform writes on a timeline, with the parameters each carries. The
// console words them (web/src/locales/*/incidents.json, detail.timeline.code); Line words them in
// Chinese for the model and a postmortem. Text holds what was written with the line, if anything.
const (
	TimelineCreated        = "created"             // system: opened by a module that gave no line of its own
	TimelineAlertFired     = "alert_fired"         // alert {alert}; Text the alert's summary
	TimelineAlertCreated   = "alert_fired_created" // alert {alert}: the alert that opened the incident; Text its summary
	TimelineAlertRecovered = "alert_recovered"     // alert {alert}
	TimelineReopened       = "reopened"            // system: a resolved incident fired again
	TimelineAutoResolved   = "auto_resolved"       // system: every alert recovered
	// A person's actions; Text is the note they wrote, if any.
	TimelineAcknowledged   = "acknowledged"
	TimelineTakenOver      = "taken_over" // {previous}: whom it was taken from; absent where names are hidden
	TimelineMarkedResolved = "marked_resolved"
	TimelineClosed         = "closed"
	TimelineGroupRemoved   = "group_removed" // {group}: the group it was taken out of
	TimelineGroupMoved     = "group_moved"   // {group}: the group it was put into
	TimelineGroupPrimary   = "group_primary" // {group}: made the group's primary incident
	// ai {report, group}: an investigation judged it related to a group and put it there.
	TimelineGroupAttached = "group_attached"
)

// TimelineCodes lists every timeline code, for the check that the console words each one.
func TimelineCodes() []string {
	return []string{
		TimelineCreated, TimelineAlertFired, TimelineAlertCreated, TimelineAlertRecovered, TimelineReopened,
		TimelineAutoResolved, TimelineAcknowledged, TimelineTakenOver, TimelineMarkedResolved, TimelineClosed,
		TimelineGroupRemoved, TimelineGroupMoved, TimelineGroupPrimary, TimelineGroupAttached,
	}
}

// Line is the entry in Chinese, as the model and a postmortem read it. It is word for word what the
// timeline held before lines had codes, so an investigation's prompt stays the same. A line without
// a code, or with one this version does not know, is its Text.
func (e TimelineEntry) Line() string {
	text := e.Text
	note := func(line string) string {
		if text != "" {
			return line + "：" + text
		}
		return line
	}
	alert := paramText(e.Params["alert"])
	switch e.Code {
	case TimelineCreated:
		return "事件创建"
	case TimelineAlertFired:
		return note(alert + " 触发")
	case TimelineAlertCreated:
		return note(alert+" 触发") + "，事件创建"
	case TimelineAlertRecovered:
		return alert + " 恢复"
	case TimelineReopened:
		return "告警再次触发，事件重开"
	case TimelineAutoResolved:
		return "全部告警已恢复，事件自动恢复"
	case TimelineAcknowledged:
		return note("认领了事件")
	case TimelineTakenOver:
		if previous := paramText(e.Params["previous"]); previous != "" {
			return note("从 " + previous + " 接手了事件")
		}
		return note("接手了事件")
	case TimelineMarkedResolved:
		return note("标记为已恢复")
	case TimelineClosed:
		return note("关闭了事件")
	case TimelineGroupRemoved:
		return "把事件移出故障组 #" + paramText(e.Params["group"])
	case TimelineGroupMoved:
		return "把事件并入故障组 #" + paramText(e.Params["group"])
	case TimelineGroupPrimary:
		return "把事件指定为故障组 #" + paramText(e.Params["group"]) + " 的主事件"
	case TimelineGroupAttached:
		return "调查报告 #" + paramText(e.Params["report"]) + " 判断它与故障组 #" + paramText(e.Params["group"]) + " 相关，已并入（可移出）"
	}
	return text
}

// paramText is a parameter as text: params read back from the database hold numbers as float64.
func paramText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1<<53 {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}
