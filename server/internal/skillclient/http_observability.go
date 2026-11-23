package skillclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"gopkg.in/yaml.v3"

	"picus/internal/skilltool"
)

func upstreamHTTPQuery(component string, request *skilltool.HTTPRequest) url.Values {
	query := make(url.Values, len(request.Query))
	for key, value := range request.Query {
		query.Set(key, value)
	}
	switch component {
	case "elasticsearch":
		filter := query.Get("filter_path")
		if request.Path == "/" && filter == "" {
			filter = skilltool.ElasticsearchInfoFilter
		}
		if filter != "" {
			// filter_path 同样作用于错误正文，要保留服务端的异常类型和原因。
			query.Set("filter_path", filter+",error.type,error.reason")
		}
	case "loki":
		if strings.HasPrefix(request.Path, "/loki/api/v1/index/") {
			start, _ := strconv.Atoi(query.Get("start"))
			end, _ := strconv.Atoi(query.Get("end"))
			now := time.Now()
			query.Set("start", strconv.FormatInt(now.Add(-time.Duration(start)*time.Second).UnixNano(), 10))
			query.Set("end", strconv.FormatInt(now.Add(-time.Duration(end)*time.Second).UnixNano(), 10))
		}
	case "alertmanager":
		if request.Path == "/api/v2/silences" {
			query.Del("state") // Versions before server-side filtering use the state in each response item.
		}
	case "docker":
		switch request.Path {
		case "/events":
			now := time.Now().Unix()
			seconds, _ := strconv.ParseInt(query.Get("since"), 10, 64)
			query.Set("since", strconv.FormatInt(now+seconds, 10))
			query.Set("until", strconv.FormatInt(now, 10))
		case "/containers/json":
			filters := make(map[string][]string)
			for _, key := range []string{"status", "health"} {
				if value := query.Get(key); value != "" {
					filters[key] = []string{value}
					query.Del(key)
				}
			}
			if len(filters) != 0 {
				encoded, _ := json.Marshal(filters)
				query.Set("filters", string(encoded))
			}
		default:
			if stream := query.Get("stream"); strings.HasSuffix(request.Path, "/logs") && stream != "" {
				query.Del("stream")
				query.Set("stdout", strconv.FormatBool(stream == "all" || stream == "stdout"))
				query.Set("stderr", strconv.FormatBool(stream == "all" || stream == "stderr"))
			}
		}
	}
	return query
}

func yamlConfigResponse(component, path string) bool {
	return component == "loki" && path == "/config" ||
		component == "tempo" && path == "/status/config"
}

func htmlStatusResponse(component, path string) bool {
	switch component {
	case "loki":
		return strings.HasSuffix(path, "/ring")
	case "tempo":
		return strings.HasSuffix(path, "/ring") || path == "/status/overrides"
	case "otel-collector":
		return strings.HasPrefix(path, "/debug/")
	default:
		return false
	}
}

func sensitiveHTTPResponse(component, path string) bool {
	switch component {
	case "prometheus":
		return path == "/api/v1/status/config" || path == "/api/v1/scrape_pools/config" || path == "/api/v1/status/flags"
	case "alertmanager":
		return path == "/api/v2/status"
	case "grafana":
		return path == "/api/admin/settings" || strings.HasPrefix(path, "/api/datasources")
	case "loki", "tempo":
		return yamlConfigResponse(component, path)
	case "docker":
		return true
	}
	return false
}

