package datasources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/textutil"
)

const (
	inspectTimeout      = 10 * time.Second
	maxInspectBody      = 2 << 20
	maxSampledDocs      = 5
	maxDetectedListSize = 30
	maxDetectedMetrics  = 40
)

// InspectResult is the unified strictly read-only inspection answer for any external datasource
// (elasticsearch, opensearch, loki, tempo, prometheus, alertmanager, grafana).
type InspectResult struct {
	Kind              string                 `json:"kind"`
	Status            string                 `json:"status"` // "ok", "empty", "forbidden", "unreachable"
	Version           string                 `json:"version,omitempty"`
	Summary           string                 `json:"summary"`
	Fields            *config.LogFieldConfig `json:"fields,omitempty"`
	Confidence        map[string]string      `json:"confidence,omitempty"` // per-field "high"|"medium"|"low"
	SampledCount      int                    `json:"sampled_count,omitempty"`
	DetectedServices  []string               `json:"detected_services,omitempty"`
	DetectedLabels    []string               `json:"detected_labels,omitempty"`
	DetectedMetrics   []string               `json:"detected_metrics,omitempty"`
	DetectedReceivers []string               `json:"detected_receivers,omitempty"`
	Capabilities      map[string]bool        `json:"capabilities,omitempty"`
	Recommendations   []string               `json:"recommendations,omitempty"`
	PreviewRows       []map[string]any       `json:"preview_rows,omitempty"`
}

// inferFields handles POST /api/v1/datasources/{elasticsearch|opensearch}/infer-fields as a semantic alias of inspect.
func (s *Service) inferFields(w http.ResponseWriter, r *http.Request, user auth.User) {
	kind, ok := kindOf(w, r)
	if !ok {
		return
	}
	if !isLogStoreKind(kind) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.infer_unsupported", "只有 elasticsearch 或 opensearch 支持字段映射推断")
		return
	}
	s.inspect(w, r, user)
}

