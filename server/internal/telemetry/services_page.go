package telemetry

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
	"golang.org/x/sync/singleflight"

	"picus/internal/config"
)

const (
	serviceSnapshotTTL     = 20 * time.Second
	serviceSnapshotLimit   = 4
	defaultServicePageSize = 25
	maxServicePageSize     = 100
	statusTrafficUnknown   = "trafficUnknown"
)

type servicePage struct {
	enabled, includeNames bool
	page, size            int
	search, namespace     string
	statuses              map[string]bool
	sort                  string
	desc                  bool
}

func parseServicePage(query url.Values) (servicePage, error) {
	p := servicePage{
		enabled:      query.Has("page") || query.Has("page_size"),
		includeNames: query.Get("include_names") == "1",
		page:         1, size: defaultServicePageSize, sort: "status", desc: true,
	}
	if !p.enabled {
		return p, nil
	}
	if query.Has("page") {
		n, err := strconv.Atoi(query.Get("page"))
		if err != nil || n <= 0 {
			return servicePage{}, badRequest("telemetry.invalid_page", "page 需要是正整数")
		}
		p.page = n
	}
	if query.Has("page_size") {
		n, err := strconv.Atoi(query.Get("page_size"))
		if err != nil || n <= 0 || n > maxServicePageSize {
			return servicePage{}, badRequest("telemetry.invalid_page_size", "page_size 需要是 1 到 100 的整数")
		}
		p.size = n
	}
	switch sort := query.Get("sort"); sort {
	case "":
	case "status", "name", "rps", "error_rate", "p99_seconds", "instances":
		p.sort = sort
	default:
		return servicePage{}, badRequest("telemetry.invalid_sort", "不支持的服务排序字段")
	}
	switch query.Get("order") {
	case "", "desc":
	case "asc":
		p.desc = false
	default:
		return servicePage{}, badRequest("telemetry.invalid_order", "order 需要是 asc 或 desc")
	}
	p.search = strings.ToLower(strings.TrimSpace(query.Get("q")))
	p.namespace = query.Get("namespace")
	if raw := query.Get("status"); raw != "" {
		p.statuses = map[string]bool{}
		for _, status := range strings.Split(raw, ",") {
			switch status = strings.TrimSpace(status); status {
			case "abnormal":
				p.statuses[statusDown], p.statuses[statusDegraded] = true, true
			case statusDown, statusDegraded, statusUnknown, statusOK, statusIdle, statusTrafficUnknown:
				p.statuses[status] = true
			default:
				return servicePage{}, badRequest("telemetry.invalid_service_status", "不支持的服务状态筛选")
			}
		}
	}
	return p, nil
}

type servicePageStats struct {
	Count          int      `json:"count"`
	RPS            *float64 `json:"rps"`
	ErrorRate      *float64 `json:"error_rate"`
	Busiest        string   `json:"busiest"`
	Worst          string   `json:"worst"`
	WorstErrorRate *float64 `json:"worst_error_rate"`
	Slowest        string   `json:"slowest"`
	P99Seconds     *float64 `json:"p99_seconds"`
}

