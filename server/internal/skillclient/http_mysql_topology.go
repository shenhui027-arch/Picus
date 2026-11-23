package skillclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"

	"picus/internal/skilltool"
)

func mysqlTopologyHTTP(component string) bool {
	return component == "mysqlrouter" || component == "orchestrator"
}

func checkOrchestratorInstance(ctx context.Context, t *Target, path string) error {
	host, port, instance := skilltool.OrchestratorInstancePath(path)
	if !instance {
		return nil
	}
	// 实例接口会解析主机名。先从同一个登记连接读已发现实例，禁止用任意主机触发解析。
	query := map[string]string{"s": host[:min(len(host), 64)]}
	reply, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: "/api/search", Query: query}, 64<<10)
	if err != nil {
		return err
	}
	if !orchestratorHasInstance(reply, host, port) {
		return Errorf(KindConfig, "Orchestrator search did not confirm instance %s:%d", host, port)
	}
	return nil
}

func orchestratorHasInstance(reply httpReply, host string, port int) bool {
	var instances []struct {
		Key struct {
			Hostname string
			Port     int
		}
	}
	if reply.cut || !decodeHTTPJSON(reply.body, &instances) {
		return false
	}
	for _, instance := range instances {
		if instance.Key.Hostname == host && instance.Key.Port == port {
			return true
		}
	}
	return false
}

func withTopologyTraits(ctx context.Context, t *Target, detected Detected) Detected {
	traits := make(map[string]string)
	switch t.Component {
	case "mysqlrouter":
		pool, _ := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: skilltool.MySQLRouterPool}, 4<<10)
		var result struct{ Items []json.RawMessage }
		var items []json.RawMessage
		switch {
		case pool.status == http.StatusNotFound:
			traits["rest_connection_pool"] = "no"
		case pool.status == http.StatusOK && !pool.cut && (decodeHTTPJSON(pool.body, &result) && result.Items != nil ||
			decodeHTTPJSON(pool.body, &items) && items != nil):
			traits["rest_connection_pool"] = "yes"
		}
	case "orchestrator":
		raft, _ := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: "/api/raft-state"}, 4<<10)
		state := strings.Trim(strings.TrimSpace(string(raft.body)), `"`)
		switch {
		case raft.status == http.StatusOK && !raft.cut && (state == "Leader" || state == "Follower" || state == "Candidate" || state == "Shutdown"):
			traits["raft"] = "yes"
		case raft.status == http.StatusInternalServerError && orchestratorRaftDisabled(raft):
			traits["raft"] = "no"
		}
	}
	if len(traits) > 0 {
		detected.Traits = traits
	}
	return detected
}

func orchestratorVersion(reply httpReply) string {
	var health struct {
		Details struct {
			Hostname       string
			AvailableNodes []struct{ Hostname, AppVersion string }
		}
	}
	if reply.cut || !decodeHTTPJSON(reply.body, &health) {
		return ""
	}
	raw := ""
	for _, node := range health.Details.AvailableNodes {
		if node.Hostname == health.Details.Hostname && health.Details.Hostname != "" ||
			health.Details.Hostname == "" && len(health.Details.AvailableNodes) == 1 {
			raw = strings.TrimSpace(node.AppVersion)
			break
		}
	}
	if _, ok := skilltool.DetectedVersion("orchestrator", raw, nil); ok {
		return raw
	}
	return ""
}

func orchestratorRaftDisabled(reply httpReply) bool {
	const disabled = "not running with raft setup"
	return !reply.cut && (httpVersionField(reply.body, "Message") == disabled ||
		strings.Trim(strings.TrimSpace(string(reply.body)), `"`) == disabled)
}

func topologyHealthResult(component, path string, reply httpReply) bool {
	if reply.cut {
		return false
	}
	switch component {
	case "mysqlrouter":
		if reply.status == http.StatusInternalServerError &&
			strings.HasPrefix(path, skilltool.MySQLRouterPrefix+"/routes/") && strings.HasSuffix(path, "/health") {
			var health struct{ IsAlive *bool }
			return decodeHTTPJSON(reply.body, &health) && health.IsAlive != nil && !*health.IsAlive
		}
	case "orchestrator":
		if reply.status == http.StatusInternalServerError && (httpVersionField(reply.body, "Code") == "ERROR" ||
			path == "/api/raft-state" && orchestratorRaftDisabled(reply)) {
			return true
		}
		if path == "/api/leader-check" && reply.status == http.StatusNotFound {
			return strings.EqualFold(strings.Trim(strings.TrimSpace(string(reply.body)), `"`), "not leader")
		}
	}
	return false
}

var (
	orchestratorUserAtHost = regexp.MustCompile(`'[^'@\r\n]+(@[^'\r\n]+')`)
	orchestratorUserError  = regexp.MustCompile(`(?i)(\bfor user\s+)'[^'\r\n]+'`)
)

type topologyProjection struct {
	target    *Target
	path      string
	rows      int
	truncated bool
}

