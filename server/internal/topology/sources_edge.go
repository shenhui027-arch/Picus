package topology

import (
	"context"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

const (
	edgeNotScheduled = "edge_not_scheduled"
	edgeTimeout      = "edge_timeout"
)

// Backlog includes every online device still awaiting a successful report.
// NotScheduled and TimedOut describe distinct subsets of that backlog.
type edgeQuality struct {
	Status                string     `json:"status"`
	Backlog               int        `json:"backlog"`
	NotScheduled          int        `json:"not_scheduled"`
	TimedOut              int        `json:"timed_out"`
	NeverSucceeded        int        `json:"never_succeeded"`
	OldestSuccessAt       *time.Time `json:"oldest_success_at"`
	OldestUnsuccessfulAt  *time.Time `json:"oldest_unsuccessful_at"`
	WorstSampleAgeSeconds *int64     `json:"worst_sample_age_seconds"`
}

// runs has already been filtered to the current online inventory by discoveryHandler.
// A newly online device can have no row. It contributes to the backlog, never to
// the worst measured age: there is no sample to date in that case.
func (m *Module) edgeQuality(runs []run, online map[string]bool, now time.Time) *edgeQuality {
	q := &edgeQuality{Status: "unknown", Backlog: len(online), NeverSucceeded: len(online)}
	if len(online) == 0 || len(runs) == 0 {
		return q
	}
	staleBefore := now.Add(-m.staleAfterFor(string(discover.SourceEdge)))
	partial := m.edgeIncomplete.Load()
	failed := 0
	for _, r := range runs {
		if at := r.LastSuccessAt; at != nil {
			q.NeverSucceeded--
			if q.OldestSuccessAt == nil || at.Before(*q.OldestSuccessAt) {
				q.OldestSuccessAt = at
			}
		}
		if at := r.UnsuccessfulSince; at != nil && (q.OldestUnsuccessfulAt == nil || at.Before(*q.OldestUnsuccessfulAt)) {
			q.OldestUnsuccessfulAt = at
		}
		if r.FinishedAt == nil {
			continue // first run or an in-flight retry, even if the previous attempt was OK
		}
		if r.OK {
			if r.LastSuccessAt == nil || r.LastSuccessAt.Before(staleBefore) {
				continue
			}
			q.Backlog--
			for _, note := range r.Notes {
				if note.Code == "section_missing" || note.Code == "section_incomplete" || note.Code == "section_truncated" {
					partial = true
				}
			}
			continue
		}
		failed++
		if r.Error != nil {
			switch r.Error.Code {
			case edgeNotScheduled:
				q.NotScheduled++
			case edgeTimeout:
				q.TimedOut++
			}
		}
	}
	if q.OldestSuccessAt != nil {
		age := max(int64(0), int64(now.Sub(*q.OldestSuccessAt)/time.Second))
		q.WorstSampleAgeSeconds = &age
	}
	switch {
	case q.NotScheduled > 0:
		q.Status = readPartial
	case failed == len(online):
		q.Status = readFailed
	case q.Backlog > 0 || partial:
		q.Status = readPartial
	default:
		q.Status = readComplete
	}
	return q
}

// Host reports get the first 100s of a two-minute round. Allow another 10s for
// their writes, then 10s for links. A shorter parent deadline scales all three.
func (m *Module) runEdges(ctx context.Context, kubeLinks ...<-chan []discover.Cluster) {
	ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
	defer cancel()
	end, _ := ctx.Deadline()
	reserve := time.Until(end) / 6
	writeCtx, cancelWrites := context.WithDeadline(ctx, end.Add(-reserve/2))
	defer cancelWrites()
	scanCtx, cancelScan := context.WithDeadline(writeCtx, end.Add(-reserve))
	defer cancelScan()
	list, err := m.devices.TopologyDevices(scanCtx)
	if err != nil {
		m.edgeIncomplete.Store(true)
		if ctx.Err() == nil {
			m.log.Error("list devices for topology", "error", err)
		}
		return
	}
	// Slow optional hints must not consume every slot's collection budget.
	hintCtx, cancelHints := context.WithTimeout(scanCtx, reserve/2)
	services, strong := m.edgeHints(hintCtx)
	cancelHints()
	links, stored := m.pollEdges(scanCtx, writeCtx, list, services, strong)
	if len(links) > 0 {
		var clusters []discover.Cluster
		if len(kubeLinks) > 0 {
			// Take already available clusters even if the poll deadline just expired.
			select {
			case clusters = <-kubeLinks[0]:
			default:
				select {
				case clusters = <-kubeLinks[0]:
				case <-scanCtx.Done():
					stored = false
				}
			}
		}
		if !m.applyEdgeLinks(ctx, links, clusters) {
			stored = false
		}
	}
	if err := m.store.removeInfrastructureServices(ctx); err != nil && ctx.Err() == nil {
		m.log.Warn("remove topology infrastructure services", "error", err)
	}
	m.edgeIncomplete.Store(!stored || ctx.Err() != nil)
}

func (m *Module) edgeHints(ctx context.Context) ([]discover.ServiceHost, []discover.KnownService) {
	// Optional: without them containers are still drawn, only not tied to the services in them.
	var services []discover.ServiceHost
	if hosts, err := m.telemetry.ServiceHosts(ctx); err != nil {
		if ctx.Err() == nil {
			m.log.Warn("list service hosts for containers", "error", err)
		}
	} else {
		for _, h := range hosts {
			services = append(services, discover.ServiceHost{Service: h.Service, Namespace: h.Namespace, Environment: h.Environment, Host: h.Host})
		}
	}
	// Optional: without them inferred services keep the keys they were inferred with.
	strong, err := m.store.knownServices(ctx)
	if err != nil && ctx.Err() == nil {
		m.log.Warn("load known services for inferred identities", "error", err)
	}
	byService := make(map[telemetry.ServiceID][]string, len(services))
	for _, h := range services {
		key := telemetry.ServiceID{Name: h.Service, Namespace: h.Namespace, Environment: h.Environment}
		byService[key] = append(byService[key], h.Host)
	}
	for i, k := range strong {
		key := telemetry.ServiceID{Name: k.Name, Namespace: k.Namespace, Environment: k.Environment}
		strong[i].HostNames = append(k.HostNames, byService[key]...)
	}
	return services, strong
}

// An ID cursor survives renames and a disappearing cursor device.
func (m *Module) edgeQueue(list []devices.Device) []*devices.Device {
	queue := make([]*devices.Device, 0, len(list))
	for i := range list {
		if list[i].Status == "online" {
			queue = append(queue, &list[i])
		}
	}
	start := sort.Search(len(queue), func(i int) bool { return queue[i].ID > m.edgeCursor })
	return append(queue[start:], queue[:start]...)
}

func (m *Module) pollEdges(scanCtx, writeCtx context.Context, list []devices.Device, services []discover.ServiceHost, strong []discover.KnownService) ([]discover.HostLinks, bool) {
	queue := m.edgeQueue(list)
	sem := make(chan struct{}, edgeConcurrency)
	var wg sync.WaitGroup
	var linksMu sync.Mutex
	var links []discover.HostLinks
	var unrecorded atomic.Bool
	scheduled := 0
	end, _ := scanCtx.Deadline()
edgeLoop:
	for _, d := range queue {
		select {
		case sem <- struct{}{}:
		case <-scanCtx.Done():
			break edgeLoop
		}
		// The semaphore and the deadline can become ready at the same instant.
		if scanCtx.Err() != nil {
			<-sem
			break
		}
		// Revisit any final wave that received less than a full RPC timeout.
		// The first wave always advances, even under a very short parent deadline.
		if scheduled < edgeConcurrency || time.Until(end) >= m.observeTimeout {
			m.edgeCursor = d.ID
		}
		scheduled++
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			stored := m.record(writeCtx, string(discover.SourceEdge), strconv.FormatInt(d.ID, 10), d.Name, func(ctx context.Context) (outcome, error) {
				var seen edgeproto.HostObservation
				started := time.Now().UTC()
				if err := m.callEdge(scanCtx, d.ID, edgeproto.MethodTopologyObserve, nil, m.observeTimeout, &seen); err != nil {
					return outcome{}, err
				}
				received := time.Now().UTC()
				if err := m.store.recordTCPRTTHistory(ctx, d.ID, received, seen); err != nil && ctx.Err() == nil {
					m.log.Warn("record topology TCP RTT", "device", d.ID, "error", err)
				}
				capHost(&seen)
				host := managedHost(*d)
				obs := discover.AlignInferred(discover.FromHost(host, seen, services), strong)
				result, _, err := m.applyObservation(ctx, obs)
				if err != nil {
					return result, err
				}
				m.recordResources(d.ID, seen.Containers, time.Now().UTC())
				link := discover.HostLinks{Host: host, Seen: seen, Conns: discover.ConnsOf(seen)}
				linksMu.Lock()
				links = append(links, link)
				linksMu.Unlock()
				// Edges timestamp the report at collection start. An undated report,
				// a future time or a clock more than a round behind cannot date it.
				at := seen.At
				if at.Before(started.Add(-sourceTimeout)) || at.After(received) {
					at = started
				}
				result.sampledAt = &at
				return result, nil
			})
			if !stored {
				unrecorded.Store(true)
			}
		}()
	}
	if scheduled == len(queue) && scheduled > 0 {
		// Even if everyone got a slot, do not always give the last device the shortest slot.
		m.edgeCursor = queue[0].ID
	}
	err := m.store.skipEdges(writeCtx, queue[scheduled:])
	if err != nil && writeCtx.Err() == nil {
		m.log.Error("record unscheduled topology devices", "error", err)
	}
	wg.Wait()
	return links, err == nil && !unrecorded.Load()
}

