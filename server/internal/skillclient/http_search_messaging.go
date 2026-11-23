package skillclient

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"picus/internal/skilltool"
)

const rabbitHealthPrefix = "/api/health/checks/"

// rabbitMQEscapedPath encodes aliases only after getHTTP has checked the route.
func rabbitMQEscapedPath(path string) string {
	const protocolPrefix = rabbitHealthPrefix + "protocol-listener/"
	if protocol, ok := strings.CutPrefix(path, protocolPrefix); ok {
		name, suffix, _ := strings.Cut(protocol, "-")
		if suffix == "ssl" || suffix == "prometheus" {
			return protocolPrefix + name + "%2F" + suffix
		}
		return path
	}
	parts := strings.Split(path, "/")
	// 已校验的路由中，仅 vhost 段可以是这个别名。
	if len(parts) > 3 && parts[3] == skilltool.RabbitMQDefaultVhost {
		parts[3] = "%2F"
		return strings.Join(parts, "/")
	}
	return path
}

// 只把组件声明的诊断失败状态交给结果渲染，其他 HTTP 错误仍走错误路径。
func searchMessagingResult(component, path string, reply httpReply) bool {
	var result struct {
		Status string `json:"status"`
		Error  struct {
			Type   string `json:"type"`
			Reason string `json:"reason"`
		} `json:"error"`
	}
	switch {
	case component == "rabbitmq" && strings.HasPrefix(path, rabbitHealthPrefix) && reply.status == http.StatusServiceUnavailable:
		if reply.cut {
			return strings.HasPrefix(reply.header.Get("Content-Type"), "application/json") &&
				bytes.HasPrefix(bytes.TrimSpace(reply.body), []byte("{"))
		}
		return decodeHTTPJSON(reply.body, &result) && result.Status != ""
	case component == "elasticsearch" && path == "/_cluster/allocation/explain" && reply.status == http.StatusBadRequest:
		return !reply.cut && decodeHTTPJSON(reply.body, &result) && result.Error.Type == "illegal_argument_exception" &&
			strings.Contains(result.Error.Reason, "there are no unassigned shards")
	default:
		return false
	}
}

func searchMessagingOutputLimit(component string, request *skilltool.HTTPRequest) int {
	if component == "rabbitmq" && (request.Path == "/api/nodes" || request.Query["page"] != "") {
		return 128 << 10
	}
	return 64 << 10
}

func writeSearchMessagingHTTP(out io.Writer, component string, request *skilltool.HTTPRequest, reply httpReply, rows int) error {
	rows = min(rows, 200)
	body := bytes.TrimSpace(reply.body)
	if component == "elasticsearch" && request.Path == "/_nodes/hot_threads" && reply.status == http.StatusOK {
		text := completeHTTPText(reply.body, reply.cut)
		return writeHTTPTextRows(out, strings.Split(maskDiagnosticText(string(text)), "\n"), rows, reply.cut)
	}

	var columns []string
	if component == "rabbitmq" {
		if value := request.Query["columns"]; value != "" {
			columns = strings.Split(value, ",")
		}
		switch {
		case request.Path == "/api/vhosts" && len(columns) == 0:
			columns = []string{"name", "cluster_state", "messages", "messages_ready", "messages_unacknowledged"}
		case request.Path == "/api/federation-links" || strings.HasPrefix(request.Path, "/api/federation-links/"):
			columns = []string{"status", "error", "upstream", "uri", "exchange", "queue", "type", "vhost"}
		}
	}
	renderer := searchMessagingJSON{component: component, path: request.Path, rows: rows}
	if request.Query["page"] == "" && (len(columns) != 0 || strings.HasPrefix(request.Path, "/_cat/") || len(body) > 0 && body[0] == '[') {
		err := writeProjectedJSONArray(out, body, rows, reply.cut, func(object map[string]any) map[string]any {
			return renderer.object(object, columns)
		})
		if renderer.truncated {
			markTruncated(out)
		}
		return err
	}
	if reply.cut {
		if reply.status >= 400 {
			if err := writeHTTPBodyValue(out, map[string]int{"http_status": reply.status}); err != nil {
				return err
			}
		}
		return httpByteCut(out)
	}
	var object map[string]any
	if !decodeHTTPJSON(body, &object) || object == nil {
		return Errorf(KindProtocol, "invalid %s HTTP response", component)
	}
	if request.Query["page"] != "" {
		items, ok := object["items"].([]any)
		if !ok {
			return Errorf(KindProtocol, "invalid RabbitMQ paginated response")
		}
		if len(items) > rows {
			renderer.truncated = true
			items = items[:rows]
		}
		for i, item := range items {
			row, ok := item.(map[string]any)
			if !ok || row == nil {
				return Errorf(KindProtocol, "invalid RabbitMQ paginated item")
			}
			items[i] = renderer.object(row, columns)
		}
		object = renderer.object(object, []string{"total_count", "filtered_count", "page", "page_size", "page_count", "item_count"})
		object["items"] = items
		object["item_count"] = len(items)
	} else {
		object = renderer.object(object, nil)
	}
	if reply.status >= 400 {
		object["http_status"] = reply.status
	}
	if renderer.truncated {
		markTruncated(out)
	}
	return writeHTTPBodyValue(out, object)
}

