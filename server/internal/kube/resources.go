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
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// Error codes of this file (httpapi.WriteErrorCode / WriteErrorParams):
//
//	kube.not_found          404  没有这个集群
//	kube.invalid_id         400  集群编号不对
//	kube.invalid_query      400  查询参数不对              (limit, offset, tail, kind, ...)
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
	pods    listing[corev1.Pod]
	podsErr error
	rs      listing[appsv1.ReplicaSet]
	rsErr   error
	jobs    listing[batchv1.Job]
	jobsErr error
}

func (m *Module) loadPods(ctx context.Context, c *clusterClient, namespace string) podData {
	var g errgroup.Group
	pods := fetch(&g, func() (listing[corev1.Pod], error) { return m.listPods(ctx, c, namespace) })
	rs := fetch(&g, func() (listing[appsv1.ReplicaSet], error) { return m.listReplicaSets(ctx, c, namespace) })
	jobs := fetch(&g, func() (listing[batchv1.Job], error) { return m.listJobs(ctx, c, namespace) })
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

func podViews(pods []corev1.Pod, o owners) []Pod {
	out := make([]Pod, 0, len(pods))
	for i := range pods {
		out = append(out, podView(&pods[i], o))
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

// listKind lists the workloads of one kind as views, without restarts.
func (m *Module) listKind(ctx context.Context, c *clusterClient, kind, namespace string) (items []Workload, truncated bool, at time.Time, err error) {
	switch kind {
	case KindDeployment:
		l, err := m.listDeployments(ctx, c, namespace)
		if err != nil {
			return nil, false, time.Time{}, err
		}
		for i := range l.items {
			items = append(items, deploymentView(&l.items[i], nil))
		}
		return items, l.truncated, l.at, nil
	case KindStatefulSet:
		l, err := m.listStatefulSets(ctx, c, namespace)
		if err != nil {
			return nil, false, time.Time{}, err
		}
		for i := range l.items {
			items = append(items, statefulSetView(&l.items[i], nil))
		}
		return items, l.truncated, l.at, nil
	case KindDaemonSet:
		l, err := m.listDaemonSets(ctx, c, namespace)
		if err != nil {
			return nil, false, time.Time{}, err
		}
		for i := range l.items {
			items = append(items, daemonSetView(&l.items[i], nil))
		}
		return items, l.truncated, l.at, nil
	case KindJob:
		l, err := m.listJobs(ctx, c, namespace)
		if err != nil {
			return nil, false, time.Time{}, err
		}
		for i := range l.items {
			items = append(items, jobView(&l.items[i], nil))
		}
		return items, l.truncated, l.at, nil
	case KindCronJob:
		l, err := m.listCronJobs(ctx, c, namespace)
		if err != nil {
			return nil, false, time.Time{}, err
		}
		for i := range l.items {
			items = append(items, cronJobView(&l.items[i]))
		}
		return items, l.truncated, l.at, nil
	}
	return nil, false, time.Time{}, &Reason{Code: "failed", Params: map[string]any{"detail": "unknown kind " + kind}}
}

// overview: GET .../overview -> Overview. It lists nodes, namespaces, pods, the five workload
// kinds, replicasets (for ownership) and events side by side (errgroup, not failing fast). A
// resource that cannot be listed leaves its section nil and is named in Missing; when the very
// first failure is a connection problem (any Reason but "forbidden") for every resource, the route
// answers kube.unavailable instead of an empty overview. Version comes from the cluster's last test.
func (m *Module) overview(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()

	var g errgroup.Group
	nodes := fetch(&g, func() (listing[corev1.Node], error) { return m.listNodes(ctx, c) })
	namespaces := fetch(&g, func() (listing[corev1.Namespace], error) { return m.listNamespaces(ctx, c) })
	pods := fetch(&g, func() (listing[corev1.Pod], error) { return m.listPods(ctx, c, "") })
	rs := fetch(&g, func() (listing[appsv1.ReplicaSet], error) { return m.listReplicaSets(ctx, c, "") })
	jobs := fetch(&g, func() (listing[batchv1.Job], error) { return m.listJobs(ctx, c, "") })
	events := fetch(&g, func() (listing[corev1.Event], error) { return m.listEvents(ctx, c, "") })
	kinds := make([]*result[Workload], len(allKinds))
	for i, kind := range allKinds {
		kinds[i] = fetch(&g, func() (listing[Workload], error) {
			items, truncated, at, err := m.listKind(ctx, c, kind, "")
			return listing[Workload]{items: items, truncated: truncated, at: at}, err
		})
	}
	_ = g.Wait()

	// Every resource failed: say why instead of answering an empty overview.
	failed := []error{nodes.err, namespaces.err, pods.err, rs.err, jobs.err, events.err}
	for _, k := range kinds {
		failed = append(failed, k.err)
	}
	var first *Reason
	all := true
	for _, err := range failed {
		if err == nil {
			all = false
			break
		}
		if reason := reasonOf(err, ""); first == nil && reason.Code != "forbidden" {
			first = reason
		}
	}
	if all && first != nil {
		writeUnavailable(w, first)
		return
	}

	ov := Overview{Version: c.row.Version, Workloads: map[string]*Tally{}, Missing: map[string]Reason{},
		Unhealthy: []Workload{}, Restarting: []Pod{}, Warnings: []Event{}}
	var oldest time.Time
	miss := func(resource string, err error) { ov.Missing[resource] = *reasonOf(err, resource) }

	if nodes.err != nil {
		miss(resNodes, nodes.err)
	} else {
		oldest = older(oldest, nodes.l.at)
		tally := &Tally{}
		cpu, memory := 0.0, int64(0)
		for i := range nodes.l.items {
			n := &nodes.l.items[i]
			tally.Total++
			if nodeView(n).Status == "ready" {
				tally.Healthy++
			}
			q := n.Status.Capacity[corev1.ResourceCPU]
			cpu += q.AsApproximateFloat64()
			mem := n.Status.Capacity[corev1.ResourceMemory]
			memory += mem.Value()
		}
		ov.Nodes, ov.CPUCores, ov.MemoryBytes = tally, &cpu, &memory
	}
	if namespaces.err != nil {
		miss(resNamespaces, namespaces.err)
	} else {
		oldest = older(oldest, namespaces.l.at)
		n := len(namespaces.l.items)
		ov.Namespaces = &n
	}

	d := podData{pods: pods.l, podsErr: pods.err, rs: rs.l, rsErr: rs.err, jobs: jobs.l, jobsErr: jobs.err}
	if rs.err != nil {
		miss(resReplicaSets, rs.err)
	}
	if pods.err != nil {
		miss(resPods, pods.err)
	} else {
		oldest = older(oldest, pods.l.at)
		views := podViews(pods.l.items, d.owners())
		tally := &PodTally{Total: len(views)}
		for i := range pods.l.items {
			switch pods.l.items[i].Status.Phase {
			case corev1.PodRunning:
				tally.Running++
			case corev1.PodPending:
				tally.Pending++
			case corev1.PodFailed:
				tally.Failed++
			case corev1.PodSucceeded:
				tally.Succeeded++
			}
		}
		restarting := []Pod{}
		for _, p := range views {
			if p.Health == "error" || p.Health == "warn" {
				tally.Unhealthy++
			}
			if p.Restarts > 0 || p.Health == "error" {
				restarting = append(restarting, p)
			}
		}
		sort.SliceStable(restarting, func(i, j int) bool {
			a, b := &restarting[i], &restarting[j]
			if a.Restarts != b.Restarts {
				return a.Restarts > b.Restarts
			}
			if ra, rb := healthRank(a.Health), healthRank(b.Health); ra != rb {
				return ra < rb
			}
			if a.Namespace != b.Namespace {
				return a.Namespace < b.Namespace
			}
			return a.Name < b.Name
		})
		ov.Pods = tally
		ov.Restarting = restarting[:min(len(restarting), 10)]
	}

	idx := d.index()
	unhealthy := []Workload{}
	for i, kind := range allKinds {
		k := kinds[i]
		if k.err != nil {
			miss(kindResource[kind], k.err)
			continue
		}
		oldest = older(oldest, k.l.at)
		tally := &Tally{Total: len(k.l.items)}
		for j := range k.l.items {
			wl := &k.l.items[j]
			wl.Restarts = idx.of(wl.Kind, wl.Namespace, wl.Name)
			if unhealthyStatus(wl.Status) {
				unhealthy = append(unhealthy, *wl)
			} else {
				tally.Healthy++
			}
		}
		ov.Workloads[kind] = tally
	}
	sortWorkloads(unhealthy)
	ov.Unhealthy = unhealthy[:min(len(unhealthy), 10)]

	if events.err != nil {
		miss(resEvents, events.err)
	} else {
		oldest = older(oldest, events.l.at)
		cutoff := time.Now().Add(-time.Hour)
		warnings := []Event{}
		recent := 0
		for i := range events.l.items {
			if events.l.items[i].Type != corev1.EventTypeWarning {
				continue
			}
			e := eventView(&events.l.items[i])
			warnings = append(warnings, e)
			if e.LastSeen != nil && e.LastSeen.After(cutoff) {
				recent++
			}
		}
		sortEvents(warnings)
		ov.Warnings = warnings[:min(len(warnings), 10)]
		ov.WarningCount = &recent
	}

	if oldest.IsZero() {
		oldest = time.Now()
	}
	ov.FetchedAt = oldest
	httpapi.WriteJSON(w, http.StatusOK, ov)
}

// namespaces: GET .../namespaces -> Page[Namespace], by name. (No namespace filter.)
func (m *Module) namespaces(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	l, err := m.listNamespaces(ctx, c)
	if err != nil {
		m.unavailable(w, r, err)
		return
	}
	items := []Namespace{}
	for i := range l.items {
		if v := namespaceView(&l.items[i]); p.matches(v.Name) {
			items = append(items, v)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	httpapi.WriteJSON(w, http.StatusOK, paginate(items, p, l.truncated, l.at))
}

// podCountsByNode counts the pods that still occupy a slot (not succeeded or failed) per node.
func podCountsByNode(pods []corev1.Pod) map[string]int {
	counts := map[string]int{}
	for i := range pods {
		p := &pods[i]
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		counts[p.Spec.NodeName]++
	}
	return counts
}

// nodes: GET .../nodes -> Page[Node], not-ready first, then by name. PodCount comes from the pod
// list; when pods cannot be listed it stays nil and the nodes are still returned.
func (m *Module) nodes(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	var g errgroup.Group
	nodes := fetch(&g, func() (listing[corev1.Node], error) { return m.listNodes(ctx, c) })
	pods := fetch(&g, func() (listing[corev1.Pod], error) { return m.listPods(ctx, c, "") })
	_ = g.Wait()
	if nodes.err != nil {
		m.unavailable(w, r, nodes.err)
		return
	}
	var counts map[string]int
	at := nodes.l.at
	if pods.err == nil {
		counts = podCountsByNode(pods.l.items)
		at = older(at, pods.l.at)
	}
	items := []Node{}
	for i := range nodes.l.items {
		v := nodeView(&nodes.l.items[i])
		if !p.matches(v.Name) {
			continue
		}
		if counts != nil {
			n := counts[v.Name]
			v.PodCount = &n
		}
		items = append(items, v)
	}
	rank := func(s string) int {
		switch s {
		case "not_ready":
			return 0
		case "unknown":
			return 1
		}
		return 2
	}
	sort.SliceStable(items, func(i, j int) bool {
		if a, b := rank(items[i].Status), rank(items[j].Status); a != b {
			return a < b
		}
		return items[i].Name < items[j].Name
	})
	httpapi.WriteJSON(w, http.StatusOK, paginate(items, p, nodes.l.truncated, at))
}

// node: GET .../nodes/{name} -> NodeDetail: the node, its conditions, taints and labels, the pods
// on it (by name) and the events about it (at most 30).
func (m *Module) node(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	name := r.PathValue("name")
	var g errgroup.Group
	nodes := fetch(&g, func() (listing[corev1.Node], error) { return m.listNodes(ctx, c) })
	events := fetch(&g, func() (listing[corev1.Event], error) { return m.listEvents(ctx, c, "") })
	var d podData
	g.Go(func() error {
		d = m.loadPods(ctx, c, "")
		return nil
	})
	_ = g.Wait()
	if nodes.err != nil {
		m.unavailable(w, r, nodes.err)
		return
	}
	var node *corev1.Node
	for i := range nodes.l.items {
		if nodes.l.items[i].Name == name {
			node = &nodes.l.items[i]
			break
		}
	}
	if node == nil {
		notFound(w)
		return
	}
	if d.podsErr != nil {
		m.unavailable(w, r, d.podsErr)
		return
	}
	detail := NodeDetail{Node: nodeView(node), Conditions: nodeConditions(node), Taints: nodeTaints(node),
		Labels: copyLabels(node.Labels), Pods: []Pod{}, Events: []Event{}}
	count := podCountsByNode(d.pods.items)[name]
	detail.PodCount = &count
	o := d.owners()
	for i := range d.pods.items {
		if d.pods.items[i].Spec.NodeName == name {
			detail.Pods = append(detail.Pods, podView(&d.pods.items[i], o))
		}
	}
	sortPods(detail.Pods)
	if events.err == nil {
		detail.Events = eventsOf(events.l.items, "Node", name, nil, maxDetailEvents)
	}
	httpapi.WriteJSON(w, http.StatusOK, detail)
}

// workloadViews lists the workloads of the kinds asked for (nil: all five) in namespace, with
// restarts from the pods when they can be listed. A kind that cannot be listed fails the call.
func (m *Module) workloadViews(ctx context.Context, c *clusterClient, namespace string, kinds []string) (items []Workload, truncated bool, at time.Time, err error) {
	if kinds == nil {
		kinds = allKinds
	}
	var g errgroup.Group
	var d podData
	g.Go(func() error {
		d = m.loadPods(ctx, c, namespace)
		return nil
	})
	results := make([]*result[Workload], len(kinds))
	for i, kind := range kinds {
		results[i] = fetch(&g, func() (listing[Workload], error) {
			got, truncated, at, err := m.listKind(ctx, c, kind, namespace)
			return listing[Workload]{items: got, truncated: truncated, at: at}, err
		})
	}
	_ = g.Wait()
	idx := d.index()
	items = []Workload{}
	for _, res := range results {
		if res.err != nil {
			return nil, false, time.Time{}, res.err
		}
		for j := range res.l.items {
			wl := &res.l.items[j]
			wl.Restarts = idx.of(wl.Kind, wl.Namespace, wl.Name)
			items = append(items, *wl)
		}
		truncated = truncated || res.l.truncated
		at = older(at, res.l.at)
	}
	if d.podsErr == nil {
		at = older(at, d.pods.at)
	}
	return items, truncated, at, nil
}

// workloads: GET .../workloads?kind=Deployment&status=unhealthy -> Page[Workload]. kind is one of
// the five (optional); status "unhealthy" keeps down, degraded and failed. Sorted unhealthy first
// (failed, down, degraded), then by namespace and name.
func (m *Module) workloads(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	var kinds []string
	if v := r.URL.Query().Get("kind"); v != "" {
		kind, ok := normalizeKind(v)
		if !ok {
			badQuery(w, "kind")
			return
		}
		kinds = []string{kind}
	}
	onlyUnhealthy := false
	switch r.URL.Query().Get("status") {
	case "":
	case "unhealthy":
		onlyUnhealthy = true
	default:
		badQuery(w, "status")
		return
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	all, truncated, at, err := m.workloadViews(ctx, c, p.namespace, kinds)
	if err != nil {
		m.unavailable(w, r, err)
		return
	}
	items := []Workload{}
	for _, v := range all {
		if p.matches(v.Name) && (!onlyUnhealthy || unhealthyStatus(v.Status)) {
			items = append(items, v)
		}
	}
	sortWorkloads(items)
	httpapi.WriteJSON(w, http.StatusOK, paginate(items, p, truncated, at))
}

// workload: GET .../workloads/{kind}/{namespace}/{name} -> WorkloadDetail, cut from the lists of
// that namespace: the view, selector, labels, strategy, conditions, its pods (by name; for a
// CronJob the pods of its jobs) and the events about it and its pods (at most 30).
func (m *Module) workload(w http.ResponseWriter, r *http.Request, _ auth.User) {
	kind, ok := normalizeKind(r.PathValue("kind"))
	if !ok {
		notFound(w)
		return
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	namespace, name := r.PathValue("namespace"), r.PathValue("name")

	var g errgroup.Group
	var d podData
	g.Go(func() error {
		d = m.loadPods(ctx, c, namespace)
		return nil
	})
	events := fetch(&g, func() (listing[corev1.Event], error) { return m.listEvents(ctx, c, namespace) })

	var det WorkloadDetail
	found := false
	var listErr error
	switch kind {
	case KindDeployment:
		var l listing[appsv1.Deployment]
		if l, listErr = m.listDeployments(ctx, c, namespace); listErr == nil {
			for i := range l.items {
				if x := &l.items[i]; x.Name == name {
					det = WorkloadDetail{Workload: deploymentView(x, nil), Selector: selectorLabels(x.Spec.Selector), Labels: copyLabels(x.Labels),
						Strategy: string(x.Spec.Strategy.Type), Conditions: deploymentConditions(x)}
					found = true
					break
				}
			}
		}
	case KindStatefulSet:
		var l listing[appsv1.StatefulSet]
		if l, listErr = m.listStatefulSets(ctx, c, namespace); listErr == nil {
			for i := range l.items {
				if x := &l.items[i]; x.Name == name {
					det = WorkloadDetail{Workload: statefulSetView(x, nil), Selector: selectorLabels(x.Spec.Selector), Labels: copyLabels(x.Labels),
						Strategy: string(x.Spec.UpdateStrategy.Type), Conditions: statefulSetConditions(x)}
					found = true
					break
				}
			}
		}
	case KindDaemonSet:
		var l listing[appsv1.DaemonSet]
		if l, listErr = m.listDaemonSets(ctx, c, namespace); listErr == nil {
			for i := range l.items {
				if x := &l.items[i]; x.Name == name {
					det = WorkloadDetail{Workload: daemonSetView(x, nil), Selector: selectorLabels(x.Spec.Selector), Labels: copyLabels(x.Labels),
						Strategy: string(x.Spec.UpdateStrategy.Type), Conditions: daemonSetConditions(x)}
					found = true
					break
				}
			}
		}
	case KindJob:
		var l listing[batchv1.Job]
		if l, listErr = m.listJobs(ctx, c, namespace); listErr == nil {
			for i := range l.items {
				if x := &l.items[i]; x.Name == name {
					det = WorkloadDetail{Workload: jobView(x, nil), Selector: selectorLabels(x.Spec.Selector), Labels: copyLabels(x.Labels),
						Conditions: jobConditions(x)}
					found = true
					break
				}
			}
		}
	case KindCronJob:
		var l listing[batchv1.CronJob]
		if l, listErr = m.listCronJobs(ctx, c, namespace); listErr == nil {
			for i := range l.items {
				if x := &l.items[i]; x.Name == name {
					det = WorkloadDetail{Workload: cronJobView(x), Selector: map[string]string{}, Labels: copyLabels(x.Labels), Conditions: []Condition{}}
					found = true
					break
				}
			}
		}
	}
	_ = g.Wait()
	if listErr != nil {
		m.unavailable(w, r, listErr)
		return
	}
	if !found {
		notFound(w)
		return
	}
	// The pods of a Deployment or CronJob are found through its replicasets or jobs.
	switch {
	case d.podsErr != nil:
		m.unavailable(w, r, d.podsErr)
		return
	case kind == KindDeployment && d.rsErr != nil:
		m.unavailable(w, r, d.rsErr)
		return
	case kind == KindCronJob && d.jobsErr != nil:
		m.unavailable(w, r, d.jobsErr)
		return
	}
	match := d.owners()
	if kind == KindJob {
		match = owners{} // a Job's own pods, even when a CronJob owns the Job
	}
	view := d.owners()
	det.Pods = []Pod{}
	podNames := []string{}
	var restarts int32
	for i := range d.pods.items {
		p := &d.pods.items[i]
		if ref := match.of(p); ref != nil && ref.Kind == kind && ref.Name == name {
			det.Pods = append(det.Pods, podView(p, view))
			podNames = append(podNames, p.Name)
			restarts += podRestarts(p)
		}
	}
	sortPods(det.Pods)
	det.Restarts = &restarts
	det.Events = []Event{}
	if events.err == nil {
		det.Events = eventsOf(events.l.items, kind, name, podNames, maxDetailEvents)
	}
	httpapi.WriteJSON(w, http.StatusOK, det)
}

// pods: GET .../pods?node=&health=&owner_kind=&owner_name= -> Page[Pod]. health is one of ok,
// warn, error, done, or "unhealthy" (warn and error). Sorted error, warn, ok, done; within a
// bucket by restarts descending, then namespace and name. Ownership uses the replicasets and jobs
// of the same namespace scope; when those cannot be listed, pods are still returned with the
// direct owner.
func (m *Module) pods(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	node, ownerKind, ownerName := query.Get("node"), query.Get("owner_kind"), query.Get("owner_name")
	health := query.Get("health")
	switch health {
	case "", "ok", "warn", "error", "done", "unhealthy":
	default:
		badQuery(w, "health")
		return
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	d := m.loadPods(ctx, c, p.namespace)
	if d.podsErr != nil {
		m.unavailable(w, r, d.podsErr)
		return
	}
	items := []Pod{}
	for _, v := range podViews(d.pods.items, d.owners()) {
		switch {
		case !p.matches(v.Name):
		case node != "" && v.Node != node:
		case health == "unhealthy" && v.Health != "warn" && v.Health != "error":
		case health != "" && health != "unhealthy" && v.Health != health:
		case ownerKind != "" && (v.Owner == nil || !strings.EqualFold(v.Owner.Kind, ownerKind)):
		case ownerName != "" && (v.Owner == nil || v.Owner.Name != ownerName):
		default:
			items = append(items, v)
		}
	}
	sortPods(items)
	httpapi.WriteJSON(w, http.StatusOK, paginate(items, p, d.pods.truncated, d.pods.at))
}

// pod: GET .../pods/{namespace}/{name} -> PodDetail, cut from the namespace's pod list, with the
// events about it (at most 30).
func (m *Module) pod(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	var g errgroup.Group
	var d podData
	g.Go(func() error {
		d = m.loadPods(ctx, c, namespace)
		return nil
	})
	events := fetch(&g, func() (listing[corev1.Event], error) { return m.listEvents(ctx, c, namespace) })
	_ = g.Wait()
	if d.podsErr != nil {
		m.unavailable(w, r, d.podsErr)
		return
	}
	for i := range d.pods.items {
		p := &d.pods.items[i]
		if p.Name != name {
			continue
		}
		detail := PodDetail{Pod: podView(p, d.owners()), Labels: copyLabels(p.Labels), Conditions: podConditions(p), Events: []Event{}}
		if events.err == nil {
			detail.Events = eventsOf(events.l.items, "Pod", name, nil, maxDetailEvents)
		}
		httpapi.WriteJSON(w, http.StatusOK, detail)
		return
	}
	notFound(w)
}

// podLogs: GET .../pods/{namespace}/{name}/logs?container=&tail=&previous= -> Logs. tail is
// 1..maxLogLines (default defaultLogLines); previous=true reads the container's previous run.
// container may be omitted when the pod has one container (the pod list says so); otherwise
// kube.invalid_query. The log is read with CoreV1().Pods(ns).GetLogs(name, &PodLogOptions{
// Container, TailLines, Previous, LimitBytes: maxLogBytes}).Do(ctx).Raw() through c.do, never
// followed. Truncated is set when the answer is maxLogBytes long. Invalid UTF-8 is replaced
// (strings.ToValidUTF8). A 400 from the API (the container has no previous run, is still
// waiting) is answered as kube.log_unavailable (409) with params {"detail": the API's message}.
func (m *Module) podLogs(w http.ResponseWriter, r *http.Request, _ auth.User) {
	query := r.URL.Query()
	tail := int64(defaultLogLines)
	if v := query.Get("tail"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLogLines {
			badQuery(w, "tail")
			return
		}
		tail = int64(n)
	}
	previous := false
	if v := query.Get("previous"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			badQuery(w, "previous")
			return
		}
		previous = b
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	namespace, name := r.PathValue("namespace"), r.PathValue("name")

	container := query.Get("container")
	if container == "" {
		l, err := m.listPods(ctx, c, namespace)
		if err != nil {
			m.unavailable(w, r, err)
			return
		}
		var pod *corev1.Pod
		for i := range l.items {
			if l.items[i].Name == name {
				pod = &l.items[i]
				break
			}
		}
		if pod == nil {
			notFound(w)
			return
		}
		if len(pod.Spec.Containers) != 1 {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "kube.invalid_query", "这个 Pod 有多个容器，请指定容器",
				map[string]any{"param": "container"})
			return
		}
		container = pod.Spec.Containers[0].Name
	}

	limit := int64(maxLogBytes)
	var raw []byte
	err := c.do(ctx, func(ctx context.Context) error {
		var err error
		raw, err = c.set.CoreV1().Pods(namespace).GetLogs(name, &corev1.PodLogOptions{
			Container: container, TailLines: &tail, Previous: previous, LimitBytes: &limit,
		}).Do(ctx).Raw()
		return err
	})
	switch {
	case apierrors.IsNotFound(err):
		notFound(w)
		return
	case apierrors.IsBadRequest(err):
		httpapi.WriteErrorParams(w, http.StatusConflict, "kube.log_unavailable", "读不到这个容器的日志",
			map[string]any{"detail": truncateText(err.Error(), 300)})
		return
	case err != nil:
		m.unavailable(w, r, reasonOf(err, resPods))
		return
	}
	text := strings.ToValidUTF8(string(raw), "�")
	lines := 0
	if text != "" {
		lines = strings.Count(text, "\n")
		if !strings.HasSuffix(text, "\n") {
			lines++
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, Logs{Container: container, Text: text, Lines: lines, Truncated: len(raw) >= maxLogBytes})
}

func isTerminal(p *corev1.Pod) bool {
	return p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed
}

func podIsReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// services: GET .../services -> Page[Service], by namespace and name, with pod counts when the
// pods can be listed.
func (m *Module) services(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	var g errgroup.Group
	services := fetch(&g, func() (listing[corev1.Service], error) { return m.listServices(ctx, c, p.namespace) })
	pods := fetch(&g, func() (listing[corev1.Pod], error) { return m.listPods(ctx, c, p.namespace) })
	_ = g.Wait()
	if services.err != nil {
		m.unavailable(w, r, services.err)
		return
	}
	items := []Service{}
	for i := range services.l.items {
		if v := serviceView(&services.l.items[i]); p.matches(v.Name) {
			items = append(items, v)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		return items[i].Name < items[j].Name
	})
	page := paginate(items, p, services.l.truncated, services.l.at)
	if pods.err == nil {
		page.FetchedAt = older(page.FetchedAt, pods.l.at)
		byNamespace := map[string][]*corev1.Pod{}
		for i := range pods.l.items {
			pod := &pods.l.items[i]
			if !isTerminal(pod) {
				byNamespace[pod.Namespace] = append(byNamespace[pod.Namespace], pod)
			}
		}
		for i := range page.Items {
			s := &page.Items[i]
			if len(s.Selector) == 0 {
				continue
			}
			total, ready := 0, 0
			for _, pod := range byNamespace[s.Namespace] {
				if selects(s.Selector, pod.Labels) {
					total++
					if podIsReady(pod) {
						ready++
					}
				}
			}
			s.PodsTotal, s.PodsReady = &total, &ready
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, page)
}

// ingresses: GET .../ingresses -> Page[Ingress], by namespace and name.
func (m *Module) ingresses(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	l, err := m.listIngresses(ctx, c, p.namespace)
	if err != nil {
		m.unavailable(w, r, err)
		return
	}
	items := []Ingress{}
	for i := range l.items {
		if v := ingressView(&l.items[i]); p.matches(v.Name) {
			items = append(items, v)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Namespace != items[j].Namespace {
			return items[i].Namespace < items[j].Namespace
		}
		return items[i].Name < items[j].Name
	})
	httpapi.WriteJSON(w, http.StatusOK, paginate(items, p, l.truncated, l.at))
}

// events: GET .../events?type=Warning&kind=Pod&name= -> Page[Event], newest first. type is Normal
// or Warning; kind and name filter on the object the event is about; q matches the reason, the
// message and the object's name.
func (m *Module) events(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	typ, kind, name := query.Get("type"), query.Get("kind"), query.Get("name")
	if typ != "" && typ != corev1.EventTypeNormal && typ != corev1.EventTypeWarning {
		badQuery(w, "type")
		return
	}
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()
	l, err := m.listEvents(ctx, c, p.namespace)
	if err != nil {
		m.unavailable(w, r, err)
		return
	}
	items := []Event{}
	for i := range l.items {
		e := &l.items[i]
		switch {
		case typ != "" && e.Type != typ:
		case kind != "" && !strings.EqualFold(e.InvolvedObject.Kind, kind):
		case name != "" && e.InvolvedObject.Name != name:
		case p.q != "" && !strings.Contains(strings.ToLower(e.Reason+"\n"+e.Message+"\n"+e.InvolvedObject.Name), p.q):
		default:
			items = append(items, eventView(e))
		}
	}
	sortEvents(items)
	httpapi.WriteJSON(w, http.StatusOK, paginate(items, p, l.truncated, l.at))
}
