package incidents

import (
	"encoding/json"
	"testing"
)

// Line must give the model word for word what the timeline held before lines had codes.
func TestTimelineLineIsTheOldWording(t *testing.T) {
	// Params as they come back from the database: numbers are float64.
	fromDB := func(params map[string]any) map[string]any {
		raw, _ := json.Marshal(params)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	for _, c := range []struct {
		entry TimelineEntry
		want  string
	}{
		{TimelineEntry{Code: TimelineCreated}, "事件创建"},
		{TimelineEntry{Code: TimelineAlertCreated, Params: map[string]any{"alert": "TargetDown"}, Text: "TargetDown 摘要"}, "TargetDown 触发：TargetDown 摘要，事件创建"},
		{TimelineEntry{Code: TimelineAlertCreated, Params: map[string]any{"alert": "TargetDown"}}, "TargetDown 触发，事件创建"},
		{TimelineEntry{Code: TimelineAlertFired, Params: map[string]any{"alert": "CPU"}, Text: "高"}, "CPU 触发：高"},
		{TimelineEntry{Code: TimelineAlertFired, Params: map[string]any{"alert": "CPU"}}, "CPU 触发"},
		{TimelineEntry{Code: TimelineAlertRecovered, Params: map[string]any{"alert": "CPU"}}, "CPU 恢复"},
		{TimelineEntry{Code: TimelineReopened}, "告警再次触发，事件重开"},
		{TimelineEntry{Code: TimelineAutoResolved}, "全部告警已恢复，事件自动恢复"},
		{TimelineEntry{Code: TimelineAcknowledged, Text: "我来看"}, "认领了事件：我来看"},
		{TimelineEntry{Code: TimelineAcknowledged}, "认领了事件"},
		{TimelineEntry{Code: TimelineTakenOver, Params: map[string]any{"previous": "显示-alice"}, Text: "我来"}, "从 显示-alice 接手了事件：我来"},
		{TimelineEntry{Code: TimelineTakenOver, Text: "先看看"}, "接手了事件：先看看"},
		{TimelineEntry{Code: TimelineMarkedResolved}, "标记为已恢复"},
		{TimelineEntry{Code: TimelineClosed, Text: "根因是连接池"}, "关闭了事件：根因是连接池"},
		{TimelineEntry{Code: TimelineGroupRemoved, Params: fromDB(map[string]any{"group": int64(12)})}, "把事件移出故障组 #12"},
		{TimelineEntry{Code: TimelineGroupMoved, Params: fromDB(map[string]any{"group": int64(7)})}, "把事件并入故障组 #7"},
		{TimelineEntry{Code: TimelineGroupPrimary, Params: map[string]any{"group": int64(7)}}, "把事件指定为故障组 #7 的主事件"},
		{TimelineEntry{Code: TimelineGroupAttached, Params: fromDB(map[string]any{"report": int64(31), "group": int64(4)})}, "调查报告 #31 判断它与故障组 #4 相关，已并入（可移出）"},
		{TimelineEntry{Text: "旧行原样"}, "旧行原样"},
		{TimelineEntry{Code: "from_a_newer_version", Text: "原文"}, "原文"},
	} {
		if got := c.entry.Line(); got != c.want {
			t.Errorf("%s: Line() = %q, want %q", c.entry.Code, got, c.want)
		}
	}
}

func TestEveryCodeIsWorded(t *testing.T) {
	for _, code := range TimelineCodes() {
		if line := (TimelineEntry{Code: code, Text: "\x00"}).Line(); line == "\x00" || line == "" {
			t.Errorf("timeline code %q has no Chinese line", code)
		}
	}
	for _, code := range ReasonCodes() {
		if text := ReasonText(Reason{Code: code}); text == code || text == "" {
			t.Errorf("reason code %q has no Chinese text", code)
		}
	}
}