// inspect handles POST /api/v1/datasources/{kind}/inspect for all 7 external datasource kinds.
// Strictly read-only, uses the SSRF-safe probeClient, and reuses saved encrypted credentials when omitted.
func (s *Service) inspect(w http.ResponseWriter, r *http.Request, _ auth.User) {
	kind, ok := kindOf(w, r)
	if !ok {
		return
	}
	component, indices, ok := s.resolveInspectTarget(w, r, kind)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), inspectTimeout)
	defer cancel()

	var res InspectResult
	switch kind {
	case "elasticsearch", "opensearch":
		res = s.inspectLogStore(ctx, kind, component, indices)
	case "loki":
		res = s.inspectLoki(ctx, component)
	case "tempo":
		res = s.inspectTempo(ctx, component)
	case "prometheus":
		res = s.inspectPrometheus(ctx, component)
	case "alertmanager":
		res = s.inspectAlertmanager(ctx, component)
	case "grafana":
		res = s.inspectGrafana(ctx, component)
	default:
		httpapi.WriteErrorCode(w, http.StatusNotFound, "datasources.unknown_kind", "没有这种数据源")
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (s *Service) resolveInspectTarget(w http.ResponseWriter, r *http.Request, kind string) (config.Component, []string, bool) {
	var d Draft
	if r.Body != nil && r.ContentLength != 0 {
		if !httpapi.ReadJSON(w, r, &d) {
			return config.Component{}, nil, false
		}
	}
	name, _ := nameOf(kind)
	savedComp := s.Source(name)

	if strings.TrimSpace(d.URL) == "" && strings.TrimSpace(d.GrafanaUID) == "" {
		if savedComp.URL == "" {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.url_required", "请填写数据源地址或先保存数据源配置")
			return config.Component{}, nil, false
		}
		var indices []string
		if len(d.Indices) > 0 {
			if !validateLogStoreDraft(w, kind, &d, false) {
				return config.Component{}, nil, false
			}
			indices = d.Indices
		} else if savedComp.LogSource != nil {
			indices = slices.Clone(savedComp.LogSource.Indices)
		}
		return savedComp, indices, true
	}

	d.GrafanaUID = strings.TrimSpace(d.GrafanaUID)
	if d.GrafanaUID != "" {
		switch kind {
		case "prometheus", "loki", "tempo":
		default:
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.grafana_kind", "只有 Prometheus、Loki、Tempo 能经 Grafana 访问")
			return config.Component{}, nil, false
		}
		if len(d.GrafanaUID) > maxGrafanaUID {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_grafana_uid", "Grafana 数据源 UID 太长")
			return config.Component{}, nil, false
		}
		grafana := s.Source("Grafana")
		if grafana.URL == "" || grafana.AuthHeader == "" {
			httpapi.WriteErrorCode(w, http.StatusConflict, "datasources.grafana_not_configured", errGrafanaNotConfigured.Error())
			return config.Component{}, nil, false
		}
		comp := viaGrafana(s.cfg.Component(name), grafana, d.GrafanaUID)
		return comp, nil, true
	}

	cleanedURL, ok := cleanURL(w, d.URL)
	if !ok || cleanedURL == "" {
		if ok {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.url_required", "请填写地址")
		}
		return config.Component{}, nil, false
	}
	d.URL = cleanedURL
	if len(d.Username) > maxUsernameLength || len(d.Secret) > maxSecretLength {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_auth", "用户名或密钥太长")
		return config.Component{}, nil, false
	}
	switch d.AuthType {
	case "", "none":
		d.AuthType = "none"
	case "basic":
		if d.Username == "" {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.username_required", "基本认证需要用户名")
			return config.Component{}, nil, false
		}
	case "bearer":
		d.Username = ""
	case "api_key":
		if !isLogStoreKind(kind) {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_auth", "认证方式必须是 none、basic 或 bearer")
			return config.Component{}, nil, false
		}
		d.Username = ""
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.invalid_auth", "认证方式不合法")
		return config.Component{}, nil, false
	}
	if isLogStoreKind(kind) {
		if !validateLogStoreDraft(w, kind, &d, false) {
			return config.Component{}, nil, false
		}
		if len(d.Indices) == 0 && savedComp.LogSource != nil {
			d.Indices = slices.Clone(savedComp.LogSource.Indices)
		}
		if len(d.Indices) == 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.indices_required", "请至少配置一个允许查询的索引模式或数据流")
			return config.Component{}, nil, false
		}
	}

	comp := s.cfg.Component(name)
	comp.Name, comp.URL = name, d.URL
	secret := []byte(d.Secret)
	if len(secret) == 0 && d.AuthType != "none" && s.pool != nil {
		rows, err := s.rows(r.Context(), s.pool)
		if err != nil {
			httpapi.Fail(s.log, w, r, err)
			return config.Component{}, nil, false
		}
		row, exists := rows[kind]
		sealed, kept := keptSecret(row, exists, d)
		if !kept {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_required", "请填写密码或令牌")
			return config.Component{}, nil, false
		}
		if secret, err = s.box.Open("datasources/"+kind, sealed); err != nil {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "datasources.secret_unreadable", "已保存的密码或令牌无法解密，请重新填写")
			return config.Component{}, nil, false
		}
	}
	comp.AuthHeader = authHeader(d.AuthType, d.Username, secret)
	return comp, d.Indices, true
}

func (s *Service) inspectGet(ctx context.Context, comp config.Component, path string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(comp.URL, "/")+path, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if comp.AuthHeader != "" {
		req.Header.Set("Authorization", comp.AuthHeader)
	}
	resp, err := s.probeClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxInspectBody))
	return body, resp.StatusCode, err
}

