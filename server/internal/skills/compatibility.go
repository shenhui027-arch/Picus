package skills

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"picus/internal/devices"
	"picus/internal/skillops"
	"picus/internal/skilltool"
)

type Compat struct {
	Component string
	Versions  string
}

// ParseCompatibility recognizes Picus component declarations within Agent Skills compatibility.
func ParseCompatibility(s string) (items []Compat, ok bool) {
	if utf8.RuneCountInString(s) > maxCompatibility {
		return nil, false
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, true
	}
	seen := make(map[string]bool)
	for item := range strings.SplitSeq(s, ";") {
		item = strings.TrimSpace(item)
		component, versions := item, ""
		if i := strings.IndexFunc(item, unicode.IsSpace); i >= 0 {
			component, versions = item[:i], strings.TrimSpace(item[i:])
		}
		if _, known := skilltool.LookupComponent(component); !known || seen[component] ||
			skilltool.CheckVersions(versions) != nil {
			return nil, false
		}
		seen[component] = true
		items = append(items, Compat{Component: component, Versions: versions})
	}
	return items, true
}

func versionNotice(host, component, raw, ranges string, traits map[string]string) string {
	if ranges == "" || raw == "" {
		return ""
	}
	if v, ok := skilltool.DetectedVersion(component, raw, traits); ok && !v.Matches(ranges) {
		return fmt.Sprintf("主机 %s 的 %s 版本是 %s，不在本技能声明的适用范围（%s）内，写法和判断可能有差异", host, component, raw, ranges)
	}
	return ""
}

type deviceInventory interface {
	Devices(ctx context.Context) ([]devices.Device, error)
}

func loadVersionNotices(ctx context.Context, compatible []Compat, inventory deviceInventory) []string {
	if inventory == nil || !slices.ContainsFunc(compatible, func(c Compat) bool { return c.Versions != "" }) {
		return nil
	}
	devs, err := inventory.Devices(ctx)
	if err != nil {
		return nil
	}
	ranges := make(map[string]string, len(compatible))
	for _, c := range compatible {
		ranges[c.Component] = c.Versions
	}
	var notices []string
	seen := make(map[string]bool)
	for _, host := range devs {
		if host.Facts.SkillTools == nil {
			continue
		}
		for _, conn := range slices.Concat(host.Facts.SkillTools.Connections, host.Facts.SkillTools.LocalComponents) {
			notice := versionNotice(host.Name, conn.Component, conn.Version, ranges[conn.Component], conn.Traits)
			if notice != "" && !seen[notice] {
				seen[notice] = true
				notices = append(notices, notice)
				if len(notices) == 5 {
					return notices
				}
			}
		}
	}
	return notices
}

func diagnosticName(component, protocol string) string {
	switch protocol {
	case skilltool.ProtocolMySQL, skilltool.ProtocolPostgres, skilltool.ProtocolClickHouse, skilltool.ProtocolSQLServer, skilltool.ProtocolOracle:
		return component + "_sql"
	case skilltool.ProtocolMongoDB:
		return "mongodb_command"
	case skilltool.ProtocolEtcd:
		return "etcd_request"
	case skilltool.ProtocolRocketMQ:
		return "rocketmq_request"
	case skilltool.ProtocolRedis:
		return "redis_command"
	case skilltool.ProtocolKafka:
		return "kafka_admin"
	case skilltool.ProtocolZooKeeper:
		return "zookeeper_four_letter"
	case skilltool.ProtocolHTTP:
		return strings.ReplaceAll(component, "-", "_") + "_get"
	case skilltool.ProtocolKeepalived:
		return "keepalived_read"
	default:
		return ""
	}
}

func catalogTools(e entry, diagnostics bool) []declaredTool {
	compatible, _ := ParseCompatibility(e.Meta.Compatibility)
	declared := make(map[string]bool)
	for _, tool := range e.Tools {
		declared[tool.Name] = true
	}
	seen := make(map[string]bool)
	diagnosticNames := make(map[string]string)
	if diagnostics {
		for _, c := range compatible {
			info, _ := skilltool.LookupComponent(c.Component)
			name := diagnosticName(c.Component, info.Protocol)
			if name != "" && !declared[name] && !seen[name] {
				seen[name] = true
				diagnosticNames[c.Component] = name
			}
		}
	}
	var tools []declaredTool
	for _, c := range compatible {
		name := diagnosticNames[c.Component]
		for _, op := range skillops.Ops(c.Component) {
			if declared[op.Name] {
				continue
			}
			callName := op.Name
			if seen[callName] {
				callName = strings.ReplaceAll(op.Component, "-", "_") + "_" + op.Name
				if len(callName) > 40 || seen[callName] || declared[callName] {
					prefix := callName[:min(31, len(callName))]
					for suffix := 0; ; suffix++ {
						hash := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", op.ID, suffix)))
						callName = fmt.Sprintf("%s_%x", prefix, hash[:4])
						if !seen[callName] && !declared[callName] {
							break
						}
					}
				}
			}
			seen[callName] = true
			t := op.Tool()
			tools = append(tools, declaredTool{Tool: t, hash: t.Hash(nil), versions: c.Versions, retryDiagnostic: name, callName: callName})
		}
		if name != "" {
			info, _ := skilltool.LookupComponent(c.Component)
			description := "固定操作失败或没有合适的操作时使用。按结果里的组件版本写该版本支持的只读查询。被拒绝时，按返回的只读规则改写。"
			if info.Protocol == skilltool.ProtocolClickHouse {
				description += "请选择单张白名单 system 表。"
			} else if info.SQL != nil {
				description += "只能查系统库和系统视图。"
			} else if info.Protocol == skilltool.ProtocolHTTP && info.HTTP != nil {
				description = "从 path 参数列出的只读路径里选一个，填路径里的参数。"
			}
			kb := 64
			switch c.Component {
			case "nginx":
				kb = 4
			case "haproxy", "nacos", "eureka":
				kb = 256
			}
			t := skilltool.Tool{
				Name: name, Component: c.Component, Description: description,
				Params: skilltool.DiagnosticParams(info.Protocol, c.Component), TimeoutSeconds: 15, MaxOutputKB: kb,
				Diagnostic: &skilltool.Diagnostic{Protocol: info.Protocol},
			}
			tools = append(tools, declaredTool{Tool: t, hash: t.Hash(nil), versions: c.Versions})
		}
	}
	return tools
}
