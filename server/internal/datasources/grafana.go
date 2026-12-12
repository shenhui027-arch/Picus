package datasources

import (
	"cmp"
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

// CatalogEntry is a Grafana data source Picus can query through the proxy.
type CatalogEntry struct {
	UID   string `json:"uid"`
	Name  string `json:"name"`
	Type  string `json:"type"` // Grafana's plugin id, e.g. "victoriametrics-metrics-datasource"
	Kind  string `json:"kind"` // "prometheus", "loki" or "tempo"
	OrgID int64  `json:"org_id"`
	url   string
}

// kindOfGrafanaType maps a Grafana plugin id to the Picus kind it speaks, "" for any other.
func kindOfGrafanaType(t string) string {
	switch t {
	case "prometheus", "victoriametrics-metrics-datasource":
		return "prometheus"
	case "loki", "tempo":
		return t
	default:
		return ""
	}
}

var (
	errGrafanaNotConfigured = errors.New("请先配置 Grafana 地址和服务账号令牌")
	errGrafanaAuth          = errors.New("Grafana 拒绝了令牌，或令牌没有读取数据源的权限")
	errGrafanaUnknownSource = errors.New("Grafana 里没有这个数据源，或它的类型不对")
	errGrafanaUnreachable   = errors.New("连接 Grafana 异常")
)

// catalog lists supported data sources through the saved Grafana connection, sorted by kind then name.
func (s *Service) catalog(ctx context.Context, rows map[string]saved) ([]CatalogEntry, error) {
	grafana := sourceNamed(s.build(rows), "Grafana")
	if grafana.URL == "" || grafana.AuthHeader == "" {
		return nil, errGrafanaNotConfigured
	}
	return s.fetchCatalog(ctx, grafana)
}

func (s *Service) fetchCatalog(ctx context.Context, grafana config.Component) ([]CatalogEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, grafana.URL+"/api/datasources", nil)
	if err != nil {
		return nil, fmt.Errorf("%w：地址不合法", errGrafanaUnreachable)
	}
	if grafana.AuthHeader != "" {
		req.Header.Set("Authorization", grafana.AuthHeader)
	}
	resp, err := s.probeClient.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w：请求超时", errGrafanaUnreachable)
		}
		return nil, fmt.Errorf("%w：请求失败，未收到 HTTP 响应", errGrafanaUnreachable)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errGrafanaAuth
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("%w：返回 %d", errGrafanaUnreachable, resp.StatusCode)
	}

	const maxCatalogBody = 4 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBody+1))
	if err != nil {
		return nil, fmt.Errorf("%w：读取目录失败", errGrafanaUnreachable)
	}
	if len(body) > maxCatalogBody {
		return nil, fmt.Errorf("%w：目录超过 4 MiB", errGrafanaUnreachable)
	}
	var entries []struct {
		UID   string `json:"uid"`
		Name  string `json:"name"`
		Type  string `json:"type"`
		OrgID int64  `json:"orgId"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal(body, &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("%w：无法解析数据源目录", errGrafanaUnreachable)
	}
	items := make([]CatalogEntry, 0, len(entries))
	for _, entry := range entries {
		if kind := kindOfGrafanaType(entry.Type); kind != "" {
			items = append(items, CatalogEntry{UID: entry.UID, Name: entry.Name, Type: entry.Type, Kind: kind, OrgID: entry.OrgID, url: entry.URL})
		}
	}
	slices.SortStableFunc(items, func(a, b CatalogEntry) int {
		if byKind := strings.Compare(a.Kind, b.Kind); byKind != 0 {
			return byKind
		}
		return strings.Compare(a.Name, b.Name)
	})
	return items, nil
}

type prometheusExploreCache struct {
	components *[]config.Component
	until      time.Time
	ref        *config.ExploreRef
}

// PrometheusExplore returns the browser URL and the Grafana reference for the current Prometheus.
// An automatic match is display metadata only. Explicit settings still control queries.
func (s *Service) PrometheusExplore(ctx context.Context) (string, *config.ExploreRef) {
	current := s.current.Load()
	grafana := sourceNamed(*current, "Grafana")
	prom := sourceNamed(*current, "Prometheus")
	if grafana.PublicURL == "" || prom.Explore != nil {
		return grafana.PublicURL, prom.Explore
	}
	target := comparableDatasourceURL(prom.URL)
	if target == "" || ctx.Err() != nil {
		return grafana.PublicURL, nil
	}
	grafana.URL = strings.TrimRight(cmp.Or(grafana.URL, grafana.PublicURL), "/")

	s.exploreMu.Lock()
	defer s.exploreMu.Unlock()
	if ctx.Err() != nil || current != s.current.Load() {
		return grafana.PublicURL, nil
	}
	if cached := s.explore; cached.components == current && time.Now().Before(cached.until) {
		return grafana.PublicURL, cached.ref
	}
	entries, _ := s.fetchCatalog(ctx, grafana)
	if current != s.current.Load() {
		return grafana.PublicURL, nil
	}
	var ref *config.ExploreRef
	for _, entry := range entries {
		if entry.Kind != "prometheus" || entry.UID == "" || entry.OrgID <= 0 || comparableDatasourceURL(entry.url) != target {
			continue
		}
		if ref != nil {
			// Several Grafana data sources share this endpoint, so none is a unique match.
			ref = nil
			break
		}
		ref = &config.ExploreRef{UID: entry.UID, Type: entry.Type, OrgID: entry.OrgID}
	}
	if ctx.Err() == nil {
		s.explore = prometheusExploreCache{components: current, until: time.Now().Add(time.Minute), ref: ref}
	}
	return grafana.PublicURL, ref
}

func comparableDatasourceURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" && !(u.Scheme == "http" && port == "80") && !(u.Scheme == "https" && port == "443") {
		host += ":" + port
	}
	address := u.Scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/")
	if u.RawQuery != "" || u.ForceQuery {
		address += "?" + u.RawQuery
	}
	return address
}

// viaGrafana points c at the Grafana data source uid through Grafana's proxy. Without a Grafana
// token the source is not configured: it is never queried anonymously.
func viaGrafana(c, grafana config.Component, uid string) config.Component {
	c.URL = ""
	if grafana.URL != "" && grafana.AuthHeader != "" {
		c.URL = grafana.URL + "/api/datasources/proxy/uid/" + url.PathEscape(uid)
	}
	c.AuthHeader = grafana.AuthHeader
	return c
}