// Record all missed scopes in one database round trip. The scheduling decision
// is a failed round, never a sighting or evidence that the device disconnected.
func (s *store) skipEdges(ctx context.Context, queue []*devices.Device) error {
	if len(queue) == 0 {
		return nil
	}
	scopes, labels := make([]string, len(queue)), make([]string, len(queue))
	for i, d := range queue {
		scopes[i], labels[i] = strconv.FormatInt(d.ID, 10), d.Name
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO topology_runs (source, scope, label, finished_at, error_code, unsuccessful_since)
		SELECT 'edge', scope, label, now(), $3, now() FROM unnest($1::text[], $2::text[]) AS missed(scope, label)
		ON CONFLICT (source, scope) DO UPDATE SET
		    label = EXCLUDED.label, started_at = EXCLUDED.started_at, finished_at = EXCLUDED.finished_at,
		    ok = false, error_code = EXCLUDED.error_code, error_detail = '', error_params = '{}',
		    nodes = 0, edges = 0, notes = '[]',
		    unsuccessful_since = COALESCE(topology_runs.unsuccessful_since, EXCLUDED.unsuccessful_since)`,
		scopes, labels, edgeNotScheduled)
	return err
}

func (m *Module) applyEdgeLinks(ctx context.Context, links []discover.HostLinks, clusters []discover.Cluster) bool {
	stored := true
	if _, err := m.store.apply(ctx, discover.FromConnections(links, clusters...)); err != nil {
		m.log.Error("apply topology instance links", "error", err)
		stored = false
	}
	services, err := m.store.unplacedServices(ctx)
	if err != nil {
		m.log.Warn("load topology services for container name placement", "error", err)
		return false
	}
	if len(services) == 0 {
		return stored
	}
	known, err := m.store.knownContainers(ctx)
	if err != nil {
		m.log.Warn("load topology containers for container name placement", "error", err)
		return false
	}
	obs := discover.FromContainerNames(links, known, services)
	if len(obs.Edges) > 0 {
		if _, err := m.store.apply(ctx, obs); err != nil {
			m.log.Warn("apply topology container name placement", "error", err)
			stored = false
		}
	}
	for _, note := range obs.Notes {
		m.log.Warn("topology container name placement", "code", note.Code, "params", note.Params)
	}
	return stored
}
