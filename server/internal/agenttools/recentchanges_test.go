package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/changerun"
	"picus/internal/changes"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/jobs"
	"picus/internal/managed"
	"picus/internal/telemetry"
	"picus/internal/terminal"
	"picus/internal/testdb"
	"picus/internal/topology"
)

func TestRecentChangesReadsHostingNodeOfService(t *testing.T) {
	db := testdb.New("agenttools_recent_changes")
	defer db.Close()
	pool := db.Pool(t)
	ctx := t.Context()
	now := time.Now().Truncate(time.Second)
	_, err := pool.Exec(ctx, `WITH
		person AS (INSERT INTO users (username, display_name, password_hash, role)
			VALUES ('change-operator', 'Operator', 'test', 'operator') RETURNING id),
		host AS (INSERT INTO devices (name) VALUES ('upstream-host') RETURNING id),
		record AS (INSERT INTO change_records (title, component, created_by, created_at, closed_at, status, outcome)
			SELECT 'rolling restart', 'other-component', id, $1::timestamptz - interval '10 minutes', $1, 'closed', 'success' FROM person RETURNING id),
		revision AS (INSERT INTO change_skill_revisions
			(skill_name, revision, component, source_outcome, source_closed_at, evidence, plan, author_id)
			SELECT 'restart skill', 1, 'other-component', 'success', $1, '{}', '{}', id FROM person RETURNING id),
		run AS (INSERT INTO change_runs (revision_id, skill_name, revision, content_digest, component, from_version, to_version,
			bindings, plan, plan_digest, scope_key, requested_by_id, requested_by, expires_at, created_at, finished_at, status)
			SELECT revision.id, 'restart skill', 1, 'digest', 'other-component', 'v1', 'v2', '{}', '{}', 'plan', 'scope',
				person.id, 'change-operator', $1 + interval '1 day', $1 - interval '10 minutes', $1, 'succeeded'
			FROM revision CROSS JOIN person RETURNING id),
		step AS (INSERT INTO change_run_steps (run_id, seq, plan_step, role, device_id, device_name, phase, approval, status)
			SELECT run.id, 1, 's1', 'node', host.id, 'upstream-host', 'change', 'per_step', 'succeeded' FROM run CROSS JOIN host),
		win AS (INSERT INTO terminal_windows (request_id, device_id, device_name, username, user_id, starts_at, expires_at, change_id)
			SELECT 500, host.id, 'upstream-host', 'change-operator', person.id, $1 - interval '10 minutes', $1, record.id
			FROM host CROSS JOIN person CROSS JOIN record),
		session AS (INSERT INTO terminal_sessions
			(request_id, device_id, device_name, username, user_id, cols, rows, max_seconds, status, started_at, ended_at)
			SELECT 500, host.id, 'upstream-host', 'change-operator', person.id, 100, 50, 600, 'ended', $1 - interval '10 minutes', $1
			FROM host CROSS JOIN person),
		target AS (INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
			SELECT 'prometheus_rules', id, 'change-operator', 'change-operator' FROM host RETURNING id),
		delivery AS (INSERT INTO managed_deliveries (target_id, sha256, size, status, trigger, requested_by, requested_at, finished_at)
			SELECT id, 'hash', 1, 'applied', 'change', 'change-operator', $1 - interval '10 minutes', $1 FROM target)
		INSERT INTO action_requests (action, steps, risk, device_id, device_name, reason, source, requested_by,
			status, expires_at, started_at, finished_at)
		SELECT 'restart', '[]', 'low', id, device_name, '', 'manual', 'change-operator', 'succeeded', $1, since, since
		FROM host CROSS JOIN (VALUES ('upstream-host', $1 - interval '5 minutes'), ('outside-host', $1 - interval '5 minutes'),
			('upstream-host', $1 - interval '15 hours')) AS actions(device_name, since)`, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `WITH nodes AS (
		INSERT INTO topology_nodes (kind, key, name, manual) VALUES
			('service', 'checkout', 'checkout', true), ('host', 'upstream-host', 'upstream-host', true)
		RETURNING id, kind
	)
	INSERT INTO topology_edges (from_id, to_id, relation, source)
	SELECT service.id, host.id, 'runs_on', 'manual'
	FROM nodes service CROSS JOIN nodes host WHERE service.kind = 'service' AND host.kind = 'host'`); err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	queue := jobs.New(pool, log)
	acts := actions.New(pool, queue, nil, nil, log)
	terms := terminal.New(pool, queue, acts, nil, nil, terminal.Options{}, log)
	defer terms.Stop(context.Background())
	records := changes.New(pool, changes.Options{})
	runs := changerun.New(pool, queue, nil, acts, log, changerun.Options{})
	deliveries := managed.New(pool, queue, nil, nil, nil, nil, log)
	cfg := config.Config{}
	devs := devices.New(pool, queue, nil, "", "", "", log, "")
	graph := topology.New(pool, nil, nil, devs, telemetry.New(cfg, log), nil, cfg, log)
	defer graph.Stop(context.Background())
	tool := RecentChanges(graph, 2, ChangeReaders{Runs: runs.InvestigationChanges, Records: records.InvestigationChanges,
		Sessions: terms.InvestigationChanges, Deliveries: deliveries.InvestigationChanges, Actions: acts.InvestigationChanges})
	args, _ := json.Marshal(map[string]any{"object": "checkout", "kind": "service", "start": now.Add(-6 * time.Hour), "end": now})
	result, err := tool.Run(ctx, viewer, args)
	if err != nil || result.Conclusion != "" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	var items map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result.Content), &items); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]string{
		"change_runs": "s1", "change_records": "rolling restart", "terminal_sessions": "change_id",
		"managed_deliveries": "prometheus_rules", "executed_actions": "restart",
	} {
		var rows []json.RawMessage
		if err := json.Unmarshal(items[source], &rows); err != nil || len(rows) != 1 || !strings.Contains(string(rows[0]), want) {
			t.Fatalf("%s = %s, err = %v", source, items[source], err)
		}
	}
}

