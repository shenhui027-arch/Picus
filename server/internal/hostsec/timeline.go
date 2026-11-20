package hostsec

import (
	"fmt"

	"picus/internal/incidents"
)

// The lines this module writes on an incident's timeline; init registers their Chinese with incidents.
const (
	TimelineHostSecurityFound         = "host_security_found"
	TimelineHostSecurityDeviceRemoved = "host_security_device_removed"
	TimelineHostSecurityResolved      = "host_security_resolved"
)

func init() {
	incidents.RegisterTimelineLine(TimelineHostSecurityFound, func(params map[string]any) string {
		return fmt.Sprintf("主机安全：%s，%s 条隐患：%s",
			incidents.ParamText(params["rule"]), incidents.ParamText(params["count"]), incidents.ParamText(params["item"]))
	})
	incidents.RegisterTimelineLine(TimelineHostSecurityDeviceRemoved, func(map[string]any) string {
		return "设备已移除，主机安全事件自动恢复"
	})
	incidents.RegisterTimelineLine(TimelineHostSecurityResolved, func(map[string]any) string {
		return "主机安全隐患已修复、确认或忽略，事件自动恢复"
	})
}
