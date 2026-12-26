package datasources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"picus/internal/config"
)

const (
	maxESProbeBody = 1 << 20
	maxESIndices   = 32
)

// LogStoreProbeResult is the read-only probe answer for an Elasticsearch or OpenSearch source.
// Status is always one of "ok", "forbidden" or "unreachable".
type LogStoreProbeResult struct {
	Name              string            `json:"name"`
	Role              string            `json:"role"`
	Status            string            `json:"status"`
	Code              string            `json:"code"`
	Detail            string            `json:"detail"`
	Value             int64             `json:"value,omitempty"`
	Engine            string            `json:"engine,omitempty"`
	DetectedEngine    string            `json:"detected_engine,omitempty"`
	Version           string            `json:"version,omitempty"`
	ClusterName       string            `json:"cluster_name,omitempty"`
	Environment       string            `json:"environment,omitempty"`
	IndicesChecked    []string          `json:"indices_checked,omitempty"`
	IndicesAccessible []string          `json:"indices_accessible,omitempty"`
	IndicesErrors     map[string]string `json:"indices_errors,omitempty"`
}

func isLogStoreKind(kind string) bool {
	return kind == "elasticsearch" || kind == "opensearch"
}

func parseLogSourceExtra(kind string, raw json.RawMessage) config.LogSourceConfig {
	cfg := config.LogSourceConfig{Engine: kind}
	if len(raw) == 0 {
		return cfg
	}
	var parsed config.LogSourceConfig
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return cfg
	}
	if parsed.Engine == "" {
		parsed.Engine = kind
	}
	return parsed
}

func marshalLogSourceExtra(kind string, cfg *config.LogSourceConfig) ([]byte, error) {
	if !isLogStoreKind(kind) || cfg == nil {
		return []byte("{}"), nil
	}
	copyCfg := *cfg
	if copyCfg.Engine == "" {
		copyCfg.Engine = kind
	}
	return json.Marshal(copyCfg)
}

func cloneLogSource(cfg *config.LogSourceConfig, kind string) *config.LogSourceConfig {
	if !isLogStoreKind(kind) {
		return nil
	}
	out := config.LogSourceConfig{Engine: kind}
	if cfg != nil {
		out = *cfg
		if out.Engine == "" {
			out.Engine = kind
		}
		out.Indices = slices.Clone(cfg.Indices)
	}
	return &out
}

type esProbeHit struct {
	Source map[string]any `json:"_source"`
}

// A reverse proxy can return a 200 login page, and the cluster can return 200
// with a timeout or failed shards. None of those proves an empty readable index.
func parseESRead(body []byte) ([]esProbeHit, bool) {
	var result struct {
		TimedOut bool `json:"timed_out"`
		Shards   struct {
			Failed int `json:"failed"`
		} `json:"_shards"`
		Hits struct {
			Hits []esProbeHit `json:"hits"`
		} `json:"hits"`
	}
	if json.Unmarshal(body, &result) != nil || result.TimedOut || result.Shards.Failed > 0 || result.Hits.Hits == nil {
		return nil, false
	}
	return result.Hits.Hits, true
}

