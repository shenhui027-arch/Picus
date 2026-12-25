package datasources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"picus/internal/config"
	"picus/internal/textutil"
)

// inspectLoki probes Loki labels, service values, and up to 5 recent lines strictly read-only.
func (s *Service) inspectLoki(ctx context.Context, comp config.Component) InspectResult {
	res := InspectResult{
		Kind:         "loki",
		Status:       "ok",
		Capabilities: map[string]bool{"labels_api": false, "query_range": false},
		Confidence:   map[string]string{},
	}
	body, code, err := s.inspectGet(ctx, comp, "/loki/api/v1/labels")
	if err != nil {
		res.Status = "unreachable"
		res.Summary = "无法连接 Loki 服务"
		return res
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		res.Status = "forbidden"
		res.Summary = fmt.Sprintf("Loki 认证失败或权限不足（HTTP %d）", code)
		return res
	}
	if code != http.StatusOK {
		res.Status = "unreachable"
		res.Summary = fmt.Sprintf("Loki /loki/api/v1/labels 返回状态码 %d", code)
		return res
	}
	var lblResp struct {
		Status string   `json:"status"`
		Data   []string `json:"data"`
	}
	if json.Unmarshal(body, &lblResp) != nil || lblResp.Status != "success" {
		res.Status = "unreachable"
		res.Summary = "Loki 返回了无法解析的标签列表"
		return res
	}
	res.Capabilities["labels_api"] = true
	labels := slices.Clone(lblResp.Data)
	sort.Strings(labels)
	res.DetectedLabels = clipStrings(labels, maxDetectedListSize)

	fields := config.LogFieldConfig{
		Service:     pickFirstLabel(labels, []string{"service_name", "service", "app", "container", "job"}),
		Level:       pickFirstLabel(labels, []string{"detected_level", "level", "severity", "severity_text", "lvl"}),
		Environment: pickFirstLabel(labels, []string{"deployment_environment", "environment", "env"}),
		Host:        pickFirstLabel(labels, []string{"host", "hostname", "node", "instance"}),
		TraceID:     pickFirstLabel(labels, []string{"trace_id", "traceID", "traceId"}),
	}
	for role, val := range map[string]string{
		"service": fields.Service, "level": fields.Level, "environment": fields.Environment,
		"host": fields.Host, "trace_id": fields.TraceID,
	} {
		if val != "" {
			res.Confidence[role] = "high"
		}
	}
	res.Fields = &fields

	if fields.Service != "" {
		if vBody, vCode, vErr := s.inspectGet(ctx, comp, "/loki/api/v1/label/"+url.PathEscape(fields.Service)+"/values"); vErr == nil && vCode == http.StatusOK {
			var vals struct {
				Status string   `json:"status"`
				Data   []string `json:"data"`
			}
			if json.Unmarshal(vBody, &vals) == nil && vals.Status == "success" {
				sort.Strings(vals.Data)
				res.DetectedServices = clipStrings(vals.Data, maxDetectedListSize)
			}
		}
		end := time.Now().UnixNano()
		start := time.Now().Add(-time.Hour).UnixNano()
		q := url.Values{
			"query": {fmt.Sprintf(`{%s=~".+"}`, fields.Service)},
			"limit": {"5"},
			"start": {strconv.FormatInt(start, 10)},
			"end":   {strconv.FormatInt(end, 10)},
		}
		if qBody, qCode, qErr := s.inspectGet(ctx, comp, "/loki/api/v1/query_range?"+q.Encode()); qErr == nil && qCode == http.StatusOK {
			var qr struct {
				Status string `json:"status"`
				Data   struct {
					Result []struct {
						Stream map[string]string `json:"stream"`
						Values [][]string        `json:"values"`
					} `json:"result"`
				} `json:"data"`
			}
			if json.Unmarshal(qBody, &qr) == nil && qr.Status == "success" {
				res.Capabilities["query_range"] = true
				jsonHits, logfmtHits := 0, 0
				for _, stream := range qr.Data.Result {
					for _, pair := range stream.Values {
						if len(pair) < 2 || len(res.PreviewRows) >= maxSampledDocs {
							continue
						}
						line := strings.TrimSpace(pair[1])
						if strings.HasPrefix(line, "{") && json.Valid([]byte(line)) {
							jsonHits++
						} else if strings.Contains(line, "=") && !strings.HasPrefix(line, "{") {
							logfmtHits++
						}
						res.PreviewRows = append(res.PreviewRows, map[string]any{
							"service": stream.Stream[fields.Service],
							"level":   stream.Stream[fields.Level],
							"line":    textutil.ClipRunes(line, 180),
						})
					}
				}
				res.SampledCount = len(res.PreviewRows)
				if jsonHits > 0 {
					res.Capabilities["json_logs"] = true
				} else if logfmtHits > 0 {
					res.Capabilities["logfmt_logs"] = true
				}
			}
		}
	}

	res.Summary = fmt.Sprintf("Loki 可读：发现 %d 个标签、%d 个服务（服务标签：%s）",
		len(labels), len(res.DetectedServices), fallbackStr(fields.Service, "未识别"))
	if fields.Level == "" {
		res.Recommendations = append(res.Recommendations, "未发现显式 level 标签，查询时建议使用 JSON/logfmt 解析或正则过滤错误级别")
	}
	return res
}

