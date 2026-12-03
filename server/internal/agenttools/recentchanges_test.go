package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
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
		hosts AS (INSERT INTO devices (name) VALUES ('app-01'), ('ledger') RETURNING id, name),
		host AS (SELECT id FROM hosts WHERE name = 'app-01'),
		record AS (INSERT INTO change_records (title, component, created_by, created_at, closed_at, status, outcome)
			SELECT 'rolling restart', 'other-component', id, $1::timestamptz - interval '10 minutes', $1, 'closed', 'success' FROM person RETURNING id),
		revision AS (INSERT INTO change_skill_revisions
			(skill_name, revision, component, source_outcome, source_closed_at, evidence, plan, author_id)
			SELECT 'restart skill', 1, 'other-component', 'success', $1, '{}', '{}', id FROM person RETURNING id),
		run AS (INSERT INTO change_runs (revision_id, skill_name, revision, content_digest, component, from_version, to_version,
			bindings, plan, plan_digest, scope_key, requested_by_id, requested_by, expires_at, created_at, finished_at, status)
			SELECT revision.id, skill.name, 1, 'digest', skill.component, 'v1', 'v2', '{}', '{}', 'plan', 'scope',
				person.id, 'change-operator', $1 + interval '1 day', $1 - interval '10 minutes', $1, 'succeeded'
			FROM revision CROSS JOIN person CROSS JOIN (VALUES ('restart skill', 'other-component'), ('ledger deploy', 'ledger'))
				AS skill(name, component) RETURNING id, skill_name),
		step AS (INSERT INTO change_run_steps (run_id, seq, plan_step, role, device_id, device_name, phase, approval, status)
			SELECT run.id, CASE WHEN name = 'app-01' THEN 1 ELSE 2 END, name, 'node', hosts.id, name,
				'change', 'per_step', 'succeeded' FROM run CROSS JOIN hosts
			WHERE run.skill_name = 'restart skill' OR hosts.name = 'app-01'),
		win AS (INSERT INTO terminal_windows (request_id, device_id, device_name, username, user_id, starts_at, expires_at, change_id)
			SELECT 500, host.id, 'app-01-before-rename', 'change-operator', person.id, $1 - interval '10 minutes', $1, record.id
			FROM host CROSS JOIN person CROSS JOIN record),
		session AS (INSERT INTO terminal_sessions
			(request_id, device_id, device_name, username, user_id, cols, rows, max_seconds, status, started_at, ended_at)
			SELECT 500 + hosts.id, hosts.id, name, 'change-operator', person.id, 100, 50, 600, 'ended', $1 - interval '10 minutes', $1
			FROM hosts CROSS JOIN person),
		target AS (INSERT INTO managed_targets (kind, device_id, created_by, updated_by)
			SELECT 'prometheus_rules', id, 'change-operator', 'change-operator' FROM hosts RETURNING id),
		delivery AS (INSERT INTO managed_deliveries (target_id, sha256, size, status, trigger, requested_by, requested_at, finished_at)
			SELECT id, 'hash', 1, 'applied', 'change', 'change-operator', $1 - interval '10 minutes', $1 FROM target),
		label_only AS (INSERT INTO change_records (title, component, created_by, created_at)
			SELECT label.title, label.component, id, $1 - interval '10 minutes'
			FROM person CROSS JOIN (VALUES ('manual release', 'ledger'), ('host-only label', 'app-01'))
				AS label(title, component))
		INSERT INTO action_requests (action, steps, risk, device_id, device_name, reason, source, requested_by,
			status, expires_at, started_at, finished_at)
		SELECT 'restart', '[]', 'low', id, CASE WHEN name = 'app-01' THEN 'app-01-before-rename' ELSE name END,
			'', 'manual', 'change-operator', 'succeeded', $1, since, since
		FROM hosts CROSS JOIN (VALUES ($1 - interval '5 minutes'), ($1 - interval '15 hours')) AS actions(since)`, now)
	if err != nil {
		t.Fatal(err)
	}
	var serviceID int64
	if err := pool.QueryRow(ctx, `WITH
		service AS (INSERT INTO topology_nodes (kind, key, name, manual)
			VALUES ('service', 'ledger', 'ledger', true) RETURNING id),
		hosts AS (INSERT INTO topology_nodes (kind, key, name, manual, attrs)
			SELECT 'host', 'device:' || id, name, true, jsonb_build_object('device_id', id)
			FROM devices RETURNING id, name),
		placement AS (INSERT INTO topology_edges (from_id, to_id, relation, source)
			SELECT service.id, hosts.id, 'runs_on', 'manual'
			FROM service CROSS JOIN hosts WHERE hosts.name = 'app-01')
		SELECT id FROM service`).Scan(&serviceID); err != nil {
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
	type runEvidence struct {
		Skill     string
		Steps     []struct{ Host string }
		StepCount int `json:"step_count"`
	}
	for _, tc := range []struct {
		name, object, kind, host, actionHost string
		service                              bool
	}{
		{"service by kind", "ledger", "service", "app-01", "app-01-before-rename", true},
		{"service by ID", strconv.FormatInt(serviceID, 10), "", "app-01", "app-01-before-rename", true},
		{"direct host", "ledger", "host", "ledger", "ledger", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, _ := json.Marshal(map[string]any{"object": tc.object, "kind": tc.kind, "start": now.Add(-6 * time.Hour), "end": now})
			result, err := tool.Run(ctx, viewer, args)
			if err != nil || result.Conclusion != "" {
				t.Fatalf("result = %+v, err = %v", result, err)
			}
			var got struct {
				Nodes      []changeNode                 `json:"matched_nodes"`
				Runs       []runEvidence                `json:"change_runs"`
				Records    []struct{ Title string }     `json:"change_records"`
				Sessions   []struct{ Host string }      `json:"terminal_sessions"`
				Deliveries []struct{ Host string }      `json:"managed_deliveries"`
				Actions    []struct{ Host string }      `json:"executed_actions"`
				Unknown    map[string][]json.RawMessage `json:"scope_unknown"`
			}
			if err := json.Unmarshal([]byte(result.Content), &got); err != nil {
				t.Fatal(err)
			}
			for _, source := range []struct {
				name, want string
				rows       []struct{ Host string }
			}{
				{"sessions", tc.host, got.Sessions},
				{"deliveries", tc.host, got.Deliveries},
				{"actions", tc.actionHost, got.Actions},
			} {
				if len(source.rows) != 1 || source.rows[0].Host != source.want {
					t.Fatalf("%s = %+v, want just %s", source.name, source.rows, source.want)
				}
			}
			wantRuns := map[string]int{"restart skill": 2}
			if tc.service {
				wantRuns["ledger deploy"] = 1
			}
			for _, run := range got.Runs {
				if run.StepCount != wantRuns[run.Skill] || len(run.Steps) != 1 || run.Steps[0].Host != tc.host {
					t.Fatalf("run = %+v, want %d total and only steps for %s", run, wantRuns[run.Skill], tc.host)
				}
				delete(wantRuns, run.Skill)
			}
			if len(wantRuns) != 0 {
				t.Fatalf("missing runs: %v", wantRuns)
			}
			if len(got.Unknown) != 0 {
				t.Fatalf("unexpected scope unknown: %+v", got.Unknown)
			}
			if tc.service {
				if len(got.Nodes) != 2 || got.Nodes[0].ID != serviceID ||
					!slices.Equal(got.Nodes[0].HostIDs, []int64{got.Nodes[1].ID}) ||
					len(got.Nodes[0].DeviceIDs) != 1 || !slices.Equal(got.Nodes[0].DeviceIDs, got.Nodes[1].DeviceIDs) {
					t.Fatalf("service and host scope = %+v", got.Nodes)
				}
				var titles []string
				for _, record := range got.Records {
					titles = append(titles, record.Title)
				}
				slices.Sort(titles)
				if !slices.Equal(titles, []string{"manual release", "rolling restart"}) {
					t.Fatalf("confirmed records = %v", titles)
				}
			} else if len(got.Records) != 0 {
				t.Fatalf("direct host matched a service's records: %s", result.Content)
			}
		})
	}
	t.Run("run without device scope", func(t *testing.T) {
		for _, resolved := range []bool{true, false} {
			items, err := runs.InvestigationChanges(ctx, nil, nil, []string{"ledger"}, resolved, now.Add(-6*time.Hour), now, 2)
			if err != nil || len(items) != 1 || items[0].Matched != resolved {
				t.Fatalf("resolved = %v, items = %+v, err = %v", resolved, items, err)
			}
			var got runEvidence
			if err := json.Unmarshal(items[0].Item, &got); err != nil || got.Skill != "ledger deploy" || got.StepCount != 1 || got.Steps != nil {
				t.Fatalf("run = %s, err = %v", items[0].Item, err)
			}
		}
	})
}

func TestRecentChangesUsesBothDirectionsAndArchivesEmptyResults(t *testing.T) {
	start := time.Date(2026, 11, 30, 2, 0, 0, 0, time.UTC)
	end := start.Add(7 * time.Hour)
	for _, test := range []struct {
		name        string
		items       []changeItem
		fail        error
		topologyGap bool
	}{
		{name: "found", items: []changeItem{{Item: json.RawMessage(`{"id":17,"status":"applied"}`), Matched: true}}},
		{name: "unknown", items: []changeItem{{Item: json.RawMessage(`{"id":17,"status":"applied"}`)}}},
		{name: "unresolved", items: []changeItem{{Item: json.RawMessage(`{"id":17,"status":"applied"}`)}}, topologyGap: true},
		{name: "empty"},
		{name: "unavailable", fail: errors.New("query unavailable")},
	} {
		t.Run(test.name, func(t *testing.T) {
			wantHosts := []string{"app-01"}
			if test.topologyGap || test.name == "empty" {
				wantHosts = nil
			}
			graph := topologyQueryFake{query: func(q agent.TopologyQuery) (json.RawMessage, error) {
				if q.Node != "ledger" || q.NodeKind != "service" || q.Direction != "both" || q.Hops != 3 {
					t.Fatalf("topology query = %+v", q)
				}
				if test.topologyGap {
					return nil, errors.New("no such service")
				}
				if len(wantHosts) == 0 {
					return json.RawMessage(`{"nodes":[{"id":1,"kind":"service","name":"Ledger"}]}`), nil
				}
				return json.RawMessage(`{"nodes":[{"id":1,"kind":"service","name":"Ledger"},{"id":2,"kind":"host","name":"app-01"}]}`), nil
			}}
			calls := 0
			read := func(_ context.Context, ids []int64, hosts, components []string, resolved bool, from, to time.Time, limit int) ([]changeItem, error) {
				calls++
				if len(ids) != 0 || !slices.Equal(hosts, wantHosts) || !slices.Equal(components, []string{"ledger"}) ||
					resolved == test.topologyGap || !from.Equal(start) || !to.Equal(end) || limit <= 0 {
					t.Fatalf("read scope = %v, %v, %v, resolved %t, %s..%s, limit %d", ids, hosts, components, resolved, from, to, limit)
				}
				return test.items, test.fail
			}
			tool := RecentChanges(graph, 3, ChangeReaders{Runs: read, Records: read, Sessions: read, Deliveries: read, Actions: read})
			args, _ := json.Marshal(map[string]any{"object": "ledger", "kind": "service", "start": start, "end": end})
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
			if len(wantHosts) > 0 && (!strings.Contains(string(content["gaps"]), "无法确定主机标识") ||
				!strings.Contains(res.Summary, "无法确定主机标识")) {
				t.Fatalf("missing host identity gap: %s", content["gaps"])
			}
			matchedCount := 0
			if test.name == "found" {
				matchedCount = 1
			}
			for _, source := range []string{"change_runs", "change_records", "terminal_sessions", "managed_deliveries", "executed_actions"} {
				var items []json.RawMessage
				if err := json.Unmarshal(content[source], &items); err != nil || len(items) != matchedCount {
					t.Fatalf("%s = %s, err = %v", source, content[source], err)
				}
			}
			switch test.name {
			case "empty":
				if !res.ArchiveOnly || res.Observation != agent.ObservationNoData || !strings.Contains(res.Conclusion, "没有 Picus 平台变更记录") {
					t.Fatalf("empty result = %+v", res)
				}
			case "unknown", "unresolved":
				var unknown map[string][]json.RawMessage
				if err := json.Unmarshal(content["scope_unknown"], &unknown); err != nil || len(unknown) != 5 ||
					res.ArchiveOnly || res.Observation != agent.ObservationPartialScan || !strings.Contains(res.Conclusion, "范围不明") {
					t.Fatalf("unconfirmed changes = %+v, err = %v", res, err)
				}
			case "found":
				if res.Conclusion != "" || res.ArchiveOnly {
					t.Fatalf("changes were hidden: %+v", res)
				}
			}
		})
	}
}