// probeLogStore performs a strictly read-only probe against Elasticsearch or OpenSearch:
//  1. Direct HTTP GET / to detect cluster engine, name, and version (no Kibana required).
//  2. Direct HTTP GET /{pattern}/_search?size=0&track_total_hits=false for each allowlisted index
//     pattern to verify read access without ever writing to customer indices.
func probeLogStore(ctx context.Context, client *http.Client, component config.Component, cfg config.LogSourceConfig) LogStoreProbeResult {
	res := LogStoreProbeResult{
		Name:        component.Name,
		Role:        component.Role,
		Engine:      cfg.Engine,
		Environment: cfg.Environment,
	}
	if component.URL == "" {
		res.Status, res.Code, res.Detail = "unreachable", "not_configured", "没有配置地址"
		return res
	}
	started := time.Now()
	body, statusCode, err := esProbeGet(ctx, client, component, "/")
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			res.Status, res.Code, res.Detail = "unreachable", "timeout", "连接超时"
		} else {
			res.Status, res.Code, res.Detail = "unreachable", "no_response", "无法连接集群"
		}
		return res
	}
	switch statusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		res.Status, res.Code, res.Value = "forbidden", "auth_failed", int64(statusCode)
		res.Detail = fmt.Sprintf("认证失败或权限不足（返回 %d）", statusCode)
		return res
	case http.StatusOK:
	default:
		res.Status, res.Code, res.Value = "unreachable", "bad_status", int64(statusCode)
		res.Detail = fmt.Sprintf("集群返回异常状态码 %d", statusCode)
		return res
	}

	var root struct {
		Name        string `json:"name"`
		ClusterName string `json:"cluster_name"`
		Tagline     string `json:"tagline"`
		Version     struct {
			Number       string `json:"number"`
			Distribution string `json:"distribution"`
		} `json:"version"`
	}
	if err := json.Unmarshal(body, &root); err != nil || root.Version.Number == "" {
		res.Status, res.Code, res.Detail = "unreachable", "bad_response", "返回的不是有效的 Elasticsearch/OpenSearch 集群信息"
		return res
	}
	res.ClusterName = root.ClusterName
	res.Version = root.Version.Number
	res.DetectedEngine = detectLogEngine(root.Version.Distribution, root.Tagline)
	if res.Engine == "" {
		res.Engine = res.DetectedEngine
	}

	if len(cfg.Indices) > 0 {
		res.IndicesChecked = slices.Clone(cfg.Indices)
		res.IndicesAccessible = make([]string, 0, len(cfg.Indices))
		forbiddenCount := 0
		for _, pattern := range cfg.Indices {
			idxPath := "/" + url.PathEscape(pattern) + "/_search?size=0&track_total_hits=false"
			data, code, idxErr := esProbeGet(ctx, client, component, idxPath)
			switch {
			case idxErr != nil:
				if res.IndicesErrors == nil {
					res.IndicesErrors = map[string]string{}
				}
				res.IndicesErrors[pattern] = "unreachable"
			case code == http.StatusUnauthorized || code == http.StatusForbidden:
				if res.IndicesErrors == nil {
					res.IndicesErrors = map[string]string{}
				}
				res.IndicesErrors[pattern] = "forbidden"
				forbiddenCount++
			case code == http.StatusNotFound:
				if res.IndicesErrors == nil {
					res.IndicesErrors = map[string]string{}
				}
				res.IndicesErrors[pattern] = "index_not_found"
			case code == http.StatusOK:
				if _, ok := parseESRead(data); ok {
					res.IndicesAccessible = append(res.IndicesAccessible, pattern)
					continue
				}
				if res.IndicesErrors == nil {
					res.IndicesErrors = map[string]string{}
				}
				res.IndicesErrors[pattern] = "bad_response"
			default:
				if res.IndicesErrors == nil {
					res.IndicesErrors = map[string]string{}
				}
				res.IndicesErrors[pattern] = fmt.Sprintf("status_%d", code)
			}
		}
		if len(res.IndicesErrors) > 0 {
			res.Value = max(time.Since(started).Milliseconds(), 1)
			if forbiddenCount > 0 {
				res.Status, res.Code = "forbidden", "index_forbidden"
				res.Detail = fmt.Sprintf("缺少部分索引的只读权限（%d/%d 可读）", len(res.IndicesAccessible), len(cfg.Indices))
			} else {
				res.Status, res.Code = "unreachable", "index_unavailable"
				res.Detail = fmt.Sprintf("部分允许的索引不可访问（%d/%d 可读）", len(res.IndicesAccessible), len(cfg.Indices))
			}
			return res
		}
	}

	res.Value = max(time.Since(started).Milliseconds(), 1)
	res.Status, res.Code = "ok", "ready"
	res.Detail = fmt.Sprintf("%s %s · 响应 %d 毫秒", res.DetectedEngine, res.Version, res.Value)
	return res
}

func detectLogEngine(distribution, tagline string) string {
	if strings.EqualFold(distribution, "opensearch") || strings.Contains(strings.ToLower(tagline), "opensearch") {
		return "opensearch"
	}
	return "elasticsearch"
}

func esProbeGet(ctx context.Context, client *http.Client, component config.Component, path string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(component.URL, "/")+path, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if component.AuthHeader != "" {
		req.Header.Set("Authorization", component.AuthHeader)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxESProbeBody))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}
