package incidents

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync"
)

// The codes of the lines the platform writes on a timeline, with the parameters each carries. The
// console words them (web/src/locales/*/incidents.json, detail.timeline.code); Line words them in
// Chinese for the model and a postmortem. Text holds what was written with the line, if anything.
const (
	TimelineCreated                      = "created"                        // system: opened by a module that gave no line of its own
	TimelineAlertFired                   = "alert_fired"                    // alert {alert}; Text the alert's summary
	TimelineAlertCreated                 = "alert_fired_created"            // alert {alert}: the alert that opened the incident; Text its summary
	TimelineAlertRecovered               = "alert_recovered"                // alert {alert}
	TimelineAlertReconciled              = "alert_reconciled"               // alert {alert}: reconciliation confirmed recovery
	TimelineReopened                     = "reopened"                       // system: a resolved incident fired again
	TimelineAutoResolved                 = "auto_resolved"                  // system: every alert recovered
	TimelineAutoReconciled               = "auto_reconciled"                // system: reconciliation determined the episode's end
	TimelineAlertReconciliationRetracted = "alert_reconciliation_retracted" // alert {alert}: all members still report this generation
	TimelineAutoReconciliationRetracted  = "auto_reconciliation_retracted"  // system: the same episode is still ongoing
	TimelineWindowCorrected              = "incident_window_corrected"      // system: a late end separated {other_incident_id}
	// A person's actions; Text is the note they wrote, if any.
	TimelineAcknowledged              = "acknowledged"
	TimelineTakenOver                 = "taken_over" // {previous}: whom it was taken from; absent where names are hidden
	TimelineMarkedResolved            = "marked_resolved"
	TimelineMarkedResolvedWhileFiring = "marked_resolved_while_firing" // {count}: alerts still firing
	TimelineClosed                    = "closed"
	TimelineGroupRemoved              = "group_removed" // {group}: the group it was taken out of
	TimelineGroupMoved                = "group_moved"   // {group}: the group it was put into
	TimelineGroupPrimary              = "group_primary" // {group}: made the group's primary incident
	// ai {report, group}: an investigation judged it related to a group and put it there.
	TimelineGroupAttached = "group_attached"
)

// CurrentEpisodeTimeline keeps the latest episode of a newest-first incident timeline.
// The reopening firing was written immediately before the reopening entry.
func CurrentEpisodeTimeline(timeline []TimelineEntry) []TimelineEntry {
	for i, e := range timeline {
		if e.Kind == "system" && e.Code == TimelineReopened {
			return timeline[:min(i+2, len(timeline))]
		}
	}
	return timeline
}

// EpisodeAlertCount counts new firings in the current episode, as alert_count does for the incident.
func EpisodeAlertCount(total int, timeline []TimelineEntry) int {
	current := CurrentEpisodeTimeline(timeline)
	if !slices.ContainsFunc(current, func(e TimelineEntry) bool {
		return e.Kind == "system" && e.Code == TimelineReopened
	}) {
		return total
	}
	count := 0
	for _, e := range current {
		if e.Kind == "alert" && (e.Code == TimelineAlertFired || e.Code == TimelineAlertCreated) {
			count++
		}
	}
	return count
}

var builtinTimelineCodes = [...]string{
	TimelineCreated, TimelineAlertFired, TimelineAlertCreated, TimelineAlertRecovered, TimelineReopened,
	TimelineAlertReconciled, TimelineAutoResolved, TimelineAutoReconciled, TimelineAlertReconciliationRetracted,
	TimelineAutoReconciliationRetracted, TimelineWindowCorrected, TimelineAcknowledged, TimelineTakenOver, TimelineMarkedResolved, TimelineMarkedResolvedWhileFiring, TimelineClosed,
	TimelineGroupRemoved, TimelineGroupMoved, TimelineGroupPrimary, TimelineGroupAttached,
	TimelineAlertRouted, TimelineAlertDirect, TimelineAlertSuppressed, TimelineAlertMuted,
}

var (
	timelineLinesMu sync.RWMutex
	timelineLines   = make(map[string]func(params map[string]any) string)
)

