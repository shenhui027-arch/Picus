package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/devices"
)

const devicesSchema = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "id": {"type": "integer", "minimum": 1, "description": "设备 ID，看这一台的详细事实。与 name 二选一。"},
    "name": {"type": "string", "description": "设备名或主机名（不区分大小写，精确匹配）。同名时列出匹配设备，可用 id 查详情。与 id 二选一。"}
  }
}`

type deviceListDigest struct {
	Total *int `json:"total"`
}

func (t *toolset) queryDevices() agent.Tool {
	out := tool("query_devices", "主机", []string{"设备清单", "服务器", "hosts", "inventory"},
		brief("要查主机是否在线、资源是否吃紧或软硬件信息时用：返回设备列表或单台设备的详情。"),
		"查询接入平台的主机。不带参数时列出 Edge 运行形态、连接状态、资源健康、告警项、主要 IP、系统和当前 CPU、内存、磁盘使用率（百分比）。"+
			"指定 id 或唯一名称可查看系统与内核、CPU、内存、启动时间、磁盘与网卡。"+
			"status 和 last_seen_at 反映连接，metrics_status 说明采样是否新鲜（fresh）、过期（stale）或缺失（missing）。"+
			"health 为 ok、warn、unknown 或 offline。单项超阈值即可告警，缺失项为 null，不能据此确认资源正常。",
		devicesSchema, t.runDevices)
	out.Digest = digestOf(t.verdicts, func(v *deviceListDigest) (any, string) {
		if v.Total == nil || *v.Total != 0 {
			return nil, ""
		}
		return nil, noDataConclusion("query_devices", "全部设备", "本次列表查询中", "平台设备清单",
			"没有接入平台的设备", "未接入的主机无法通过此清单查看状态。")
	})
	return out
}

type deviceView = devices.Device

func deviceSystem(d deviceView) string {
	return strings.TrimSpace(d.Facts.Platform + " " + d.Facts.PlatformVersion)
}

func (t *toolset) runDevices(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		ID   *int64 `json:"id"`
		Name string `json:"name"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	name := strings.TrimSpace(a.Name)
	if a.ID != nil && name != "" {
		return agent.ToolResult{}, userError("id 和 name 只能给一个")
	}
	if a.ID != nil {
		var resp struct {
			Device deviceView `json:"device"`
		}
		if err := t.get(ctx, user, "/api/v1/devices/"+strconv.FormatInt(*a.ID, 10), nil, &resp); err != nil {
			return agent.ToolResult{}, err
		}
		return t.deviceDetail(resp.Device)
	}

	var resp struct {
		Items []deviceView `json:"items"`
	}
	if err := t.get(ctx, user, "/api/v1/devices", nil, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	if name != "" {
		return t.deviceByName(resp.Items, name)
	}
	return t.deviceList(resp.Items)
}

func (t *toolset) deviceList(devices []deviceView) (agent.ToolResult, error) {
	type item struct {
		ID            int64    `json:"id"`
		Name          string   `json:"name"`
		Status        string   `json:"status"`
		Health        string   `json:"health"`
		Warnings      []string `json:"warnings,omitempty"`
		PrimaryIP     string   `json:"primary_ip,omitempty"`
		EdgeRuntime   string   `json:"edge_runtime"`
		System        string   `json:"system,omitempty"`
		CPUPercent    any      `json:"cpu_percent"`
		MemPercent    any      `json:"memory_percent"`
		DiskPercent   any      `json:"disk_percent"`
		MetricsStatus string   `json:"metrics_status"`
		MetricsAt     string   `json:"metrics_at,omitempty"`
		LastSeenAt    string   `json:"last_seen_at,omitempty"`
	}
	out := struct {
		Total   int    `json:"total"`
		Online  int    `json:"online"`
		Warn    int    `json:"warn"`
		Devices []item `json:"devices"`
		Note    string `json:"note,omitempty"`
	}{Total: len(devices), Devices: []item{}}
	for _, d := range devices {
		if d.Status == "online" {
			out.Online++
		}
		if d.Health == "warn" {
			out.Warn++
		}
		it := item{
			ID: d.ID, Name: d.Name, Status: d.Status, Health: d.Health, Warnings: d.Warnings, PrimaryIP: d.PrimaryIP,
			EdgeRuntime: d.EdgeRuntime, System: deviceSystem(d), LastSeenAt: t.formatTimePtr(d.LastSeenAt), MetricsStatus: d.MetricsStatus,
		}
		if d.Metrics != nil {
			it.MetricsAt = t.formatTime(d.Metrics.At)
		}
		if m := d.CurrentMetrics(); m != nil {
			it.CPUPercent, it.MemPercent, it.DiskPercent = numberPtr(m.CPUPercent), numberPtr(m.MemoryPercent), numberPtr(m.DiskPercent)
		}
		out.Devices = append(out.Devices, it)
	}
	if len(devices) == 0 {
		out.Note = "还没有设备接入。"
		return result(out, "没有接入的设备")
	}
	out.Note = "使用率只展示在线主机的新鲜样本。metrics_at 是采样时间，last_seen_at 是最近连接活动时间。"
	summary := fmt.Sprintf("%d 台设备，%d 台在线", out.Total, out.Online)
	if out.Warn > 0 {
		summary += fmt.Sprintf("，%d 台资源告警", out.Warn)
	}
	return result(out, summary)
}