// inspectTempo probes Tempo v2/v1 search tags and service.name tag values strictly read-only.
func (s *Service) inspectTempo(ctx context.Context, comp config.Component) InspectResult {
	res := InspectResult{
		Kind:         "tempo",
		Status:       "ok",
		Capabilities: map[string]bool{"v2_search": false, "traceql": false, "service_tags": false},
	}
	body, code, err := s.inspectGet(ctx, comp, "/api/v2/search/tags")
	if err != nil {
		res.Status = "unreachable"
		res.Summary = "无法连接 Tempo 服务"
		return res
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		res.Status = "forbidden"
		res.Summary = fmt.Sprintf("Tempo 认证失败或权限不足（HTTP %d）", code)
		return res
	}
	var tags []string
	if code == http.StatusOK {
		res.Capabilities["v2_search"] = true
		res.Capabilities["traceql"] = true
		var v2 struct {
			Scopes []struct {
				Name string   `json:"name"`
				Tags []string `json:"tags"`
			} `json:"scopes"`
		}
		if json.Unmarshal(body, &v2) == nil {
			for _, sc := range v2.Scopes {
				for _, t := range sc.Tags {
					if sc.Name != "" && sc.Name != "intrinsic" {
						tags = append(tags, sc.Name+"."+t)
					} else {
						tags = append(tags, t)
					}
				}
			}
		}
	} else {
		b1, c1, e1 := s.inspectGet(ctx, comp, "/api/search/tags")
		if e1 != nil || c1 != http.StatusOK {
			res.Status = "unreachable"
			res.Summary = fmt.Sprintf("Tempo 标签接口不可用（HTTP %d）", code)
			return res
		}
		var v1 struct {
			TagNames []string `json:"tagNames"`
		}
		if json.Unmarshal(b1, &v1) == nil {
			tags = v1.TagNames
		}
	}
	sort.Strings(tags)
	res.DetectedLabels = clipStrings(tags, maxDetectedListSize)

	for _, tagPath := range []string{"/api/v2/search/tag/resource.service.name/values", "/api/search/tag/service.name/values"} {
		vBody, vCode, vErr := s.inspectGet(ctx, comp, tagPath)
		if vErr != nil || vCode != http.StatusOK {
			continue
		}
		var v1Vals struct {
			TagValues []string `json:"tagValues"`
		}
		if json.Unmarshal(vBody, &v1Vals) == nil && len(v1Vals.TagValues) > 0 {
			sort.Strings(v1Vals.TagValues)
			res.DetectedServices = clipStrings(v1Vals.TagValues, maxDetectedListSize)
			res.Capabilities["service_tags"] = true
			break
		}
		var v2Vals struct {
			TagValues []struct {
				Value string `json:"value"`
			} `json:"tagValues"`
		}
		if json.Unmarshal(vBody, &v2Vals) == nil && len(v2Vals.TagValues) > 0 {
			svcs := make([]string, 0, len(v2Vals.TagValues))
			for _, tv := range v2Vals.TagValues {
				if tv.Value != "" {
					svcs = append(svcs, tv.Value)
				}
			}
			sort.Strings(svcs)
			res.DetectedServices = clipStrings(svcs, maxDetectedListSize)
			res.Capabilities["service_tags"] = true
			break
		}
	}
	res.Summary = fmt.Sprintf("Tempo 可读：发现 %d 个链路标签、%d 个服务", len(tags), len(res.DetectedServices))
	if len(res.DetectedServices) == 0 {
		res.Recommendations = append(res.Recommendations, "暂未发现近期上报的调用链服务，请检查 OTel Collector 链路导出配置")
	}
	return res
}

