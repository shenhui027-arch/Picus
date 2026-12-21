package kube

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/textutil"
)

// workloadViews lists the workloads of the kinds asked for (nil: all five) in namespace, with
// restarts from the pods when they can be listed. A kind that cannot be listed is left out and
// named in missing (kind -> why).
func (m *Module) workloadViews(ctx context.Context, c *clusterClient, namespace string, kinds []string) (items []Workload, truncated bool, at time.Time, missing map[string]Reason) {
	if kinds == nil {
		kinds = allKinds
	}
	var g errgroup.Group
	var d podData
	g.Go(func() error {
		d = m.loadPods(ctx, c, namespace)
		return nil
	})
	results := make([]*result[workloadItem], len(kinds))
	for i, kind := range kinds {
		results[i] = fetch(&g, func() (listing[workloadItem], error) { return m.listKind(ctx, c, kind, namespace) })
	}
	_ = g.Wait()
	idx := d.index()
	items = []Workload{}
	missing = map[string]Reason{}
	for i, res := range results {
		if res.err != nil {
			missing[kinds[i]] = *reasonOf(res.err, kindResource[kinds[i]])
			continue
		}
		for j := range res.l.items {
			wl := res.l.items[j].view
			wl.Restarts = idx.of(wl.Kind, wl.Namespace, wl.Name)
			items = append(items, wl)
		}
		truncated = truncated || res.l.truncated
		at = older(at, res.l.at)
	}
	if d.podsErr == nil {
		at = older(at, d.pods.at)
	}
	return items, truncated, at, missing
}

// workloads: GET .../workloads?kind=Deployment&status=unhealthy -> WorkloadPage. kind is one of
// the five (optional); status "unhealthy" keeps down, degraded and failed. Sorted unhealthy first
// (failed, down, degraded), then by namespace and name. A kind that cannot be listed is named in
// Missing and the others are still returned; only when the kind asked for, or every kind, fails
// does the route answer kube.unavailable.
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
	ctx, cancel, c, ok := m.beginIn(w, r, p.namespace)
	if !ok {
		return
	}
	defer cancel()
	all, truncated, at, missing := m.workloadViews(ctx, c, p.namespace, kinds)
	asked := kinds
	if asked == nil {
		asked = allKinds
	}
	if len(missing) == len(asked) {
		reason := missing[asked[0]]
		writeUnavailable(w, &reason)
		return
	}
	items := []Workload{}
	for _, v := range all {
		if p.matches(v.Name) && (!onlyUnhealthy || unhealthyStatus(v.Status)) {
			items = append(items, v)
		}
	}
	sortWorkloads(items)
	page := WorkloadPage{Page: paginate(items, p, truncated, at)}
	if len(missing) > 0 {
		page.Missing = missing
	}
	httpapi.WriteJSON(w, http.StatusOK, page)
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
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	ctx, cancel, c, ok := m.beginIn(w, r, namespace)
	if !ok {
		return
	}
	defer cancel()

	var g errgroup.Group
	var d podData
	g.Go(func() error {
		d = m.loadPods(ctx, c, namespace)
		return nil
	})
	events := fetch(&g, func() (listing[Event], error) { return m.listEvents(ctx, c, namespace) })
	l, listErr := m.listKind(ctx, c, kind, namespace)
	_ = g.Wait()
	if listErr != nil {
		m.unavailable(w, r, listErr)
		return
	}
	var found *workloadItem
	for i := range l.items {
		if l.items[i].view.Name == name {
			found = &l.items[i]
			break
		}
	}
	if found == nil {
		notFound(w)
		return
	}
	det := WorkloadDetail{Workload: found.view, Selector: found.selector, Labels: found.labels,
		Strategy: found.strategy, Conditions: found.conditions}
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
		if ref := match.of(p.view.Namespace, p.controller); ref != nil && ref.Kind == kind && ref.Name == name {
			det.Pods = append(det.Pods, p.withOwner(view))
			podNames = append(podNames, p.view.Name)
			restarts += p.view.Restarts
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
	ctx, cancel, c, ok := m.beginIn(w, r, p.namespace)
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
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	ctx, cancel, c, ok := m.beginIn(w, r, namespace)
	if !ok {
		return
	}
	defer cancel()
	var g errgroup.Group
	var d podData
	g.Go(func() error {
		d = m.loadPods(ctx, c, namespace)
		return nil
	})
	events := fetch(&g, func() (listing[Event], error) { return m.listEvents(ctx, c, namespace) })
	_ = g.Wait()
	if d.podsErr != nil {
		m.unavailable(w, r, d.podsErr)
		return
	}
	for i := range d.pods.items {
		p := &d.pods.items[i]
		if p.view.Name != name {
			continue
		}
		detail := PodDetail{Pod: p.withOwner(d.owners()), Labels: p.labels, Conditions: p.conditions, Events: []Event{}}
		if events.err == nil {
			detail.Events = eventsOf(events.l.items, "Pod", name, nil, maxDetailEvents)
		}
		httpapi.WriteJSON(w, http.StatusOK, detail)
		return
	}
	notFound(w)
}

// podLogs: GET .../pods/{namespace}/{name}/logs?container=&tail=&previous= -> Logs. The route is
// registered for operators and above; nothing here depends on the caller's role. tail is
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
	namespace, name := r.PathValue("namespace"), r.PathValue("name")
	ctx, cancel, c, ok := m.beginIn(w, r, namespace)
	if !ok {
		return
	}
	defer cancel()

	container := query.Get("container")
	if container == "" {
		l, err := m.listPods(ctx, c, namespace)
		if err != nil {
			m.unavailable(w, r, err)
			return
		}
		var pod *podItem
		for i := range l.items {
			if l.items[i].view.Name == name {
				pod = &l.items[i]
				break
			}
		}
		if pod == nil {
			notFound(w)
			return
		}
		var names []string
		for _, ct := range pod.view.Containers {
			if !ct.Init {
				names = append(names, ct.Name)
			}
		}
		if len(names) != 1 {
			httpapi.WriteErrorParams(w, http.StatusBadRequest, "kube.invalid_query", "这个 Pod 有多个容器，请指定容器",
				map[string]any{"param": "container"})
			return
		}
		container = names[0]
	}

	limit := int64(maxLogBytes)
	started := probeTime()
	var raw []byte
	err := c.do(ctx, func(ctx context.Context) error {
		var err error
		raw, err = c.set.CoreV1().Pods(namespace).GetLogs(name, &corev1.PodLogOptions{
			Container: container, TailLines: &tail, Previous: previous, LimitBytes: &limit,
		}).Do(ctx).Raw()
		return err
	})
	m.recordResourceHealth(ctx, c.row, started, err, resPods)
	switch {
	case apierrors.IsNotFound(err):
		notFound(w)
		return
	case apierrors.IsBadRequest(err):
		httpapi.WriteErrorParams(w, http.StatusConflict, "kube.log_unavailable", "读不到这个容器的日志",
			map[string]any{"detail": textutil.CutRunes(err.Error(), 300)})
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
