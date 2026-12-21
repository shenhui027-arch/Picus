package kube

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/httpapi"
)

// Error codes of this file (httpapi.WriteErrorCode / WriteErrorParams):
//
//	kube.not_found          404  没有这个集群
//	kube.invalid_id         400  集群编号不对
//	kube.invalid_query      400  查询参数不对              (limit, offset, tail, kind, namespace, ...)
//	kube.object_not_found   404  集群里没有这个对象
//	kube.unavailable        502  集群暂时读不到            params: {"reason": <Reason.Code>, ...Reason.Params}
//	kube.log_unavailable    409  读不到这个容器的日志      params: {"detail": the API's message}
//
// A *Reason from a list becomes kube.unavailable with WriteErrorParams; the console words the
// reason. Anything else goes to httpapi.Fail.
//
// Every list route takes: namespace (optional, one namespace), q (optional, case-insensitive
// substring of the name), limit (1..maxPageSize, default defaultPageSize), offset (>= 0), and
// answers a Page: {"items", "total" (after filtering), "truncated", "fetched_at"}. Sorting is fixed
// per resource and said below. Each handler works under viewTimeout.
//
// A namespace, given as a query or a path parameter, must be one of the cluster's (cached)
// namespace list; anything else is kube.invalid_query {"param": "namespace"} and never reaches the
// API server. When the namespace list cannot be read, the route answers kube.unavailable.
//
// The views are open to viewers; the pod log (podLogs) is registered for operators and above.

const maxDetailEvents = 30

var allKinds = []string{KindDeployment, KindStatefulSet, KindDaemonSet, KindJob, KindCronJob}

var kindResource = map[string]string{
	KindDeployment:  resDeployments,
	KindStatefulSet: resStatefulSets,
	KindDaemonSet:   resDaemonSets,
	KindJob:         resJobs,
	KindCronJob:     resCronJobs,
}

// normalizeKind returns the workload kind that s spells, ignoring case.
func normalizeKind(s string) (string, bool) {
	for _, k := range allKinds {
		if strings.EqualFold(k, s) {
			return k, true
		}
	}
	return "", false
}

// client resolves {id} to the cluster's client; on failure it has written the error.
func (m *Module) client(w http.ResponseWriter, r *http.Request) (*clusterClient, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "kube.invalid_id", "集群编号不对")
		return nil, false
	}
	row, err := m.store.get(r.Context(), id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "kube.not_found", "没有这个集群")
		return nil, false
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return nil, false
	}
	c, err := m.clients.of(row)
	if err != nil {
		m.recordHealth(r.Context(), row, probeTime(), TestResult{Reason: reasonOf(err, "")}, false)
		m.unavailable(w, r, err)
		return nil, false
	}
	return c, true
}

// begin starts a view request: the context carries viewTimeout and the cluster's client is
// resolved. cancel is always safe to call; when ok is false the error has been written.
func (m *Module) begin(w http.ResponseWriter, r *http.Request) (ctx context.Context, cancel context.CancelFunc, c *clusterClient, ok bool) {
	ctx, cancel = context.WithTimeout(r.Context(), viewTimeout)
	c, ok = m.client(w, r.WithContext(ctx))
	if !ok {
		cancel()
	}
	return ctx, cancel, c, ok
}

// beginIn is begin for a request scoped to namespace ("" is every namespace): it also checks that
// the namespace is one of the cluster's, so a made-up name never turns into a list request.
func (m *Module) beginIn(w http.ResponseWriter, r *http.Request, namespace string) (ctx context.Context, cancel context.CancelFunc, c *clusterClient, ok bool) {
	ctx, cancel, c, ok = m.begin(w, r)
	if !ok || namespace == "" {
		return ctx, cancel, c, ok
	}
	l, err := m.listNamespaces(ctx, c)
	if err != nil {
		m.unavailable(w, r, err)
		cancel()
		return ctx, cancel, nil, false
	}
	// Past maxObjects the list is incomplete and cannot rule a name out.
	if l.truncated {
		return ctx, cancel, c, true
	}
	for _, n := range l.items {
		if n.Name == namespace {
			return ctx, cancel, c, true
		}
	}
	badQuery(w, "namespace")
	cancel()
	return ctx, cancel, nil, false
}

// unavailable writes err: a *Reason as kube.unavailable (502), anything else through httpapi.Fail.
func (m *Module) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	var reason *Reason
	if !errors.As(err, &reason) {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	writeUnavailable(w, reason)
}

func writeUnavailable(w http.ResponseWriter, reason *Reason) {
	params := map[string]any{"reason": reason.Code}
	for k, v := range reason.Params {
		params[k] = v
	}
	httpapi.WriteErrorParams(w, http.StatusBadGateway, "kube.unavailable", "集群暂时读不到", params)
}

func badQuery(w http.ResponseWriter, param string) {
	httpapi.WriteErrorParams(w, http.StatusBadRequest, "kube.invalid_query", "查询参数不对："+param, map[string]any{"param": param})
}

func notFound(w http.ResponseWriter) {
	httpapi.WriteErrorCode(w, http.StatusNotFound, "kube.object_not_found", "集群里没有这个对象")
}

// pageParams reads namespace, q, limit and offset; on failure it has written kube.invalid_query.
type pageParams struct {
	namespace string
	q         string // lower case
	limit     int
	offset    int
}

func readPage(w http.ResponseWriter, r *http.Request) (pageParams, bool) {
	query := r.URL.Query()
	p := pageParams{
		namespace: strings.TrimSpace(query.Get("namespace")),
		q:         strings.ToLower(strings.TrimSpace(query.Get("q"))),
		limit:     defaultPageSize,
	}
	if v := query.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageSize {
			badQuery(w, "limit")
			return p, false
		}
		p.limit = n
	}
	if v := query.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			badQuery(w, "offset")
			return p, false
		}
		p.offset = n
	}
	return p, true
}