// inspectPrometheus probes Prometheus buildinfo, metric families, labels, and active services/jobs.
func (s *Service) inspectPrometheus(ctx context.Context, comp config.Component) InspectResult {
	res := InspectResult{
		Kind:         "prometheus",
		Status:       "ok",
		Capabilities: map[string]bool{"buildinfo": false, "mimir_ruler": false},
	}
	if bBody, bCode, bErr := s.inspectGet(ctx, comp, "/api/v1/status/buildinfo"); bErr == nil {
		if bCode == http.StatusUnauthorized || bCode == http.StatusForbidden {
			res.Status = "forbidden"
			res.Summary = fmt.Sprintf("Prometheus 认证失败或权限不足（HTTP %d）", bCode)
			return res
		}
		if bCode == http.StatusOK {
			res.Capabilities["buildinfo"] = true
			var bi struct {
				Data struct {
					Version     string `json:"version"`
					Application string `json:"application"`
				} `json:"data"`
			}
			if json.Unmarshal(bBody, &bi) == nil {
				res.Version = bi.Data.Version
				if strings.Contains(strings.ToLower(bi.Data.Application), "mimir") {
					res.Capabilities["mimir_ruler"] = true
				}
			}
		}
	}

	mBody, mCode, mErr := s.inspectGet(ctx, comp, "/api/v1/label/__name__/values")
	if mErr != nil {
		res.Status = "unreachable"
		res.Summary = "无法连接 Prometheus 服务"
		return res
	}
	if mCode == http.StatusUnauthorized || mCode == http.StatusForbidden {
		res.Status = "forbidden"
		res.Summary = fmt.Sprintf("Prometheus 认证失败或权限不足（HTTP %d）", mCode)
		return res
	}
	if mCode != http.StatusOK {
		res.Status = "unreachable"
		res.Summary = fmt.Sprintf("Prometheus 指标目录接口返回状态码 %d", mCode)
		return res
	}
	var mResp struct {
		Status string   `json:"status"`
		Data   []string `json:"data"`
	}
	if json.Unmarshal(mBody, &mResp) != nil || mResp.Status != "success" {
		res.Status = "unreachable"
		res.Summary = "Prometheus 返回了无法解析的指标列表"
		return res
	}

	hasNode, hasCadvisor, hasSpan, hasKube := false, false, false, false
	for _, name := range mResp.Data {
		switch {
		case strings.HasPrefix(name, "node_"):
			hasNode = true
		case strings.HasPrefix(name, "container_"):
			hasCadvisor = true
		case strings.HasPrefix(name, "traces_spanmetrics_") || strings.HasPrefix(name, "calls_total") || strings.HasPrefix(name, "duration_milliseconds"):
			hasSpan = true
		case strings.HasPrefix(name, "kube_"):
			hasKube = true
		}
	}
	res.Capabilities["node_exporter"] = hasNode
	res.Capabilities["cadvisor"] = hasCadvisor
	res.Capabilities["spanmetrics"] = hasSpan
	res.Capabilities["kube_state_metrics"] = hasKube
	sort.Strings(mResp.Data)
	res.DetectedMetrics = clipStrings(mResp.Data, maxDetectedMetrics)

	if lBody, lCode, lErr := s.inspectGet(ctx, comp, "/api/v1/labels"); lErr == nil && lCode == http.StatusOK {
		var lResp struct {
			Data []string `json:"data"`
		}
		if json.Unmarshal(lBody, &lResp) == nil {
			sort.Strings(lResp.Data)
			res.DetectedLabels = clipStrings(lResp.Data, maxDetectedListSize)
		}
	}
	for _, svcLbl := range []string{"service", "service_name", "job"} {
		if sBody, sCode, sErr := s.inspectGet(ctx, comp, "/api/v1/label/"+svcLbl+"/values"); sErr == nil && sCode == http.StatusOK {
			var sResp struct {
				Data []string `json:"data"`
			}
			if json.Unmarshal(sBody, &sResp) == nil && len(sResp.Data) > 0 {
				sort.Strings(sResp.Data)
				res.DetectedServices = clipStrings(sResp.Data, maxDetectedListSize)
				break
			}
		}
	}
	if hasSpan {
		res.Recommendations = append(res.Recommendations, "已检测到 spanmetrics 指标，推荐开启服务延迟/错误率异常基线规则")
	}
	if hasNode {
		res.Recommendations = append(res.Recommendations, "已检测到 node_exporter 主机指标，推荐开启主机负载与内存泄漏增长率规则（growth + shadow）")
	}
	if hasCadvisor {
		res.Recommendations = append(res.Recommendations, "已检测到 cAdvisor 容器指标，推荐开启容器内存持续增长检测规则")
	}
	res.Summary = fmt.Sprintf("Prometheus 可读：共发现 %d 个指标、%d 个活跃服务/任务", len(mResp.Data), len(res.DetectedServices))
	return res
}

