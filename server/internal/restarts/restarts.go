// Package restarts keeps a record of every time a systemd service, a container, a Kubernetes pod's
// container or a bare process went down and came back (or was given up on): when it went down,
// when it came back, how (exit code, signal, OOM, ...), what brought it back (the service manager,
// a person) and how sure the times are. A crash restart policy hides between two looks is never
// silent: an abnormal restart opens an incident even when the object came straight back.
//
// Where records come from (collect.go):
//
//   - Edges: every interval the server asks each online Edge for the records it has not taken yet
//     (restarts.list, edgeproto/restarts.go), together with whether each form can be observed there
//     and the stretches it could not. An Edge too old for the method counts as "cannot observe".
//   - Kubernetes: the pods of every configured cluster (package kube); a container's restart
//     counter that went up is a restart, its last termination says when and why.
//
// Records are idempotent: one restart of one object is one row however often it is reported (by
// its up time, or by its down time while it did not come back). Whether a host's form could be
// observed is kept apart (observers, gaps, the time it was last read), so that a quiet stretch can
// be told "no restart" from "could not see" (Coverage).
package restarts

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/kube"
	"picus/internal/topology"
)

// Devices is what the module needs from package devices.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Kube is what the module needs from package kube.
type Kube interface {
	Restarts(ctx context.Context) ([]kube.ClusterRestarts, error)
}

// Topology is what the module needs from package topology.
type Topology interface {
	ResolveNodes(ctx context.Context, refs []topology.NodeRef) (map[topology.NodeRef]int64, error)
	RestartScopes(ctx context.Context, ids []int64) (map[int64]topology.RestartScope, error)
}

// Incidents is what the module needs from package incidents.
type Incidents interface {
	Open(ctx context.Context, tx pgx.Tx, in incidents.NewIncident) (incidents.Incident, error)
	ResolveSystem(ctx context.Context, tx pgx.Tx, id int64, text string, quiet bool) error
	Incident(ctx context.Context, id int64) (incidents.Incident, error)
	IncidentIn(ctx context.Context, tx pgx.Tx, id int64) (incidents.Incident, error)
}

const (
	// pullInterval paces the Edges and the clusters.
	pullInterval = 30 * time.Second
	// edgeConcurrency is how many Edges are asked at once; callTimeout bounds one call.
	edgeConcurrency = 8
	callTimeout     = 15 * time.Second
	// maxPullsPerRound bounds the calls to one Edge in one round when it keeps answering More.
	maxPullsPerRound = 10
	// incidentAge: a record whose restart is older than this when it arrives (the first read of a
	// cluster, an Edge back after days) is kept without an incident.
	incidentAge = 24 * time.Hour
	pruneEvery  = 24 * time.Hour
)

// Options configure the module.
type Options struct {
	Config config.Restarts
	// Location is the site's time zone, in which incident texts give times.
	Location *time.Location
	// Interval paces the background pulls; 0 runs none (tests call round themselves).
	Interval time.Duration
}

// Module serves /api/v1/restarts and pulls records in the background.
type Module struct {
	pool      *pgxpool.Pool
	devices   Devices
	topology  Topology
	incidents Incidents
	opts      Options
	log       *slog.Logger

	mu           sync.Mutex
	kube         Kube                       // nil: no clusters; guarded by mu
	pending      map[string]map[string]bool // object keys waiting to come back, by host; guarded by mu
	checkOffsets map[int64]int              // next deletion check by device; guarded by mu

	lastPrune time.Time // touched by the loop only

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New starts the background loop unless opts.Interval is 0.
func New(pool *pgxpool.Pool, devicesModule Devices, topologyModule Topology, incidentService Incidents, opts Options, log *slog.Logger) *Module {
	ctx, cancel := context.WithCancel(context.Background())
	if opts.Location == nil {
		opts.Location = time.UTC
	}
	m := &Module{pool: pool, devices: devicesModule, topology: topologyModule, incidents: incidentService, opts: opts, log: log,
		pending: map[string]map[string]bool{}, checkOffsets: map[int64]int{}, ctx: ctx, cancel: cancel}
	if opts.Interval > 0 {
		m.wg.Add(1)
		go m.loop()
	}
	return m
}

// DefaultInterval is the interval main uses.
const DefaultInterval = pullInterval

// UseKube adds the Kubernetes clusters as a source.
func (m *Module) UseKube(k Kube) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.kube = k
}

func (m *Module) kubeSource() Kube {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.kube
}

