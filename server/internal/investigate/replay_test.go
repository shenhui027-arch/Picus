package investigate

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// replayFixture is a field drill as Alertmanager pushed it (testdata/replay): batches at offsets from
// the injection, and what the platform should make of them.
type replayFixture struct {
	Name   string `json:"name"`
	Pushes []struct {
		At     string        `json:"at"`
		Alerts []replayAlert `json:"alerts"`
	} `json:"pushes"`
	// Topology are the relations fusion relied on in the field, between the objects the alerts name;
	// Kind "entry" marks an entry service, "host" a host, and "component" a middleware instance on a host.
	Topology []struct {
		Kind    string `json:"kind"`
		From    string `json:"from"`
		To      string `json:"to"`
		Toward  int    `json:"toward"`
		Subtype string `json:"subtype"`
	} `json:"topology"`
	Expect struct {
		Groups []struct {
			Members []string `json:"members"`
			Primary string   `json:"primary"`
			Impact  *string  `json:"impact"` // empty requires SQL NULL; otherwise a member alias
		} `json:"groups"`
		Auto    int      `json:"auto"`
		Skipped []string `json:"skipped"`
		// Cycles are the alert cycles (one notification card each) the round opens for an alert, and
		// how often the last of them was triggered.
		Cycles map[string]struct {
			Cycles   int `json:"cycles"`
			Triggers int `json:"triggers"`
		} `json:"cycles"`
	} `json:"expect"`
}

type replayAlert struct {
	ID     string            `json:"id"`
	Status string            `json:"status"`
	Starts string            `json:"starts"`
	Ends   string            `json:"ends"`
	Labels map[string]string `json:"labels"`
}

// replayed are the drills the platform is checked against; a fix adds the drill it makes pass.
var replayed = []string{"h01", "h02", "h03", "h04", "h05", "delayed-caller", "f04", "f05", "f06", "f06-host", "f07"}

// Each field drill replayed against the platform: its incidents end up in the expected fault groups
// with the expected primary, the fault is investigated automatically as often as expected, and what
// was not investigated says why. Earlier rounds (negative offsets) are pushed first, with automatic
// investigation off, and their recovery times are written back as they were, so that they lie as far
// in the past as in the field.
func TestDrillReplay(t *testing.T) {
	for _, name := range replayed {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", "replay", name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var f replayFixture
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatal(err)
			}
			replay(t, name, f)
		})
	}
}