func writeComponentHTTP(out io.Writer, component string, request *skilltool.HTTPRequest, body []byte, limit int, cut bool) error {
	path := request.Path
	switch {
	case component == "haproxy" && path == skilltool.HAProxyCSVRoute:
		return writeHAProxyCSV(out, body, limit, cut)
	case component == "haproxy" && path == skilltool.HAProxyProcessRoute:
		return writeHAProxyProcess(out, body, limit, cut)
	case component == "docker":
		return writeDockerHTTP(out, request, body, limit, cut)
	case component == "otel-collector" && path == "/metrics":
		var samples []string
		for line := range strings.SplitSeq(string(completeHTTPText(body, cut)), "\n") {
			if otelMetricSample.MatchString(line) {
				samples = append(samples, maskDiagnosticText(line))
			}
		}
		return writeHTTPTextRows(out, samples, limit, cut)
	case htmlStatusResponse(component, path):
		trimmed := bytes.TrimSpace(body)
		if bytes.HasPrefix(trimmed, []byte("<")) {
			text := maskDiagnosticText(htmlDiagnosticText(completeHTTPText(body, cut)))
			return writeHTTPTextRows(out, strings.Split(text, "\n"), limit, cut)
		}
	case component == "alertmanager" && path == "/api/v2/silences" && request.Query["state"] != "":
		state := request.Query["state"]
		return writeProjectedJSONArray(out, body, limit, cut, func(object map[string]any) map[string]any {
			status, _ := object["status"].(map[string]any)
			if status["state"] != state {
				return nil
			}
			return maskJSON(object).(map[string]any)
		})
	case component == "prometheus" && path == "/api/v1/query":
		if cut {
			return httpByteCut(out)
		}
		var response map[string]any
		if !decodeHTTPJSON(body, &response) || response == nil {
			return Errorf(KindProtocol, "invalid Prometheus query response")
		}
		data, _ := response["data"].(map[string]any)
		if data["resultType"] == "vector" || data["resultType"] == "matrix" {
			rows, _ := data["result"].([]any)
			requested, _ := strconv.Atoi(request.Query["limit"])
			if n := min(limit, requested); len(rows) > n {
				markTruncated(out)
				data["result"] = rows[:n]
			}
		}
		return writeHTTPBodyValue(out, maskJSON(response))
	case yamlConfigResponse(component, path):
		config := string(body)
		if component == "tempo" {
			// Tempo can prefix the YAML document with the request it is reporting.
			if header, rest, ok := strings.Cut(config, "\n"); ok && strings.TrimSuffix(header, "\r") == "GET "+path {
				config = rest
			}
		}
		text, err := maskDiagnosticYAML(config, cut)
		if err != nil {
			if cut {
				markTruncated(out)
			}
			return Errorf(KindProtocol, "%s GET %s: %v", component, path, err)
		}
		return writeHTTPTextRows(out, strings.Split(text, "\n"), limit, cut)
	case sensitiveHTTPResponse(component, path):
		if component == "grafana" && strings.HasPrefix(path, "/api/datasources") && !strings.HasSuffix(path, "/health") {
			if path == "/api/datasources" {
				return writeProjectedJSONArray(out, body, limit, cut, projectGrafanaDatasource)
			}
			if cut {
				return httpByteCut(out)
			}
			var object map[string]any
			if !decodeHTTPJSON(body, &object) {
				return Errorf(KindProtocol, "invalid Grafana datasource response")
			}
			return writeHTTPBodyValue(out, projectGrafanaDatasource(object))
		}
		if cut {
			return httpByteCut(out)
		}
		var value any
		if !decodeHTTPJSON(body, &value) {
			return Errorf(KindProtocol, "invalid HTTP configuration response")
		}
		return writeHTTPBodyValue(out, maskObservabilityJSON(value, true))
	}
	return writeHTTPBody(out, body, limit, cut)
}

var otelMetricSample = regexp.MustCompile("^(?:otelcol_[A-Za-z0-9_:]+|target_info)(?:\\{|[ \\t])")

func completeHTTPText(body []byte, cut bool) []byte {
	if cut {
		return body[:bytes.LastIndexByte(body, '\n')+1]
	}
	return body
}

func httpByteCut(out io.Writer) error {
	markTruncated(out)
	return finishOutput(out, []byte("…（已达到字节上限）\n"))
}

func writeHTTPTextRows(out io.Writer, rows []string, limit int, cut bool) error {
	count := 0
	for _, row := range rows {
		if strings.TrimSpace(row) == "" {
			continue
		}
		if count == limit {
			return truncateRows(out, limit)
		}
		if err := finishOutput(out, []byte(row+"\n")); err != nil {
			return err
		}
		count++
	}
	if cut {
		return httpByteCut(out)
	}
	return nil
}

func decodeHTTPJSON(body []byte, into any) bool {
	if !json.Valid(body) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	return d.Decode(into) == nil
}

