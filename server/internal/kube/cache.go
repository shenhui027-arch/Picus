package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
)

// Resource names, as the API and Reason params spell them.
const (
	resNamespaces   = "namespaces"
	resNodes        = "nodes"
	resPods         = "pods"
	resServices     = "services"
	resEvents       = "events"
	resDeployments  = "deployments"
	resStatefulSets = "statefulsets"
	resDaemonSets   = "daemonsets"
	resReplicaSets  = "replicasets"
	resJobs         = "jobs"
	resCronJobs     = "cronjobs"
	resIngresses    = "ingresses"
)

// listing is one fetched list: the items (each object converted to its view or *Item type as its
// page arrived, never the API object), whether the cluster had more than maxObjects, and when it
// was read. Cached items are shared between requests and must not be changed; copy before setting
// a field.
type listing[T any] struct {
	items     []T
	truncated bool
	at        time.Time
}

const maxCacheEntries = 256

// cache keeps listings for cacheTTL, keyed by (cluster id, resource, namespace); namespace "" is
// every namespace. Concurrent askers of the same key share one fetch. A failed fetch is not kept.
// Entries past their TTL are dropped when the cache is next written, and completed entries are
// evicted oldest-first when maxEntries is reached, so memory stays bounded.
type cache struct {
	mu         sync.Mutex
	entries    map[cacheKey]*cacheEntry
	maxEntries int
	bg         *bgTracker
}

type cacheKey struct {
	cluster   int64
	revision  time.Time
	resource  string
	namespace string
}

type cacheEntry struct {
	ready chan struct{} // closed when the fetch ended
	value any           // listing[T]
	err   error
	at    time.Time
}

func newCache() *cache {
	return &cache{entries: map[cacheKey]*cacheEntry{}, maxEntries: maxCacheEntries}
}

func (c *cache) evictOverflowLocked() {
	limit := c.maxEntries
	if limit <= 0 {
		limit = maxCacheEntries
	}
	for len(c.entries) >= limit {
		var oldestKey cacheKey
		var oldestAt time.Time
		found := false
		for k, old := range c.entries {
			if !old.done() {
				continue
			}
			if !found || old.at.Before(oldestAt) {
				oldestKey, oldestAt, found = k, old.at, true
			}
		}
		if !found {
			return
		}
		delete(c.entries, oldestKey)
	}
}

// forget drops everything cached of a cluster.
func (c *cache) forget(cluster int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.entries {
		if key.cluster == cluster {
			delete(c.entries, key)
		}
	}
}

// done reports whether e's fetch has ended.
func (e *cacheEntry) done() bool {
	select {
	case <-e.ready:
		return true
	default:
		return false
	}
}

// cached returns the listing under key, fetching it with fetch when there is none younger than
// cacheTTL. The fetch runs under its own context (context.WithoutCancel(ctx) with viewTimeout), so
// one asker going away does not fail the others; each asker still stops waiting when its ctx ends.
func cached[T any](ctx context.Context, c *cache, key cacheKey, fetch func(ctx context.Context) (listing[T], error)) (listing[T], error) {
	c.mu.Lock()
	now := time.Now()
	e := c.entries[key]
	if e != nil && e.done() && (e.err != nil || now.Sub(e.at) >= cacheTTL) {
		e = nil
	}
	if e == nil {
		for k, old := range c.entries {
			if old.done() && (old.err != nil || now.Sub(old.at) >= cacheTTL) {
				delete(c.entries, k)
			}
		}
		c.evictOverflowLocked()
		e = &cacheEntry{ready: make(chan struct{})}
		c.entries[key] = e
		started := c.bg.start(viewTimeout, func(fetchCtx context.Context) {
			value, err := fetch(fetchCtx)
			c.mu.Lock()
			e.value, e.err, e.at = value, err, time.Now()
			if err != nil && c.entries[key] == e {
				delete(c.entries, key)
			}
			c.mu.Unlock()
			close(e.ready)
		})
		if !started {
			delete(c.entries, key)
			c.mu.Unlock()
			return listing[T]{}, context.Canceled
		}
	}
	c.mu.Unlock()

	select {
	case <-e.ready:
	case <-ctx.Done():
		return listing[T]{}, ctx.Err()
	}
	if e.err != nil {
		return listing[T]{}, e.err
	}
	return e.value.(listing[T]), nil
}

