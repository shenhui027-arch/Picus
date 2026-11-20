// Package hostsec queues read-only host scans and keeps their coverage, baseline and findings.
package hostsec

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/hostrules"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/topology"
)

// Devices is what the module needs from package devices.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Link(deviceID int64) (devices.Link, bool)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Incidents is what the module needs from package incidents.
type Incidents interface {
	Open(ctx context.Context, tx pgx.Tx, in incidents.NewIncident) (incidents.Incident, error)
	ResolveSystem(ctx context.Context, tx pgx.Tx, id int64, code string, params map[string]any, quiet bool) error
}

// Topology is what the module needs from package topology.
type Topology interface {
	ResolveNodes(ctx context.Context, refs []topology.NodeRef) (map[topology.NodeRef]int64, error)
}

// Options configure the module.
type Options struct {
	Config config.HostSecurity
}

const (
	callTimeout     = 60 * time.Second
	runAttempts     = 2
	recordDeadline  = 5 * time.Second
	authWindowSlack = 10 * time.Minute
	builtinParams   = "builtin_params"
)

// Module serves /api/v1/host-security and queues scans.
type Module struct {
	pool  *pgxpool.Pool
	queue *jobs.Queue
	devs  Devices
	incs  Incidents
	topo  Topology
	opts  Options
	log   *slog.Logger
}

// New registers the plan, device and tick workers before the queue starts.
func New(pool *pgxpool.Pool, queue *jobs.Queue, devs Devices, incs Incidents, topo Topology, opts Options, log *slog.Logger) *Module {
	m := &Module{pool: pool, queue: queue, devs: devs, incs: incs, topo: topo, opts: opts, log: log}
	jobs.AddWorker[runArgs](queue, runWorker{m})
	jobs.AddWorker[deviceArgs](queue, deviceWorker{m})
	jobs.AddWorker[tickArgs](queue, tickWorker{m})
	queue.AddPeriodic(30*time.Second, tickArgs{})
	return m
}

type runArgs struct {
	RunID int64 `json:"run_id"`
}

func (runArgs) Kind() string { return "host_security_run" }

type deviceArgs struct {
	RunID      int64  `json:"run_id"`
	DeviceID   int64  `json:"device_id"`
	DeviceName string `json:"device_name"`
}

func (deviceArgs) Kind() string { return "host_security_device" }

type tickArgs struct{}

func (tickArgs) Kind() string { return "host_security_tick" }

type runWorker struct{ m *Module }

func (w runWorker) Work(ctx context.Context, job *jobs.Job[runArgs]) error {
	err := w.m.plan(ctx, job.Args.RunID)
	if err != nil && job.Attempt >= job.MaxAttempts {
		w.m.failRun(ctx, job.Args.RunID)
	}
	return err
}

type deviceWorker struct{ m *Module }

// Timeout leaves time to record the outcome after the full Edge call timeout.
func (deviceWorker) Timeout() time.Duration { return callTimeout + 15*time.Second }

func (w deviceWorker) Work(ctx context.Context, job *jobs.Job[deviceArgs]) error {
	started := time.Now()
	err := w.m.scanDevice(ctx, job.Args)
	if err != nil && job.Attempt >= job.MaxAttempts {
		rec, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordDeadline)
		defer cancel()
		text := err.Error()
		detail := strings.ToValidUTF8(text[:min(len(text), 300)], "")
		recordErr := pgx.BeginFunc(rec, w.m.pool, func(tx pgx.Tx) error {
			total, err := lockRunDevice(rec, tx, job.Args)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			return w.m.completeDevice(rec, tx, job.Args, total, "failed", detail, time.Since(started).Milliseconds(), map[string]string{})
		})
		if recordErr != nil {
			return errors.Join(err, recordErr)
		}
	}
	return err
}

type tickWorker struct{ m *Module }

func (w tickWorker) Work(ctx context.Context, _ *jobs.Job[tickArgs]) error { return w.m.tick(ctx) }

