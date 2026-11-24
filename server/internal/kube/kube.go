// Package kube reads Kubernetes clusters: an administrator registers a cluster in the settings,
// everybody sees its nodes, workloads, pods, services, ingresses and events, and an operator (or
// admin) reads a pod's log, which may hold whatever the application printed, secrets included.
//
// The module only ever reads. It issues GET requests and nothing else: every client is built on
// readOnly (client.go), a transport that refuses any other method before it leaves the process, so
// no code path can create, change or delete an object, exec into a pod or forward a port. It never
// asks for Secrets, and what it shows of a pod leaves out environment variables.
//
// A cluster is reached in one of two ways:
//
//   - direct: the platform calls the API address itself, with a kubeconfig or a ServiceAccount
//     token sealed by package secrets;
//   - edge: the API address is only reachable inside its own network, so the Edge there forwards
//     each GET (edgeproto.MethodKubeGet) to the address and with the credentials its owner
//     configured. The platform holds no credentials for such a cluster.
//
// Both ways end in the same client-go clientset; the edge way just swaps the transport
// (edgetransport.go).
//
// Nothing is mirrored. A view lists the resource it needs (cache.go: paged list, kept for
// cacheTTL, at most maxObjects) and details are cut from those lists, so the only requests the
// API server sees are lists and pod logs.
package kube

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/secrets"
)

const (
	cacheTTL       = 15 * time.Second
	maxObjects     = 5000             // of one resource in one list
	listChunk      = 250              // objects asked for per request; small enough for a tunnel frame through an Edge
	requestTimeout = 20 * time.Second // one request to an API server
	dialTimeout    = 5 * time.Second  // connecting to a direct cluster's API address
	viewTimeout    = 45 * time.Second // everything one console request needs
	testTimeout    = 15 * time.Second
	// edgeParallel is the requests in flight through one Edge, shared by all its clusters
	// (clients.slotsOf). The Edge serves eight at once for everything; the rest is left to
	// inspections and actions.
	edgeParallel = 2
	// edgeBusyRetry is how long edgeTransport waits before asking a busy Edge once more.
	edgeBusyRetry = 300 * time.Millisecond

	defaultPageSize = 100
	maxPageSize     = 500

	defaultLogLines = 200
	maxLogLines     = 2000
	maxLogBytes     = 512 << 10

	maxNameLength       = 80
	maxKubeconfigLength = 256 << 10
	maxTokenLength      = 16 << 10
	maxCALength         = 64 << 10

	sealPurpose = "kube/credentials"
)

// Devices is what the module needs from package devices: the Edges, and a way to ask one.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Module serves /api/v1/kube.
type Module struct {
	store     *store
	box       *secrets.Box
	devices   Devices
	log       *slog.Logger
	clients   *clients
	cache     *cache
	summaries *summaryCache
	health    clusterHealth
}

func New(pool *pgxpool.Pool, box *secrets.Box, devicesModule Devices, log *slog.Logger) *Module {
	m := &Module{store: &store{pool: pool}, box: box, devices: devicesModule, log: log}
	m.clients = newClients(m)
	m.cache = newCache()
	m.summaries = &summaryCache{entries: map[int64]*summaryEntry{}, wait: summaryWait}
	m.health.entries = make(map[int64]healthSnapshot)
	return m
}

func (m *Module) Register(r *httpapi.Router) {
	// Settings (clusters.go). Everybody may list the clusters: the switcher on the page needs them.
	r.Handle("GET /api/v1/kube/clusters", "viewer", m.listClusters)
	r.Handle("POST /api/v1/kube/clusters", "admin", m.createCluster)
	r.Handle("PUT /api/v1/kube/clusters/{id}", "admin", m.updateCluster)
	r.Handle("DELETE /api/v1/kube/clusters/{id}", "admin", m.deleteCluster)
	r.Handle("POST /api/v1/kube/clusters/test", "admin", m.testDraft)
	r.Handle("POST /api/v1/kube/clusters/{id}/test", "admin", m.testCluster)
	r.Handle("GET /api/v1/kube/rbac", "admin", m.rbacManifest)

	// Views (resources.go).
	r.Handle("GET /api/v1/kube/clusters/{id}/overview", "viewer", m.overview)
	r.Handle("GET /api/v1/kube/clusters/{id}/namespaces", "viewer", m.namespaces)
	r.Handle("GET /api/v1/kube/clusters/{id}/nodes", "viewer", m.nodes)
	r.Handle("GET /api/v1/kube/clusters/{id}/nodes/{name}", "viewer", m.node)
	r.Handle("GET /api/v1/kube/clusters/{id}/workloads", "viewer", m.workloads)
	r.Handle("GET /api/v1/kube/clusters/{id}/workloads/{kind}/{namespace}/{name}", "viewer", m.workload)
	r.Handle("GET /api/v1/kube/clusters/{id}/pods", "viewer", m.pods)
	r.Handle("GET /api/v1/kube/clusters/{id}/pods/{namespace}/{name}", "viewer", m.pod)
	// A log is for operators: applications often print connection strings and passwords to stdout.
	r.Handle("GET /api/v1/kube/clusters/{id}/pods/{namespace}/{name}/logs", "operator", m.podLogs)
	r.Handle("GET /api/v1/kube/clusters/{id}/services", "viewer", m.services)
	r.Handle("GET /api/v1/kube/clusters/{id}/ingresses", "viewer", m.ingresses)
	r.Handle("GET /api/v1/kube/clusters/{id}/events", "viewer", m.events)
}