func replay(t *testing.T, name string, f replayFixture) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("replay") }))
	topo := replayTopology{
		links:      map[[2]string]incidents.Link{},
		entries:    map[string]bool{},
		kinds:      map[string]string{},
		components: map[[2]string]string{},
	}
	for _, l := range f.Topology {
		switch l.Kind {
		case "entry":
			topo.entries[l.From] = true
		case "host":
			topo.kinds[l.From] = incidents.ObjectHost
		case "component":
			topo.components[[2]string{l.From, l.To}] = l.Subtype
		default:
			topo.links[[2]string{l.From, l.To}] = incidents.Link{Kind: l.Kind, Hops: 1, Toward: l.Toward, Path: []string{l.From, l.To}}
		}
	}
	testIncidents.UseTopology(topo)
	t.Cleanup(func() { testIncidents.UseTopology(nil) })
	endEarlierIncidents(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	offset := func(s string) time.Duration {
		t.Helper()
		d, err := time.ParseDuration(s)
		if err != nil {
			t.Fatalf("offset %q: %v", s, err)
		}
		return d
	}
	// The injection is put so that the last push is a minute ago: every time is in the past.
	last := time.Duration(0)
	for _, p := range f.Pushes {
		last = max(last, offset(p.At))
	}
	inject := time.Now().Add(-last - time.Minute)
	// Fingerprints of this run only: an alert a closed incident of an earlier run holds with a later
	// start would be taken for that incident's and dropped.
	run := strconv.FormatInt(time.Now().UnixNano(), 36)
	fingerprint := func(id string) string { return name + "/" + run + "/" + id }

	exec(`UPDATE investigation_settings SET enabled = FALSE`)
	var round time.Time
	var firstCycle int64 // the first alert cycle the round may open
	// settleCycles ends the stability window of every recovered alert cycle and settles them.
	settleCycles := func() {
		t.Helper()
		exec(`UPDATE incident_alert_cycles SET resolve_after = now() - interval '1 second' WHERE status = 'resolving'`)
		if err := testIncidents.SettleCycles(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range f.Pushes {
		if round.IsZero() && offset(p.At) >= 0 {
			// Earlier rounds lie hours back: their recoveries are long settled.
			settleCycles()
			if err := testPool.QueryRow(ctx, `SELECT COALESCE(max(id), 0) + 1 FROM incident_alert_cycles`).Scan(&firstCycle); err != nil {
				t.Fatal(err)
			}
			exec(`UPDATE investigation_settings SET enabled = TRUE`)
			round = time.Now()
		}
		// In the field investigations ran while the fault went on: let them, before anything recovers.
		if !round.IsZero() && slices.ContainsFunc(p.Alerts, func(a replayAlert) bool { return a.Status == "resolved" }) {
			waitForInvestigations(t)
		}
		var alerts []any
		for _, a := range p.Alerts {
			alert := map[string]any{"status": a.Status, "labels": a.Labels, "fingerprint": fingerprint(a.ID),
				"annotations": map[string]string{"summary": a.Labels["alertname"]},
				"startsAt":    inject.Add(offset(a.Starts)).Format(time.RFC3339Nano)}
			if a.Ends != "" {
				alert["endsAt"] = inject.Add(offset(a.Ends)).Format(time.RFC3339Nano)
			}
			alerts = append(alerts, alert)
		}
		body, _ := json.Marshal(map[string]any{"alerts": alerts})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/incidents/alertmanager", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+webhookToken)
		rec := httptest.NewRecorder()
		testHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("push at %s: %d %s", p.At, rec.Code, rec.Body)
		}
		// Earlier rounds recovered when the alerts said, not now. The round itself is pushed as it
		// happens, in a hurry: its recoveries are as recent as the pushes.
		if round.IsZero() {
			exec(`UPDATE incidents i SET resolved_at = e.ended_at FROM incident_episodes e
				WHERE e.incident_id = i.id AND e.ended_at IS NOT NULL AND i.status = 'resolved' AND i.resolved_at > e.ended_at
				  AND e.id = (SELECT max(id) FROM incident_episodes WHERE incident_id = i.id)`)
		}
	}
	if round.IsZero() {
		t.Fatal("no push at or after the injection")
	}

	incidentOf := map[string]int64{}
	for _, p := range f.Pushes {
		for _, a := range p.Alerts {
			var id int64
			if err := testPool.QueryRow(ctx, `SELECT incident_id FROM incident_alerts WHERE fingerprint = $1 ORDER BY incident_id DESC LIMIT 1`,
				fingerprint(a.ID)).Scan(&id); err != nil {
				t.Fatalf("incident of %s: %v", a.ID, err)
			}
			incidentOf[a.ID] = id
		}
	}
	var members []int64
	for _, id := range incidentOf {
		members = append(members, id)
	}
	waitForInvestigations(t)

	for _, g := range f.Expect.Groups {
		groupOf := func(alias string) (int64, int64) {
			t.Helper()
			var group, primary int64
			if err := testPool.QueryRow(ctx, `SELECT g.id, COALESCE(g.primary_incident_id, 0) FROM fault_group_members m JOIN fault_groups g ON g.id = m.group_id
				WHERE m.incident_id = $1`, incidentOf[alias]).Scan(&group, &primary); err != nil {
				t.Fatalf("group of %s: %v", alias, err)
			}
			return group, primary
		}
		want, primary := groupOf(g.Primary)
		if primary != incidentOf[g.Primary] {
			t.Errorf("primary of the group of %s is #%d, want %s (#%d)", g.Primary, primary, g.Primary, incidentOf[g.Primary])
		}
		expected := map[int64]bool{incidentOf[g.Primary]: true}
		for _, alias := range g.Members {
			expected[incidentOf[alias]] = true
			if got, _ := groupOf(alias); got != want {
				t.Errorf("%s is in group %d, want %d with %s", alias, got, want, g.Primary)
			}
		}
		// Nothing else of the drill joined it.
		for alias, id := range incidentOf {
			if got, _ := groupOf(alias); got == want && !expected[id] {
				t.Errorf("%s is in the group of %s", alias, g.Primary)
			}
		}
		if g.Impact != nil {
			var raw []byte
			if err := testPool.QueryRow(ctx, `SELECT impact FROM fault_groups WHERE id = $1`, want).Scan(&raw); err != nil {
				t.Fatalf("impact of the group of %s: %v", g.Primary, err)
			}
			if *g.Impact == "" {
				if raw != nil {
					t.Errorf("impact of the group of %s is %s, want NULL", g.Primary, raw)
				}
				continue
			}
			id, ok := incidentOf[*g.Impact]
			if !ok || !expected[id] {
				t.Fatalf("impact alias %s is not a member of the group of %s", *g.Impact, g.Primary)
			}
			var impact incidents.Impact
			if err := json.Unmarshal(raw, &impact); err != nil || impact.Member != id {
				t.Errorf("impact of the group of %s is %s, want member %s (#%d)", g.Primary, raw, *g.Impact, id)
			}
		}
	}
	var auto int
	var skipped []string
	rows, err := testPool.Query(ctx, `SELECT trigger, status, reason_code FROM investigation_reports
		WHERE incident_id = ANY($1) AND created_at >= $2`, members, round)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var trigger, status, code string
		if err := rows.Scan(&trigger, &status, &code); err != nil {
			t.Fatal(err)
		}
		switch {
		case status == StatusSkipped:
			skipped = append(skipped, code)
		case trigger == "auto":
			auto++
		}
	}
	rows.Close()
	sort.Strings(skipped)
	expected := slices.Clone(f.Expect.Skipped)
	sort.Strings(expected)
	if auto != f.Expect.Auto || !slices.Equal(skipped, expected) {
		t.Errorf("%s: %d automatic investigations, skipped %v; want %d, skipped %v", f.Name, auto, skipped, f.Expect.Auto, expected)
	}

	// Notifications: an alert that fires again within the stability window stays one card, counted up;
	// once the window passes, every cycle of the round is settled and none is left open.
	cycleOf := func(alias string) (cycles, triggers int, open bool) {
		t.Helper()
		if err := testPool.QueryRow(ctx, `SELECT count(*), COALESCE(max(trigger_count) FILTER (WHERE id = (SELECT max(id) FROM incident_alert_cycles WHERE incident_id = $1)), 0),
			COALESCE(bool_or(status <> 'resolved'), false)
			FROM incident_alert_cycles WHERE incident_id = $1 AND id >= $2`, incidentOf[alias], firstCycle).Scan(&cycles, &triggers, &open); err != nil {
			t.Fatal(err)
		}
		return
	}
	for alias, want := range f.Expect.Cycles {
		if cycles, triggers, _ := cycleOf(alias); cycles != want.Cycles || triggers != want.Triggers {
			t.Errorf("%s: %d alert cycles, the last triggered %d times; want %d, %d", alias, cycles, triggers, want.Cycles, want.Triggers)
		}
	}
	settleCycles()
	for alias := range incidentOf {
		if _, _, open := cycleOf(alias); open {
			t.Errorf("%s: an alert cycle is still open after its window", alias)
		}
	}
	if t.Failed() {
		dumpReplay(t, incidentOf, round)
	}
}

