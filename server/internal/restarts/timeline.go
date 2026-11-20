package restarts

import (
	"cmp"
	"fmt"
	"strconv"

	"picus/internal/edgeproto"
	"picus/internal/incidents"
)

// The lines this module writes on an incident's timeline; init registers their Chinese with incidents.
const (
	TimelineRestartRecorded  = "restart_recorded"
	TimelineRestartRecovered = "restart_recovered"
	TimelineRestartDeleted   = "restart_deleted"
	TimelineRestartStable    = "restart_stable"
)

// reasons words a restart's cause (edgeproto.Reason*) in the description and the timeline line.
var reasons = map[string]string{
	edgeproto.ReasonExitCode:   "非零退出",
	edgeproto.ReasonSignal:     "被信号终止",
	edgeproto.ReasonCoreDump:   "被信号终止并转储",
	edgeproto.ReasonOOMKill:    "内存不足被杀（OOM）",
	edgeproto.ReasonWatchdog:   "看门狗超时",
	edgeproto.ReasonTimeout:    "启停超时",
	edgeproto.ReasonStartLimit: "重启过于频繁被放弃",
	edgeproto.ReasonSuccess:    "正常退出",
	edgeproto.ReasonStopped:    "被停止",
	edgeproto.ReasonUnknown:    "未知",
}

func init() {
	incidents.RegisterTimelineLine(TimelineRestartRecorded, func(params map[string]any) string {
		down := cmp.Or(incidents.ParamText(params["down"]), "未知")
		up := cmp.Or(incidents.ParamText(params["up"]), "未拉起")
		reason := cmp.Or(reasons[incidents.ParamText(params["cause"])], "未知")
		if exitCode := incidents.ParamText(params["exit_code"]); exitCode != "" {
			reason += "，退出码 " + exitCode
		}
		if signal := incidents.ParamText(params["signal"]); signal != "" {
			reason += "，信号 " + signal
		}
		return down + " → " + up + "，" + reason
	})
	incidents.RegisterTimelineLine(TimelineRestartRecovered, func(map[string]any) string {
		return "对象已恢复运行，事件自动恢复"
	})
	incidents.RegisterTimelineLine(TimelineRestartDeleted, func(map[string]any) string {
		return "对象已被删除，事件自动恢复"
	})
	incidents.RegisterTimelineLine(TimelineRestartStable, func(params map[string]any) string {
		minutes, _ := strconv.Atoi(incidents.ParamText(params["minutes"]))
		duration := fmt.Sprintf("%d 分", minutes)
		if minutes >= 60 {
			duration = fmt.Sprintf("%d 小时 %d 分", minutes/60, minutes%60)
		}
		return "对象已连续稳定运行 " + duration + "，事件自动恢复"
	})
}