// minChunk is the smallest page fetchAll asks for after an answer exceeded the body limit.
const minChunk = 10

// fetchAll pages through one list, starting with listChunk objects per request
// (metav1.ListOptions{Limit, Continue}), until it ends or maxObjects are read, running every
// request through c.do. page lists one chunk, already converted to the cached item type, and
// returns the items and the continue token.
//
//   - An answer exceeding the body limit (Reason too_large) is asked again with half the
//     limit, down to minChunk; the smaller limit is kept for the pages that follow.
//   - An expired continue token (apierrors.IsResourceExpired) restarts the list once.
//
// Errors are returned as reasonOf(err, resource).
func fetchAll[T any](ctx context.Context, c *clusterClient, resource string,
	page func(ctx context.Context, limit int64, cont string) (items []T, next string, err error)) (listing[T], error) {
	out := listing[T]{at: time.Now()}
	cont := ""
	limit := int64(listChunk)
	restarted := false
	for {
		var items []T
		var next string
		err := c.do(ctx, func(ctx context.Context) error {
			var err error
			items, next, err = page(ctx, limit, cont)
			return err
		})
		if err != nil {
			var reason *Reason
			if errors.As(err, &reason) && reason.Code == "too_large" && limit > minChunk {
				limit = max(limit/2, minChunk)
				continue
			}
			if cont != "" && !restarted && apierrors.IsResourceExpired(err) {
				restarted = true
				cont, out.items, out.at = "", nil, time.Now()
				continue
			}
			return listing[T]{}, reasonOf(err, resource)
		}
		out.items = append(out.items, items...)
		if len(out.items) >= maxObjects {
			if len(out.items) > maxObjects || next != "" {
				out.truncated = true
			}
			out.items = out.items[:maxObjects]
			return out, nil
		}
		if next == "" {
			return out, nil
		}
		cont = next
	}
}

// listCached lists one resource through the cache. list asks for one chunk; every object is
// converted with conv as soon as its page arrives, so only the converted items are kept.
func listCached[T, V any](ctx context.Context, m *Module, c *clusterClient, resource, namespace string,
	list func(ctx context.Context, opts metav1.ListOptions) ([]T, string, error), conv func(*T) V) (listing[V], error) {
	key := cacheKey{cluster: c.row.ID, revision: c.row.UpdatedAt, resource: resource, namespace: namespace}
	return cached(ctx, m.cache, key, func(ctx context.Context) (listing[V], error) {
		started := probeTime()
		result, err := fetchAll(ctx, c, resource, func(ctx context.Context, limit int64, cont string) ([]V, string, error) {
			items, next, err := list(ctx, metav1.ListOptions{Limit: limit, Continue: cont})
			if err != nil {
				return nil, "", err
			}
			out := make([]V, len(items))
			for i := range items {
				out[i] = conv(&items[i])
			}
			return out, next, nil
		})
		m.recordResourceHealth(ctx, c.row, started, err, resource)
		return result, err
	})
}

// The lists below read through the cache. namespace "" lists every namespace; nodes and
// namespaces are cluster-wide. All but pods use the typed client.