// dumpReplay logs what became of each alert of a failed replay.
func dumpReplay(t *testing.T, incidentOf map[string]int64, round time.Time) {
	t.Helper()
	ctx := context.Background()
	aliases := slices.Sorted(maps.Keys(incidentOf))
	for _, alias := range aliases {
		id := incidentOf[alias]
		var group, primary int64
		var status, reason string
		_ = testPool.QueryRow(ctx, `SELECT COALESCE(g.id, 0), COALESCE(g.primary_incident_id, 0), i.status, COALESCE(m.reasons::text, '')
			FROM incidents i LEFT JOIN fault_group_members m ON m.incident_id = i.id LEFT JOIN fault_groups g ON g.id = m.group_id
			WHERE i.id = $1`, id).Scan(&group, &primary, &status, &reason)
		var reports []string
		rows, _ := testPool.Query(ctx, `SELECT trigger || '/' || status || '/' || COALESCE(reason_code, '') FROM investigation_reports
			WHERE incident_id = $1 AND created_at >= $2 ORDER BY id`, id, round)
		for rows != nil && rows.Next() {
			var r string
			_ = rows.Scan(&r)
			reports = append(reports, r)
		}
		if rows != nil {
			rows.Close()
		}
		var cycles string
		_ = testPool.QueryRow(ctx, `SELECT COALESCE(string_agg(id || ':' || status || '×' || trigger_count, ' ' ORDER BY id), '') FROM incident_alert_cycles WHERE incident_id = $1`, id).Scan(&cycles)
		t.Logf("%-32s #%d group %d (%s, primary #%d) %s reports %v cycles [%s]", alias, id, group, status, primary, reason, reports, cycles)
	}
}