// inspectLogStore performs strictly read-only GET /{pattern}/_search?size=5 sampling and infers the 7 ECS fields.
func (s *Service) inspectLogStore(ctx context.Context, kind string, comp config.Component, indices []string) InspectResult {
	res := InspectResult{
		Kind:         kind,
		Status:       "ok",
		Capabilities: map[string]bool{"read_only_search": false},
	}
	if rootBody, code, err := s.inspectGet(ctx, comp, "/"); err == nil && code == http.StatusOK {
		var root struct {
			Version struct {
				Number string `json:"number"`
			} `json:"version"`
		}
		if json.Unmarshal(rootBody, &root) == nil {
			res.Version = root.Version.Number
		}
	}

	var docs []map[string]any
	var lastStatus int
	var lastErr error
	for _, pattern := range indices {
		if len(docs) >= maxSampledDocs {
			break
		}
		remain := maxSampledDocs - len(docs)
		path := fmt.Sprintf("/%s/_search?size=%d", url.PathEscape(pattern), remain)
		body, code, err := s.inspectGet(ctx, comp, path)
		lastStatus, lastErr = code, err
		if err != nil {
			continue
		}
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			res.Status = "forbidden"
			res.Summary = fmt.Sprintf("索引 %s 认证失败或缺少只读权限（HTTP %d）", pattern, code)
			return res
		}
		if code != http.StatusOK {
			continue
		}
		res.Capabilities["read_only_search"] = true
		var parsed struct {
			Hits struct {
				Hits []struct {
					Source map[string]any `json:"_source"`
				} `json:"hits"`
			} `json:"hits"`
		}
		if json.Unmarshal(body, &parsed) != nil {
			continue
		}
		for _, h := range parsed.Hits.Hits {
			if len(h.Source) > 0 {
				docs = append(docs, h.Source)
			}
			if len(docs) >= maxSampledDocs {
				break
			}
		}
	}

	if !res.Capabilities["read_only_search"] {
		res.Status = "unreachable"
		if lastErr != nil {
			res.Summary = "无法连接集群执行只读采样"
		} else {
			res.Summary = fmt.Sprintf("索引采样返回状态码 %d", lastStatus)
		}
		return res
	}
	res.SampledCount = len(docs)
	if len(docs) == 0 {
		defaults := (config.LogSourceConfig{Engine: kind}).EffectiveFields()
		res.Status = "empty"
		res.Fields = &defaults
		res.Confidence = map[string]string{}
		res.Summary = "索引可读，但未采样到日志文档，已返回默认 ECS 字段映射"
		res.Recommendations = []string{"确认索引模式包含近期写入的日志，或在字段映射中手动指定字段名"}
		return res
	}

	fields, confidence, allKeys, services, preview := inferESFieldsFromDocs(docs)
	res.Fields = &fields
	res.Confidence = confidence
	res.DetectedLabels = allKeys
	res.DetectedServices = services
	res.PreviewRows = preview

	highCount := 0
	for _, c := range confidence {
		if c == "high" {
			highCount++
		}
	}
	res.Summary = fmt.Sprintf("已只读采样 %d 条日志文档，自动推断出 7 项字段映射（高置信度 %d 项，发现 %d 个候选字段）",
		len(docs), highCount, len(allKeys))
	if fields.TraceID == "" {
		res.Recommendations = append(res.Recommendations, "样本中未检测到 trace_id 字段，如需链路关联请在应用日志中注入 trace_id")
	}
	if fields.Service == "" {
		res.Recommendations = append(res.Recommendations, "未能高置信度识别服务名字段，请检查 service 映射")
	}
	return res
}

