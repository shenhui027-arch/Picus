// Package assets answers the resource pages' depth: what runs on a host, the incidents and changes
// that concern it, and the database and middleware instances with where they run and who depends on
// them. It collects nothing and stores nothing: every answer is read from the module that owns the
// data, through that module's exported functions, and is cut to what the caller may see by that
// module's own rule.
package assets

import (
	"context"
	"log/slog"
	"time"

	"picus/internal/auth"
	"picus/internal/home"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/topology"
)

const (
	// incidentWindow is how far back resolved and closed incidents are still "recent".
	incidentWindow = 7 * 24 * time.Hour
	// Resolve at most this many scoped candidates per request. One extra detects continuation.
	maxScanned = 200
	// maxRelated is how many related incidents one answer lists.
	maxRelated = 50

	defaultPageSize = 50
	maxPageSize     = 200
)

type (
	Topology interface {
		Assets(ctx context.Context) (*topology.Assets, error)
		AssetsHaving(ctx context.Context, id int64) (*topology.Assets, error)
		ServiceIdentities(ctx context.Context) ([]topology.ServiceIdentity, error)
	}
	Incidents interface {
		AssetCandidates(ctx context.Context, scope incidents.AssetScope, since time.Time, after *incidents.AssetCursor, limit int) ([]incidents.Incident, error)
	}
	Changes interface {
		// DeviceChanges is the overview's recent-changes feed narrowed to one device, cut by role there.
		DeviceChanges(ctx context.Context, user auth.User, deviceID int64) home.ChangeFeed
	}
)

type Module struct {
	topology  Topology
	incidents Incidents
	changes   Changes
	log       *slog.Logger
}

func New(topologyModule Topology, incidentService Incidents, changes Changes, log *slog.Logger) *Module {
	return &Module{topology: topologyModule, incidents: incidentService, changes: changes, log: log}
}

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/assets/hosts/{id}/workloads", "viewer", m.hostWorkloads)
	r.Handle("GET /api/v1/assets/hosts/{id}/incidents", "viewer", m.hostIncidents)
	r.Handle("GET /api/v1/assets/hosts/{id}/changes", "viewer", m.hostChanges)
	r.Handle("GET /api/v1/assets/middleware", "viewer", m.middlewareList)
	r.Handle("GET /api/v1/assets/middleware/{id}", "viewer", m.middlewareDetail)
	r.Handle("GET /api/v1/assets/middleware/{id}/incidents", "viewer", m.middlewareIncidents)
	r.Handle("GET /api/v1/assets/services", "viewer", m.services)
	r.Handle("GET /api/v1/assets/services/{id}", "viewer", m.service)
	r.Handle("GET /api/v1/assets/services/{id}/incidents", "viewer", m.serviceIncidents)
	r.Handle("GET /api/v1/assets/services/{id}/changes", "viewer", m.serviceChanges)
}

// The states of an answer about a host.
const (
	stateOK = "ok"
	// stateNotInTopology: the device exists but discovery has not made its host node yet (or it was
	// removed); the lists are empty because nothing can be told, not because nothing is there.
	stateNotInTopology = "not_in_topology"
)