func (p servicePage) apply(body map[string]any, items []serviceItem) []serviceItem {
	visible := make([]*serviceItem, 0, len(items))
	counts := map[string]int{statusDown: 0, statusDegraded: 0, statusUnknown: 0, statusOK: 0, statusIdle: 0, statusTrafficUnknown: 0}
	var stats servicePageStats
	var totalRPS, failures, maxRPS float64
	var hasRPS, errorRateMissing bool

	for i := range items {
		item := &items[i]
		if p.namespace != "" && item.Namespace != p.namespace {
			continue
		}
		if p.search != "" && !strings.Contains(strings.ToLower(item.Name), p.search) &&
			!strings.Contains(strings.ToLower(item.Namespace), p.search) &&
			!strings.Contains(strings.ToLower(item.Environment), p.search) {
			continue
		}
		status := item.Status
		if IsTrafficUnknown(item.ReasonCode) {
			status = statusTrafficUnknown
		}
		stats.Count++
		counts[status]++
		if item.RPS != nil {
			hasRPS = true
			totalRPS += *item.RPS
			if *item.RPS > 0 {
				errorRateMissing = errorRateMissing || item.ErrorRate == nil
				if item.ErrorRate != nil {
					failures += *item.RPS * *item.ErrorRate
				}
			}
			if *item.RPS > maxRPS {
				maxRPS, stats.Busiest = *item.RPS, item.Name
			}
		}
		if serviceSortValue(item.ErrorRate) > max(0, serviceSortValue(stats.WorstErrorRate)) {
			stats.Worst, stats.WorstErrorRate = item.Name, item.ErrorRate
		}
		if serviceSortValue(item.P99Seconds) > max(0, serviceSortValue(stats.P99Seconds)) {
			stats.Slowest, stats.P99Seconds = item.Name, item.P99Seconds
		}
		if len(p.statuses) == 0 || p.statuses[status] {
			visible = append(visible, item)
		}
	}
	if hasRPS {
		stats.RPS = finiteMetric(totalRPS)
	}
	if totalRPS > 0 && !errorRateMissing {
		stats.ErrorRate = finiteMetric(failures / totalRPS)
	}

	slices.SortFunc(visible, p.compare)
	total := len(visible)
	page := min(p.page, max(1, (total+p.size-1)/p.size))
	offset := (page - 1) * p.size
	current := visible[offset:min(offset+p.size, total)]
	pageItems := make([]serviceItem, len(current))
	for i, item := range current {
		pageItems[i] = *item
	}
	body["items"] = pageItems
	body["total"] = total
	body["page"] = page
	body["page_size"] = p.size
	body["service_count"] = len(items)
	body["namespaces"] = serviceLabels(items, func(item serviceItem) string { return item.Namespace })
	body["status_counts"] = counts
	body["stats"] = stats
	return pageItems
}

func (p servicePage) compare(a, b *serviceItem) int {
	var diff int
	switch p.sort {
	case "name":
		diff = cmp.Compare(a.Name, b.Name)
	case "rps":
		diff = cmp.Compare(serviceSortValue(a.RPS), serviceSortValue(b.RPS))
	case "error_rate":
		diff = cmp.Compare(serviceSortValue(a.ErrorRate), serviceSortValue(b.ErrorRate))
	case "p99_seconds":
		diff = cmp.Compare(serviceSortValue(a.P99Seconds), serviceSortValue(b.P99Seconds))
	case "instances":
		diff = cmp.Compare(serviceSortValue(a.Instances), serviceSortValue(b.Instances))
	default:
		// Smaller ranks in the legacy list mean a more severe status.
		diff = cmp.Compare(statusRank(b.Status), statusRank(a.Status))
	}
	if diff != 0 {
		if p.desc {
			return -diff
		}
		return diff
	}
	return cmp.Or(
		cmp.Compare(serviceSortValue(b.RPS), serviceSortValue(a.RPS)),
		cmp.Compare(a.Name, b.Name),
		cmp.Compare(a.Namespace, b.Namespace),
		cmp.Compare(a.Environment, b.Environment),
	)
}

func serviceSortValue[T int | float64](value *T) T {
	if value == nil {
		return -1
	}
	return *value
}

// IsTrafficUnknown reports whether an idle service reason indicates missing
// traffic samples rather than confirmed zero requests.
func IsTrafficUnknown(reasonCode string) bool {
	return reasonCode == "no_recent_samples" || reasonCode == "no_inbound_requests"
}

func serviceLabels(items []serviceItem, label func(serviceItem) string) []string {
	unique := make(map[string]struct{})
	for _, item := range items {
		if value := label(item); value != "" {
			unique[value] = struct{}{}
		}
	}
	labels := slices.AppendSeq(make([]string, 0, len(unique)), maps.Keys(unique))
	slices.Sort(labels)
	return labels
}

type serviceSnapshot struct {
	items      []serviceItem
	components []componentItem
	warnings   []cause
	trace      traceMetricSet
	trends     serviceTrendCache
}

type serviceSnapshotEntry struct {
	key     string
	expires time.Time
	value   *serviceSnapshot
}

// Only a load (possibly shared by concurrent readers) has these timings.
// A cache hit must never report the cost of building a previous snapshot.
type serviceLoadTiming struct {
	fetch, probe, discovery, historyEdges, historyMiddle, logs, assemble time.Duration
}

type serviceRead struct {
	snapshot *serviceSnapshot
	timing   *serviceLoadTiming
}

// Cached verdicts are immutable. Sorting and attaching trends only touch response copies.
type serviceSnapshotCache struct {
	mu      sync.Mutex
	entries []serviceSnapshotEntry
	pinned  []serviceSnapshotEntry
	flight  singleflight.Group
}

