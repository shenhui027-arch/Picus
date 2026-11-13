package kube

import (
	"context"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// listing is one fetched list: the objects (a slice of the resource's API type), whether the
// cluster had more than maxObjects, and when it was read.
type listing[T any] struct {
	items     []T
	truncated bool
	at        time.Time
}

// cache keeps listings for cacheTTL, keyed by (cluster id, resource, namespace); namespace "" is
// every namespace. Concurrent askers of the same key share one fetch. A failed fetch is not kept.
// Entries past their TTL are dropped when the cache is next written, so an idle cluster holds no
// memory for long.
type cache struct {
	mu      sync.Mutex
	entries map[cacheKey]*cacheEntry
}

type cacheKey struct {
	cluster   int64
	resource  string
	namespace string
}

type cacheEntry struct {
	ready chan struct{} // closed when the fetch ended
	value any           // listing[T]
	err   error
	at    time.Time
}

func newCache() *cache { return &cache{entries: map[cacheKey]*cacheEntry{}} }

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
		e = &cacheEntry{ready: make(chan struct{})}
		c.entries[key] = e
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), viewTimeout)
		go func() {
			defer cancel()
			value, err := fetch(fetchCtx)
			c.mu.Lock()
			e.value, e.err, e.at = value, err, time.Now()
			if err != nil && c.entries[key] == e {
				delete(c.entries, key)
			}
			c.mu.Unlock()
			close(e.ready)
		}()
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

// fetchAll pages through one list with listChunk objects per request (metav1.ListOptions{Limit,
// Continue}) until it ends or maxObjects are read, running every request through c.do. page lists
// one chunk and returns its items and the continue token. An expired continue token
// (apierrors.IsResourceExpired) restarts the list once. Errors are returned as reasonOf(err, resource).
func fetchAll[T any](ctx context.Context, c *clusterClient, resource string,
	page func(ctx context.Context, limit int64, cont string) (items []T, next string, err error)) (listing[T], error) {
	out := listing[T]{at: time.Now()}
	cont := ""
	restarted := false
	for {
		var items []T
		var next string
		err := c.do(ctx, func(ctx context.Context) error {
			var err error
			items, next, err = page(ctx, listChunk, cont)
			return err
		})
		if err != nil {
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

// object is a pointer to an API type, whose managed fields can be dropped.
type object[T any] interface {
	*T
	SetManagedFields([]metav1.ManagedFieldsEntry)
}

// listCached lists one resource through the cache; list asks for one chunk with the typed client.
func listCached[T any, P object[T]](ctx context.Context, m *Module, c *clusterClient, resource, namespace string,
	list func(ctx context.Context, opts metav1.ListOptions) ([]T, string, error)) (listing[T], error) {
	key := cacheKey{cluster: c.row.ID, resource: resource, namespace: namespace}
	return cached(ctx, m.cache, key, func(ctx context.Context) (listing[T], error) {
		return fetchAll(ctx, c, resource, func(ctx context.Context, limit int64, cont string) ([]T, string, error) {
			items, next, err := list(ctx, metav1.ListOptions{Limit: limit, Continue: cont})
			if err != nil {
				return nil, "", err
			}
			for i := range items {
				P(&items[i]).SetManagedFields(nil)
			}
			return items, next, nil
		})
	})
}

// The lists below read through the cache. namespace "" lists every namespace; nodes and
// namespaces are cluster-wide. Each calls cached with a fetch built on fetchAll and the typed
// client (c.set.CoreV1().Pods(namespace).List, ...). managedFields are dropped from every object
// before it is cached (obj.ManagedFields = nil): they are most of an object's size and never shown.

func (m *Module) listNamespaces(ctx context.Context, c *clusterClient) (listing[corev1.Namespace], error) {
	return listCached[corev1.Namespace](ctx, m, c, resNamespaces, "", func(ctx context.Context, o metav1.ListOptions) ([]corev1.Namespace, string, error) {
		l, err := c.set.CoreV1().Namespaces().List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listNodes(ctx context.Context, c *clusterClient) (listing[corev1.Node], error) {
	return listCached[corev1.Node](ctx, m, c, resNodes, "", func(ctx context.Context, o metav1.ListOptions) ([]corev1.Node, string, error) {
		l, err := c.set.CoreV1().Nodes().List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listPods(ctx context.Context, c *clusterClient, namespace string) (listing[corev1.Pod], error) {
	return listCached[corev1.Pod](ctx, m, c, resPods, namespace, func(ctx context.Context, o metav1.ListOptions) ([]corev1.Pod, string, error) {
		l, err := c.set.CoreV1().Pods(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listServices(ctx context.Context, c *clusterClient, namespace string) (listing[corev1.Service], error) {
	return listCached[corev1.Service](ctx, m, c, resServices, namespace, func(ctx context.Context, o metav1.ListOptions) ([]corev1.Service, string, error) {
		l, err := c.set.CoreV1().Services(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listEvents(ctx context.Context, c *clusterClient, namespace string) (listing[corev1.Event], error) {
	return listCached[corev1.Event](ctx, m, c, resEvents, namespace, func(ctx context.Context, o metav1.ListOptions) ([]corev1.Event, string, error) {
		l, err := c.set.CoreV1().Events(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listDeployments(ctx context.Context, c *clusterClient, namespace string) (listing[appsv1.Deployment], error) {
	return listCached[appsv1.Deployment](ctx, m, c, resDeployments, namespace, func(ctx context.Context, o metav1.ListOptions) ([]appsv1.Deployment, string, error) {
		l, err := c.set.AppsV1().Deployments(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listStatefulSets(ctx context.Context, c *clusterClient, namespace string) (listing[appsv1.StatefulSet], error) {
	return listCached[appsv1.StatefulSet](ctx, m, c, resStatefulSets, namespace, func(ctx context.Context, o metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
		l, err := c.set.AppsV1().StatefulSets(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listDaemonSets(ctx context.Context, c *clusterClient, namespace string) (listing[appsv1.DaemonSet], error) {
	return listCached[appsv1.DaemonSet](ctx, m, c, resDaemonSets, namespace, func(ctx context.Context, o metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
		l, err := c.set.AppsV1().DaemonSets(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listReplicaSets(ctx context.Context, c *clusterClient, namespace string) (listing[appsv1.ReplicaSet], error) {
	return listCached[appsv1.ReplicaSet](ctx, m, c, resReplicaSets, namespace, func(ctx context.Context, o metav1.ListOptions) ([]appsv1.ReplicaSet, string, error) {
		l, err := c.set.AppsV1().ReplicaSets(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listJobs(ctx context.Context, c *clusterClient, namespace string) (listing[batchv1.Job], error) {
	return listCached[batchv1.Job](ctx, m, c, resJobs, namespace, func(ctx context.Context, o metav1.ListOptions) ([]batchv1.Job, string, error) {
		l, err := c.set.BatchV1().Jobs(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listCronJobs(ctx context.Context, c *clusterClient, namespace string) (listing[batchv1.CronJob], error) {
	return listCached[batchv1.CronJob](ctx, m, c, resCronJobs, namespace, func(ctx context.Context, o metav1.ListOptions) ([]batchv1.CronJob, string, error) {
		l, err := c.set.BatchV1().CronJobs(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func (m *Module) listIngresses(ctx context.Context, c *clusterClient, namespace string) (listing[networkingv1.Ingress], error) {
	return listCached[networkingv1.Ingress](ctx, m, c, resIngresses, namespace, func(ctx context.Context, o metav1.ListOptions) ([]networkingv1.Ingress, string, error) {
		l, err := c.set.NetworkingV1().Ingresses(namespace).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}
