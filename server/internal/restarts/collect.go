package restarts

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/kube"
	"picus/internal/topology"
	"picus/internal/topology/discover"
)

// edgeCursor is where the server stands with one Edge (restart_cursors.state).
type edgeCursor struct {
	Epoch       string               `json:"epoch"`
	After       uint64               `json:"after"`
	Through     time.Time            `json:"through"`
	FormThrough map[string]time.Time `json:"form_through,omitempty"`
	// ObservedThrough advances only after a complete pull for forms that can be observed.
	ObservedThrough map[string]time.Time       `json:"observed_through"`
	Running         []edgeproto.RestartRunning `json:"running,omitempty"`
}

// watermark returns the form's catch-up point, using the whole-Edge mark from legacy replies.
func (c edgeCursor) watermark(form string) time.Time {
	if len(c.FormThrough) == 0 {
		return c.Through
	}
	return c.FormThrough[form]
}

// kubeCursor is the restart counters of one cluster as last read (restart_cursors.state).
type kubeCursor struct {
	// Containers maps "<namespace>/<pod>/<container>" to what was last seen of it.
	Containers map[string]kubeSeen `json:"containers"`
	// Through tracks the last complete read even when a truncated list updates the counters.
	Through time.Time `json:"through"`
}

type kubeSeen struct {
	Restarts int32  `json:"restarts"`
	UID      string `json:"uid,omitempty"`
	// Open: the last record has no up time yet (the container was waiting); it is reported again,
	// with the up time, once the container runs.
	Open    bool `json:"open,omitempty"`
	Running bool `json:"running,omitempty"`
}

// pullEdges asks every online Edge, edgeConcurrency at a time. An offline one is not asked; its
// cursor's pulled_at stays behind, which Coverage reports as not_pulled.
func (m *Module) pullEdges(ctx context.Context) {
	list, err := m.devices.Devices(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("读取重启观察设备失败", "error", err)
		}
		return
	}
	keep := make([]string, 0, len(list))
	var group errgroup.Group
	group.SetLimit(edgeConcurrency)
	for _, d := range list {
		keep = append(keep, deviceHost(d.ID))
		if d.Status != "online" || ctx.Err() != nil {
			continue
		}
		group.Go(func() error {
			if err := m.pullEdge(ctx, d); err != nil && ctx.Err() == nil {
				m.log.Warn("拉取重启记录失败", "device_id", d.ID, "error", err)
			}
			return nil
		})
	}
	_ = group.Wait()
	if ctx.Err() == nil {
		err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error { return forgetHosts(ctx, tx, "device:", keep) })
		if err != nil && ctx.Err() == nil {
			m.log.Warn("清理已移除设备的重启观察状态失败", "error", err)
		}
	}
}