func (m *Module) failRun(ctx context.Context, runID int64) error {
	rec, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordDeadline)
	defer cancel()
	err := pgx.BeginFunc(rec, m.pool, func(tx pgx.Tx) error {
		return summarizeRuns(rec, tx, []int64{runID}, "failed", false)
	})
	if err != nil {
		m.log.Error("标记主机安全扫描失败", "run_id", runID, "error", err)
	}
	return err
}

const stalledRunSQL = `((r.status = 'queued' AND r.created_at < now() - interval '1 hour') OR
	(r.status = 'running' AND GREATEST(r.started_at, (
		SELECT max(rd.finished_at) FROM host_security_run_devices rd WHERE rd.run_id = r.id
	)) < now() - interval '30 minutes'))`

func (m *Module) tick(ctx context.Context) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT r.id FROM host_security_runs r WHERE `+stalledRunSQL+`
			FOR NO KEY UPDATE OF r SKIP LOCKED`)
		if err != nil {
			return err
		}
		stalled, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		if len(stalled) > 0 {
			// Recheck progress with a fresh snapshot after locking the selected runs.
			if err := summarizeRuns(ctx, tx, stalled, "failed", true); err != nil {
				return err
			}
		}
		days := m.opts.Config.RetentionDays
		if _, err := tx.Exec(ctx, `DELETE FROM host_security_runs WHERE id IN (
			SELECT id FROM host_security_runs WHERE finished_at < now() - make_interval(days => $1)
			ORDER BY finished_at, id LIMIT 100
		)`, days); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM host_security_findings WHERE id IN (
			SELECT id FROM host_security_findings WHERE status <> 'open' AND closed_at < now() - make_interval(days => $1)
			ORDER BY closed_at, id LIMIT 1000
		) AND status <> 'open' AND closed_at < now() - make_interval(days => $1)`, days); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT i.id FROM incidents i
			WHERE i.status IN ('firing', 'acknowledged') AND i.labels->>'source' = 'host_security'
			AND NULLIF(i.labels->>'device_id', '') IS NOT NULL AND NOT EXISTS (
				SELECT 1 FROM devices d WHERE d.id::text = i.labels->>'device_id'
			) ORDER BY i.id LIMIT 50 FOR UPDATE OF i SKIP LOCKED`)
		if err != nil {
			return err
		}
		orphans, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, id := range orphans {
			if err := m.incs.ResolveSystem(ctx, tx, id, TimelineHostSecurityDeviceRemoved, nil, !m.opts.Config.Notify); err != nil {
				return err
			}
		}

		if !m.opts.Config.Enabled {
			return nil
		}
		rows, err = tx.Query(ctx, `SELECT id, name, interval_minutes, device_ids, rule_ids FROM host_security_tasks
			WHERE enabled AND interval_minutes > 0 AND next_run_at <= now()
			ORDER BY next_run_at, id LIMIT 50 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		type dueTask struct {
			id        int64
			name      string
			interval  int
			deviceIDs []int64
			ruleIDs   []string
		}
		due, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (t dueTask, err error) {
			err = row.Scan(&t.id, &t.name, &t.interval, &t.deviceIDs, &t.ruleIDs)
			return t, err
		})
		if err != nil {
			return err
		}
		for _, t := range due {
			_, ok, err := m.createRun(ctx, tx, &t.id, t.name, "schedule", "", t.deviceIDs, t.ruleIDs)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE host_security_tasks SET next_run_at = now() + make_interval(mins => $2)
				WHERE id = $1`, t.id, t.interval); err != nil {
				return err
			}
		}
		return nil
	})
}

// createRun records the requested scope and queues its planner in the same transaction.
func (m *Module) createRun(ctx context.Context, tx pgx.Tx, taskID *int64, taskName, trigger, by string, deviceIDs []int64, ruleIDs []string) (runID int64, ok bool, err error) {
	err = tx.QueryRow(ctx, `INSERT INTO host_security_runs
		(task_id, task_name, trigger, triggered_by, status, device_ids, rule_ids, auth_window_seconds)
		VALUES ($1, $2, $3, $4, 'queued', NULLIF($5::bigint[], '{}'), NULLIF($6::text[], '{}'),
			LEAST(COALESCE((SELECT NULLIF(interval_minutes, 0) FROM host_security_tasks WHERE id = $1), 30) * 60 + $7::int, $8::int))
		ON CONFLICT DO NOTHING RETURNING id`, taskID, taskName, trigger, by, deviceIDs, ruleIDs,
		int(authWindowSlack/time.Second), edgeproto.MaxSecurityAuthWindow).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if err := m.queue.InsertTx(ctx, tx, runArgs{RunID: runID}, &jobs.InsertOpts{MaxAttempts: runAttempts}); err != nil {
		return 0, false, err
	}
	return runID, true, nil
}

func (m *Module) plan(ctx context.Context, runID int64) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var deviceIDs []int64
		var ruleIDs []string
		err := tx.QueryRow(ctx, `UPDATE host_security_runs SET status = 'running', started_at = now()
			WHERE id = $1 AND status = 'queued' RETURNING device_ids, rule_ids`, runID).Scan(&deviceIDs, &ruleIDs)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, name FROM devices
			WHERE COALESCE(cardinality($1::bigint[]), 0) = 0 OR id = ANY($1) ORDER BY id`, deviceIDs)
		if err != nil {
			return err
		}
		targets, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (d deviceArgs, err error) {
			d.RunID = runID
			err = row.Scan(&d.DeviceID, &d.DeviceName)
			return d, err
		})
		if err != nil {
			return err
		}

		overrides, err := m.ruleOverrides(ctx, tx)
		if err != nil {
			return err
		}
		plannedRules := make([]string, 0)
		for _, rule := range hostrules.All() {
			if ruleEnabled(rule, overrides[rule.ID]) && rule.CoveredBy == "" && (len(ruleIDs) == 0 || slices.Contains(ruleIDs, rule.ID)) {
				plannedRules = append(plannedRules, rule.ID)
			}
		}
		plannedDevices := make([]int64, 0, len(targets))
		for _, d := range targets {
			plannedDevices = append(plannedDevices, d.DeviceID)
		}
		if _, err := tx.Exec(ctx, `UPDATE host_security_runs SET device_ids = $2, rule_ids = $3, device_total = $4
			WHERE id = $1`, runID, plannedDevices, plannedRules, len(targets)); err != nil {
			return err
		}
		for _, d := range targets {
			if err := m.queue.InsertTx(ctx, tx, d, &jobs.InsertOpts{MaxAttempts: runAttempts}); err != nil {
				return err
			}
		}
		if len(targets) == 0 {
			return m.finish(ctx, tx, runID)
		}
		return nil
	})
}