// Stop ends the background loop and waits for the round in progress, at most until ctx ends.
func (m *Module) Stop(ctx context.Context) {
	m.cancel()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// loop runs a round every opts.Interval until Stop, the first one right away.
func (m *Module) loop() {
	defer m.wg.Done()
	tick := time.NewTicker(m.opts.Interval)
	defer tick.Stop()
	for {
		m.round(m.ctx)
		select {
		case <-m.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// round pulls the Edges and the clusters side by side, settles stable loops after both finish,
// and prunes once every pruneEvery.
func (m *Module) round(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); m.pullEdges(ctx) }()
	if k := m.kubeSource(); k != nil {
		wg.Add(1)
		go func() { defer wg.Done(); m.pullKube(ctx, k) }()
	}
	wg.Wait()
	if ctx.Err() == nil {
		m.settleStable(ctx)
	}
	if ctx.Err() == nil && time.Since(m.lastPrune) >= pruneEvery {
		if err := m.prune(ctx); err != nil {
			if ctx.Err() == nil {
				m.log.Warn("清理过期重启记录失败", "error", err)
			}
		} else {
			m.lastPrune = time.Now()
		}
	}
}

// settleStable resolves an object's open loop incidents together once its latest run has lasted
// at least LoopWindow, its host reports no pending restart for it, and the stable stretch is observed.
// An observation gap can start a new stretch only with positive evidence the object is running.
// Coverage also requires a successful host pull within two pull intervals; stale data never proves stability.
func (m *Module) settleStable(ctx context.Context) {
	list, err := stableLoopIncidents(ctx, m.pool)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("恢复已稳定对象的事件失败", "error", err)
		}
		return
	}
	byObject := map[string][]stableLoop{}
	for _, item := range list {
		byObject[item.ObjectKey] = append(byObject[item.ObjectKey], item)
	}
	now := time.Now().UTC()
	window := m.opts.Config.LoopWindow
	for objectKey, loops := range byObject {
		if ctx.Err() != nil {
			return
		}
		parts := strings.SplitN(objectKey, "/", 3)
		if len(parts) != 3 {
			m.log.Debug("重启事件未恢复：对象键无效", "object", objectKey)
			continue
		}
		form := parts[0]
		host := "device:" + parts[1]
		if form == FormPod {
			host = "kube:" + parts[1]
		}
		// An Edge not pulled since this server started has said nothing about what it is waiting on.
		m.mu.Lock()
		waiting, known := m.pending[host]
		pending := waiting[objectKey]
		m.mu.Unlock()
		if !known && form != FormPod {
			m.log.Debug("重启事件未恢复：尚未完成设备拉取", "object", objectKey)
			continue
		}
		if pending {
			m.log.Debug("重启事件未恢复：对象仍待拉起", "object", objectKey)
			continue
		}
		if loops[0].UpAt == nil {
			m.log.Debug("重启事件未恢复：最新记录没有拉起时间", "object", objectKey)
			continue
		}
		start := *loops[0].UpAt
		if now.Sub(start) < window {
			m.log.Debug("重启事件未恢复：拉起后未满稳定窗口", "object", objectKey, "start", start)
			continue
		}
		refs := []ObjectRef{{Key: objectKey}}
		coverage, err := m.Coverage(ctx, start, now, refs)
		if err != nil {
			if ctx.Err() == nil {
				m.log.Warn("恢复已稳定对象的事件失败", "object", objectKey, "error", err)
			}
			continue
		}
		var cursor edgeCursor
		if form != FormPod {
			if _, _, err := loadCursor(ctx, m.pool, host, &cursor); err != nil {
				if ctx.Err() == nil {
					m.log.Warn("读取稳定恢复游标失败", "object", objectKey, "error", err)
				}
				continue
			}
		}
		gapEnd := start
		for _, gap := range coverage.Missing {
			if strings.HasPrefix(gap.Reason, "gap:") && gap.To != nil && gap.To.After(gapEnd) {
				gapEnd = *gap.To
			}
		}
		if gapEnd.After(start) {
			start = gapEnd
			i := slices.IndexFunc(cursor.Running, func(item edgeproto.RestartRunning) bool {
				return item.Form == form && item.Object == parts[2] && item.At.After(gapEnd) && !item.Since.IsZero()
			})
			running := i >= 0
			if running && cursor.Running[i].Since.After(start) {
				start = cursor.Running[i].Since
			}
			if form == FormPod {
				var cluster kubeCursor
				if _, _, err := loadCursor(ctx, m.pool, host, &cluster); err != nil {
					if ctx.Err() == nil {
						m.log.Warn("读取稳定恢复游标失败", "object", objectKey, "error", err)
					}
					continue
				}
				running = cluster.Containers[parts[2]].Running
			}
			if !running {
				m.log.Debug("重启事件未恢复：缺口后未确认对象在运行", "object", objectKey, "gap_end", gapEnd)
				continue
			}
			if now.Sub(start) < window {
				m.log.Debug("重启事件未恢复：本次运行未满稳定窗口", "object", objectKey, "start", start)
				continue
			}
			coverage, err = m.Coverage(ctx, start, now, refs)
			if err != nil {
				if ctx.Err() == nil {
					m.log.Warn("恢复已稳定对象的事件失败", "object", objectKey, "error", err)
				}
				continue
			}
		}
		if coverage.State != CoverageObserved {
			m.log.Debug("重启事件未恢复：观察覆盖不完整", "object", objectKey, "coverage", coverage.State, "missing", coverage.Missing)
			continue
		}
		through := coverage.Through
		if at, ok := cursor.FormThrough[form]; ok {
			through = &at
		}
		if through == nil || through.Before(start.Add(window)) {
			m.log.Debug("重启事件未恢复：观察记录未追平窗口", "object", objectKey, "through", through, "window_end", start.Add(window))
			continue
		}
		minutes := int(now.Sub(start) / time.Minute)
		duration := fmt.Sprintf("%d 分", minutes)
		if minutes >= 60 {
			duration = fmt.Sprintf("%d 小时 %d 分", minutes/60, minutes%60)
		}
		text := "对象已连续稳定运行 " + duration + "，事件自动恢复"
		err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			for _, item := range loops {
				if err := m.incidents.ResolveSystem(ctx, tx, item.IncidentID, text, !m.opts.Config.Loop.Notify); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil && ctx.Err() == nil {
			m.log.Warn("恢复已稳定对象的事件失败", "object", objectKey, "error", err)
		}
	}
}

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/restarts", "viewer", m.listHandler)
	r.Handle("GET /api/v1/restarts/summary", "viewer", m.summaryHandler)
	r.Handle("GET /api/v1/restarts/observers", "viewer", m.observersHandler)
}