// inspectAlertmanager probes Alertmanager status, receivers, Picus webhook integration, active alerts & silences.
func (s *Service) inspectAlertmanager(ctx context.Context, comp config.Component) InspectResult {
	res := InspectResult{
		Kind:         "alertmanager",
		Status:       "ok",
		Capabilities: map[string]bool{"status_api": false, "picus_webhook": false},
	}
	body, code, err := s.inspectGet(ctx, comp, "/api/v2/status")
	if err != nil {
		res.Status = "unreachable"
		res.Summary = "无法连接 Alertmanager 服务"
		return res
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		res.Status = "forbidden"
		res.Summary = fmt.Sprintf("Alertmanager 认证失败或权限不足（HTTP %d）", code)
		return res
	}
	if code != http.StatusOK {
		res.Status = "unreachable"
		res.Summary = fmt.Sprintf("Alertmanager /api/v2/status 返回状态码 %d", code)
		return res
	}
	res.Capabilities["status_api"] = true
	var statusResp struct {
		VersionInfo struct {
			Version string `json:"version"`
		} `json:"versionInfo"`
		Config struct {
			Original string `json:"original"`
		} `json:"config"`
	}
	if json.Unmarshal(body, &statusResp) == nil {
		res.Version = statusResp.VersionInfo.Version
		if statusResp.Config.Original != "" {
			var cfg struct {
				Receivers []struct {
					Name           string `yaml:"name"`
					WebhookConfigs []struct {
						URL string `yaml:"url"`
					} `yaml:"webhook_configs"`
				} `yaml:"receivers"`
			}
			if yaml.Unmarshal([]byte(statusResp.Config.Original), &cfg) == nil {
				for _, rec := range cfg.Receivers {
					if rec.Name != "" {
						res.DetectedReceivers = append(res.DetectedReceivers, rec.Name)
					}
					if strings.Contains(strings.ToLower(rec.Name), "picus") {
						res.Capabilities["picus_webhook"] = true
					}
					for _, wh := range rec.WebhookConfigs {
						if strings.Contains(strings.ToLower(wh.URL), "picus") || strings.Contains(wh.URL, "/api/v1/alerts/webhook") {
							res.Capabilities["picus_webhook"] = true
						}
					}
				}
				sort.Strings(res.DetectedReceivers)
			}
		}
	}

	activeAlerts, activeSilences := 0, 0
	if aBody, aCode, aErr := s.inspectGet(ctx, comp, "/api/v2/alerts"); aErr == nil && aCode == http.StatusOK {
		var alerts []map[string]any
		if json.Unmarshal(aBody, &alerts) == nil {
			activeAlerts = len(alerts)
		}
	}
	if sBody, sCode, sErr := s.inspectGet(ctx, comp, "/api/v2/silences"); sErr == nil && sCode == http.StatusOK {
		var silences []struct {
			Status struct {
				State string `json:"state"`
			} `json:"status"`
		}
		if json.Unmarshal(sBody, &silences) == nil {
			for _, sil := range silences {
				if sil.Status.State == "active" {
					activeSilences++
				}
			}
		}
	}
	res.Summary = fmt.Sprintf("Alertmanager 可读：发现 %d 个接收器、%d 条活跃告警、%d 条生效静默",
		len(res.DetectedReceivers), activeAlerts, activeSilences)
	if !res.Capabilities["picus_webhook"] {
		res.Recommendations = append(res.Recommendations, "未检测到 Picus Webhook 接收器，请在路由中配置指向 Picus 的 webhook 以便自动接入告警与影子隔离")
	}
	return res
}