// pullEdge reads one Edge up to date: up to maxPullsPerRound calls of restarts.list (callTimeout
// each) from the stored cursor while the answer says More. Each answer is stored in one
// transaction after records and topology links are prepared: records, deleted-object incident
// resolutions on the last page only, observers, gaps, and the cursor. The transaction serializes
// this host and discards the answer if another collector moved its cursor during the call.
// A complete pull updates the watermarks, the running confirmations and the in-memory pending set.
//
// A version or feature mismatch stores observers for the three forms and touches the cursor's
// pulled_at so coverage reports the reason. Other call errors are returned without storing anything.
func (m *Module) pullEdge(ctx context.Context, d devices.Device) error {
	host := deviceHost(d.ID)
	device := strconv.FormatInt(d.ID, 10)
	rows, err := m.pool.Query(ctx, `SELECT DISTINCT labels->>'restart_object' AS object_key FROM incidents
		WHERE status IN ('firing', 'acknowledged') AND labels->>'source' = 'restarts'
		AND (starts_with(labels->>'restart_object', 'systemd/' || $1 || '/')
		  OR starts_with(labels->>'restart_object', 'container/' || $1 || '/'))
		ORDER BY object_key`, device)
	if err != nil {
		return err
	}
	check, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if len(check) > 64 {
		m.mu.Lock()
		offset := m.checkOffsets[d.ID] % len(check)
		end := offset + 64
		m.checkOffsets[d.ID] = end % len(check)
		m.mu.Unlock()
		if end <= len(check) {
			check = check[offset:end]
		} else {
			check = append(check[offset:], check[:end-len(check)]...)
		}
	}
	for range maxPullsPerRound {
		var cursor edgeCursor
		pulledAt, found, err := loadCursor(ctx, m.pool, host, &cursor)
		if err != nil {
			return err
		}
		callCtx, cancel := context.WithTimeout(ctx, callTimeout)
		raw, err := m.devices.Call(callCtx, d.ID, edgeproto.MethodRestartsList,
			edgeproto.RestartsListParams{Epoch: cursor.Epoch, After: cursor.After, Check: check})
		cancel()
		var answer edgeproto.RestartsList
		mismatch := err != nil
		if mismatch {
			var reason, detail string
			switch {
			case errors.Is(err, devices.ErrEdgeOutdated):
				reason, detail = "edge_outdated", d.EdgeVersion
			case errors.Is(err, devices.ErrServerOutdated):
				reason, detail = edgeproto.ObserverReadFailed, err.Error()
			default:
				return err
			}
			for _, form := range []string{FormSystemd, FormContainer, FormProcess} {
				answer.Observers = append(answer.Observers, edgeproto.RestartObserver{Form: form, Reason: reason, Detail: detail})
			}
		} else if err := json.Unmarshal(raw, &answer); err != nil {
			return err
		}
		receivedAt := time.Now().UTC()
		next := cursor
		if !mismatch {
			if answer.Epoch != cursor.Epoch {
				next = edgeCursor{Epoch: answer.Epoch, Through: cursor.Through}
			}
			// Through holds once every page is in: until then the earlier mark stands.
			if !answer.More {
				next.Through = answer.Through
				next.FormThrough = answer.FormThrough
				next.Running = answer.Running
			}
		}
		next.ObservedThrough = maps.Clone(cursor.ObservedThrough)
		records := make([]Record, 0, len(answer.Records))
		for _, item := range answer.Records {
			r := edgeRecord(d, item)
			m.linkNode(ctx, &r)
			records = append(records, r)
			next.After = item.Seq
		}
		advanced := false
		err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('restarts:' || $1))`, host); err != nil {
				return err
			}
			var current edgeCursor
			currentAt, currentFound, err := loadCursor(ctx, tx, host, &current)
			if err != nil {
				return err
			}
			if currentFound != found || !currentAt.Equal(pulledAt) || current.Epoch != cursor.Epoch ||
				current.After != cursor.After || !current.Through.Equal(cursor.Through) ||
				!maps.Equal(current.FormThrough, cursor.FormThrough) ||
				!maps.Equal(current.ObservedThrough, cursor.ObservedThrough) || !slices.Equal(current.Running, cursor.Running) {
				advanced = true
				return nil
			}
			for _, r := range records {
				stored, fresh, err := insertRecord(ctx, tx, r)
				if err != nil {
					return err
				}
				if err := m.raiseOrSettle(ctx, tx, stored, fresh); err != nil {
					return err
				}
			}
			if !answer.More {
				for _, item := range answer.Removed {
					if item.Form == FormSystemd && !answer.RemovalChecked {
						continue
					}
					key := item.Form + "/" + device + "/" + item.Object
					if err := m.resolveRemoved(ctx, tx, key, item.At); err != nil {
						return err
					}
				}
			}
			if next.ObservedThrough == nil {
				// Cursors stored before per-form coverage tracked observation only in observer rows.
				next.ObservedThrough = map[string]time.Time{}
				if !cursor.Through.IsZero() || len(cursor.FormThrough) > 0 {
					rows, err := tx.Query(ctx, `SELECT form FROM restart_observers WHERE host = $1 AND observable`, host)
					if err != nil {
						return err
					}
					forms, err := pgx.CollectRows(rows, pgx.RowTo[string])
					if err != nil {
						return err
					}
					for _, form := range forms {
						if at := cursor.watermark(form); !at.IsZero() {
							if pulledAt.Before(at) {
								at = pulledAt
							}
							next.ObservedThrough[form] = at
						}
					}
				}
			}
			if !mismatch && !answer.More {
				for _, observer := range answer.Observers {
					if at := next.watermark(observer.Form); observer.Observable && !at.IsZero() {
						if receivedAt.Before(at) {
							at = receivedAt
						}
						next.ObservedThrough[observer.Form] = at
					}
				}
			}
			if err := saveObservers(ctx, tx, host, answer.Observers); err != nil {
				return err
			}
			if err := saveGaps(ctx, tx, host, answer.Gaps); err != nil {
				return err
			}
			return saveCursor(ctx, tx, host, next)
		})
		if err != nil {
			return err
		}
		if !advanced && !mismatch && !answer.More {
			pending := make(map[string]bool, len(answer.Pending))
			for _, item := range answer.Pending {
				key := item.Form + "/" + device + "/" + item.Object
				pending[key] = true
			}
			m.mu.Lock()
			m.pending[host] = pending
			m.mu.Unlock()
		} else if !advanced && answer.More && len(answer.FormThrough) != 0 {
			m.mu.Lock()
			delete(m.pending, host)
			m.mu.Unlock()
		}
		if advanced || mismatch || !answer.More {
			break
		}
	}
	return nil
}

// resolveRemoved settles every active restart incident for a removed object, unless
// a record after at shows that the object has reappeared.
func (m *Module) resolveRemoved(ctx context.Context, tx pgx.Tx, objectKey string, at time.Time) error {
	var reappeared bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM restart_records
		WHERE object_key = $1 AND COALESCE(up_at, down_at) > $2)`, objectKey, at).Scan(&reappeared); err != nil {
		return err
	}
	if reappeared {
		return nil
	}
	list, err := objectIncidents(ctx, tx, []string{objectKey})
	if err != nil {
		return err
	}
	for _, r := range list {
		cfg := m.opts.Config.Single
		if r.IncidentKind == "loop" {
			cfg = m.opts.Config.Loop
		}
		if err := m.incidents.ResolveSystem(ctx, tx, *r.IncidentID, TimelineRestartDeleted, nil, !cfg.Notify); err != nil {
			return err
		}
	}
	return nil
}

