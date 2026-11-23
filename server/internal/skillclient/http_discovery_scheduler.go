package skillclient

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"picus/internal/skilltool"
)

func discoverySchedulerHTTP(component string) bool {
	return component == "nacos" || component == "eureka" || component == "dolphinscheduler"
}

func discoveryOutputLimit(component, path string) int {
	if component == "eureka" || strings.HasSuffix(path, "/ns/instance/list") {
		return 256 << 10
	}
	return 64 << 10
}

func discoverHTTPVersion(ctx context.Context, t *Target) (Detected, error) {
	switch t.Component {
	case "nacos":
		path := skilltool.NacosLegacyState
		reply, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: path}, 64<<10)
		if reply.status == http.StatusGone || reply.status == http.StatusNotFound {
			path = skilltool.NacosAdminState
			reply, err = getHTTP(ctx, t, &skilltool.HTTPRequest{Path: path}, 64<<10)
		}
		if err != nil {
			return Detected{}, err
		}
		raw := nacosHTTPVersion(path, reply)
		if _, ok := skilltool.DetectedVersion(t.Component, raw, nil); !ok {
			return Detected{}, Errorf(KindProtocol, "Nacos state response has no version")
		}
		return Detected{Raw: raw}, nil
	case "eureka":
		_, detected, err := getEurekaStatus(ctx, t, "", 64<<10)
		return detected, err
	default:
		return dolphinHTTPVersion(ctx, t)
	}
}

func nacosHTTPVersion(path string, reply httpReply) string {
	if reply.cut || reply.status != http.StatusOK {
		return ""
	}
	if path == skilltool.NacosAdminState {
		return httpVersionField(reply.body, "data.version")
	}
	return httpVersionField(reply.body, "version")
}

func getEurekaStatus(ctx context.Context, t *Target, major string, limit int) (httpReply, Detected, error) {
	request := &skilltool.HTTPRequest{Path: skilltool.EurekaStatus}
	var reply httpReply
	var err error
	if major != "2" {
		reply, err = getHTTP(ctx, t, request, limit)
		if err == nil {
			if reply.cut {
				return reply, Detected{}, nil
			}
			if _, err = readEurekaStatus(reply.body); err == nil {
				return eurekaStatusVersion(t, reply, "1")
			}
			// 1.10 也支持 XML，JSON 解析失败时仍可用状态端点确认。
			major = "1"
		} else if major == "1" || reply.status != http.StatusInternalServerError {
			return reply, Detected{}, err
		} else {
			// 实测只有 2.0 的 JSON 请求返回 500，还要验证 XML 正文。
			major = "2"
		}
	}
	xmlReply, xmlErr := getHTTPWithAccept(ctx, t, request, limit, "application/xml")
	if xmlErr != nil {
		if err != nil {
			return reply, Detected{}, err
		}
		return xmlReply, Detected{}, xmlErr
	}
	if !xmlReply.cut {
		if _, err := readEurekaXMLStatus(xmlReply.body); err != nil {
			return xmlReply, Detected{}, err
		}
	}
	return eurekaStatusVersion(t, xmlReply, major)
}

func eurekaStatusVersion(t *Target, reply httpReply, major string) (httpReply, Detected, error) {
	if reply.cut {
		return reply, Detected{}, nil
	}
	version := "1.10"
	if major == "2" {
		version = "2.0"
	}
	t.responseVersion = version
	return reply, Detected{Raw: version, Traits: map[string]string{"eureka_major": major}}, nil
}