// deviceByName returns details for a unique name or lists the devices sharing it.
func (t *toolset) deviceByName(devices []deviceView, name string) (agent.ToolResult, error) {
	var matches []deviceView
	var similar []string
	for _, d := range devices {
		if strings.EqualFold(d.Name, name) || strings.EqualFold(d.Facts.Hostname, name) {
			matches = append(matches, d)
		}
		if strings.Contains(strings.ToLower(d.Name), strings.ToLower(name)) {
			similar = append(similar, d.Name)
		}
	}
	if len(matches) == 1 {
		return t.deviceDetail(matches[0])
	}
	if len(matches) > 1 {
		return t.deviceList(matches)
	}
	if len(similar) > 0 {
		return agent.ToolResult{}, userError("没有名为「%s」的设备，名称里包含它的有：%s", name, strings.Join(similar, "、"))
	}
	return agent.ToolResult{}, userError("没有名为「%s」的设备；不带参数调用可以列出全部设备", name)
}

func (t *toolset) deviceDetail(d deviceView) (agent.ToolResult, error) {
	const gib = float64(1 << 30)
	type disk struct {
		Mountpoint string `json:"mountpoint"`
		Device     string `json:"device,omitempty"`
		FSType     string `json:"fstype,omitempty"`
		TotalGB    any    `json:"total_gb"`
	}
	type iface struct {
		Name  string   `json:"name"`
		Up    bool     `json:"up"`
		Addrs []string `json:"addrs,omitempty"`
	}
	type metrics struct {
		At             string `json:"at"`
		CPUPercent     any    `json:"cpu_percent"`
		MemoryPercent  any    `json:"memory_percent"`
		DiskPercent    any    `json:"disk_percent"`
		DiskMountpoint string `json:"disk_mountpoint,omitempty"`
	}
	out := struct {
		ID            int64    `json:"id"`
		Name          string   `json:"name"`
		Status        string   `json:"status"`
		Health        string   `json:"health"`
		Warnings      []string `json:"warnings,omitempty"`
		PrimaryIP     string   `json:"primary_ip,omitempty"`
		EdgeRuntime   string   `json:"edge_runtime"`
		EdgeVersion   string   `json:"edge_version,omitempty"`
		EnrolledAt    string   `json:"enrolled_at"`
		LastSeenAt    string   `json:"last_seen_at,omitempty"`
		Hostname      string   `json:"hostname"`
		OS            string   `json:"os"`
		System        string   `json:"system,omitempty"`
		Kernel        string   `json:"kernel,omitempty"`
		Arch          string   `json:"arch,omitempty"`
		CPUModel      string   `json:"cpu_model,omitempty"`
		CPUCores      int      `json:"cpu_cores"`
		MemoryGB      any      `json:"memory_gb"`
		BootTime      string   `json:"boot_time,omitempty"`
		Disks         []disk   `json:"disks"`
		Interfaces    []iface  `json:"interfaces"`
		Metrics       *metrics `json:"latest_metrics"`
		MetricsStatus string   `json:"metrics_status"`
		MetricsAt     string   `json:"metrics_at,omitempty"`
		Note          string   `json:"note,omitempty"`
	}{
		ID: d.ID, Name: d.Name, Status: d.Status, Health: d.Health, Warnings: d.Warnings, PrimaryIP: d.PrimaryIP,
		EdgeRuntime: d.EdgeRuntime, EdgeVersion: d.EdgeVersion, EnrolledAt: t.formatTime(d.EnrolledAt), LastSeenAt: t.formatTimePtr(d.LastSeenAt),
		Hostname: d.Facts.Hostname, OS: d.Facts.OS, System: deviceSystem(d), Kernel: d.Facts.KernelVersion, Arch: d.Facts.Arch,
		MetricsStatus: d.MetricsStatus,
		CPUModel:      d.Facts.CPUModel, CPUCores: d.Facts.CPUCores, MemoryGB: number(float64(d.Facts.MemoryBytes) / gib),
		Disks: []disk{}, Interfaces: []iface{},
	}
	if !d.Facts.BootTime.IsZero() {
		out.BootTime = t.formatTime(d.Facts.BootTime)
	}
	for _, x := range d.Facts.Disks {
		out.Disks = append(out.Disks, disk{x.Mountpoint, x.Device, x.FSType, number(float64(x.TotalBytes) / gib)})
	}
	for _, x := range d.Facts.Interfaces {
		out.Interfaces = append(out.Interfaces, iface{x.Name, x.Up, x.Addrs})
	}
	if d.Metrics != nil {
		out.MetricsAt = t.formatTime(d.Metrics.At)
	}
	if m := d.CurrentMetrics(); m != nil {
		out.Metrics = &metrics{out.MetricsAt, numberPtr(m.CPUPercent), numberPtr(m.MemoryPercent), numberPtr(m.DiskPercent), m.DiskMountpoint}
		out.Note = "latest_metrics 是最近有效样本，null 表示该项缺失。"
	} else {
		out.Note = "当前没有可用的资源读数，不能据此判断资源正常。"
	}
	summary := fmt.Sprintf("设备 %s，%s", d.Name, map[string]string{"online": "在线", "offline": "离线"}[d.Status])
	if d.Health == "unknown" {
		summary += "，资源健康未知"
	}
	if len(d.Warnings) > 0 {
		summary += "，需要关注：" + strings.Join(d.Warnings, "、")
	}
	return result(out, summary)
}