func (m *Module) scanDevice(ctx context.Context, args deviceArgs) error {
	started := time.Now()
	var ruleIDs []string
	var authWindowSeconds int
	err := m.pool.QueryRow(ctx, `SELECT ARRAY(
			SELECT p.rule_id FROM unnest(r.rule_ids) WITH ORDINALITY AS p(rule_id, pos)
			LEFT JOIN host_security_rules o ON o.rule_id = p.rule_id
			WHERE o.enabled IS DISTINCT FROM false ORDER BY p.pos
		), r.auth_window_seconds FROM host_security_runs r
		WHERE r.id = $1 AND r.status = 'running' AND NOT EXISTS (
			SELECT 1 FROM host_security_run_devices rd WHERE rd.run_id = r.id AND rd.device_id = $2
		)`, args.RunID, args.DeviceID).Scan(&ruleIDs, &authWindowSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	d, err := m.device(ctx, args.DeviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		d = devices.Device{ID: args.DeviceID, Name: args.DeviceName, Status: "offline"}
	} else if err != nil {
		return err
	}

	status, detail := "ok", ""
	skipped := make(map[string]string)
	var result edgeproto.SecurityScanResult
	var root *string
	params := edgeproto.SecurityScanParams{AuthWindowSeconds: authWindowSeconds}
	var factsRules []hostrules.Rule
	tuned := make(map[string]bool)
	wanted := ruleIDs[:0]
	for _, id := range ruleIDs {
		rule, ok := hostrules.Lookup(id)
		if !ok || rule.SiteDisabled || rule.CoveredBy != "" {
			continue
		}
		wanted = append(wanted, id)
		if rule.Facts != nil {
			factsRules = append(factsRules, rule)
			continue
		}
		params.Checks = append(params.Checks, id)
		if values := rule.CheckParams(); values != nil {
			if params.CheckParams == nil {
				params.CheckParams = make(edgeproto.CheckParams)
			}
			params.CheckParams[id] = values
			if rule.Tuned() {
				tuned[id] = true
			}
		}
	}
	ruleIDs = wanted
	if d.Status != "online" {
		status = "offline"
	} else {
		if len(params.Checks) > 0 {
			usingBuiltinParams := false
			if len(tuned) > 0 {
				link, ok := m.devs.Link(d.ID)
				usingBuiltinParams = !ok || !slices.Contains(link.Features, edgeproto.FeatureSecurityParams)
			}
			callCtx, cancel := context.WithTimeout(ctx, callTimeout)
			raw, err := m.devs.Call(callCtx, d.ID, edgeproto.MethodSecurityScan, params)
			cancel()
			var reply *edgeproto.SecurityScanResult
			switch {
			case errors.Is(err, devices.ErrNotConnected):
				status = "offline"
			case errors.Is(err, devices.ErrEdgeOutdated):
				status = "edge_outdated"
				for _, id := range params.Checks {
					skipped[id] = status
				}
			case err != nil:
				status, detail = "failed", err.Error()
				detail = strings.ToValidUTF8(detail[:min(len(detail), 300)], "")
			case json.Unmarshal(raw, &reply) != nil || reply == nil:
				status, detail = "failed", "bad_answer"
			default:
				root = &reply.Root
				result.At = reply.At
				answered, unansweredDetail := false, "no_answer"
				for _, id := range params.Checks {
					i := slices.IndexFunc(reply.Checks, func(c edgeproto.SecurityCheck) bool { return c.ID == id })
					if i < 0 {
						result.Checks = append(result.Checks, edgeproto.SecurityCheck{ID: id, State: edgeproto.SecurityFailed, Detail: "no_answer"})
						continue
					}
					c := reply.Checks[i]
					if (c.State == edgeproto.SecurityOK || c.State == edgeproto.SecurityDegraded) && c.Items == nil {
						c.State, c.Detail = edgeproto.SecurityFailed, "bad_answer"
						unansweredDetail = c.Detail
					} else {
						answered = true
						if usingBuiltinParams && tuned[id] && c.State == edgeproto.SecurityOK && c.Detail == "" {
							c.Detail = builtinParams
						}
					}
					result.Checks = append(result.Checks, c)
				}
				if !answered {
					status, detail = "failed", unansweredDetail
				} else if usingBuiltinParams {
					detail = builtinParams
				}
			}
		}
		if status == "ok" || status == "edge_outdated" || root != nil {
			for _, rule := range factsRules {
				at := time.Now()
				items, state := rule.Facts(d.Facts, at)
				result.Checks = append(result.Checks, edgeproto.SecurityCheck{
					ID: rule.ID, State: state, Source: hostrules.SourceFacts, Items: items, DurationMS: time.Since(at).Milliseconds(),
				})
			}
		}
	}

	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		total, err := lockRunDevice(ctx, tx, args)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		var deviceID int64
		err = tx.QueryRow(ctx, `SELECT id FROM devices WHERE id = $1 FOR KEY SHARE`, d.ID).Scan(&deviceID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			status, detail = "offline", ""
		case err != nil:
			return err
		default:
			if err := m.ingest(ctx, tx, args.RunID, d, result, skipped); err != nil {
				return err
			}
			if len(params.Checks) > 0 {
				if err := m.recordAttempt(ctx, tx, d.ID, status, detail, status == "ok", root); err != nil {
					return err
				}
			}
		}
		if status == "offline" {
			for _, id := range ruleIDs {
				skipped[id] = status
			}
		}
		args.DeviceName = d.Name
		return m.completeDevice(ctx, tx, args, total, status, detail, time.Since(started).Milliseconds(), skipped)
	})
}