func dolphinHTTPVersion(ctx context.Context, t *Target) (Detected, error) {
	reply, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: skilltool.DolphinHealth}, 64<<10)
	if err != nil {
		return Detected{}, err
	}
	var health struct {
		Status     string
		Components map[string]json.RawMessage
	}
	if !decodeHTTPJSON(reply.body, &health) || health.Status == "" {
		return Detected{}, Errorf(KindProtocol, "invalid DolphinScheduler health response")
	}
	version := func(series string) Detected {
		return Detected{Raw: series, Traits: map[string]string{"major_minor": series}}
	}
	if len(health.Components) == 2 && health.Components["db"] != nil && health.Components["discoveryComposite"] != nil {
		return version("3.1"), nil
	}
	_, modernErr := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: skilltool.DolphinWorkflowCount}, 64<<10)
	if modernErr == nil {
		return version("3.3"), nil
	}
	if health.Components["master"] == nil || health.Components["worker"] == nil {
		_, err := getHTTP(ctx, t, &skilltool.HTTPRequest{Path: skilltool.DolphinSchedulerContext + "/monitor/masters"}, 64<<10)
		if err == nil {
			return version("3.1"), nil
		}
	}
	// 要求旧路径也返回成功的业务包，避免把 401 或统一错误页判为 3.2。
	_, err = getHTTP(ctx, t, &skilltool.HTTPRequest{Path: skilltool.DolphinSchedulerContext + "/projects/analysis/process-state-count"}, 64<<10)
	if err == nil {
		if health.Components["master"] != nil && health.Components["worker"] != nil {
			return version("3.2"), nil
		}
		_, err = getHTTP(ctx, t, &skilltool.HTTPRequest{Path: skilltool.DolphinSchedulerContext + "/monitor/MASTER"}, 64<<10)
		if err == nil {
			return version("3.2"), nil
		}
	}
	return Detected{}, modernErr
}

func discoveryHealthResult(path string, reply httpReply) bool {
	if !strings.HasSuffix(path, "/actuator/health") || reply.cut ||
		reply.status != http.StatusServiceUnavailable && reply.status != http.StatusInternalServerError {
		return false
	}
	status := httpVersionField(reply.body, "status")
	return status == "DOWN" || status == "OUT_OF_SERVICE"
}

func checkDiscoveryResult(t *Target, path string, reply httpReply) error {
	body := bytes.TrimSpace(reply.body)
	if t.Component == "dolphinscheduler" &&
		(strings.HasPrefix(reply.header.Get("Content-Type"), "text/html") || bytes.HasPrefix(body, []byte("<"))) {
		return Errorf(KindServer, "HTTP %d: DolphinScheduler returned the frontend HTML for %s", reply.status, path)
	}
	if t.Component != "dolphinscheduler" || strings.Contains(path, "/actuator/") {
		return nil
	}
	if reply.cut {
		return Errorf(KindProtocol, "DolphinScheduler business response exceeds byte limit")
	}
	var result struct {
		Code    *int
		Success *bool
		Failed  bool
	}
	if !decodeHTTPJSON(body, &result) || result.Code == nil {
		return Errorf(KindProtocol, "invalid DolphinScheduler business response")
	}
	if *result.Code != 0 || result.Failed || result.Success != nil && !*result.Success {
		return Errorf(KindServer, "HTTP %d: %s", reply.status, discoveryErrorText(t, reply))
	}
	return nil
}

func discoveryErrorText(t *Target, reply httpReply) string {
	if reply.cut {
		return "…（错误正文已达到字节上限）"
	}
	body := bytes.TrimSpace(reply.body)
	if len(body) == 0 {
		return ""
	}
	var value any
	if decodeHTTPJSON(body, &value) {
		projector := discoveryProjection{target: t, rows: 20}
		var preview bytes.Buffer
		_ = writeHTTPBodyValue(&preview, projector.value(value))
		return diagnosticPrefix(strings.TrimSpace(preview.String()), 4<<10)
	}
	if body[0] == '{' || body[0] == '[' {
		return ""
	}
	if body[0] == '<' {
		if t.Component == "dolphinscheduler" {
			return "DolphinScheduler returned the frontend HTML"
		}
		body = []byte(htmlDiagnosticText(body))
	}
	return diagnosticPrefix(discoveryText(t, string(body)), 4<<10)
}