// inspectGrafana reuses fetchCatalog to report discoverable Prometheus/Loki/Tempo datasources.
func (s *Service) inspectGrafana(ctx context.Context, comp config.Component) InspectResult {
	res := InspectResult{
		Kind:         "grafana",
		Status:       "ok",
		Capabilities: map[string]bool{"catalog_api": false, "has_prometheus": false, "has_loki": false, "has_tempo": false},
	}
	entries, err := s.fetchCatalog(ctx, comp)
	if err != nil {
		if errors.Is(err, errGrafanaAuth) {
			res.Status = "forbidden"
		} else {
			res.Status = "unreachable"
		}
		res.Summary = err.Error()
		return res
	}
	res.Capabilities["catalog_api"] = true
	for _, e := range entries {
		res.DetectedServices = append(res.DetectedServices, fmt.Sprintf("%s (%s)", e.Name, e.Kind))
		res.PreviewRows = append(res.PreviewRows, map[string]any{
			"uid":    e.UID,
			"name":   e.Name,
			"kind":   e.Kind,
			"type":   e.Type,
			"org_id": e.OrgID,
		})
		res.Capabilities["has_"+e.Kind] = true
	}
	res.SampledCount = len(entries)
	res.Summary = fmt.Sprintf("Grafana 可读：发现 %d 个可一键代理接入的数据源（Prometheus/Loki/Tempo）", len(entries))
	if len(entries) > 0 {
		res.Recommendations = append(res.Recommendations, "可直接在数据源页面选择已发现的 Grafana UID 一键绑定 Prometheus、Loki 或 Tempo")
	}
	return res
}

func pickFirstLabel(available []string, candidates []string) string {
	set := make(map[string]bool, len(available))
	for _, a := range available {
		set[a] = true
	}
	for _, c := range candidates {
		if set[c] {
			return c
		}
	}
	return ""
}

func clipStrings(in []string, maxLen int) []string {
	if len(in) > maxLen {
		return in[:maxLen]
	}
	return in
}

func fallbackStr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}