// waitForInvestigations waits until all queued or running investigations settle. Report or job
// progress resets the 30-second idle deadline, up to three minutes total. Job retries first back off 15 seconds.
func waitForInvestigations(t *testing.T) {
	t.Helper()
	const idleLimit = 30 * time.Second
	started := time.Now()
	ctx, cancel := context.WithDeadline(context.Background(), started.Add(3*time.Minute))
	defer cancel()
	idleDeadline := started.Add(idleLimit)
	var previous [2]string
	for ctx.Err() == nil && time.Now().Before(idleDeadline) {
		var busy bool
		var fingerprint [2]string
		poll, cancelPoll := context.WithDeadline(ctx, idleDeadline)
		err := testPool.QueryRow(poll, `SELECT
			EXISTS (SELECT 1 FROM investigation_reports WHERE status IN ('queued', 'investigating')),
			(SELECT COALESCE(string_agg(id || ':' || status, ',' ORDER BY id), '') FROM investigation_reports),
			(SELECT COALESCE(string_agg(id || ':' || attempt || ':' || run_at, ',' ORDER BY id), '') FROM jobs)`).
			Scan(&busy, &fingerprint[0], &fingerprint[1])
		pollErr := poll.Err()
		cancelPoll()
		if err != nil {
			if pollErr != nil {
				break
			}
			t.Fatal(err)
		}
		if !busy {
			return
		}
		if fingerprint != previous {
			previous = fingerprint
			idleDeadline = time.Now().Add(idleLimit)
		}
		time.Sleep(30 * time.Millisecond)
	}

	diagnostics, cancelDiagnostics := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDiagnostics()
	var reports, pendingJobs string
	if err := testPool.QueryRow(diagnostics, `SELECT
		(SELECT COALESCE(string_agg(format('id=%s status=%s reason_code=%L retry_at=%L', id, status, reason_code, retry_at), chr(10) ORDER BY id), '')
			FROM investigation_reports WHERE status IN ('queued', 'investigating')),
		(SELECT COALESCE(string_agg(format('kind=%s attempt=%s run_at=%s', kind, attempt, run_at), chr(10) ORDER BY id), '') FROM jobs)`).
		Scan(&reports, &pendingJobs); err != nil {
		t.Logf("读取超时诊断失败：%v", err)
	} else {
		t.Logf("仍在排队或调查中的报告：\n%s", reports)
		t.Logf("未完成的任务：\n%s", pendingJobs)
	}
	t.Fatalf("investigations did not settle after %s", time.Since(started).Round(time.Second))
}

// replayTopology knows the objects of a drill by name and the relations between them, listed one way
// and read both ways, and which of them are entry services; an instance is located at its host.
type replayTopology struct {
	links      map[[2]string]incidents.Link
	entries    map[string]bool
	kinds      map[string]string
	components map[[2]string]string
}

func (r replayTopology) FusionView(context.Context) (incidents.TopologyView, error) { return r, nil }

func (r replayTopology) node(name string) int64 {
	names := r.names()
	return int64(slices.Index(names, name) + 1)
}

func (r replayTopology) names() []string {
	var names []string
	add := func(n string) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	for pair := range r.links {
		add(pair[0])
		add(pair[1])
	}
	for n := range r.entries {
		add(n)
	}
	for n := range r.kinds {
		add(n)
	}
	for pair := range r.components {
		add(pair[0])
		add(pair[1])
	}
	sort.Strings(names)
	return names
}