func writeDiscoveryHTTP(out io.Writer, t *Target, request *skilltool.HTTPRequest, reply httpReply, rows int) error {
	if reply.cut {
		// 必须先拿到完整对象才能投影并可靠地遮蔽凭据。
		return httpByteCut(out)
	}
	body := bytes.TrimSpace(reply.body)
	var value any
	switch {
	case t.Component == "eureka" && request.Path == "/":
		projected, err := readEurekaDashboard(body)
		if err != nil {
			return err
		}
		value = projected
	case t.Component == "eureka" && request.Path == skilltool.EurekaStatus:
		projected, err := readEurekaStatus(body)
		if err != nil {
			return err
		}
		value = projected
	case t.Component == "dolphinscheduler" && strings.HasSuffix(request.Path, "/actuator/prometheus"):
		return writeDolphinPrometheus(out, t, body, request.Query["includedNames"], rows)
	case t.Component == "nacos" && (strings.HasSuffix(request.Path, "/readiness") || strings.HasSuffix(request.Path, "/liveness")) &&
		strings.EqualFold(string(body), "ok"):
		return finishOutput(out, append(body, '\n'))
	default:
		if !decodeHTTPJSON(body, &value) || value == nil {
			return Errorf(KindProtocol, "invalid %s HTTP response", t.Component)
		}
	}
	projector := discoveryProjection{target: t, rows: rows}
	value = projector.value(value)
	if reply.status >= 400 {
		if object, ok := value.(map[string]any); ok {
			object["http_status"] = reply.status
		}
	}
	if projector.truncated {
		markTruncated(out)
	}
	return writeHTTPBodyValue(out, value)
}

type discoveryProjection struct {
	target    *Target
	rows      int
	truncated bool
}

func (r *discoveryProjection) value(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, field := range v {
			name := strings.ToLower(camelConfigName.ReplaceAllString(strings.TrimSpace(key), "${1}_${2}"))
			switch {
			case r.target.Component != "dolphinscheduler" && (name == "metadata" || name == "selector"):
				delete(v, key)
			case name == "health_checker" && r.target.Component == "nacos":
				v[key] = r.value(projectDiscoveryFields(field, "type"))
			case r.target.Component == "nacos" && (name == "auth_enabled" || name == "auth_system_type"):
				v[key] = r.value(field)
			case (name == "heart_beat_info" || name == "res_info") && r.target.Component == "dolphinscheduler":
				if payload, ok := field.(string); ok && !decodeHTTPJSON([]byte(payload), &field) {
					delete(v, key)
					continue
				}
				v[key] = dolphinHeartbeat(field)
			case name == "authorization" || name == "headers" || name == "accesstoken" || sensitiveConfigName(name):
				if r.target.Component == "dolphinscheduler" {
					delete(v, key)
				} else {
					v[key] = "***"
				}
			default:
				v[key] = r.value(field)
			}
		}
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
		return discoveryText(r.target, v)
	}
	return value
}

func projectDiscoveryFields(value any, fields ...string) map[string]any {
	src, _ := value.(map[string]any)
	out := make(map[string]any, len(fields))
	for _, key := range fields {
		if field, ok := src[key]; ok {
			out[key] = field
		}
	}
	return out
}

func dolphinHeartbeat(value any) map[string]any {
	fields := projectDiscoveryFields(value, "cpuUsage", "jvmCpuUsage", "memoryUsage", "jvmMemoryUsage", "loadAverage",
		"diskUsage", "diskAvailable", "availablePhysicalMemorySize", "maxCpuloadAvg", "reservedMemory", "workerWaitingTaskCount",
		"workerExecThreadCount", "workerHostWeight", "lastHeartbeatTime", "reportTime", "startupTime", "serverStatus",
		"jvmHeapUsed", "jvmNonHeapUsed", "jvmHeapMax", "jvmNonHeapMax")
	for key, value := range fields {
		switch v := value.(type) {
		case json.Number:
			continue
		case string:
			if key == "serverStatus" && slices.Contains([]string{"NORMAL", "BUSY", "ABNORMAL"}, v) ||
				key == "lastHeartbeatTime" && dolphinHeartbeatTime.MatchString(v) {
				continue
			}
		}
		delete(fields, key)
	}
	return fields
}

var (
	dolphinHeartbeatTime  = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$`)
	discoveryCredential   = regexp.MustCompile(`(?i)(\b(?:access[_-]?token|user[_-]?password|authorization|api[_-]?key|key)(?:[ \t]*[:=][ \t]*))(?:"[^"\r\n]*"|'[^'\r\n]*'|(?:bearer[ \t]+)?[^\s;&,]+)`)
	eurekaLeaseEnabled    = regexp.MustCompile(`(?i)\bLease expiration enabled\s+(true|false)\b`)
	eurekaRenewsThreshold = regexp.MustCompile(`(?i)\bRenews threshold\s+([0-9]+)\b`)
	eurekaRecentRenews    = regexp.MustCompile(`(?i)\bRenews \(last min\)\s+([0-9]+)\b`)
)