// edgeRecord turns an Edge's record into a Record of device d: the object key of its form, the
// device id, Attrs host (d.Name), and image, runtime, ports when set. Abnormal by abnormal(), except
// for the Edge's own systemd unit: its downtime is already represented by device connection state,
// so its records are kept without opening incidents or starting investigations.
func edgeRecord(d devices.Device, r edgeproto.RestartRecord) Record {
	out := Record{ObjectKey: r.Form + "/" + strconv.FormatInt(d.ID, 10) + "/" + r.Object, Form: r.Form,
		DeviceID: &d.ID, Name: r.Name, Attrs: map[string]any{"host": d.Name}, DownAt: r.DownAt, UpAt: r.UpAt,
		ExitCode: r.ExitCode, Signal: r.Signal, Reason: r.Reason, Trigger: r.Trigger, Restarts: r.Restarts,
		Missed: r.Missed, GaveUp: r.GaveUp, Source: r.Source, Precision: r.Precision}
	if r.Image != "" {
		out.Attrs["image"] = r.Image
	}
	if r.Runtime != "" {
		out.Attrs["runtime"] = r.Runtime
	}
	if len(r.Ports) > 0 {
		out.Attrs["ports"] = r.Ports
	}
	out.Abnormal = abnormal(out)
	if r.Self {
		out.Abnormal = false
	}
	return out
}

