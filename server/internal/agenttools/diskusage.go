package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// DiskUsage gives one investigation a shared scan allowance across all its callers.
func DiskUsage(api http.Handler) agent.Tool {
	var calls atomic.Uint32
	t := &toolset{api: api}
	return tool("get_disk_usage", "主机", []string{"磁盘占用", "挂载点", "disk", "du"},
		brief("读取告警挂载点中占用最大的目录和文件。"),
		"在指定 Linux Edge 可见的本地挂载点读取文件元数据，按实际分配空间返回最多 10 个目录和 10 个文件。"+
			"只扫描该挂载点，跳过其它挂载、符号链接和特殊文件，最多 8 层、5 万项，每轮调查最多调用 3 次。"+
			"scan_limited 或 unreadable_entries 表示扫描不完整。结果是当前快照，目录占用仅统计扫到的子项。"+
			"filesystem_type 是 Edge 看到的文件系统类型。容器或 Pod 中部署的 Edge 只能看到自身挂载命名空间里的卷，先核对是否为告警对应的文件系统。",
		`{
  "type": "object",
  "additionalProperties": false,
  "required": ["host", "mountpoint"],
  "properties": {
    "host": {"type": "string", "description": "设备名、主机名或 device:<id>，精确匹配。"},
    "mountpoint": {"type": "string", "description": "告警指向的绝对挂载点，例如 / 或 /data。"}
  }
}`, func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Host       string `json:"host"`
				Mountpoint string `json:"mountpoint"`
			}
			if err := decodeArgs(raw, &a); err != nil {
				return agent.ToolResult{}, err
			}
			a.Host = strings.TrimSpace(a.Host)
			if a.Host == "" || len(a.Host) > 255 || a.Mountpoint == "" || len(a.Mountpoint) > 4096 {
				return agent.ToolResult{}, userError("请指定主机与挂载点")
			}
			if calls.Add(1) > 3 {
				return agent.ToolResult{}, userError("这轮调查的磁盘占用扫描已达 3 次上限")
			}
			out := struct {
				Host   string           `json:"host"`
				Device devices.ToolHost `json:"device"`
				edgeproto.DiskUsageSnapshot
			}{Host: a.Host}
			reply := struct {
				Device   *devices.ToolHost            `json:"device"`
				Snapshot *edgeproto.DiskUsageSnapshot `json:"snapshot"`
			}{Device: &out.Device, Snapshot: &out.DiskUsageSnapshot}
			if err := t.get(ctx, user, "/api/v1/devices/disk-usage", url.Values{"host": {a.Host}, "mountpoint": {a.Mountpoint}}, &reply); err != nil {
				return agent.ToolResult{}, err
			}
			summary := fmt.Sprintf("磁盘占用：%s %s 扫描 %d 项，列出 %d 个目录和 %d 个文件",
				a.Host, out.Mountpoint, out.Scanned, len(out.Directories), len(out.Files))
			if out.ScanLimited || out.Unreadable > 0 {
				summary += "（扫描不完整）"
			}
			return result(out, summary)
		})
}