// RegisterTimelineLine registers a code another module writes (Open, ResolveSystem) with its line in
// Chinese, as Line gives it to the model and a postmortem. Call it from an init function; a code
// registered twice, or one of this package's, panics.
func RegisterTimelineLine(code string, line func(params map[string]any) string) {
	timelineLinesMu.Lock()
	defer timelineLinesMu.Unlock()
	if _, exists := timelineLines[code]; exists || slices.Contains(builtinTimelineCodes[:], code) {
		panic(fmt.Sprintf("timeline code %q already registered", code))
	}
	timelineLines[code] = line
}

// TimelineCodes lists every timeline code, for the check that the console words each one.
func TimelineCodes() []string {
	timelineLinesMu.RLock()
	codes := make([]string, len(builtinTimelineCodes), len(builtinTimelineCodes)+len(timelineLines))
	copy(codes, builtinTimelineCodes[:])
	for code := range timelineLines {
		codes = append(codes, code)
	}
	timelineLinesMu.RUnlock()
	slices.Sort(codes[len(builtinTimelineCodes):])
	return codes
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
	alert := ParamText(e.Params["alert"])
	switch e.Code {
	case TimelineCreated:
		return "事件创建"
	case TimelineAlertFired:
		return note(alert + " 触发")
	case TimelineAlertCreated:
		return note(alert+" 触发") + "，事件创建"
	case TimelineAlertRecovered:
		return alert + " 恢复"
	case TimelineAlertReconciled:
		return alert + " 对账确认恢复，实际时间未知"
	case TimelineAlertReconciliationRetracted:
		return "Alertmanager 全部成员确认 " + alert + " 仍在触发，已撤回此前推断的恢复"
	case TimelineAutoReconciliationRetracted:
		return "本轮仍有告警在触发，已撤回事件的自动恢复"
	case TimelineWindowCorrected:
		return "根据迟到的恢复时间校正事件边界，关联事件 #" + ParamText(e.Params["other_incident_id"])
	case TimelineAlertRouted:
		return "经 Alertmanager 路由送达"
	case TimelineAlertDirect:
		reason := ParamText(e.Params["reason"])
		switch reason {
		case DirectNotConfigured:
			reason = "没有配置 Alertmanager"
		case DirectPushFailed:
			reason = "推送 Alertmanager 失败"
		case DirectNotRoutedBack:
			reason = "Alertmanager 没有在时限内送回"
		case DirectNoPicusRoute:
			reason = "Alertmanager 的路由不会送到 Picus"
		case DirectStatusUnknown:
			reason = "长时间读不到 Alertmanager 的状态"
		}
		return "未经 Alertmanager，直接生成（" + reason + "）"
	case TimelineAlertSuppressed:
		return "被 Alertmanager 静默或抑制，暂不通知、不调查"
	case TimelineAlertMuted:
		return "处在 Alertmanager 的维护时段（" + ParamText(e.Params["intervals"]) + "），暂不通知、不调查"
	case TimelineReopened:
		return "告警再次触发，事件重开"
	case TimelineAutoResolved:
		return "全部告警已恢复，事件自动恢复"
	case TimelineAutoReconciled:
		return "对账确认恢复，实际时间未知"
	case TimelineAcknowledged:
		return note("认领了事件")
	case TimelineTakenOver:
		if previous := ParamText(e.Params["previous"]); previous != "" {
			return note("从 " + previous + " 接手了事件")
		}
		return note("接手了事件")
	case TimelineMarkedResolved:
		return note("标记为已恢复")
	case TimelineMarkedResolvedWhileFiring:
		return note("人工标记恢复，仍有 " + ParamText(e.Params["count"]) + " 条告警在触发")
	case TimelineClosed:
		return note("关闭了事件")
	case TimelineGroupRemoved:
		return "把事件移出故障组 #" + ParamText(e.Params["group"])
	case TimelineGroupMoved:
		return "把事件并入故障组 #" + ParamText(e.Params["group"])
	case TimelineGroupPrimary:
		return "把事件指定为故障组 #" + ParamText(e.Params["group"]) + " 的主事件"
	case TimelineGroupAttached:
		return "调查报告 #" + ParamText(e.Params["report"]) + " 判断它与故障组 #" + ParamText(e.Params["group"]) + " 相关，已并入（可移出）"
	}
	timelineLinesMu.RLock()
	line, found := timelineLines[e.Code]
	timelineLinesMu.RUnlock()
	if found {
		return line(e.Params)
	}
	return text
}

// ParamText is a parameter as text: params read back from the database hold numbers as float64.
func ParamText(v any) string {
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