// nodeRefs are the topology nodes a record may be, best first: a container's own node (inside the
// device's host), a systemd unit's or a process's middleware instance per listening port
// ("tcp/<port>" inside the host), then the device's host node; a pod's workload
// (discover.WorkloadKey, when the workload is known).
func nodeRefs(r Record) []topology.NodeRef {
	refs := []topology.NodeRef{}
	switch r.Form {
	case FormContainer:
		if r.DeviceID != nil {
			_, rest, _ := strings.Cut(r.ObjectKey, "/")
			_, object, _ := strings.Cut(rest, "/")
			refs = append(refs, topology.NodeRef{DeviceID: *r.DeviceID, Kind: "container", Key: object})
		}
	case FormSystemd, FormProcess:
		if r.DeviceID != nil {
			add := func(port uint16) {
				refs = append(refs, topology.NodeRef{DeviceID: *r.DeviceID, Kind: "middleware", Key: "tcp/" + strconv.Itoa(int(port))})
			}
			switch ports := r.Attrs["ports"].(type) {
			case []uint16:
				for _, port := range ports {
					add(port)
				}
			case []any:
				for _, port := range ports {
					if n, ok := port.(float64); ok {
						add(uint16(n))
					}
				}
			}
		}
	}
	// A unit or process with no node of its own shows on its host.
	if r.DeviceID != nil {
		refs = append(refs, topology.NodeRef{Kind: "host", Key: discover.DeviceKey(*r.DeviceID)})
	}
	switch r.Form {
	case FormPod:
		namespace, _ := r.Attrs["namespace"].(string)
		kind, _ := r.Attrs["workload_kind"].(string)
		name, _ := r.Attrs["workload_name"].(string)
		if r.ClusterID != nil && kind != "" && name != "" {
			refs = append(refs, topology.NodeRef{Kind: "workload", Key: discover.WorkloadKey(*r.ClusterID, namespace, kind, name)})
		}
	}
	return refs
}

// linkNode sets r.NodeID to the first of nodeRefs(r) the topology knows; a lookup failure leaves it
// nil (logged).
func (m *Module) linkNode(ctx context.Context, r *Record) {
	refs := nodeRefs(*r)
	if len(refs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	found, err := m.topology.ResolveNodes(ctx, refs)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("关联重启记录的拓扑节点失败", "object", r.ObjectKey, "error", err)
		}
		return
	}
	for _, ref := range refs {
		if id, ok := found[ref]; ok {
			r.NodeID = &id
			return
		}
	}
}

