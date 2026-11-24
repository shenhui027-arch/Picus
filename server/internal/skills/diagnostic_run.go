package skills

import (
	"context"
	"fmt"

	"picus/internal/agent"
	"picus/internal/devices"
	"picus/internal/skilltool"
)

func diagnosticKey(host devices.ToolHost, component, connection string) string {
	if connection == "" && host.SkillTools != nil {
		for _, candidate := range host.SkillTools.Connections {
			if candidate.Component != component {
				continue
			}
			if connection != "" {
				connection = "" // With several connections the Edge requires an explicit one.
				break
			}
			connection = candidate.Name
		}
	}
	return fmt.Sprintf("%d/%s/%s", host.ID, component, connection)
}

// beginDiagnostic serializes calls for one connection within a run so parallel model calls
// cannot race past the third consecutive failure. Other connections can run independently.
func (m *Module) beginDiagnostic(ctx context.Context, key string) (finish func(string), detail string, err error) {
	id, ok := agent.RunID(ctx)
	if !ok {
		return func(string) {}, "", nil
	}
	for {
		m.runMu.Lock()
		use := m.loaded[id]
		if use == nil {
			m.runMu.Unlock()
			return nil, "skill_not_loaded", skillToolError("先用 load_skill 加载技能，再调用它的工具。")
		}
		if use.diagFailures[key] >= 3 {
			m.runMu.Unlock()
			return nil, "diagnostic_failure_limit", skillToolError("这个连接上的诊断查询已连续失败 3 次，请把它写进缺口，不要再试。")
		}
		if pending := use.diagPending[key]; pending != nil {
			m.runMu.Unlock()
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return nil, "diagnostic_cancelled", ctx.Err()
			}
		}
		if use.calls >= m.maxToolCalls {
			m.runMu.Unlock()
			return nil, "run_call_limit", skillToolError("这次运行调用技能工具已达 %d 次上限，请根据已有结果下结论。", m.maxToolCalls)
		}
		pending := make(chan struct{})
		if use.diagPending == nil {
			use.diagPending = make(map[string]chan struct{})
		}
		use.diagPending[key] = pending
		use.calls++
		m.runMu.Unlock()
		return func(status string) {
			m.runMu.Lock()
			defer m.runMu.Unlock()
			switch status {
			case "ok":
				delete(use.diagFailures, key)
			case "refused", "failed", "timeout", "unknown":
				if use.diagFailures == nil {
					use.diagFailures = make(map[string]int)
				}
				use.diagFailures[key]++
			}
			delete(use.diagPending, key)
			close(pending)
		}, "", nil
	}
}

func diagnosticRefusal(v *skilltool.Violation) *agent.UserError {
	return skillToolError("被只读规则 %s 拒绝：%s。%s", v.Rule, v.Reason, skilltool.RuleHint(v.Rule))
}

func diagnosticArgRule(protocol, name string) string {
	switch protocol {
	case skilltool.ProtocolSQLServer, skilltool.ProtocolOracle:
		return "s3.sql"
	case skilltool.ProtocolMongoDB:
		return "mongodb.command"
	case skilltool.ProtocolEtcd:
		return "etcd.request"
	case skilltool.ProtocolRocketMQ:
		return "rocketmq.request"
	case skilltool.ProtocolClickHouse:
		return "clickhouse.sql"
	case skilltool.ProtocolMySQL, skilltool.ProtocolPostgres:
		return "sql.syntax"
	case skilltool.ProtocolRedis:
		return "redis.command"
	case skilltool.ProtocolKafka:
		if name == "request" {
			return "kafka.type"
		}
		return "kafka.param"
	case skilltool.ProtocolKeepalived:
		return "keepalived.request"
	case skilltool.ProtocolZooKeeper:
		return "zookeeper.word"
	case skilltool.ProtocolHTTP:
		if name == "method" {
			return "http.method"
		}
		return "http.path"
	default:
		return "request.protocol"
	}
}

func listedTool(e entry, name string) bool {
	for _, tool := range e.Tools {
		if tool.Name == name {
			return true
		}
	}
	for _, tool := range catalogTools(e, true) {
		if tool.nameForCall() == name {
			return true
		}
	}
	return false
}