func (m *Module) listNamespaces(ctx context.Context, c *clusterClient) (listing[Namespace], error) {
	return listCached(ctx, m, c, resNamespaces, "", func(ctx context.Context, o metav1.ListOptions) ([]corev1.Namespace, string, error) {
		l, err := c.set.CoreV1().Namespaces().List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, namespaceView)
}

func (m *Module) listNodes(ctx context.Context, c *clusterClient) (listing[nodeItem], error) {
	return listCached(ctx, m, c, resNodes, "", func(ctx context.Context, o metav1.ListOptions) ([]corev1.Node, string, error) {
		l, err := c.set.CoreV1().Nodes().List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, nodeItemOf)
}

// tablePod is one row of a pod Table answer: the pod and the Status cell computed for it.
type tablePod struct {
	pod    corev1.Pod
	status string
}

// podTablePage reads one page of a meta.k8s.io/v1 Table answer for pods with the objects included.
func podTablePage(raw []byte) ([]tablePod, string, error) {
	var table metav1.Table
	if err := json.Unmarshal(raw, &table); err != nil {
		return nil, "", fmt.Errorf("pod table: %w", err)
	}
	out := make([]tablePod, 0, len(table.Rows))
	for _, row := range table.Rows {
		var p tablePod
		if err := json.Unmarshal(row.Object.Raw, &p.pod); err != nil {
			return nil, "", fmt.Errorf("pod table row: %w", err)
		}
		p.status = tableStatus(table.ColumnDefinitions, row.Cells)
		out = append(out, p)
	}
	return out, table.Continue, nil
}

// listPods asks for the pods as a meta.k8s.io/v1 Table with the objects included
// (includeObject=Object): one GET brings both each pod and the Status column the API server
// computes for its table view (what kubectl get pods shows). Paging works as for any list.
func (m *Module) listPods(ctx context.Context, c *clusterClient, namespace string) (listing[podItem], error) {
	return listCached(ctx, m, c, resPods, namespace, func(ctx context.Context, o metav1.ListOptions) ([]tablePod, string, error) {
		raw, err := c.set.CoreV1().RESTClient().Get().Resource("pods").Namespace(namespace).
			VersionedParams(&o, scheme.ParameterCodec).Param("includeObject", "Object").
			SetHeader("Accept", "application/json;as=Table;g=meta.k8s.io;v=v1").Do(ctx).Raw()
		if err != nil {
			return nil, "", err
		}
		return podTablePage(raw)
	}, func(p *tablePod) podItem { return podItemOf(&p.pod, p.status) })
}

func (m *Module) listServices(ctx context.Context, c *clusterClient, namespace string) (listing[Service], error) {
	return listCached(ctx, m, c, resServices, namespace, func(ctx context.Context, o metav1.ListOptions) ([]corev1.Service, string, error) {
		l, err := c.set.CoreV1().Services(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, serviceView)
}

func (m *Module) listEvents(ctx context.Context, c *clusterClient, namespace string) (listing[Event], error) {
	return listCached(ctx, m, c, resEvents, namespace, func(ctx context.Context, o metav1.ListOptions) ([]corev1.Event, string, error) {
		l, err := c.set.CoreV1().Events(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, eventView)
}

func (m *Module) listDeployments(ctx context.Context, c *clusterClient, namespace string) (listing[workloadItem], error) {
	return listCached(ctx, m, c, resDeployments, namespace, func(ctx context.Context, o metav1.ListOptions) ([]appsv1.Deployment, string, error) {
		l, err := c.set.AppsV1().Deployments(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, deploymentItemOf)
}

func (m *Module) listStatefulSets(ctx context.Context, c *clusterClient, namespace string) (listing[workloadItem], error) {
	return listCached(ctx, m, c, resStatefulSets, namespace, func(ctx context.Context, o metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
		l, err := c.set.AppsV1().StatefulSets(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, statefulSetItemOf)
}

func (m *Module) listDaemonSets(ctx context.Context, c *clusterClient, namespace string) (listing[workloadItem], error) {
	return listCached(ctx, m, c, resDaemonSets, namespace, func(ctx context.Context, o metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
		l, err := c.set.AppsV1().DaemonSets(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, daemonSetItemOf)
}

func (m *Module) listReplicaSets(ctx context.Context, c *clusterClient, namespace string) (listing[ownerItem], error) {
	return listCached(ctx, m, c, resReplicaSets, namespace, func(ctx context.Context, o metav1.ListOptions) ([]appsv1.ReplicaSet, string, error) {
		l, err := c.set.AppsV1().ReplicaSets(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, replicaSetItemOf)
}

func (m *Module) listJobs(ctx context.Context, c *clusterClient, namespace string) (listing[workloadItem], error) {
	return listCached(ctx, m, c, resJobs, namespace, func(ctx context.Context, o metav1.ListOptions) ([]batchv1.Job, string, error) {
		l, err := c.set.BatchV1().Jobs(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, jobItemOf)
}

func (m *Module) listCronJobs(ctx context.Context, c *clusterClient, namespace string) (listing[workloadItem], error) {
	return listCached(ctx, m, c, resCronJobs, namespace, func(ctx context.Context, o metav1.ListOptions) ([]batchv1.CronJob, string, error) {
		l, err := c.set.BatchV1().CronJobs(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, cronJobItemOf)
}

func (m *Module) listIngresses(ctx context.Context, c *clusterClient, namespace string) (listing[Ingress], error) {
	return listCached(ctx, m, c, resIngresses, namespace, func(ctx context.Context, o metav1.ListOptions) ([]networkingv1.Ingress, string, error) {
		l, err := c.set.NetworkingV1().Ingresses(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	}, ingressView)
}
