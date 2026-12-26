package alertrules

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

const (
	defaultDiscoverLimit = 30
	maxDiscoverLimit     = 100
	promQueryTimeout     = 15 * time.Second
	maxPromResponseBytes = 8 << 20
	maxSeriesSampled     = 40
	maxLabelValuesSample = 8
)

// DiscoverMetricsRequest asks live Prometheus for real metric names and sample labels.
type DiscoverMetricsRequest struct {
	Query         string `json:"query"`
	Limit         int    `json:"limit"`
	IncludeLabels bool   `json:"include_labels"`
}

// DiscoveredMetric describes one metric actually present in Prometheus.
type DiscoveredMetric struct {
	Name        string              `json:"name"`
	Help        string              `json:"help,omitempty"`
	Type        string              `json:"type,omitempty"`
	SeriesCount int                 `json:"series_count"`
	Labels      map[string][]string `json:"labels"`
}

// DiscoverMetricsResponse is the answer of POST /api/v1/alert-rules/discover-metrics.
type DiscoverMetricsResponse struct {
	Metrics             []DiscoveredMetric `json:"metrics"`
	PrometheusAvailable bool               `json:"prometheus_available"`
	TotalMatched        int                `json:"total_matched"`
}

func (s *Service) discoverMetricsHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	var req DiscoverMetricsRequest
	if !httpapi.ReadJSON(w, r, &req) {
		return
	}
	res, err := s.DiscoverMetrics(r.Context(), req)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

// DiscoverMetrics queries Prometheus for real metric names, optional metadata, and sample label keys/values.
// When Prometheus is not configured or unreachable, it returns an empty list with prometheus_available: false
// rather than fabricating metrics.
func (s *Service) DiscoverMetrics(ctx context.Context, req DiscoverMetricsRequest) (DiscoverMetricsResponse, error) {
	out := DiscoverMetricsResponse{Metrics: []DiscoveredMetric{}}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultDiscoverLimit
	}
	if limit > maxDiscoverLimit {
		limit = maxDiscoverLimit
	}
	source := s.prometheusSource()
	if strings.TrimSpace(source.URL) == "" {
		return out, nil
	}

	qCtx, cancel := context.WithTimeout(ctx, promQueryTimeout)
	defer cancel()

	now := time.Now()
	params := url.Values{
		"start": {strconv.FormatInt(now.Add(-6*time.Hour).Unix(), 10)},
		"end":   {strconv.FormatInt(now.Unix(), 10)},
	}
	var namesResp struct {
		Status string   `json:"status"`
		Data   []string `json:"data"`
	}
	if err := s.promGetJSON(qCtx, source, "/api/v1/label/__name__/values", params, &namesResp); err != nil || namesResp.Status != "success" {
		return out, nil
	}
	out.PrometheusAvailable = true

	// Best-effort metadata lookup for metric help & type.
	meta := s.fetchPromMetadata(qCtx, source)

	matched := rankMetrics(namesResp.Data, req.Query, meta)
	out.TotalMatched = len(matched)
	if len(matched) > limit {
		matched = matched[:limit]
	}

	out.Metrics = make([]DiscoveredMetric, 0, len(matched))
	for i, name := range matched {
		item := DiscoveredMetric{
			Name:   name,
			Labels: map[string][]string{},
		}
		if m, ok := meta[name]; ok {
			item.Help = m.Help
			item.Type = m.Type
		}
		if req.IncludeLabels && i < 20 {
			count, lbls := s.fetchMetricSeriesSample(qCtx, source, name, now)
			item.SeriesCount = count
			item.Labels = lbls
		}
		out.Metrics = append(out.Metrics, item)
	}
	return out, nil
}

type promMetaEntry struct {
	Type string `json:"type"`
	Help string `json:"help"`
}

func (s *Service) fetchPromMetadata(ctx context.Context, source config.Component) map[string]promMetaEntry {
	var resp struct {
		Status string                     `json:"status"`
		Data   map[string][]promMetaEntry `json:"data"`
	}
	if err := s.promGetJSON(ctx, source, "/api/v1/metadata", nil, &resp); err != nil || resp.Status != "success" {
		return nil
	}
	out := make(map[string]promMetaEntry, len(resp.Data))
	for name, list := range resp.Data {
		if len(list) > 0 {
			out[name] = list[0]
		}
	}
	return out
}