func (r replayTopology) Locate(kind, name string, _ incidents.Scope) []int64 {
	if kind == incidents.ObjectPod {
		return nil
	}
	if host, _, err := net.SplitHostPort(name); err == nil {
		name = host
	}
	if id := r.node(name); id > 0 {
		return []int64{id}
	}
	return nil
}

func (r replayTopology) Component(hosts []int64, component, _ string) []int64 {
	component = strings.ToLower(strings.TrimSpace(component))
	var found []int64
	for pair, subtype := range r.components {
		if subtype == component && slices.Contains(hosts, r.node(pair[1])) {
			if found != nil {
				return nil
			}
			found = []int64{r.node(pair[0])}
		}
	}
	return found
}

func (r replayTopology) Link(a, b []int64, maxHops int) incidents.Link {
	names := r.names()
	an, bn := names[a[0]-1], names[b[0]-1]
	if an == bn {
		return incidents.Link{Kind: incidents.LinkSameNode, NodeKind: r.kinds[an], Path: []string{an}}
	}
	if l, ok := r.links[[2]string{an, bn}]; ok {
		return l
	}
	if l, ok := r.links[[2]string{bn, an}]; ok {
		l.Toward = -l.Toward
		l.Path = []string{an, bn}
		return l
	}
	// Like the real view, a chain of calls within maxHops relates the two: one depends on the other
	// through what lies between (an application, its database proxy, the database). Only calls are
	// followed, so the walk never passes through a host.
	if path := r.callChain(an, bn, maxHops); path != nil {
		return incidents.Link{Kind: incidents.LinkCalls, Hops: len(path) - 1, Toward: 1, Path: path}
	}
	if path := r.callChain(bn, an, maxHops); path != nil {
		slices.Reverse(path)
		return incidents.Link{Kind: incidents.LinkCalls, Hops: len(path) - 1, Toward: -1, Path: path}
	}
	return incidents.Link{}
}

// callChain is the shortest walk from a to what it depends on, along calls only, ending at b; nil
// when there is none within maxHops.
func (r replayTopology) callChain(a, b string, maxHops int) []string {
	pairs := slices.SortedFunc(maps.Keys(r.links), func(p, q [2]string) int {
		return strings.Compare(p[0]+"\x00"+p[1], q[0]+"\x00"+q[1])
	})
	paths := [][]string{{a}}
	for hop := 1; hop <= maxHops; hop++ {
		var next [][]string
		for _, p := range paths {
			x := p[len(p)-1]
			for _, pair := range pairs {
				l := r.links[pair]
				if pair[0] != x || l.Kind != incidents.LinkCalls || l.Toward != 1 || slices.Contains(p, pair[1]) ||
					r.kinds[pair[1]] == incidents.ObjectHost {
					continue
				}
				q := append(slices.Clone(p), pair[1])
				if pair[1] == b {
					return q
				}
				next = append(next, q)
			}
		}
		paths = next
	}
	return nil
}

// Entries walks from the node to what depends on it, one listed relation at a time.
func (r replayTopology) Entries(nodes []int64, maxHops int, firstService string) []incidents.ImpactEntry {
	var result []incidents.ImpactEntry
	seen := map[string]bool{}
	names := r.names()
	paths := [][]string{{names[nodes[0]-1]}}
	for hop := 0; hop <= maxHops; hop++ {
		var next [][]string
		for _, p := range paths {
			x := p[len(p)-1]
			if seen[x] || hop == 1 && firstService != "" && !strings.EqualFold(firstService, x) {
				continue
			}
			seen[x] = true
			if r.entries[x] {
				result = append(result, incidents.ImpactEntry{NodeID: int64(slices.Index(names, x) + 1), Path: p})
			}
			for pair, l := range r.links {
				switch {
				case pair[1] == x && l.Toward == 1:
					next = append(next, append(slices.Clone(p), pair[0]))
				case pair[0] == x && l.Toward == -1:
					next = append(next, append(slices.Clone(p), pair[1]))
				}
			}
		}
		paths = next
	}
	return result
}