func writeHTTPBodyValue(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func writeProjectedJSONArray(out io.Writer, body []byte, limit int, cut bool, project func(map[string]any) map[string]any) error {
	if !cut && !json.Valid(body) {
		return Errorf(KindProtocol, "invalid HTTP array response")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		if cut {
			return httpByteCut(out)
		}
		return Errorf(KindProtocol, "expected an HTTP array response")
	}
	count := 0
	for decoder.More() {
		var object map[string]any
		if err := decoder.Decode(&object); err != nil {
			if cut {
				break
			}
			return Errorf(KindProtocol, "invalid HTTP array item")
		}
		object = project(object)
		if object == nil {
			continue
		}
		if count == limit {
			return truncateRows(out, limit)
		}
		if err := writeHTTPBodyValue(out, object); err != nil {
			return err
		}
		count++
	}
	if cut {
		return httpByteCut(out)
	}
	return nil
}

func projectGrafanaDatasource(object map[string]any) map[string]any {
	result := selectJSONFields(object, "id", "uid", "name", "type", "url", "access", "isDefault", "readOnly", "database")
	if data, ok := object["jsonData"].(map[string]any); ok {
		result["jsonData"] = maskObservabilityJSON(data, false)
	}
	if fields, ok := object["secureJsonFields"].(map[string]any); ok {
		flags := make(map[string]bool)
		for name, field := range fields {
			if set, ok := field.(bool); ok {
				flags[name] = set
			}
		}
		result["secureJsonFields"] = flags
	}
	return result
}

func selectJSONFields(object map[string]any, fields ...string) map[string]any {
	result := make(map[string]any, len(fields))
	for _, field := range fields {
		if value, ok := object[field]; ok {
			result[field] = maskObservabilityJSON(value, true)
		}
	}
	return result
}

var (
	httpUserinfo     = regexp.MustCompile("(?i)(\\b[a-z][a-z0-9+.-]*://)[^\\s/@'\"<>]+(@)")
	diagnosticSecret = regexp.MustCompile("(?i)(\\b(?:password|passwd|pwd|token|secret|api[_-]key|auth_pass)(?:[ \\t]*[:=][ \\t]*|[ \\t]+))(?:(?:\"[^\"\\r\\n]*(?:\"|$))|(?:'[^'\\r\\n]*(?:'|$))|[^\\s;&,]+)")
	camelConfigName  = regexp.MustCompile("([a-z0-9])([A-Z])")
)

func maskDiagnosticText(text string) string {
	text = MaskConnectionStrings(text)
	text = httpUserinfo.ReplaceAllString(text, "$1***$2")
	return diagnosticSecret.ReplaceAllString(text, "$1***")
}

func sensitiveObservabilityKey(key string) bool {
	key = strings.ToLower(camelConfigName.ReplaceAllString(strings.TrimSpace(key), "${1}_${2}"))
	if sensitiveConfigName(key) {
		return true
	}
	switch key {
	case "headers", "http_headers", "secure_json_data", "authorization", "auth_pass",
		"access_key_id", "account_key", "service_account_key", "json_key", "s3",
		"smtp_from", "smtp_smarthost", "smtp_user", "smtp_username", "smtp_identity",
		"from_address", "from_name",
		"basic_auth_user", "basic_auth_username", "user", "username":
		return true
	}
	return strings.HasSuffix(key, "headers") ||
		strings.HasSuffix(key, "url") && (strings.Contains(key, "webhook") ||
			strings.Contains(key, "api") || strings.Contains(key, "slack")) ||
		strings.HasPrefix(key, "http_header_")
}

func maskObservabilityJSON(value any, config bool) any {
	return maskObservationFields(value, config, "")
}

func sensitiveNestedObservabilityKey(parent, key string) bool {
	parent = strings.ToLower(parent)
	return sensitiveObservabilityKey(key) ||
		parent == "smtp" && (strings.EqualFold(key, "host") || strings.EqualFold(key, "identity")) ||
		strings.EqualFold(key, "url") && (strings.Contains(parent, "webhook") || strings.Contains(parent, "slack"))
}

func maskObservationFields(value any, config bool, parent string) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if sensitiveNestedObservabilityKey(parent, key) {
				if config {
					v[key] = "***"
				} else {
					delete(v, key)
				}
			} else if text, ok := item.(string); ok && config && (key == "yaml" || key == "original" || key == "config") {
				v[key] = maskEmbeddedConfig(text)
			} else {
				v[key] = maskObservationFields(item, config, key)
			}
		}
	case []any:
		for i, item := range v {
			v[i] = maskObservationFields(item, config, parent)
		}
	case string:
		if strings.ContainsAny(v, "\r\n") && config {
			return maskEmbeddedConfig(v)
		}
		return maskDiagnosticText(v)
	}
	return value
}