func (s *Service) fetchMetricSeriesSample(ctx context.Context, source config.Component, metric string, now time.Time) (int, map[string][]string) {
	params := url.Values{
		"match[]": {fmt.Sprintf("{__name__=%q}", metric)},
		"start":   {strconv.FormatInt(now.Add(-time.Hour).Unix(), 10)},
		"end":     {strconv.FormatInt(now.Unix(), 10)},
		"limit":   {strconv.Itoa(maxSeriesSampled)},
	}
	var resp struct {
		Status string              `json:"status"`
		Data   []map[string]string `json:"data"`
	}
	if err := s.promGetJSON(ctx, source, "/api/v1/series", params, &resp); err != nil || resp.Status != "success" {
		return 0, map[string][]string{}
	}
	labelSets := map[string]map[string]struct{}{}
	for _, series := range resp.Data {
		for k, v := range series {
			if k == "__name__" || strings.HasPrefix(k, "__") {
				continue
			}
			if labelSets[k] == nil {
				labelSets[k] = map[string]struct{}{}
			}
			if len(labelSets[k]) < maxLabelValuesSample {
				labelSets[k][v] = struct{}{}
			}
		}
	}
	labels := make(map[string][]string, len(labelSets))
	for k, set := range labelSets {
		vals := make([]string, 0, len(set))
		for v := range set {
			vals = append(vals, v)
		}
		sort.Strings(vals)
		labels[k] = vals
	}
	return len(resp.Data), labels
}

func (s *Service) promGetJSON(ctx context.Context, source config.Component, path string, params url.Values, out any) error {
	base, err := url.Parse(strings.TrimRight(source.URL, "/"))
	if err != nil {
		return err
	}
	endpoint := base.JoinPath(strings.TrimPrefix(path, "/"))
	if len(params) > 0 {
		endpoint.RawQuery = params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if source.AuthHeader != "" {
		req.Header.Set("Authorization", source.AuthHeader)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("prometheus %s returned status %d", path, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPromResponseBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxPromResponseBytes {
		return fmt.Errorf("prometheus %s response exceeded limit", path)
	}
	return json.Unmarshal(body, out)
}

// keywordHints maps common Chinese/English ops concepts to Prometheus metric tokens for better discovery.
var keywordHints = map[string][]string{
	"内存":   {"memory", "mem", "rss", "heap", "oom", "working_set"},
	"泄漏":   {"memory", "mem", "rss", "heap", "fd", "open_fds", "goroutines", "connections"},
	"增长":   {"memory", "bytes", "rss", "heap", "fd", "connections", "queue", "lag"},
	"延迟":   {"latency", "duration", "seconds", "bucket", "p99", "p95"},
	"耗时":   {"duration", "latency", "seconds", "bucket"},
	"错误":   {"error", "errors", "5xx", "status", "failed", "failure", "http_requests"},
	"错误率":  {"error", "errors", "http_requests", "calls", "status"},
	"cpu":  {"cpu", "load", "throttl"},
	"磁盘":   {"disk", "filesystem", "fs", "io", "avail", "size"},
	"连接":   {"conn", "connections", "sockets", "pool", "active"},
	"队列":   {"queue", "lag", "backlog", "pending", "depth"},
	"积压":   {"lag", "queue", "backlog", "pending"},
	"句柄":   {"fd", "fds", "filefd", "open_fds"},
	"协程":   {"goroutines", "go_goroutines"},
	"gc":   {"gc", "pause", "go_gc"},
	"网络":   {"network", "net", "transmit", "receive", "tcp", "drop"},
	"pod":  {"kube_pod", "container", "pod"},
	"容器":   {"container", "cadvisor", "kube_pod"},
	"数据库":  {"pg_", "mysql", "redis", "mongo", "db", "sql", "connections"},
	"http": {"http", "request", "duration", "status"},
}

func extractMetricTokens(query string) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var tokens []string
	seen := map[string]bool{}
	add := func(t string) {
		t = strings.TrimSpace(t)
		if len(t) < 2 || seen[t] {
			return
		}
		seen[t] = true
		tokens = append(tokens, t)
	}
	for zh, hints := range keywordHints {
		if strings.Contains(q, zh) {
			for _, h := range hints {
				add(h)
			}
		}
	}
	fields := strings.FieldsFunc(q, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == ':')
	})
	for _, f := range fields {
		if isASCIIWord(f) {
			add(f)
			for _, sub := range strings.Split(f, "_") {
				if len(sub) >= 2 {
					add(sub)
				}
			}
		}
	}
	return tokens
}

func isASCIIWord(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

func rankMetrics(all []string, query string, meta map[string]promMetaEntry) []string {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		out := slices.Clone(all)
		sort.Strings(out)
		return out
	}
	tokens := extractMetricTokens(q)
	type scored struct {
		name  string
		score int
	}
	var hits []scored
	for _, name := range all {
		lower := strings.ToLower(name)
		helpLower := ""
		if m, ok := meta[name]; ok {
			helpLower = strings.ToLower(m.Help)
		}
		score := 0
		if lower == q {
			score += 100
		} else if strings.Contains(lower, q) {
			score += 40
		}
		for _, tok := range tokens {
			if strings.Contains(lower, tok) {
				score += 10
				if strings.HasPrefix(lower, tok) {
					score += 4
				}
			} else if helpLower != "" && strings.Contains(helpLower, tok) {
				score += 3
			}
		}
		if score > 0 {
			hits = append(hits, scored{name: name, score: score})
		}
	}
	// If nothing matched narrow tokens (e.g. generic Chinese prompt), return top sorted metrics so LLM still sees real names.
	if len(hits) == 0 {
		out := slices.Clone(all)
		sort.Strings(out)
		return out
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].name < hits[j].name
	})
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.name
	}
	return out
}