var (
	levelTokens = map[string]bool{
		"trace": true, "debug": true, "info": true, "information": true, "notice": true,
		"warn": true, "warning": true, "error": true, "err": true, "fatal": true, "critical": true, "panic": true, "severe": true,
	}
	envTokens = map[string]bool{
		"prod": true, "production": true, "prd": true, "staging": true, "stage": true, "stg": true,
		"dev": true, "development": true, "test": true, "qa": true, "uat": true, "pre": true, "canary": true,
	}
	isoTimeRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}`)
	hexTraceRe = regexp.MustCompile(`^[0-9a-fA-F]{16,32}$`)
)

func inferESFieldsFromDocs(docs []map[string]any) (config.LogFieldConfig, map[string]string, []string, []string, []map[string]any) {
	valuesByKey := map[string][]any{}
	preview := make([]map[string]any, 0, len(docs))
	for _, doc := range docs {
		flat := map[string]any{}
		flattenJSON("", doc, flat, 0)
		for k, v := range flat {
			valuesByKey[k] = append(valuesByKey[k], v)
		}
		preview = append(preview, flat)
	}
	allKeys := slices.Sorted(maps.Keys(valuesByKey))

	used := map[string]bool{}
	confidence := map[string]string{}
	pick := func(role string, scorer func(key string, vals []any) int) string {
		bestKey := ""
		bestScore := 0
		for _, k := range allKeys {
			if used[k] {
				continue
			}
			sc := scorer(k, valuesByKey[k])
			if sc > bestScore {
				bestScore = sc
				bestKey = k
			}
		}
		if bestKey == "" || bestScore < 20 {
			confidence[role] = "low"
			return ""
		}
		used[bestKey] = true
		switch {
		case bestScore >= 70:
			confidence[role] = "high"
		case bestScore >= 40:
			confidence[role] = "medium"
		default:
			confidence[role] = "low"
		}
		return bestKey
	}

	fields := config.LogFieldConfig{
		Timestamp:   pick("timestamp", scoreTimestampField),
		Level:       pick("level", scoreLevelField),
		TraceID:     pick("trace_id", scoreTraceIDField),
		Service:     pick("service", scoreServiceField),
		Environment: pick("environment", scoreEnvironmentField),
		Host:        pick("host", scoreHostField),
		Message:     pick("message", scoreMessageField),
	}

	// Keep recognized log fields in every sample before filling the remaining slots by name.
	priority := []string{fields.Timestamp, fields.Message, fields.Service, fields.Level, fields.TraceID, fields.Host, fields.Environment}
	previewKeys := append(priority, allKeys...)
	for i, flat := range preview {
		row := make(map[string]any, min(len(flat), 12))
		for _, k := range previewKeys {
			if v, ok := flat[k]; ok {
				row[k] = compactPreviewValue(v)
				if len(row) == 12 {
					break
				}
			}
		}
		preview[i] = row
	}

	var services []string
	if fields.Service != "" {
		seen := map[string]bool{}
		for _, v := range valuesByKey[fields.Service] {
			if s, ok := v.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" && !seen[s] {
					seen[s] = true
					services = append(services, s)
				}
			}
		}
		sort.Strings(services)
	}
	return fields, confidence, clipStrings(allKeys, maxDetectedListSize), services, preview
}

func flattenJSON(prefix string, src map[string]any, dst map[string]any, depth int) {
	if depth > 4 {
		return
	}
	// A literal dotted key takes precedence over the same path in a nested object.
	for _, k := range slices.Sorted(maps.Keys(src)) {
		v := src[k]
		full := k
		if prefix != "" {
			full = prefix + "." + k
		}
		switch typed := v.(type) {
		case map[string]any:
			flattenJSON(full, typed, dst, depth+1)
		case []any, nil:
		default:
			dst[full] = typed
		}
	}
}

func compactPreviewValue(v any) any {
	if s, ok := v.(string); ok {
		return textutil.ClipRunes(s, 140)
	}
	return v
}

func lowerBase(key string) string {
	k := strings.ToLower(key)
	if idx := strings.LastIndexByte(k, '.'); idx >= 0 {
		return k[idx+1:]
	}
	return k
}

func scoreTimestampField(key string, vals []any) int {
	k, base := strings.ToLower(key), lowerBase(key)
	score := 0
	switch k {
	case "@timestamp", "timestamp", "time", "ts", "datetime", "event.created":
		score += 70
	default:
		switch base {
		case "@timestamp", "timestamp", "ts", "time", "datetime", "created_at", "log_time", "event_time":
			score += 55
		default:
			if strings.Contains(k, "time") || strings.Contains(k, "date") {
				score += 25
			}
		}
	}
	tsHits := 0
	for _, v := range vals {
		switch x := v.(type) {
		case string:
			if isoTimeRe.MatchString(strings.TrimSpace(x)) {
				tsHits++
			}
		case float64:
			if x > 1_500_000_000 && x < 2_500_000_000_000 {
				tsHits++
			}
		}
	}
	if tsHits > 0 && tsHits == len(vals) {
		score += 30
	} else if tsHits > 0 {
		score += 15
	}
	return score
}

func scoreLevelField(key string, vals []any) int {
	k, base := strings.ToLower(key), lowerBase(key)
	score := 0
	switch k {
	case "log.level", "level", "severity", "severity_text", "lvl", "loglevel", "log_level":
		score += 65
	default:
		switch base {
		case "level", "lvl", "severity", "severity_text", "loglevel", "log_level":
			score += 55
		default:
			if strings.Contains(k, "level") || strings.Contains(k, "severity") {
				score += 25
			}
		}
	}
	hits := 0
	for _, v := range vals {
		if s, ok := v.(string); ok && levelTokens[strings.ToLower(strings.TrimSpace(s))] {
			hits++
		}
	}
	if hits > 0 && hits == len(vals) {
		score += 35
	} else if hits > 0 {
		score += 15
	}
	return score
}

func scoreTraceIDField(key string, vals []any) int {
	k, base := strings.ToLower(key), lowerBase(key)
	score := 0
	switch k {
	case "trace.id", "trace_id", "traceid", "x_trace_id", "x-trace-id", "dd.trace_id":
		score += 70
	default:
		if strings.Contains(base, "trace") && strings.Contains(base, "id") {
			score += 60
		} else if strings.Contains(k, "trace") && !strings.Contains(k, "stack") {
			score += 35
		}
	}
	hits := 0
	for _, v := range vals {
		if s, ok := v.(string); ok {
			s = strings.TrimSpace(s)
			if hexTraceRe.MatchString(s) || (len(s) >= 16 && len(s) <= 64 && !strings.Contains(s, " ")) {
				hits++
			}
		}
	}
	if hits > 0 && score > 0 {
		score += 25
	}
	return score
}

func scoreServiceField(key string, vals []any) int {
	k, base := strings.ToLower(key), lowerBase(key)
	score := 0
	switch k {
	case "service.name", "service", "service_name", "app", "app_name", "application", "kubernetes.container.name":
		score += 75
	default:
		switch base {
		case "service", "service_name", "app", "app_name", "application", "svc", "component":
			score += 60
		default:
			if strings.Contains(k, "service") || strings.Contains(k, "app") {
				score += 25
			}
		}
	}
	good := 0
	for _, v := range vals {
		if s, ok := v.(string); ok {
			s = strings.TrimSpace(s)
			if len(s) >= 2 && len(s) <= 64 && !strings.Contains(s, " ") {
				good++
			}
		}
	}
	if good > 0 && good == len(vals) && score > 0 {
		score += 20
	}
	return score
}

func scoreEnvironmentField(key string, vals []any) int {
	k, base := strings.ToLower(key), lowerBase(key)
	score := 0
	switch k {
	case "service.environment", "deployment.environment", "environment", "env", "deploy_env", "app_env":
		score += 70
	default:
		if base == "env" || base == "environment" || base == "stage" {
			score += 60
		} else if strings.Contains(k, "env") {
			score += 25
		}
	}
	hits := 0
	for _, v := range vals {
		if s, ok := v.(string); ok && envTokens[strings.ToLower(strings.TrimSpace(s))] {
			hits++
		}
	}
	if hits > 0 {
		score += 25
	}
	return score
}

func scoreHostField(key string, vals []any) int {
	k, base := strings.ToLower(key), lowerBase(key)
	score := 0
	switch k {
	case "host.name", "host.hostname", "hostname", "host", "node", "instance", "kubernetes.node.name":
		score += 70
	default:
		if base == "hostname" || base == "host" || base == "node" || base == "instance" || base == "server" {
			score += 55
		} else if strings.Contains(k, "host") || strings.Contains(k, "node") {
			score += 25
		}
	}
	good := 0
	for _, v := range vals {
		if s, ok := v.(string); ok && len(s) >= 2 && len(s) <= 128 && !strings.Contains(s, " ") {
			good++
		}
	}
	if good > 0 && score > 0 {
		score += 15
	}
	return score
}

func scoreMessageField(key string, vals []any) int {
	k, base := strings.ToLower(key), lowerBase(key)
	score := 0
	switch k {
	case "message", "msg", "log.message", "body", "log", "text":
		score += 70
	default:
		if base == "message" || base == "msg" || base == "body" || base == "content" || base == "log" {
			score += 55
		} else if strings.Contains(k, "msg") || strings.Contains(k, "message") {
			score += 30
		}
	}
	longCount := 0
	for _, v := range vals {
		if s, ok := v.(string); ok && len(strings.TrimSpace(s)) >= 10 {
			longCount++
		}
	}
	if longCount > 0 && longCount == len(vals) {
		score += 25
	}
	return score
}
