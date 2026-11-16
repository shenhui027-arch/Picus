// Package topology keeps the graph of what runs where and what talks to what: applications,
// services, workloads, middleware, clusters, hosts, network devices and the links between them.
//
// Five sources feed it on a schedule (sources.go): the Tempo service graph, the device list, what
// each Edge sees of its own network, SNMP walks done through an Edge, and the Kubernetes clusters. Package discover turns
// each report into an Observation; apply.go stores it, merging what several sources saw of the
// same machine into one node. Rows keep their last sighting and go stale with time (graph.go);
// old discovered machines and automatic edges are pruned. The console reads the graph,
// a node's neighbourhood and its blast radius through http.go.
package topology

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/kube"
	"picus/internal/secrets"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// Devices is what the topology needs from package devices.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Telemetry is what the topology needs from package telemetry. Errors carry the Chinese reason.
type Telemetry interface {
	Services(ctx context.Context) ([]telemetry.ServiceState, error)
	ServiceGraph(ctx context.Context) ([]telemetry.GraphEdge, error)
	ServiceHosts(ctx context.Context) ([]telemetry.ServiceHost, error)
	ServiceWorkloads(ctx context.Context) ([]telemetry.ServiceWorkload, error)
}

// Kube is what the topology needs from package kube: what each configured cluster holds.
type Kube interface {
	Inventories(ctx context.Context) ([]kube.Inventory, error)
}

// Incidents is what the topology needs from package incidents.
type Incidents interface {
	Incident(ctx context.Context, id int64) (incidents.Incident, error)
}

// firstRunDelay leaves the server time to settle (Edges reconnect) before the first discovery round.
const firstRunDelay = 10 * time.Second

// Module serves /api/v1/topology and runs discovery in the background.
type Module struct {
	store     *store
	auth      *auth.Service
	box       *secrets.Box
	devices   Devices
	telemetry Telemetry
	incidents Incidents
	kube      Kube // nil: no cluster source; guarded by mu
	log       *slog.Logger

	interval     time.Duration // traces, devices, edge; 0: no background discovery
	snmpInterval time.Duration
	staleAfter   time.Duration

	// Timeouts of the calls to Edges; tests shorten them.
	observeTimeout time.Duration
	probeTimeout   time.Duration
	walkTimeout    time.Duration

	edgeSlots sync.Map // device id -> chan struct{}

	assets assetsCache // the resource pages' reading of the graph

	// pods are the pod names (lower case) of each cluster as the kube source last read them, for
	// the traces source to tell pods from machines without asking the clusters itself.
	podsMu sync.Mutex
	pods   map[int64]map[string]bool
	// containerNames are, per device, the names a process in one of its containers may report as
	// host.name (short id, name, pod), as its Edge last listed them; guarded by podsMu.
	containerNames map[int64][]string

	mu      sync.Mutex
	running bool // a discovery round is in progress
	stopped bool

	ctx    context.Context // cancelled by Stop; every round runs under it
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New starts the background discovery loop unless cfg.Topology.Interval is 0.
func New(pool *pgxpool.Pool, authService *auth.Service, box *secrets.Box, devicesModule Devices, telemetryModule Telemetry,
	incidentService Incidents, cfg config.Config, log *slog.Logger) *Module {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Module{
		store: &store{pool: pool}, auth: authService, box: box,
		devices: devicesModule, telemetry: telemetryModule, incidents: incidentService, log: log,
		interval: cfg.Topology.Interval, snmpInterval: cfg.Topology.SNMPInterval, staleAfter: cfg.Topology.StaleAfter,
		observeTimeout: 20 * time.Second, probeTimeout: 60 * time.Second, walkTimeout: 90 * time.Second,
		ctx: ctx, cancel: cancel,
	}
	if m.interval > 0 {
		m.wg.Add(1)
		go m.loop()
	}
	return m
}

// UseKube adds the Kubernetes clusters as a source. Call it before the first discovery round.
func (m *Module) UseKube(k Kube) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kube = k
}

// kubeSource is the cluster source, nil when there is none.
func (m *Module) kubeSource() Kube {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.kube
}

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/topology/graph", "viewer", m.graphHandler)
	r.Handle("GET /api/v1/topology/nodes/{id}", "viewer", m.nodeHandler)
	r.Handle("GET /api/v1/topology/nodes/{id}/impact", "viewer", m.impactHandler)
	r.Handle("POST /api/v1/topology/nodes", "operator", m.createNodeHandler)
	r.Handle("DELETE /api/v1/topology/nodes/{id}", "operator", m.deleteNodeHandler)
	r.Handle("POST /api/v1/topology/edges", "operator", m.createEdgeHandler)
	r.Handle("DELETE /api/v1/topology/edges/{id}", "operator", m.deleteEdgeHandler)
	r.Handle("GET /api/v1/topology/hosts/{device_id}/containers", "viewer", m.hostContainersHandler)
	r.Handle("GET /api/v1/topology/discovery", "viewer", m.discoveryHandler)
	r.Handle("POST /api/v1/topology/discovery/run", "operator", m.runHandler)
	r.Handle("GET /api/v1/topology/snmp-profiles", "admin", m.listProfilesHandler)
	r.Handle("POST /api/v1/topology/snmp-profiles", "admin", m.createProfileHandler)
	r.Handle("PUT /api/v1/topology/snmp-profiles/{id}", "admin", m.updateProfileHandler)
	r.Handle("DELETE /api/v1/topology/snmp-profiles/{id}", "admin", m.deleteProfileHandler)
}

// Stop cancels the discovery in progress and waits for it to end, at most until ctx expires.
func (m *Module) Stop(ctx context.Context) {
	m.mu.Lock()
	m.stopped = true
	m.mu.Unlock()
	m.cancel()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		m.log.Warn("topology discovery did not stop in time")
	}
}

// staleAfterFor is how long an observation by source stays current: the configured window, but
// never less than three runs of that source, so one slow or failed run does not grey the graph.
func (m *Module) staleAfterFor(source string) time.Duration {
	interval := m.interval
	if source == string(discover.SourceSNMP) {
		interval = m.snmpInterval
	}
	return max(m.staleAfter, 3*interval)
}
