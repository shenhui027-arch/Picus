package kube

import (
	"context"
	"sync"
	"time"
)

const healthWriteInterval = time.Minute

type healthSnapshot struct {
	revision, checkedAt, writeAt time.Time
	status, version              string
	params                       map[string]any
}

type clusterHealth struct {
	mu      sync.Mutex
	entries map[int64]healthSnapshot
}

func (h *clusterHealth) forget(id int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.entries, id)
}

func (h *clusterHealth) latest(r row) row {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.overlay(r)
}

func (h *clusterHealth) overlay(r row) row {
	snapshot := h.entries[r.ID]
	if snapshot.revision.Equal(r.UpdatedAt) && !snapshot.checkedAt.IsZero() &&
		(r.CheckedAt == nil || snapshot.checkedAt.After(*r.CheckedAt)) {
		r.Status, r.StatusParams, r.Version = snapshot.status, snapshot.params, snapshot.version
		r.CheckedAt = &snapshot.checkedAt
	}
	return r
}

// observe takes the probe's start time so a slow probe cannot supersede a newer observation.
// Repeated observations advance the in-memory timestamp and only occasionally write to storage.
func (h *clusterHealth) observe(r row, started time.Time, result TestResult, manual bool) (row, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	current := h.entries[r.ID]
	r = h.overlay(r)
	if current.revision.After(r.UpdatedAt) || r.CheckedAt != nil && !started.After(*r.CheckedAt) {
		return r, false
	}
	status, params := "ok", map[string]any{}
	if !result.OK {
		status = "failed"
		if result.Reason != nil {
			status = result.Reason.Code
			if result.Reason.Params != nil {
				params = result.Reason.Params
			}
		}
	}
	version := r.Version
	if manual {
		version = result.Version
	}
	writeAt := started
	if current.revision.Equal(r.UpdatedAt) {
		writeAt = current.writeAt
	} else if r.CheckedAt != nil {
		writeAt = *r.CheckedAt
	}
	write := manual || status != r.Status || started.Sub(writeAt) >= healthWriteInterval
	if write {
		writeAt = started
	}
	h.entries[r.ID] = healthSnapshot{r.UpdatedAt, started, writeAt, status, version, params}
	r.Status, r.StatusParams, r.Version, r.CheckedAt = status, params, version, &started
	return r, write
}

// PostgreSQL stores timestamps at microsecond precision.
func probeTime() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func (m *Module) recordHealth(ctx context.Context, r row, started time.Time, result TestResult, manual bool) row {
	r, write := m.health.observe(r, started, result, manual)
	if write {
		persist := func(ctx context.Context) {
			ctx, cancel := context.WithTimeout(ctx, testTimeout)
			defer cancel()
			if err := m.store.recordHealth(ctx, r); err != nil {
				m.log.Error("record kube cluster health", "cluster", r.ID, "error", err)
			}
		}
		if manual {
			persist(ctx)
		} else {
			go persist(context.WithoutCancel(ctx))
		}
	}
	return r
}

// Only fresh resource reads can change connection health. A resource-specific error carries no
// conclusion about cluster health, and a caller canceling its request is not a failed probe.
func (m *Module) recordResourceHealth(ctx context.Context, r row, started time.Time, err error, resource string) {
	reason := reasonOf(err, resource)
	if reason != nil {
		switch reason.Code {
		case "unreachable", "unavailable", "tls", "unauthorized", "not_kubernetes",
			"edge_offline", "edge_missing", "edge_outdated", "edge_not_configured":
		default:
			return
		}
	}
	m.recordHealth(ctx, r, started, TestResult{OK: err == nil, Reason: reason}, false)
}
