package kube

import (
	"net/http"
	"sort"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// services: GET .../services -> Page[Service], by namespace and name, with pod counts when the
// pods can be listed.
func (m *Module) services(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	ctx, cancel, c, ok := m.beginIn(w, r, p.namespace)
	if !ok {
		return
	}
	defer cancel()
	var g errgroup.Group
	services := fetch(&g, func() (listing[Service], error) { return m.listServices(ctx, c, p.namespace) })
	pods := fetch(&g, func() (listing[podItem], error) { return m.listPods(ctx, c, p.namespace) })
	_ = g.Wait()
	if services.err != nil {
		m.unavailable(w, r, services.err)
		return
	}
	items := []Service{}
	for _, v := range services.l.items {
		if p.matches(v.Name) {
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
		byNamespace := map[string][]*podItem{}
		for i := range pods.l.items {
			pod := &pods.l.items[i]
			if !pod.terminal() {
				byNamespace[pod.view.Namespace] = append(byNamespace[pod.view.Namespace], pod)
			}
		}
		for i := range page.Items {
			s := &page.Items[i]
			if len(s.Selector) == 0 {
				continue
			}
			total, ready := 0, 0
			for _, pod := range byNamespace[s.Namespace] {
				if selects(s.Selector, pod.labels) {
					total++
					if pod.ready {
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
	ctx, cancel, c, ok := m.beginIn(w, r, p.namespace)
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
	for _, v := range l.items {
		if p.matches(v.Name) {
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
