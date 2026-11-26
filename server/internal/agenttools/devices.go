package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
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
		"查询接入平台的设备（装了 Edge 的主机）及其事实。不带参数时列出全部设备的紧凑信息：Edge 运行形态、状态（online 在线、offline 离线）、健康（ok、warn、offline）、需要关注的项、主要 IP、系统、"+
			"最近一次上报的 CPU / 内存 / 磁盘使用率（百分比）和最后上报时间；给 id 或唯一的 name 时返回这台设备的详细事实：系统与内核、CPU 型号与核数、内存大小、启动时间、磁盘与网卡。"+
			"使用率是最近一次心跳的快照；设备离线时它可能已经过期，请先看 status 和 last_seen_at。读不到的数值是 null，不是 0。"+
			"何时用：确认告警对应的主机是什么、在不在线、资源是否吃紧。",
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

// deviceView is a device as the devices route answers it.
type deviceView struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Health      string     `json:"health"`
	Warnings    []string   `json:"warnings"`
	PrimaryIP   string     `json:"primary_ip"`
	EdgeRuntime string     `json:"edge_runtime"`
	EdgeVersion string     `json:"edge_version"`
	EnrolledAt  time.Time  `json:"enrolled_at"`
	LastSeenAt  *time.Time `json:"last_seen_at"`
	Facts       struct {
		Hostname        string    `json:"hostname"`
		OS              string    `json:"os"`
		Platform        string    `json:"platform"`
		PlatformVersion string    `json:"platform_version"`
		KernelVersion   string    `json:"kernel_version"`
		Arch            string    `json:"arch"`
		CPUModel        string    `json:"cpu_model"`
		CPUCores        int       `json:"cpu_cores"`
		MemoryBytes     uint64    `json:"memory_bytes"`
		BootTime        time.Time `json:"boot_time"`
		Disks           []struct {
			Mountpoint string `json:"mountpoint"`
			Device     string `json:"device"`
			FSType     string `json:"fstype"`
			TotalBytes uint64 `json:"total_bytes"`
		} `json:"disks"`
		Interfaces []struct {
			Name  string   `json:"name"`
			MAC   string   `json:"mac"`
			Addrs []string `json:"addrs"`
			Up    bool     `json:"up"`
		} `json:"interfaces"`
	} `json:"facts"`
	Metrics *struct {
		At             time.Time `json:"at"`
		CPUPercent     *float64  `json:"cpu_percent"`
		MemoryPercent  *float64  `json:"memory_percent"`
		DiskPercent    *float64  `json:"disk_percent"`
		DiskMountpoint string    `json:"disk_mountpoint"`
	} `json:"metrics"`
}

func (d deviceView) system() string {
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
		ID          int64    `json:"id"`
		Name        string   `json:"name"`
		Status      string   `json:"status"`
		Health      string   `json:"health"`
		Warnings    []string `json:"warnings,omitempty"`
		PrimaryIP   string   `json:"primary_ip,omitempty"`
		EdgeRuntime string   `json:"edge_runtime"`
		System      string   `json:"system,omitempty"`
		CPUPercent  any      `json:"cpu_percent"`
		MemPercent  any      `json:"memory_percent"`
		DiskPercent any      `json:"disk_percent"`
		LastSeenAt  string   `json:"last_seen_at,omitempty"`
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
			EdgeRuntime: d.EdgeRuntime, System: d.system(), LastSeenAt: t.formatTimePtr(d.LastSeenAt),
		}
		if d.Metrics != nil {
			it.CPUPercent, it.MemPercent, it.DiskPercent = numberPtr(d.Metrics.CPUPercent), numberPtr(d.Metrics.MemoryPercent), numberPtr(d.Metrics.DiskPercent)
		}
		out.Devices = append(out.Devices, it)
	}
	if len(devices) == 0 {
		out.Note = "还没有设备接入。"
		return result(out, "没有接入的设备")
	}
	out.Note = "使用率是各设备最近一次心跳的快照，离线设备的数值可能已过期。"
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
		ID          int64    `json:"id"`
		Name        string   `json:"name"`
		Status      string   `json:"status"`
		Health      string   `json:"health"`
		Warnings    []string `json:"warnings,omitempty"`
		PrimaryIP   string   `json:"primary_ip,omitempty"`
		EdgeRuntime string   `json:"edge_runtime"`
		EdgeVersion string   `json:"edge_version,omitempty"`
		EnrolledAt  string   `json:"enrolled_at"`
		LastSeenAt  string   `json:"last_seen_at,omitempty"`
		Hostname    string   `json:"hostname"`
		OS          string   `json:"os"`
		System      string   `json:"system,omitempty"`
		Kernel      string   `json:"kernel,omitempty"`
		Arch        string   `json:"arch,omitempty"`
		CPUModel    string   `json:"cpu_model,omitempty"`
		CPUCores    int      `json:"cpu_cores"`
		MemoryGB    any      `json:"memory_gb"`
		BootTime    string   `json:"boot_time,omitempty"`
		Disks       []disk   `json:"disks"`
		Interfaces  []iface  `json:"interfaces"`
		Metrics     *metrics `json:"latest_metrics"`
		Note        string   `json:"note,omitempty"`
	}{
		ID: d.ID, Name: d.Name, Status: d.Status, Health: d.Health, Warnings: d.Warnings, PrimaryIP: d.PrimaryIP,
		EdgeRuntime: d.EdgeRuntime, EdgeVersion: d.EdgeVersion, EnrolledAt: t.formatTime(d.EnrolledAt), LastSeenAt: t.formatTimePtr(d.LastSeenAt),
		Hostname: d.Facts.Hostname, OS: d.Facts.OS, System: d.system(), Kernel: d.Facts.KernelVersion, Arch: d.Facts.Arch,
		CPUModel: d.Facts.CPUModel, CPUCores: d.Facts.CPUCores, MemoryGB: number(float64(d.Facts.MemoryBytes) / gib),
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
	if m := d.Metrics; m != nil {
		out.Metrics = &metrics{t.formatTime(m.At), numberPtr(m.CPUPercent), numberPtr(m.MemoryPercent), numberPtr(m.DiskPercent), m.DiskMountpoint}
		out.Note = "latest_metrics 是最近一次心跳的快照，时间见 at；设备离线时可能已过期。"
	} else {
		out.Note = "这台设备还没有上报过使用率。"
	}
	summary := fmt.Sprintf("设备 %s，%s", d.Name, map[string]string{"online": "在线", "offline": "离线"}[d.Status])
	if len(d.Warnings) > 0 {
		summary += "，需要关注：" + strings.Join(d.Warnings, "、")
	}
	return result(out, summary)
}