// lockRunDevice serializes writes for a device and returns ErrNoRows if its work is already over.
func lockRunDevice(ctx context.Context, tx pgx.Tx, args deviceArgs) (int, error) {
	if _, err := tx.Exec(ctx, lockDeviceSQL, strconv.FormatInt(args.DeviceID, 10)); err != nil {
		return 0, err
	}
	var total int
	err := tx.QueryRow(ctx, `SELECT r.device_total FROM host_security_runs r
		WHERE r.id = $1 AND r.status = 'running' AND NOT EXISTS (
			SELECT 1 FROM host_security_run_devices rd WHERE rd.run_id = r.id AND rd.device_id = $2
		) FOR NO KEY UPDATE OF r`, args.RunID, args.DeviceID).Scan(&total)
	return total, err
}

func (m *Module) completeDevice(ctx context.Context, tx pgx.Tx, args deviceArgs, total int, status, detail string, durationMS int64, skipped map[string]string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO host_security_run_devices
		(run_id, device_id, device_name, status, detail, duration_ms, new_count, skipped, finished_at)
		VALUES ($1, $2, $3, $4, $5, $6, (
			SELECT count(*) FROM host_security_findings WHERE first_run_id = $1 AND device_id = $2 AND status = 'open'
		), $7::jsonb, statement_timestamp())`,
		args.RunID, args.DeviceID, args.DeviceName, status, detail, durationMS, skipped); err != nil {
		return err
	}
	var completed int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM host_security_run_devices WHERE run_id = $1`, args.RunID).Scan(&completed); err != nil {
		return err
	}
	if completed == total {
		return m.finish(ctx, tx, args.RunID)
	}
	return nil
}

