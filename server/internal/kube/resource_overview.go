package kube

import (
	"net/http"
	"slices"
	"sort"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// overview: GET .../overview -> Overview. It lists nodes, namespaces, pods, the five workload
// kinds, replicasets (for ownership) and events side by side (errgroup, not failing fast). A
// resource that cannot be listed (forbidden, resource_unsupported, or any other Reason) leaves its
// section nil and is named in Missing; when every resource failed and some failure is a connection
// problem (not forbidden or resource_unsupported), the route answers kube.unavailable instead of
// an empty overview. Truncated names lists cut at maxObjects. Version comes from the shared health state.
func (m *Module) overview(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx, cancel, c, ok := m.begin(w, r)
	if !ok {
		return
	}
	defer cancel()

	var g errgroup.Group
	nodes := fetch(&g, func() (listing[nodeItem], error) { return m.listNodes(ctx, c) })
	namespaces := fetch(&g, func() (listing[Namespace], error) { return m.listNamespaces(ctx, c) })
	pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, c, "") })
	rs := fetch(&g, func() (listing[ownerItem], error) { return m.listReplicaSets(ctx, c, "") })
	jobs := fetch(&g, func() (listing[workloadItem], error) { return m.listJobs(ctx, c, "") })
	events := fetch(&g, func() (listing[Event], error) { return m.listEvents(ctx, c, "") })
	kinds := make([]*result[workloadItem], len(allKinds))
	for i, kind := range allKinds {
		kinds[i] = fetch(&g, func() (listing[workloadItem], error) { return m.listKind(ctx, c, kind, "") })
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
		if reason := reasonOf(err, ""); first == nil && reason.Code != "forbidden" && reason.Code != "resource_unsupported" {
			first = reason
		}
	}
	if all && first != nil {
		writeUnavailable(w, first)
		return
	}

	ov := Overview{Version: m.health.latest(c.row).Version, Workloads: map[string]*Tally{}, Missing: map[string]Reason{}}
	var oldest time.Time
	miss := func(resource string, err error) { ov.Missing[resource] = *reasonOf(err, resource) }
	for resource, truncated := range map[string]bool{
		resNodes:       nodes.err == nil && nodes.l.truncated,
		resNamespaces:  namespaces.err == nil && namespaces.l.truncated,
		resPods:        pods.err == nil && pods.l.truncated,
		resReplicaSets: rs.err == nil && rs.l.truncated,
		resJobs:        jobs.err == nil && jobs.l.truncated,
		resEvents:      events.err == nil && events.l.truncated,
	} {
		if truncated {
			ov.Truncated = append(ov.Truncated, resource)
		}
	}

	if nodes.err != nil {
		miss(resNodes, nodes.err)
	} else {
		oldest = older(oldest, nodes.l.at)
		tally := &Tally{}
		cpu, memory := 0.0, int64(0)
		for i := range nodes.l.items {
			n := &nodes.l.items[i]
			tally.Total++
			if n.view.Status == "ready" {
				tally.Healthy++
			}
			cpu += n.cpuCores
			memory += n.view.MemoryBytes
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
		restarting := []Pod{}
		for _, p := range views {
			switch corev1.PodPhase(p.Phase) {
			case corev1.PodRunning:
				tally.Running++
			case corev1.PodPending:
				tally.Pending++
			case corev1.PodFailed:
				tally.Failed++
			case corev1.PodSucceeded:
				tally.Succeeded++
			}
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
		if k.l.truncated {
			ov.Truncated = append(ov.Truncated, kindResource[kind])
		}
		tally := &Tally{Total: len(k.l.items)}
		for j := range k.l.items {
			wl := k.l.items[j].view
			wl.Restarts = idx.of(wl.Kind, wl.Namespace, wl.Name)
			if unhealthyStatus(wl.Status) {
				unhealthy = append(unhealthy, wl)
			} else {
				tally.Healthy++
			}
		}
		ov.Workloads[kind] = tally
	}
	// With no kind listed, an empty list would claim that nothing is unhealthy.
	if len(ov.Workloads) > 0 {
		sortWorkloads(unhealthy)
		ov.Unhealthy = unhealthy[:min(len(unhealthy), 10)]
	}

	if events.err != nil {
		miss(resEvents, events.err)
	} else {
		oldest = older(oldest, events.l.at)
		cutoff := time.Now().Add(-time.Hour)
		warnings := []Event{}
		recent := 0
		for _, e := range events.l.items {
			if e.Type != corev1.EventTypeWarning {
				continue
			}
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
	sort.Strings(ov.Truncated)
	ov.Truncated = slices.Compact(ov.Truncated)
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
	for _, v := range l.items {
		if p.matches(v.Name) {
			items = append(items, v)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	httpapi.WriteJSON(w, http.StatusOK, paginate(items, p, l.truncated, l.at))
}

// podCountsByNode counts the pods that still occupy a slot (not succeeded or failed) per node.
func podCountsByNode(pods []podItem) map[string]int {
	counts := map[string]int{}
	for i := range pods {
		p := &pods[i]
		if p.view.Node == "" || p.terminal() {
			continue
		}
		counts[p.view.Node]++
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
	nodes := fetch(&g, func() (listing[nodeItem], error) { return m.listNodes(ctx, c) })
	pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, c, "") })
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
		v := nodes.l.items[i].view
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
	nodes := fetch(&g, func() (listing[nodeItem], error) { return m.listNodes(ctx, c) })
	events := fetch(&g, func() (listing[Event], error) { return m.listEvents(ctx, c, "") })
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
	var node *nodeItem
	for i := range nodes.l.items {
		if nodes.l.items[i].view.Name == name {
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
	detail := NodeDetail{Node: node.view, Conditions: node.conditions, Taints: node.taints,
		Labels: node.labels, Pods: []Pod{}, Events: []Event{}}
	count := podCountsByNode(d.pods.items)[name]
	detail.PodCount = &count
	o := d.owners()
	for i := range d.pods.items {
		if d.pods.items[i].view.Node == name {
			detail.Pods = append(detail.Pods, d.pods.items[i].withOwner(o))
		}
	}
	sortPods(detail.Pods)
	if events.err == nil {
		detail.Events = eventsOf(events.l.items, "Node", name, nil, maxDetailEvents)
	}
	httpapi.WriteJSON(w, http.StatusOK, detail)
}
