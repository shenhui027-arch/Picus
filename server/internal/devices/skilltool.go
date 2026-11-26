package devices

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

var (
	// ErrAmbiguousHost means several online devices match a tool's target.
	ErrAmbiguousHost = errors.New("ambiguous device name or hostname")
	// ErrToolHostOffline means none of the devices matching a host name can take the call.
	ErrToolHostOffline = errors.New("all matching devices are offline")
)

// ToolHost is what running a skill tool needs to know about a device.
type ToolHost struct {
	ID          int64                     `json:"device_id"`
	Name        string                    `json:"device_name"`
	EdgeRuntime string                    `json:"edge_runtime"`
	Online      bool                      `json:"-"`
	LastSeenAt  *time.Time                `json:"-"`
	SkillTools  *edgeproto.SkillToolScope `json:"-"` // from facts; nil when unreported
}

func (h ToolHost) DisplayName() string {
	return fmt.Sprintf("%s（设备 ID %d，运行形态 %s）", h.Name, h.ID, h.EdgeRuntime)
}

// ToolHostTarget narrows an ambiguous name by registered connection, then by deployment for local calls.
type ToolHostTarget struct {
	Component  string
	Connection string
	PreferHost bool
}

// FindToolHost accepts device:<id> or an exact, case-insensitive device name or hostname.
func (m *Module) FindToolHost(ctx context.Context, name string, target ToolHostTarget) (ToolHost, error) {
	name = strings.TrimSpace(name)
	if value, ok := strings.CutPrefix(name, "device:"); ok {
		id, err := strconv.ParseInt(value, 10, 64)
		if err == nil && id > 0 {
			row, err := m.store.get(ctx, id)
			if err != nil {
				return ToolHost{}, err
			}
			return m.asToolHost(row), nil
		}
	}
	rows, _, err := m.store.list(ctx)
	if err != nil {
		return ToolHost{}, err
	}
	var matches []ToolHost
	for _, row := range rows {
		if strings.EqualFold(row.Name, name) || (row.Facts.Hostname != "" && strings.EqualFold(row.Facts.Hostname, name)) {
			matches = append(matches, m.asToolHost(row))
		}
	}
	return selectToolHost(name, matches, target)
}

func (m *Module) asToolHost(r row) ToolHost {
	// TODO(codex): 设备按机器合并后一台机器只剩一个 row，按名字不再因为两种 Edge 而歧义。这里改为：
	// connected 看设备「技能属主」（pickAgent(..., MethodSkillToolRun, routeHint{})）是否有会话；
	// EdgeRuntime 显示 strings.Join(edgeRuntimes(agents), "+")（如 "host+k8s"），让候选列表看得出是一台合并设备；
	// SkillTools 用合并后的 r.Facts.SkillTools（mergeFacts 已并上两个 Edge 的连接）。
	// selectToolHost 的 PreferHost 分支保留：只对没有机器标识、仍未合并的旧设备起作用。
	_, connected := m.Link(r.ID)
	return ToolHost{ID: r.ID, Name: r.Name, EdgeRuntime: reportedRuntime(r.Facts), LastSeenAt: r.LastSeenAt,
		Online: r.Online && connected, SkillTools: r.Facts.SkillTools}
}

func selectToolHost(name string, matches []ToolHost, target ToolHostTarget) (ToolHost, error) {
	switch len(matches) {
	case 0:
		return ToolHost{}, ErrNotFound
	case 1:
		return matches[0], nil // keep the specific offline device available for reporting
	}
	var online []ToolHost
	for _, h := range matches {
		if h.Online {
			online = append(online, h)
		}
	}
	switch len(online) {
	case 0:
		return ToolHost{}, ErrToolHostOffline
	case 1:
		return online[0], nil
	}

	if target.Component != "" {
		var registered []ToolHost
		for _, h := range online {
			if h.SkillTools != nil && slices.ContainsFunc(h.SkillTools.Connections, func(c edgeproto.SkillConnection) bool {
				return c.Component == target.Component && (target.Connection == "" || c.Name == target.Connection)
			}) {
				registered = append(registered, h)
			}
		}
		switch len(registered) {
		case 1:
			return registered[0], nil
		case 0:
			if target.Connection != "" {
				return ToolHost{}, ambiguousToolHostError{name, online}
			}
		default:
			return ToolHost{}, ambiguousToolHostError{name, registered}
		}
	}
	if target.PreferHost {
		var hosts []ToolHost
		for _, h := range online {
			if h.EdgeRuntime == edgeproto.EdgeRuntimeHost {
				hosts = append(hosts, h)
			}
		}
		switch len(hosts) {
		case 1:
			return hosts[0], nil
		case 0:
		default:
			online = hosts
		}
	}
	return ToolHost{}, ambiguousToolHostError{name, online}
}

type ambiguousToolHostError struct {
	name       string
	candidates []ToolHost
}

func (e ambiguousToolHostError) Unwrap() error { return ErrAmbiguousHost }

func (e ambiguousToolHostError) Error() string {
	var out strings.Builder
	fmt.Fprintf(&out, "有多台在线设备匹配「%s」。请从候选中选择设备，把 host 填成对应的 device:<id> 重试。", e.name)
	for _, h := range e.candidates {
		seen := "未知"
		if h.LastSeenAt != nil {
			seen = h.LastSeenAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(&out, "\n- %s，在线状态 online，最后心跳 %s，host=device:%d", h.DisplayName(), seen, h.ID)
	}
	return out.String()
}
