// Package home answers the overview page: how the estate is doing right now, what is on fire, what
// changed lately and what waits for the person looking. It collects nothing of its own. Every figure
// comes from the module that owns it, through that module's exported functions, and each source is
// read on its own clock: one that fails or is slow is reported as failed and the rest still answer.
package home

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/assistant"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/inspections"
	"picus/internal/investigate"
	"picus/internal/kube"
	"picus/internal/telemetry"
	"picus/internal/terminal"
	"picus/internal/topology"
	"picus/internal/workflows"
)

// sourceTimeout bounds one source's read. The page refreshes on a timer, so a slow source is better
// shown as failed now and tried again than waited for.
const sourceTimeout = 4 * time.Second

// The states of one source or one asset class.
const (
	StateOK     = "ok"
	StateAbsent = "absent" // nothing of this kind is connected: no cluster added, no data source configured
	StateError  = "error"  // the read failed or ran out of time
)

// What the page needs from each module. Every method is one bounded read; none is called per item.
type (
	Devices interface {
		Devices(ctx context.Context) ([]devices.Device, error)
		Events(ctx context.Context, deviceID int64, since time.Time, limit int) ([]devices.Event, error)
	}
	Kube interface {
		// Summaries is one entry per connected cluster; an unreadable cluster carries its reason.
		Summaries(ctx context.Context) ([]kube.ClusterSummary, error)
	}
	Topology interface {
		NetworkDevices(ctx context.Context) (topology.NetworkSummary, error)
		MiddlewareCount(ctx context.Context) (int, time.Time, error)
	}
	Telemetry interface {
		Services(ctx context.Context) ([]telemetry.ServiceState, error)
	}
	Sources interface {
		Source(name string) config.Component
	}
	Incidents interface {
		ActiveGroupCount(ctx context.Context) (int, error)
		Overview(ctx context.Context, incidentLimit, alertLimit int) (incidents.Overview, error)
		Search(ctx context.Context, q incidents.Query, limit int) (items []incidents.Incident, total int, err error)
	}
	Investigations interface {
		// Latest is the newest report of each of the incidents, in one query.
		Latest(ctx context.Context, incidentIDs []int64) (map[int64]investigate.Brief, error)
		SearchReports(ctx context.Context, keyword string, limit int) ([]investigate.ReportMatch, int, error)
	}
	Actions interface {
		// Awaiting is the pending, unexpired requests user may decide (never their own), oldest first.
		Awaiting(ctx context.Context, user auth.User, limit int) (items []actions.Request, total int, err error)
		// Turned is user's own requests that were rejected or expired since the given time, newest first.
		Turned(ctx context.Context, user auth.User, since time.Time, limit int) ([]actions.Request, error)
		// Executed is the requests that ran on a machine (succeeded, failed or unknown) since the given
		// time, newest first. Terminal windows are access, not a change, and are left out.
		Executed(ctx context.Context, since time.Time, limit int) ([]actions.Request, error)
		// ExecutedOn is Executed for one device.
		ExecutedOn(ctx context.Context, deviceID int64, since time.Time, limit int) ([]actions.Request, error)
	}
	Workflows interface {
		// RecentRuns is the runs that started since the given time, newest first, across all workflows.
		RecentRuns(ctx context.Context, since time.Time, limit int) ([]workflows.Run, error)
	}
	Inspections interface {
		// Failing is the tasks whose latest run failed or found failing checks.
		Failing(ctx context.Context, limit int) (items []inspections.Task, total int, err error)
	}
	Terminal interface {
		// OpenWindows is the windows user asked for that are still open.
		OpenWindows(ctx context.Context, user auth.User) ([]terminal.Window, error)
		// WindowsOn is the windows on one device that started since the given time, newest first, as
		// far as user may see them (the rule of the terminal module's own list).
		WindowsOn(ctx context.Context, user auth.User, deviceID int64, since time.Time, limit int) ([]terminal.Window, error)
	}
	Audit interface {
		AuditLog(ctx context.Context, filter auth.AuditFilter) ([]auth.AuditEntry, int, error)
		Users(ctx context.Context) ([]auth.UserRow, error)
	}
	Assistant interface {
		SearchConversations(ctx context.Context, user auth.User, keyword string, limit int) ([]assistant.Conversation, int, error)
	}
	Security interface {
		OpenFindingCounts(ctx context.Context) (total, highRisk int, enabled bool, err error)
	}
)

// Deps is everything the overview reads from.
type Deps struct {
	Devices        Devices
	Kube           Kube
	Topology       Topology
	Telemetry      Telemetry
	Sources        Sources
	Incidents      Incidents
	Investigations Investigations
	VisibleReports func(context.Context, auth.User) (int, error)
	Actions        Actions
	Workflows      Workflows
	Inspections    Inspections
	Terminal       Terminal
	Audit          Audit
	Assistant      Assistant
	Security       Security
	SkillCount     func() int
	Pool           *pgxpool.Pool
}

type Module struct {
	deps          Deps
	log           *slog.Logger
	servicesCache serviceCache
	navCache      navCountsCache
}

func New(deps Deps, log *slog.Logger) *Module {
	return &Module{deps: deps, log: log}
}

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/home/assets", "viewer", m.assets)
	r.Handle("GET /api/v1/home/incidents", "viewer", m.incidents)
	r.Handle("GET /api/v1/home/changes", "viewer", m.changes)
	r.Handle("GET /api/v1/home/changes/summary", "viewer", m.changesSummary)
	r.Handle("GET /api/v1/home/todo", "viewer", m.todo)
	r.Handle("GET /api/v1/nav/counts", "viewer", m.navCounts)
	r.Handle("GET /api/v1/nav/search", "viewer", m.navSearch)
}

// Source says how one of a block's sources fared, so the page can mark the part that is missing.
type Source struct {
	Name  string `json:"name"`
	State string `json:"state"` // StateOK or StateError
}

// read runs one source under sourceTimeout and logs its failure. It reports whether the read worked.
// A cancelled request (the browser left) is not a failure worth logging.
func (m *Module) read(ctx context.Context, source string, fn func(ctx context.Context) error) bool {
	readCtx, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	err := fn(readCtx)
	if err == nil {
		err = readCtx.Err()
	}
	if err != nil && ctx.Err() == nil {
		m.log.Warn("home source failed", "source", source, "error", err)
	}
	return err == nil
}