func (m *Module) recordAttempt(ctx context.Context, tx pgx.Tx, deviceID int64, status, detail string, answered bool, root *string) error {
	_, err := tx.Exec(ctx, `INSERT INTO host_security_devices
		(device_id, status, detail, root, scanned_at, attempted_at)
		VALUES ($1, $2, $3, COALESCE($5::text, ''), CASE WHEN $4::boolean THEN statement_timestamp() END, statement_timestamp())
		ON CONFLICT (device_id) DO UPDATE SET status = EXCLUDED.status, detail = EXCLUDED.detail,
		root = COALESCE($5, host_security_devices.root),
		scanned_at = COALESCE(EXCLUDED.scanned_at, host_security_devices.scanned_at),
		attempted_at = EXCLUDED.attempted_at`, deviceID, status, detail, answered, root)
	return err
}

// finish summarizes a run while its row is locked by the caller.
func (m *Module) finish(ctx context.Context, tx pgx.Tx, runID int64) error {
	return summarizeRuns(ctx, tx, []int64{runID}, "done", false)
}

func summarizeRuns(ctx context.Context, tx pgx.Tx, runIDs []int64, status string, stalledOnly bool) error {
	_, err := tx.Exec(ctx, `UPDATE host_security_runs r SET status = $2, finished_at = statement_timestamp(),
		new_count = COALESCE((SELECT sum(rd.new_count) FROM host_security_run_devices rd WHERE rd.run_id = r.id), 0),
		open_count = (SELECT count(*) FROM host_security_findings f WHERE f.status = 'open'
			AND f.rule_id = ANY(r.rule_ids) AND EXISTS (
				SELECT 1 FROM host_security_run_devices rd WHERE rd.run_id = r.id AND rd.device_id = f.device_id
			))
		WHERE r.id = ANY($1::bigint[]) AND (r.status = 'running' OR (r.status = 'queued' AND $2 = 'failed'))
		AND (NOT $3::boolean OR `+stalledRunSQL+`)`, runIDs, status, stalledOnly)
	return err
}
