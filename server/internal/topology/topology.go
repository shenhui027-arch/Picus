// Package topology keeps the graph of what runs where and what talks to what: applications,
// services, workloads, middleware, clusters, hosts, network devices and the links between them.
//
// Sources feed it on a schedule (sources.go): the Tempo service graph, the device list, what
// each Edge sees of its own network, SNMP walks, Kubernetes clusters and Prometheus metrics.
// Package discover turns each report into an Observation. apply.go stores it, merging what several
// sources saw of the same machine into one node. Rows keep their last sighting and go stale with time (graph.go);
// old discovered machines and automatic edges are pruned. The console reads the graph,
// a node's neighbourhood and its blast radius through http.go.
package topology

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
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
	// TopologyDevices is the complete inventory in ascending ID order.
	TopologyDevices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Telemetry is what the topology needs from package telemetry. Errors carry the Chinese reason.
type Telemetry interface {
	Services(ctx context.Context) ([]telemetry.ServiceState, error)
	ServiceGraph(ctx context.Context, window time.Duration) ([]telemetry.GraphEdge, error)
	ActiveServices(ctx context.Context, window time.Duration) ([]telemetry.ServiceID, error)
	TraceChildren(ctx context.Context, service string) ([]string, error)
	ServiceHosts(ctx context.Context) ([]telemetry.ServiceHost, error)
	ServiceWorkloads(ctx context.Context) ([]telemetry.ServiceWorkload, error)
	ExporterRelations(ctx context.Context) ([]telemetry.ExporterRelation, error)
	ScrapeTargets(ctx context.Context) ([]telemetry.ScrapeTarget, error)
}

// Kube is what the topology needs from package kube: what each configured cluster holds.
type Kube interface {
	Inventories(ctx context.Context) ([]kube.Inventory, error)
}

// Incidents is what the topology needs from package incidents.
type Incidents interface {
	Incident(ctx context.Context, id int64) (incidents.Incident, error)
	Active(ctx context.Context, limit int) (incidents.ActiveList, error)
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

	prometheusAddr string
	scrapes        atomic.Pointer[scrapeSnapshot]

	interval      time.Duration // traces, devices, edge; 0: no background discovery
	snmpInterval  time.Duration
	edgeIdleAfter time.Duration
	edgeRetention time.Duration
	tcpRTTMaxRows int
	traceSilence  time.Duration
	traceCursor   time.Time // when the last successful traces run read the service graph; rounds never overlap
	tracedKept    []string  // sorted hosts kept for manual relations in the last traces round
	// freshness and freshnessFactor set the sources' windows (staleAfterFor).
	freshness       map[string]time.Duration
	freshnessFactor int

	agentMaxNodes, agentMaxEdges int

	// Timeouts of the calls to Edges; tests shorten them.
	observeTimeout time.Duration
	probeTimeout   time.Duration
	walkTimeout    time.Duration

	edgeSlots      sync.Map    // device id -> chan struct{}
	edgeCursor     int64       // resume after this device ID; regular discovery rounds never overlap
	edgeIncomplete atomic.Bool // the last round could not read the inventory or persist all outcomes/links
	resources      resourceHistory

	assets assetsCache // the resource pages' reading of the graph
	fusion fusionCache // the view fault groups read (fusion.go)

	handoffs        handoffCache
	serviceLiveness serviceLivenessCache

	traceJoinsMu sync.Mutex
	prevJoins    map[int64]traceJoin // immutable after publication by recordPresence

	// pods are the pod names (lower case) of each cluster as the kube source recently read them,
	// retained briefly after pod recreation so traces reporting a retiring pod still attach to its
	// owning workload instead of spawning a disconnected host node.
	podsMu sync.Mutex
	pods   map[int64]map[string]rememberedPod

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
		store: &store{pool: pool, interval: cfg.Topology.Interval}, auth: authService, box: box,
		devices: devicesModule, telemetry: telemetryModule, incidents: incidentService, log: log,
		interval: cfg.Topology.Interval, snmpInterval: cfg.Topology.SNMPInterval,
		edgeIdleAfter: cfg.Topology.EdgeIdleAfter, edgeRetention: cfg.Topology.EdgeRetention, traceSilence: cfg.Topology.TraceOnlySilence,
		tcpRTTMaxRows: cfg.Topology.TCPRTTMaxRows,
		freshness:     cfg.Topology.Freshness.BySource(), freshnessFactor: cfg.Topology.FreshnessFactor,
		agentMaxNodes: cfg.Topology.AgentMaxNodes, agentMaxEdges: cfg.Topology.AgentMaxEdges,
		observeTimeout: 20 * time.Second, probeTimeout: 60 * time.Second, walkTimeout: 90 * time.Second,
		ctx: ctx, cancel: cancel,
	}
	m.store.previousTraceJoins = m.previousTraceJoins
	if m.tcpRTTMaxRows == 0 {
		m.tcpRTTMaxRows = config.DefaultTCPRTTMaxRows
	}
	if u, err := url.Parse(cfg.Datasources.Prometheus.URL); err == nil && u.Hostname() != "" {
		port := u.Port()
		if port == "" {
			switch u.Scheme {
			case "http":
				port = "80"
			case "https":
				port = "443"
			}
		}
		if port != "" {
			m.prometheusAddr = net.JoinHostPort(u.Hostname(), port)
		}
	}
	if m.interval > 0 {
		m.wg.Add(1)
		go m.loop()
	}
	return m
}