func discoveryText(t *Target, value string) string {
	value = t.Redact(value)
	value = discoveryCredential.ReplaceAllString(value, "1***")
	return maskDiagnosticText(value)
}

func readEurekaDashboard(body []byte) (map[string]any, error) {
	text := strings.Join(strings.Fields(htmlDiagnosticText(body)), " ")
	enabled := eurekaLeaseEnabled.FindStringSubmatch(text)
	threshold := eurekaRenewsThreshold.FindStringSubmatch(text)
	recent := eurekaRecentRenews.FindStringSubmatch(text)
	if enabled == nil || threshold == nil || recent == nil {
		return nil, Errorf(KindProtocol, "missing Eureka lease statistics in dashboard")
	}
	return map[string]any{
		"lease_expiration_enabled": strings.EqualFold(enabled[1], "true"),
		"renews_threshold":         json.Number(threshold[1]),
		"renews_last_min":          json.Number(recent[1]),
	}, nil
}

type eurekaXMLStats struct {
	Entries []struct {
		Key     string   `xml:"key"`
		Value   string   `xml:"value"`
		Strings []string `xml:"string"`
	} `xml:"entry"`
	Fields []struct {
		XMLName xml.Name
		Value   string `xml:",chardata"`
	} `xml:",any"`
}

func (s eurekaXMLStats) values() map[string]any {
	fields := make(map[string]any, len(s.Entries)+len(s.Fields))
	for _, entry := range s.Entries {
		if entry.Key != "" {
			fields[entry.Key] = strings.TrimSpace(entry.Value)
		} else if len(entry.Strings) == 2 {
			fields[entry.Strings[0]] = strings.TrimSpace(entry.Strings[1])
		}
	}
	for _, field := range s.Fields {
		fields[field.XMLName.Local] = strings.TrimSpace(field.Value)
	}
	return fields
}

func readEurekaStatus(body []byte) (map[string]any, error) {
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")) {
		return readEurekaXMLStatus(body)
	}
	// 只保留统计字段，节点自身的注册详情可能带用户自定义信息。
	var status struct {
		GeneralStats     map[string]any `json:"generalStats"`
		ApplicationStats map[string]any `json:"applicationStats"`
	}
	if !decodeHTTPJSON(body, &status) || status.ApplicationStats == nil {
		return nil, Errorf(KindProtocol, "invalid Eureka JSON status response")
	}
	value := map[string]any{"applicationStats": status.ApplicationStats}
	if status.GeneralStats != nil {
		value["generalStats"] = status.GeneralStats
	}
	return value, nil
}

func readEurekaXMLStatus(body []byte) (map[string]any, error) {
	var status struct {
		GeneralStats     *eurekaXMLStats `xml:"generalStats"`
		ApplicationStats *eurekaXMLStats `xml:"applicationStats"`
	}
	if xml.Unmarshal(body, &status) != nil || status.ApplicationStats == nil {
		return nil, Errorf(KindProtocol, "invalid Eureka XML status response")
	}
	value := map[string]any{"applicationStats": status.ApplicationStats.values()}
	if status.GeneralStats != nil {
		value["generalStats"] = status.GeneralStats.values()
	}
	return value, nil
}

func writeDolphinPrometheus(out io.Writer, t *Target, body []byte, included string, rows int) error {
	names := strings.Split(included, ",")
	var lines []string
	for line := range strings.SplitSeq(string(body), "\n") {
		name, _, _ := strings.Cut(line, " ")
		if tag := strings.IndexByte(name, '{'); tag >= 0 {
			name = name[:tag]
		}
		if slices.Contains(names, name) || slices.Contains(names, strings.TrimSuffix(name, "_total")) {
			lines = append(lines, discoveryText(t, line))
		}
	}
	return writeHTTPTextRows(out, lines, rows, false)
}