func (p *topologyProjection) value(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, field := range v {
			name := strings.ToLower(camelConfigName.ReplaceAllString(key, "${1}_${2}"))
			switch {
			case p.target.Component == "orchestrator" && orchestratorInstanceKey(name, field):
				v[key] = p.value(selectJSONFields(field.(map[string]any), "Hostname", "Port"))
			case p.target.Component == "orchestrator" && (name == "has_replication_credentials" || name == "replication_credentials_available"):
				if _, ok := field.(bool); !ok {
					v[key] = "***"
				}
			case name == "details" && strings.HasPrefix(p.path, "/api/topology/"):
				if tree, ok := field.(string); ok {
					lines := strings.SplitN(strings.TrimSpace(tree), "\n", p.rows+1)
					if len(lines) > p.rows {
						p.truncated = true
						field = strings.Join(lines[:p.rows], "\n")
					}
				}
				v[key] = p.value(field)
			case sensitiveConfigName(name):
				v[key] = "***"
			case p.target.Component == "mysqlrouter" && name == "source_address":
				address, _ := field.(string)
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					host = address
				}
				if net.ParseIP(host) == nil {
					host = "***"
				}
				v[key] = host
			default:
				v[key] = p.value(field)
			}
		}
	case []any:
		if len(v) > p.rows {
			p.truncated = true
			v = v[:p.rows]
		}
		for i, item := range v {
			v[i] = p.value(item)
		}
		return v
	case string:
		return topologyText(p.target, v)
	}
	return value
}

func orchestratorInstanceKey(name string, field any) bool {
	if _, ok := field.(map[string]any); !ok {
		return false
	}
	switch name {
	case "key", "master_key", "analyzed_instance_key", "instance_key", "successor_key":
		return true
	default:
		return false
	}
}

func topologyText(t *Target, text string) string {
	if t.Component == "orchestrator" {
		// 包括 LastIOError、恢复步骤与错误正文中的两种复制账号格式。
		text = orchestratorUserAtHost.ReplaceAllString(text, "'***${1}")
		text = orchestratorUserError.ReplaceAllString(text, "${1}'***'")
	}
	return t.Redact(maskDiagnosticText(text))
}

func writeTopologyHTTP(out io.Writer, t *Target, path string, reply httpReply, rows int) error {
	projector := topologyProjection{target: t, path: path, rows: rows}
	var value any
	if !reply.cut && decodeHTTPJSON(reply.body, &value) {
		value = projector.value(value)
		if reply.status >= 400 {
			if object, ok := value.(map[string]any); ok {
				object["http_status"] = reply.status
			} else {
				value = map[string]any{"http_status": reply.status, "body": value}
			}
		}
	} else if reply.cut {
		value = topologyPartialRows(path, reply.body, rows)
		if value == nil {
			return httpByteCut(out)
		}
		value = projector.value(value)
	} else {
		text := strings.TrimSpace(string(reply.body))
		if t.Component != "orchestrator" || !orchestratorTextResult(path, text) {
			return Errorf(KindProtocol, "invalid %s HTTP response", t.Component)
		}
		value = topologyText(t, text)
		if reply.status >= 400 {
			value = map[string]any{"http_status": reply.status, "body": value}
		}
	}
	if err := writeHTTPBodyValue(out, value); err != nil {
		return err
	}
	if reply.cut {
		return httpByteCut(out)
	}
	if projector.truncated {
		return truncateRows(out, rows)
	}
	return nil
}

func orchestratorTextResult(path, text string) bool {
	switch path {
	case "/api/leader-check", "/api/lb-check":
		return strings.EqualFold(text, "OK") || strings.EqualFold(text, "not leader")
	case "/api/raft-state":
		return text == "Leader" || text == "Follower" || text == "Candidate" || text == "Shutdown" || text == "not running with raft setup"
	case "/api/raft-health":
		return text == "healthy"
	}
	return false
}

// 字节截断时只保留带结束分隔符的完整数组元素，避免输出半条记录或未遮蔽的数据。
func topologyPartialRows(path string, body []byte, limit int) any {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	token, err := decoder.Token()
	wrapped := token == json.Delim('{') && strings.HasPrefix(path, skilltool.MySQLRouterPrefix+"/routes/") &&
		(strings.HasSuffix(path, "/connections") || strings.HasSuffix(path, "/blockedHosts"))
	if wrapped {
		key, keyErr := decoder.Token()
		if keyErr != nil || key != "items" {
			return nil
		}
		token, err = decoder.Token()
	}
	if err != nil || token != json.Delim('[') {
		return nil
	}
	values := make([]any, 0)
	for len(values) < limit && decoder.More() {
		var item any
		if decoder.Decode(&item) != nil {
			break
		}
		rest := bytes.TrimSpace(body[decoder.InputOffset():])
		if len(rest) == 0 || rest[0] != ',' && rest[0] != ']' {
			break
		}
		values = append(values, item)
	}
	if wrapped {
		return map[string]any{"items": values}
	}
	return values
}

func topologyHTTPError(t *Target, reply httpReply) string {
	if reply.cut {
		return "…（错误正文已达到字节上限）"
	}
	body := bytes.TrimSpace(reply.body)
	var value any
	if decodeHTTPJSON(body, &value) {
		projector := topologyProjection{target: t, rows: 20}
		var preview bytes.Buffer
		_ = writeHTTPBodyValue(&preview, projector.value(value))
		return diagnosticPrefix(strings.TrimSpace(preview.String()), 4<<10)
	}
	if bytes.HasPrefix(body, []byte("{")) || bytes.HasPrefix(body, []byte("[")) {
		return "invalid JSON error response"
	}
	if bytes.HasPrefix(body, []byte("<")) {
		body = []byte(htmlDiagnosticText(body))
	}
	return diagnosticPrefix(topologyText(t, string(body)), 4<<10)
}

func topologyLimit(component, path string) int {
	if component == "mysqlrouter" && path == skilltool.MySQLRouterPrefix+"/routing/guidelines" {
		return 32 << 10
	}
	return 64 << 10
}