type searchMessagingJSON struct {
	component string
	path      string
	rows      int
	truncated bool
}

func (r *searchMessagingJSON) object(object map[string]any, columns []string) map[string]any {
	if len(columns) != 0 {
		projected := make(map[string]any, len(columns))
		for _, column := range columns {
			if value, ok := object[column]; ok {
				projected[column] = value
			}
		}
		object = projected
	}
	for key, value := range object {
		name := strings.ToLower(camelConfigName.ReplaceAllString(key, "${1}_${2}"))
		switch {
		case r.component == "elasticsearch" && (name == "input_arguments" || name == "clients" ||
			r.path == "/_tasks" && name == "description"):
			delete(object, key)
		case r.component == "rabbitmq" && (name == "client_properties" || strings.HasPrefix(name, "peer_cert_")):
			delete(object, key)
		case name == "headers", sensitiveConfigName(name) && name != "routing_key",
			r.path == "/_cluster/settings" && elasticsearchSettingSecret(name):
			object[key] = "***"
		default:
			object[key] = r.value(value)
			if text, ok := object[key].(string); ok && r.component == "elasticsearch" &&
				(r.path == "/_slm/policy" && name == "details" || strings.HasSuffix(r.path, "/_ilm/explain") && name == "reason") {
				object[key] = diagnosticPrefix(text, 2048)
			}
		}
	}
	return object
}

func elasticsearchSettingSecret(name string) bool {
	for _, token := range []string{"password", "secret", "token", "key", "credential"} {
		if strings.Contains(name, token) {
			return true
		}
	}
	return false
}

func (r *searchMessagingJSON) value(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return r.object(v, nil)
	case []any:
		if len(v) > r.rows {
			r.truncated = true
			v = v[:r.rows]
		}
		for i, item := range v {
			v[i] = r.value(item)
		}
		return v
	case string:
		return maskDiagnosticText(v)
	default:
		return value
	}
}

func searchMessagingErrorText(component string, request *skilltool.HTTPRequest, reply httpReply) string {
	var preview bytes.Buffer
	body := bytes.TrimSpace(reply.body)
	var value any
	switch {
	case !reply.cut && decodeHTTPJSON(body, &value):
		renderer := searchMessagingJSON{component: component, path: request.Path, rows: 200}
		_ = writeHTTPBodyValue(&preview, renderer.value(value))
	case len(body) > 0 && (body[0] == '{' || body[0] == '['):
		// 无法安全解码半条 JSON 时，不返回可能含未遮蔽字段的原文。
		if reply.cut {
			return "…（错误正文已达到字节上限）"
		}
		return ""
	case len(body) > 0 && body[0] == '<':
		preview.WriteString(maskDiagnosticText(htmlDiagnosticText(completeHTTPText(reply.body, reply.cut))))
	default:
		preview.WriteString(maskDiagnosticText(string(completeHTTPText(reply.body, reply.cut))))
	}
	return diagnosticPrefix(strings.TrimSpace(preview.String()), 4<<10)
}

func diagnosticPrefix(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	const suffix = "…"
	end := limit - len(suffix)
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + suffix
}