// A deliberate freeze includes trends for every page. Keep its lifetime and eviction
// separate from the short live cache so other users' live refreshes cannot displace it.
func serviceScope(base, loki config.Component, tr timeRange, directory *dialectCatalog) string {
	sources := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q", base.URL, base.AuthHeader, loki.URL, loki.AuthHeader))
	return fmt.Sprintf("%p/%s/%s/%x/", directory, tr.start.UTC().Format(time.RFC3339Nano), tr.end.UTC().Format(time.RFC3339Nano), sources)
}

func (m *Module) pinScope(base config.Component, tr timeRange, userID int64) string {
	return serviceScope(base, m.source(lokiSource.name), tr, activeDialects.Load()) + strconv.FormatInt(userID, 10) + "/"
}

func (c *serviceSnapshotCache) pin(scope string, value *serviceSnapshot) string {
	token := rand.Text()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pinned) == serviceSnapshotLimit {
		c.pinned = slices.Delete(c.pinned, 0, 1)
	}
	c.pinned = append(c.pinned, serviceSnapshotEntry{scope + token, time.Now().Add(5 * time.Minute), value})
	return token
}

func (c *serviceSnapshotCache) pinnedSnapshot(scope, token string) *serviceSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.pinned {
		if entry.key == scope+token && time.Now().Before(entry.expires) {
			return entry.value
		}
	}
	return nil
}

func (c *serviceSnapshotCache) read(key string) *serviceSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.entries = slices.DeleteFunc(c.entries, func(entry serviceSnapshotEntry) bool {
		return !now.Before(entry.expires)
	})
	for _, entry := range c.entries {
		if entry.key == key {
			return entry.value
		}
	}
	return nil
}

func (c *serviceSnapshotCache) save(key string, value *serviceSnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == serviceSnapshotLimit {
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	c.entries = append(c.entries, serviceSnapshotEntry{key, time.Now().Add(serviceSnapshotTTL), value})
}

func (m *Module) loadServiceSnapshot(ctx context.Context, prom v1.API, base config.Component, tr timeRange, fullTrends bool) (serviceRead, *fetched, error) {
	start := time.Now()
	data, err := m.fetchServices(ctx, prom, base, tr, fullTrends)
	if err != nil {
		return serviceRead{}, nil, err
	}
	data.timing.fetch = time.Since(start)
	start = time.Now()
	items, components, warnings := m.assembleServices(data)
	data.timing.assemble = time.Since(start)
	snapshot := &serviceSnapshot{items: items, components: components, warnings: warnings, trace: traceMetricSet{data.trace, data.alt}}
	return serviceRead{snapshot, &data.timing}, data, nil
}

func (m *Module) cachedServiceSnapshot(ctx context.Context, prom v1.API, base config.Component, tr timeRange, fullTrends bool) (serviceRead, error) {
	cache := m.serviceSnapshots
	if cache == nil {
		value, _, err := m.loadServiceSnapshot(ctx, prom, base, tr, fullTrends)
		return value, err
	}
	loki := m.source(lokiSource.name)
	directory := activeDialects.Load()
	key := serviceScope(base, loki, tr, directory) + strconv.FormatBool(fullTrends)
	if value := cache.read(key); value != nil {
		return serviceRead{snapshot: value}, nil
	}
	result := cache.flight.DoChan(key, func() (any, error) {
		if value := cache.read(key); value != nil {
			return serviceRead{snapshot: value}, nil
		}
		// A page change may cancel one client while other requests need the same results.
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.timeout)
		defer cancel()
		module := *m
		module.source = func(name string) config.Component {
			if name == lokiSource.name {
				return loki
			}
			return m.source(name)
		}
		value, data, err := module.loadServiceSnapshot(loadCtx, prom, base, tr, fullTrends)
		if err != nil {
			return nil, err
		}
		lokiComplete := loki.URL == "" || (data.lokiErr == nil && data.demoErr == nil && data.streamsErr == nil)
		socketsComplete := m.sockets == nil || data.socketsErr == nil
		if lokiComplete && socketsComplete && data.traceProbeErr == nil && data.historyErr == nil &&
			!data.errorRateUnavailable && !data.slowRatesUnavailable && !data.trendUnavailable &&
			loadCtx.Err() == nil && directory == activeDialects.Load() {
			cache.save(key, value.snapshot)
		}
		return value, nil
	})
	select {
	case got := <-result:
		if got.Err != nil {
			return serviceRead{}, got.Err
		}
		return got.Val.(serviceRead), nil
	case <-ctx.Done():
		return serviceRead{}, ctx.Err()
	}
}