// previousTraceJoins returns the last completed discovery round's address joins.
func (m *Module) previousTraceJoins() map[int64]traceJoin {
	m.traceJoinsMu.Lock()
	defer m.traceJoinsMu.Unlock()
	return m.prevJoins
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
	r.HandleAPIRead("/api/v1/topology/graph", auth.ScopeTopology, m.graphHandler)
	r.HandleAPIRead("/api/v1/topology/map", auth.ScopeTopology, m.mapHandler)
	r.HandleAPIRead("/api/v1/topology/catalog", auth.ScopeTopology, m.catalogHandler)
	r.HandleAPIRead("/api/v1/topology/overrides", auth.ScopeTopology, m.listOverridesHandler)
	r.Handle("POST /api/v1/topology/overrides", "operator", m.saveOverrideHandler)
	r.Handle("DELETE /api/v1/topology/overrides/{id}", "operator", m.deleteOverrideHandler)
	r.HandleAPIRead("/api/v1/topology/layouts/{scope}", auth.ScopeTopology, m.getLayoutHandler)
	r.Handle("PUT /api/v1/topology/layouts/{scope}", "operator", m.putLayoutHandler)
	r.Handle("DELETE /api/v1/topology/layouts/{scope}", "operator", m.deleteLayoutHandler)
	r.HandleAPIRead("/api/v1/topology/nodes/{id}", auth.ScopeTopology, m.nodeHandler)
	r.HandleAPIRead("/api/v1/topology/nodes/{id}/resources", auth.ScopeTopology, m.nodeResourcesHandler)
	r.HandleAPIRead("/api/v1/topology/nodes/{id}/impact", auth.ScopeTopology, m.impactHandler)
	r.Handle("POST /api/v1/topology/nodes", "operator", m.createNodeHandler)
	r.Handle("DELETE /api/v1/topology/nodes/{id}", "operator", m.deleteNodeHandler)
	r.Handle("POST /api/v1/topology/edges", "operator", m.createEdgeHandler)
	r.Handle("DELETE /api/v1/topology/edges/{id}", "operator", m.deleteEdgeHandler)
	r.HandleAPIRead("/api/v1/topology/hosts/{device_id}/containers", auth.ScopeTopology, m.hostContainersHandler)
	r.Handle("GET /api/v1/topology/discovery", "viewer", m.discoveryHandler)
	r.HandleAPIRead("/api/v1/topology/offline", auth.ScopeTopology, m.offlineHandler)
	r.Handle("POST /api/v1/topology/offline/confirm", "operator", m.confirmHandler)
	r.HandleAPIRead("/api/v1/topology/presence/changes", auth.ScopeTopology, m.changesHandler)
	r.Handle("POST /api/v1/topology/discovery/run", "operator", m.runHandler)
	r.Handle("GET /api/v1/topology/snmp-profiles", "admin", m.listProfilesHandler)
	r.Handle("GET /api/v1/topology/vendor-profiles", "viewer", m.vendorProfilesHandler)
	r.Handle("POST /api/v1/topology/snmp-profiles", "admin", m.createProfileHandler)
	r.Handle("PUT /api/v1/topology/snmp-profiles/{id}", "admin", m.updateProfileHandler)
	r.Handle("DELETE /api/v1/topology/snmp-profiles/{id}", "admin", m.deleteProfileHandler)
}

// Stop cancels the discovery in progress and waits for it to end, at most until ctx expires.
func (m *Module) Stop(ctx context.Context) {
	m.mu.Lock()
	m.stopped = true
	m.scrapes.Store(nil)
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

// staleAfterFor is the freshness window of source: how long what it saw stays current. It is the
// window configured for the source, else freshnessFactor of its runs (so one slow run does not
// disconnect anything).
func (m *Module) staleAfterFor(source string) time.Duration {
	if w, ok := m.freshness[source]; ok && w > 0 {
		return w
	}
	interval := m.interval
	if source == string(discover.SourceSNMP) {
		interval = m.snmpInterval
	}
	if interval <= 0 {
		interval = time.Minute // discovery off: what was seen stays current for a while, then its sources are overdue
	}
	return time.Duration(max(m.freshnessFactor, 1)) * interval
}

func (m *Module) health(snap snapshot, devs map[int64]devices.Device) *sourceHealth {
	h := newSourceHealth(snap, m.staleAfterFor, devs)
	h.silence = m.traceSilence
	h.idleAfter = m.edgeIdleAfter
	return h
}