var configAssignment = regexp.MustCompile("^[ \\t]*([A-Za-z0-9_.-]+)[ \\t]*=")
var configSection = regexp.MustCompile("^\\[([A-Za-z0-9_.-]+)\\]$")

func maskEmbeddedConfig(text string) string {
	var lines []string
	var section string
	for line := range strings.SplitSeq(text, "\n") {
		if match := configSection.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
			section = match[1]
			lines = append(lines, strings.TrimSpace(line))
		} else if match := configAssignment.FindStringSubmatch(line); match != nil {
			if sensitiveNestedObservabilityKey(section, match[1]) {
				line = match[0] + "***"
			}
			lines = append(lines, maskDiagnosticText(line))
		}
	}
	if len(lines) != 0 {
		return strings.Join(lines, "\n")
	}
	if masked, err := maskDiagnosticYAML(text, false); err == nil {
		return masked
	}
	return "***"
}

var yamlRootKey = regexp.MustCompile(`(?m)^[A-Za-z_][A-Za-z0-9_.-]*:(?:[ \t\r]|$)`)

func maskDiagnosticYAML(text string, cut bool) (string, error) {
	if cut {
		// The final section might contain an incomplete multiline credential.
		keys := yamlRootKey.FindAllStringIndex(text, -1)
		if len(keys) == 0 {
			return "", errors.New("could not find a complete YAML configuration section before the byte limit")
		}
		text = text[:keys[len(keys)-1][0]]
	}
	var out bytes.Buffer
	decoder := yaml.NewDecoder(strings.NewReader(text))
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	for {
		var doc yaml.Node
		err := decoder.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", errors.New("could not safely read the configuration as YAML")
		}
		if len(doc.Content) != 1 || (doc.Content[0].Kind != yaml.MappingNode && doc.Content[0].Kind != yaml.SequenceNode) {
			return "", errors.New("expected a YAML configuration mapping or sequence")
		}
		maskYAMLNode(&doc, "", cut)
		if err := encoder.Encode(&doc); err != nil {
			return "", errors.New("could not safely render the YAML configuration")
		}
	}
	return out.String(), nil
}

func maskYAMLNode(node *yaml.Node, parent string, cut bool) {
	if cut && node.Anchor != "" {
		// A sensitive alias referring to this anchor might be beyond the byte limit.
		*node = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Anchor: node.Anchor, Value: "***"}
		return
	}
	// Comments can contain copied credentials, including comments on redacted keys.
	node.HeadComment, node.LineComment, node.FootComment = "", "", ""
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		node.Value = maskDiagnosticText(node.Value)
	}
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if sensitiveNestedObservabilityKey(parent, key.Value) {
				if value.Alias != nil {
					*value.Alias = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Anchor: value.Alias.Anchor, Value: "***"}
				}
				*value = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Anchor: value.Anchor, Value: "***"}
			}
			maskYAMLNode(key, "", cut)
			maskYAMLNode(value, key.Value, cut)
		}
		return
	}
	for _, child := range node.Content {
		maskYAMLNode(child, parent, cut)
	}
}

func htmlDiagnosticText(body []byte) string {
	z := html.NewTokenizer(bytes.NewReader(body))
	var result strings.Builder
	var hidden string
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(result.String())
		case html.StartTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "script" || tag == "style" {
				hidden = tag
			}
			switch tag {
			case "tr", "p", "br", "li", "h1", "h2", "h3":
				result.WriteByte('\n')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if string(name) == hidden {
				hidden = ""
			}
		case html.TextToken:
			if hidden == "" {
				if value := strings.Join(strings.Fields(string(z.Text())), " "); value != "" {
					result.WriteString(value)
					result.WriteByte(' ')
				}
			}
		}
	}
}