func TestRecentChangesUsesBothDirectionsAndArchivesEmptyResults(t *testing.T) {
	start := time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC)
	end := start.Add(7 * time.Hour)
	graph := topologyQueryFake{query: func(q agent.TopologyQuery) (json.RawMessage, error) {
		if q.Node != "db" || q.Direction != "both" || q.Hops != 3 {
			t.Fatalf("topology query = %+v", q)
		}
		return json.RawMessage(`{"nodes":[{"name":"db"},{"name":"API"},{"name":"gateway"},{"name":"db-host"},{"name":"db"}]}`), nil
	}}
	for _, test := range []struct {
		name  string
		items []json.RawMessage
		fail  error
	}{
		{name: "found", items: []json.RawMessage{json.RawMessage(`{"id":17,"status":"applied"}`)}},
		{name: "empty"},
		{name: "unavailable", fail: errors.New("query unavailable")},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			read := func(_ context.Context, names []string, from, to time.Time, limit int) ([]json.RawMessage, error) {
				calls++
				if !slices.Equal(names, []string{"api", "db", "db-host", "gateway"}) || !from.Equal(start) || !to.Equal(end) || limit <= 0 {
					t.Fatalf("read scope = %v, %s..%s, limit %d", names, from, to, limit)
				}
				return test.items, test.fail
			}
			tool := RecentChanges(graph, 3, ChangeReaders{Runs: read, Records: read, Sessions: read, Deliveries: read, Actions: read})
			args, _ := json.Marshal(map[string]any{"object": "db", "start": start, "end": end})
			res, err := tool.Run(t.Context(), viewer, args)
			if err != nil || calls != 5 || !tool.ReadOnly {
				t.Fatalf("calls = %d, result = %+v, err = %v", calls, res, err)
			}
			if test.fail != nil {
				if res.Observation != agent.ObservationPartialScan || !res.ArchiveOnly || !strings.Contains(res.Conclusion, "未查全") {
					t.Fatalf("missing data read as complete: %+v", res)
				}
				return
			}
			var content map[string]json.RawMessage
			if err := json.Unmarshal([]byte(res.Content), &content); err != nil {
				t.Fatal(err)
			}
			for _, source := range []string{"change_runs", "change_records", "terminal_sessions", "managed_deliveries", "executed_actions"} {
				var items []json.RawMessage
				if err := json.Unmarshal(content[source], &items); err != nil || len(items) != len(test.items) {
					t.Fatalf("%s = %s, err = %v", source, content[source], err)
				}
			}
			if test.name == "empty" {
				if !res.ArchiveOnly || res.Observation != agent.ObservationNoData || !strings.Contains(res.Conclusion, "没有 Picus 平台变更记录") {
					t.Fatalf("empty result = %+v", res)
				}
			} else if res.Conclusion != "" || res.ArchiveOnly {
				t.Fatalf("changes were hidden: %+v", res)
			}
		})
	}
}