// matches reports whether name contains the query.
func (p pageParams) matches(name string) bool {
	return p.q == "" || strings.Contains(strings.ToLower(name), p.q)
}

// paginate cuts items[offset:offset+limit] into a Page (Items is never nil). at is when the oldest
// list behind the answer was read.
func paginate[T any](items []T, p pageParams, truncated bool, at time.Time) Page[T] {
	total := len(items)
	start := min(p.offset, total)
	end := min(start+p.limit, total)
	return Page[T]{Items: append(make([]T, 0, end-start), items[start:end]...), Total: total, Truncated: truncated, FetchedAt: at}
}

// older returns the earlier of two read times, ignoring a zero one.
func older(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

// result is one list started by fetch.
type result[T any] struct {
	l   listing[T]
	err error
}

// fetch runs f in g and keeps both its outcome and its error, so the group never fails fast.
func fetch[T any](g *errgroup.Group, f func() (listing[T], error)) *result[T] {
	res := &result[T]{}
	g.Go(func() error {
		res.l, res.err = f()
		return nil
	})
	return res
}

// podData is the pod list of a scope with what is needed to resolve ownership; each part has its
// own error because pods are still shown when replicasets or jobs cannot be listed.
type podData struct {
	pods    listing[podItem]
	podsErr error
	rs      listing[ownerItem]
	rsErr   error
	jobs    listing[workloadItem]
	jobsErr error
}

func (m *Module) loadPods(ctx context.Context, c *clusterClient, namespace string) podData {
	var g errgroup.Group
	pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, c, namespace) })
	rs := fetch(&g, func() (listing[ownerItem], error) { return m.listReplicaSets(ctx, c, namespace) })
	jobs := fetch(&g, func() (listing[workloadItem], error) { return m.listJobs(ctx, c, namespace) })
	_ = g.Wait()
	return podData{pods: pods.l, podsErr: pods.err, rs: rs.l, rsErr: rs.err, jobs: jobs.l, jobsErr: jobs.err}
}

func (d podData) owners() owners { return ownersOf(d.rs.items, d.jobs.items) }

// restartIndex answers how many restarts the pods of a workload have, or nil when that cannot be
// known: the pods were not listed, or the replicasets (for a Deployment) or jobs (for a CronJob)
// that link them to their workload were not.
type restartIndex struct {
	resolved    map[string]*podStats
	direct      map[string]*podStats // by direct owner, for a Job that a CronJob owns
	deployments bool
	cronJobs    bool
}

func (d podData) index() restartIndex {
	if d.podsErr != nil {
		return restartIndex{}
	}
	resolved, _ := statsByOwner(d.pods.items, d.owners())
	direct, _ := statsByOwner(d.pods.items, owners{})
	return restartIndex{resolved: resolved, direct: direct, deployments: d.rsErr == nil, cronJobs: d.jobsErr == nil}
}

func (x restartIndex) of(kind, namespace, name string) *int32 {
	if x.resolved == nil {
		return nil
	}
	stats := x.resolved
	switch kind {
	case KindDeployment:
		if !x.deployments {
			return nil
		}
	case KindCronJob:
		if !x.cronJobs {
			return nil
		}
	case KindJob:
		stats = x.direct
	}
	var n int32
	if s := stats[workloadKey(kind, namespace, name)]; s != nil {
		n = s.restarts
	}
	return &n
}

func podViews(pods []podItem, o owners) []Pod {
	out := make([]Pod, 0, len(pods))
	for i := range pods {
		out = append(out, pods[i].withOwner(o))
	}
	return out
}

func healthRank(h string) int {
	switch h {
	case "error":
		return 0
	case "warn":
		return 1
	case "ok":
		return 2
	}
	return 3
}

// sortPods orders error, warn, ok, done; within a bucket by restarts descending, then namespace and name.
func sortPods(pods []Pod) {
	sort.SliceStable(pods, func(i, j int) bool {
		a, b := &pods[i], &pods[j]
		if ra, rb := healthRank(a.Health), healthRank(b.Health); ra != rb {
			return ra < rb
		}
		if a.Restarts != b.Restarts {
			return a.Restarts > b.Restarts
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
}

func statusRank(s string) int {
	switch s {
	case "failed":
		return 0
	case "down":
		return 1
	case "degraded":
		return 2
	}
	return 3
}

// sortWorkloads puts failed, down and degraded first, then orders by namespace and name.
func sortWorkloads(items []Workload) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := &items[i], &items[j]
		if ra, rb := statusRank(a.Status), statusRank(b.Status); ra != rb {
			return ra < rb
		}
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Kind < b.Kind
	})
}

// listKind lists the workloads of one kind as cached items.
func (m *Module) listKind(ctx context.Context, c *clusterClient, kind, namespace string) (listing[workloadItem], error) {
	switch kind {
	case KindDeployment:
		return m.listDeployments(ctx, c, namespace)
	case KindStatefulSet:
		return m.listStatefulSets(ctx, c, namespace)
	case KindDaemonSet:
		return m.listDaemonSets(ctx, c, namespace)
	case KindJob:
		return m.listJobs(ctx, c, namespace)
	case KindCronJob:
		return m.listCronJobs(ctx, c, namespace)
	}
	return listing[workloadItem]{}, &Reason{Code: "failed", Params: map[string]any{"detail": "unknown kind " + kind}}
}