// pullKube snapshots cursors before reading clusters, then prepares records and topology links
// before serializing each cluster's writes in one transaction. A changed cursor discards the
// batch. An unobservable previous snapshot saves a gap since the last pull, including on recovery;
// failed reads also save that gap and the observer. Successful reads store records and advance the
// cursor. A truncated list keeps unseen counters, marks the observer unobservable, and saves a gap
// since the last pull even when that previous snapshot was observable. Complete snapshots resolve
// incidents of containers no longer listed. A changed pod UID or falling counter resolves the old
// container's incidents before records for the rebuilt container are inserted, even in a truncated
// snapshot. Removed clusters are forgotten.
func (m *Module) pullKube(ctx context.Context, k Kube) {
	rows, err := m.pool.Query(ctx, `SELECT scope, state, pulled_at FROM restart_cursors WHERE starts_with(scope, 'kube:')`)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("读取集群重启游标失败", "error", err)
		}
		return
	}
	cursors := map[string]kubeCursor{}
	pulled := map[string]time.Time{}
	for rows.Next() {
		var host string
		var data []byte
		var at time.Time
		if err = rows.Scan(&host, &data, &at); err != nil {
			break
		}
		var cursor kubeCursor
		if err = json.Unmarshal(data, &cursor); err != nil {
			break
		}
		cursors[host], pulled[host] = cursor, at
	}
	rows.Close()
	if err == nil {
		err = rows.Err()
	}
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("读取集群重启游标失败", "error", err)
		}
		return
	}
	clusters, err := k.Restarts(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("读取集群重启计数失败", "error", err)
		}
		return
	}
	keep := make([]string, 0, len(clusters))
	for _, c := range clusters {
		host := clusterHost(c.ClusterID)
		keep = append(keep, host)
		prev, found := cursors[host]
		pulledAt := pulled[host]
		records, next := kubeRecords(c, prev, found)
		for i := range records {
			m.linkNode(ctx, &records[i])
		}
		o := edgeproto.RestartObserver{Form: FormPod, Observable: c.Err == nil && !c.Truncated}
		if c.Err != nil {
			o.Reason = c.Err.Code
		} else if c.Truncated {
			o.Reason = "list_truncated"
		}
		now := time.Now().UTC()
		err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('restarts:' || $1))`, host); err != nil {
				return err
			}
			var old edgeproto.RestartObserver
			err := tx.QueryRow(ctx, `SELECT observable, reason FROM restart_observers WHERE host = $1 AND form = $2`,
				host, FormPod).Scan(&old.Observable, &old.Reason)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			var current kubeCursor
			currentAt, currentFound, err := loadCursor(ctx, tx, host, &current)
			if err != nil {
				return err
			}
			if currentFound != found || !currentAt.Equal(pulledAt) || !current.Through.Equal(prev.Through) ||
				!maps.Equal(current.Containers, prev.Containers) {
				return nil
			}
			lastComplete := prev.Through
			if lastComplete.IsZero() && old.Observable {
				lastComplete = pulledAt
			}
			if (c.Truncated || !old.Observable) && !pulledAt.IsZero() {
				reason := "pull_failed"
				if c.Truncated || old.Reason == "list_truncated" {
					reason = "list_truncated"
				}
				if err := saveGaps(ctx, tx, host, []edgeproto.RestartGap{{Form: FormPod, From: pulledAt, To: now, Reason: reason}}); err != nil {
					return err
				}
			}
			if c.Err != nil {
				if err := saveObservers(ctx, tx, host, []edgeproto.RestartObserver{o}); err != nil {
					return err
				}
				if prev.Through.IsZero() && !lastComplete.IsZero() {
					// Preserve the legacy complete read without updating pulled_at on failure.
					current.Through = lastComplete
					if _, err := tx.Exec(ctx, `UPDATE restart_cursors SET state = $2 WHERE scope = $1`, host, current); err != nil {
						return err
					}
				}
				if !pulledAt.IsZero() {
					return saveGaps(ctx, tx, host, []edgeproto.RestartGap{{Form: FormPod, From: pulledAt, To: now, Reason: "pull_failed"}})
				}
				return nil
			}
			next.Through = now
			if c.Truncated {
				next.Through = lastComplete
			}
			for _, item := range c.Containers {
				key := item.Namespace + "/" + item.Pod + "/" + item.Container
				old := prev.Containers[key]
				if old.UID != "" && old.UID != item.PodUID || item.Restarts < old.Restarts {
					if err := m.resolveRemoved(ctx, tx, podKey(c.ClusterID, item.Namespace, item.Pod, item.Container), now); err != nil {
						return err
					}
				}
			}
			for _, r := range records {
				stored, fresh, err := insertRecord(ctx, tx, r)
				if err != nil {
					return err
				}
				if err := m.raiseOrSettle(ctx, tx, stored, fresh); err != nil {
					return err
				}
			}
			if !c.Truncated {
				for key := range prev.Containers {
					if _, exists := next.Containers[key]; exists {
						continue
					}
					objectKey := FormPod + "/" + strconv.FormatInt(c.ClusterID, 10) + "/" + key
					if err := m.resolveRemoved(ctx, tx, objectKey, now); err != nil {
						return err
					}
				}
			}
			if err := saveObservers(ctx, tx, host, []edgeproto.RestartObserver{o}); err != nil {
				return err
			}
			return saveCursor(ctx, tx, host, next)
		})
		if err != nil && ctx.Err() == nil {
			m.log.Warn("保存集群重启记录失败", "cluster_id", c.ClusterID, "error", err)
		}
	}
	if ctx.Err() == nil {
		err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error { return forgetHosts(ctx, tx, "kube:", keep) })
		if err != nil && ctx.Err() == nil {
			m.log.Warn("清理已移除集群的重启观察状态失败", "error", err)
		}
	}
}

// kubeRecords compares a cluster's containers with the last counters. found is false the first
// time a cluster is read: every counter is only remembered, nothing is recorded (the restarts
// before are not known well enough to alert on). After that, for each container:
//
//   - not seen before, the pod UID changed, or the counter fell: as if its counter went up from 0,
//     with no open record carried over. A falling counter also covers pre-upgrade cursors without UID.
//   - counter went up by d: one record. DownAt = LastTermination.FinishedAt, UpAt = StartedAt when
//     running (else nil, and Open), ExitCode and Signal from LastTermination, Reason from its
//     reason (OOMKilled -> oom-kill, Completed -> success, a signal -> signal, Error or anything
//     else -> exit-code; unknown without LastTermination), Trigger auto, Restarts the counter,
//     Missed d-1, Source kube, Precision exact (count_only when DownAt is unknown), Attrs namespace,
//     pod, container, workload_kind, workload_name, host (the cluster's name).
//   - counter unchanged, Open and now running: the same record again with its UpAt (the store
//     fills it in), Open cleared.
//
// A record needs DownAt or UpAt; one that would have neither is not made. Containers no longer
// listed are forgotten unless the list was truncated, in which case their old counters remain.
func kubeRecords(c kube.ClusterRestarts, prev kubeCursor, found bool) ([]Record, kubeCursor) {
	out, next := []Record{}, kubeCursor{Containers: map[string]kubeSeen{}}
	if c.Truncated {
		maps.Copy(next.Containers, prev.Containers)
	}
	for _, item := range c.Containers {
		key := item.Namespace + "/" + item.Pod + "/" + item.Container
		old := prev.Containers[key]
		if old.UID != "" && old.UID != item.PodUID || item.Restarts < old.Restarts {
			old = kubeSeen{}
		}
		seen := kubeSeen{Restarts: item.Restarts, UID: item.PodUID, Running: item.State == "running"}
		delta := int(item.Restarts - old.Restarts)
		pending := delta == 0 && old.Open
		if found && (delta > 0 || pending) {
			seen.Open = item.State != "running"
			if delta > 0 || item.State == "running" {
				count := int(item.Restarts)
				r := Record{ObjectKey: podKey(c.ClusterID, item.Namespace, item.Pod, item.Container), Form: FormPod,
					ClusterID: &c.ClusterID, Name: item.Pod + "/" + item.Container,
					Attrs: map[string]any{"namespace": item.Namespace, "pod": item.Pod, "container": item.Container,
						"workload_kind": item.WorkloadKind, "workload_name": item.WorkloadName, "host": c.Cluster},
					Trigger: edgeproto.TriggerAuto, Reason: edgeproto.ReasonUnknown, Restarts: &count,
					Missed: max(delta-1, 0), Source: SourceKube, Precision: edgeproto.PrecisionCountOnly}
				if item.State == "running" {
					r.UpAt = item.StartedAt
				}
				if term := item.LastTermination; term != nil {
					r.DownAt = term.FinishedAt
					exit := int(term.ExitCode)
					r.ExitCode = &exit
					if term.Signal != 0 {
						names := []string{"", "HUP", "INT", "QUIT", "ILL", "TRAP", "ABRT", "BUS", "FPE", "KILL", "USR1", "SEGV", "USR2", "PIPE", "ALRM", "TERM"}
						r.Signal = strconv.Itoa(int(term.Signal))
						if term.Signal > 0 && int(term.Signal) < len(names) {
							r.Signal = names[term.Signal]
						}
					}
					switch {
					case term.Reason == "OOMKilled":
						r.Reason = edgeproto.ReasonOOMKill
					case term.Reason == "Completed":
						r.Reason = edgeproto.ReasonSuccess
					case term.Signal != 0:
						r.Reason = edgeproto.ReasonSignal
					default:
						r.Reason = edgeproto.ReasonExitCode
					}
					if r.DownAt != nil {
						r.Precision = edgeproto.PrecisionExact
					}
				}
				if r.DownAt != nil || r.UpAt != nil {
					r.Abnormal = abnormal(r)
					out = append(out, r)
				}
			}
		}
		next.Containers[key] = seen
	}
	return out, next
}
