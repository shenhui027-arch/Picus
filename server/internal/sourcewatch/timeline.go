package sourcewatch

import (
	"picus/internal/incidents"
)

// The lines this module writes on an incident's timeline; init registers their Chinese with incidents.
const (
	TimelineDown      = "datasource_down"
	TimelineRecovered = "datasource_recovered"
)

func init() {
	incidents.RegisterTimelineLine(TimelineDown, func(params map[string]any) string {
		return "数据源 " + incidents.ParamText(params["name"]) + " 已连续 " + incidents.ParamText(params["minutes"]) + " 分钟探测失败"
	})
	incidents.RegisterTimelineLine(TimelineRecovered, func(map[string]any) string {
		return "数据源已恢复响应，事件自动恢复"
	})
}
