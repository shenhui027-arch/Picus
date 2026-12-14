package incidents

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/config"
)

// fakeTopology knows nodes by name and the links between them, listed one way and read both ways,
// and which of them are entry services.
type fakeTopology struct {
	links      map[[2]string]Link
	entries    map[string]bool
	kinds      map[string]string
	components map[[2]string]string
}

func (f *fakeTopology) FusionView(context.Context) (TopologyView, error) { return f, nil }

var fakeNames = []string{}

func nodeID(name string) int64 {
	if i := slices.Index(fakeNames, name); i >= 0 {
		return int64(i + 1)
	}
	fakeNames = append(fakeNames, name)
	return int64(len(fakeNames))
}

// Entries walks from the node to what depends on it, one listed link at a time.
func (f *fakeTopology) Entries(nodes []int64, maxHops int, firstService string) []ImpactEntry {
	var result []ImpactEntry
	seen := map[string]bool{}
	names := fakeNames
	paths := [][]string{{names[nodes[0]-1]}}
	for hop := 0; hop <= maxHops; hop++ {
		var next [][]string
		for _, p := range paths {
			x := p[len(p)-1]
			if seen[x] || hop == 1 && firstService != "" && !strings.EqualFold(firstService, x) {
				continue
			}
			seen[x] = true
			if f.entries[x] {
				result = append(result, ImpactEntry{NodeID: nodeID(x), Path: p})
			}
			for pair, l := range f.links {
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

func (f *fakeTopology) known(name string) bool {
	if f.entries[name] || f.kinds[name] != "" {
		return true
	}
	for pair := range f.links {
		if pair[0] == name || pair[1] == name {
			return true
		}
	}
	return false
}

// Locate finds the object itself by its name, an instance by its host; like the real view, never a pod.
func (f *fakeTopology) Locate(kind, name string, _ Scope) []int64 {
	if kind == ObjectPod {
		return nil
	}
	if host, _, err := net.SplitHostPort(name); err == nil && kind == ObjectInstance {
		name = host
	}
	if name != "" && f.known(name) {
		return []int64{nodeID(name)}
	}
	return nil
}

func (f *fakeTopology) Component(hosts []int64, component, _ string) []int64 {
	component = strings.ToLower(strings.TrimSpace(component))
	var found []int64
	for _, h := range hosts {
		if name := f.components[[2]string{fakeNames[h-1], component}]; name != "" {
			if found != nil {
				return nil
			}
			found = []int64{nodeID(name)}
		}
	}
	return found
}

func (f *fakeTopology) Link(a, b []int64, _ int) Link {
	an, bn := fakeNames[a[0]-1], fakeNames[b[0]-1]
	if an == bn {
		return Link{Kind: LinkSameNode, NodeKind: f.kinds[an], Path: []string{an}}
	}
	if l, ok := f.links[[2]string{an, bn}]; ok {
		return l
	}
	if l, ok := f.links[[2]string{bn, an}]; ok {
		l.Toward = -l.Toward
		l.Path = slices.Clone(l.Path)
		slices.Reverse(l.Path)
		return l
	}
	return Link{}
}

// dependsOn links a to b, a depending on b.
func dependsOn(kind, a, b string) (key [2]string, link Link) {
	return [2]string{a, b}, Link{Kind: kind, Hops: 1, Toward: 1, Path: []string{a, b}}
}

func link(kind, a, b string) [2]any {
	k, l := dependsOn(kind, a, b)
	return [2]any{k, l}
}

func coLocated(kind, a, b, via string) [2]any {
	return [2]any{[2]string{a, b}, Link{Kind: LinkCoLocated, NodeKind: kind, Hops: 2, Path: []string{a, via, b}}}
}

func topoOf(pairs ...[2]any) *fakeTopology {
	f := &fakeTopology{links: map[[2]string]Link{}}
	for _, p := range pairs {
		f.links[p[0].([2]string)] = p[1].(Link)
	}
	return f
}

func (f *fakeTopology) hosts(names ...string) *fakeTopology {
	if f.kinds == nil {
		f.kinds = map[string]string{}
	}
	for _, name := range names {
		f.kinds[name] = ObjectHost
	}
	return f
}

func (f *fakeTopology) withComponent(host, component, instance string) *fakeTopology {
	if f.components == nil {
		f.components = map[[2]string]string{}
	}
	f.components[[2]string{host, strings.ToLower(strings.TrimSpace(component))}] = instance
	return f
}

func (e *testEnv) group(id int64) *Group {
	e.t.Helper()
	g, err := e.service.groupOf(context.Background(), e.pool, id)
	if err != nil {
		e.t.Fatal(err)
	}
	if g == nil {
		e.t.Fatalf("incident %d has no group", id)
	}
	return g
}

// incidentOf finds the one incident of a rule about an object name.
func (e *testEnv) incidentOf(rule, object string) Incident {
	e.t.Helper()
	for _, inc := range e.all() {
		if inc.Rule == rule && inc.Object == object {
			return inc
		}
	}
	e.t.Fatalf("no incident of %s on %s in %+v", rule, object, e.all())
	return Incident{}
}

func memberIDs(g *Group) []int64 {
	var out []int64
	for _, m := range g.Members {
		out = append(out, m.ID)
	}
	slices.Sort(out)
	return out
}

func reasonCodes(m GroupMember) []string {
	var out []string
	for _, r := range m.Reasons {
		out = append(out, r.Code)
	}
	return out
}

func memberOf(g *Group, id int64) GroupMember {
	for _, m := range g.Members {
		if m.ID == id {
			return m
		}
	}
	return GroupMember{}
}

func TestSameObjectRulesShareAGroup(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("HighCPU", "fp1", t0, "host", "node-1"))
	e.mustSend(firing("DiskFull", "fp2", t0.Add(time.Minute), "host", "node-1"))
	e.mustSend(firing("HighCPU", "fp3", t0.Add(time.Minute), "host", "node-1", "core", "2"))

	cpu, disk := e.incidentOf("HighCPU", "node-1"), e.incidentOf("DiskFull", "node-1")
	if len(e.all()) != 2 || cpu.AlertCount != 2 || cpu.ObjectKind != ObjectHost {
		t.Fatalf("want one incident per rule on the host: %+v", e.all())
	}
	g := e.group(cpu.ID)
	if !slices.Equal(memberIDs(g), []int64{cpu.ID, disk.ID}) || g.PrimaryID != cpu.ID {
		t.Fatalf("group: %+v", g)
	}
	if codes := reasonCodes(memberOf(g, disk.ID)); !slices.Equal(codes, []string{"same_object", "close_in_time"}) {
		t.Fatalf("reasons: %v", codes)
	}
}

func TestFusionKeepsRelatedCandidatesDuringAlertStorm(t *testing.T) {
	for _, tt := range []struct {
		name, service, reason string
		topology              Topology
		otherCluster          bool
	}{
		{"same object", "database", "same_object", nil, false},
		{"direct dependency", "api", LinkCalls, topoOf(link(LinkCalls, "api", "database")), false},
		{"same name in another cluster", "database", "same_object", nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, testToken)
			e.service.UseTopology(tt.topology)
			e.mustSend(firing("DatabaseDown", "origin", t0, "service", "database", "cluster", "prod"))
			origin := e.incidentOf("DatabaseDown", "database")
			wantGroup := e.group(origin.ID).ID

			// Seed unrelated active groups outside the webhook timings.
			seedNoise := func(at time.Time, count int, cluster, service string) {
				t.Helper()
				if _, err := e.pool.Exec(t.Context(), `WITH noise AS (
					SELECT 'noise:' || $3::text || ':' || n AS key, COALESCE(NULLIF($4::text, ''), 'noise-' || n) AS object
					FROM generate_series(1, $2::int) n
				), subjects AS (
					INSERT INTO incidents (group_key, title, severity, status, service, labels, object_kind, object, started_at, last_seen_at)
					SELECT key, 'Unrelated alert', 'P1', 'firing', object,
						jsonb_build_object('service', object, 'cluster', $3::text), 'service', object, $1, $1
					FROM noise RETURNING id
				), groups AS (
					INSERT INTO fault_groups (primary_incident_id, started_at)
					SELECT id, $1 FROM subjects RETURNING id, primary_incident_id
				)
				INSERT INTO fault_group_members (incident_id, group_id, source)
				SELECT primary_incident_id, id, 'auto' FROM groups`, at, count, cluster, service); err != nil {
					t.Fatal(err)
				}
			}
			seedNoise(t0.Add(time.Minute), maxCandidates-2, "prod", "")
			started := time.Now()
			e.mustSend(firing("UnrelatedProbe", "probe", t0.Add(time.Minute), "service", "unrelated", "cluster", "prod"))
			baseline := time.Since(started)
			e.mustSend(firing("UnrelatedProbe", "extra", t0.Add(time.Minute), "service", "unrelated-extra", "cluster", "prod"))
			noiseCount := maxCandidates
			if tt.otherCluster {
				// These precede the original in the reserve query and would exhaust the unscoped limit.
				seedNoise(t0.Add(30*time.Second), reservedCandidates, "staging", "database")
				noiseCount += reservedCandidates
			}
			started = time.Now()
			e.mustSend(firing("NewSymptom", "symptom", t0.Add(2*time.Minute), "service", tt.service, "cluster", "prod"))
			t.Logf("webhook latency with %d unrelated incidents: %s; with %d and reserved candidates: %s",
				maxCandidates-2, baseline, noiseCount, time.Since(started))

			var symptomID int64
			if err := e.pool.QueryRow(t.Context(), `SELECT id FROM incidents WHERE rule = 'NewSymptom' AND object = $1`, tt.service).Scan(&symptomID); err != nil {
				t.Fatal(err)
			}
			got := e.group(symptomID)
			if got.ID != wantGroup || !slices.Contains(reasonCodes(memberOf(got, symptomID)), tt.reason) {
				t.Fatalf("symptom joined group %d, want %d via %q: %+v", got.ID, wantGroup, tt.reason, got.Members)
			}
		})
	}
}

func TestPrimaryReasonRefreshesWhenTheWinnerStays(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("HighCPU", "fp1", t0, "host", "node-1"))
	cpu := e.incidentOf("HighCPU", "node-1")
	initial := e.group(cpu.ID)
	e.mustSend(firing("DiskFull", "fp2", t0.Add(time.Minute), "host", "node-1"))

	assertReason := func() int64 {
		t.Helper()
		g := e.group(cpu.ID)
		if g.PrimaryID != cpu.ID || g.MemberCount != 2 || len(g.Log) == 0 || g.Log[0].Kind != "primary" {
			t.Fatalf("want the same winner with a decision for the two-member group: %+v", g)
		}
		reason, _ := g.Log[0].Detail["reason"].(map[string]any)
		if reason["code"] != "primary_earliest" {
			t.Fatalf("want the new primary reason, got %+v", reason)
		}
		return g.Log[0].ID
	}
	revised := assertReason()

	// Reproduce a group persisted by the old code, then check that repair appends only once.
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM fault_group_log WHERE id = $1`, revised); err != nil {
		t.Fatal(err)
	}
	if err := e.service.RefreshLegacyPrimaryReasons(t.Context()); err != nil {
		t.Fatal(err)
	}
	repaired := assertReason()
	if err := e.service.RefreshLegacyPrimaryReasons(t.Context()); err != nil {
		t.Fatal(err)
	}
	if repaired == initial.Log[0].ID || repaired != assertReason() {
		t.Fatal("repair should append a new decision once")
	}
}

func TestFusionCandidateAge(t *testing.T) {
	window := config.Defaults().Fusion.Window
	maxAge := config.Defaults().Fusion.MaxAge
	for _, tc := range []struct {
		name      string
		maxAge    time.Duration
		gap       time.Duration
		retrigger bool
		wantJoin  bool
	}{
		{name: "old candidate", maxAge: maxAge, gap: 7 * time.Hour},
		{name: "within max age", maxAge: maxAge, gap: 5 * time.Hour, wantJoin: true},
		{name: "old candidate fired again", maxAge: maxAge, gap: 7 * time.Hour, retrigger: true, wantJoin: true},
		{name: "no age limit", gap: 7 * time.Hour, wantJoin: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, testToken)
			e.service.fusion.MaxAge = tc.maxAge
			original := firing("HighCPU", "cpu", t0, "host", "node-1")
			e.mustSend(original)
			at := t0.Add(tc.gap)
			if tc.retrigger {
				e.mustSend(firing("HighCPU", "cpu-other-core", at.Add(-window/2), "host", "node-1"))
			} else {
				e.mustSend(original)
			}
			e.mustSend(firing("DiskFull", "disk", at, "host", "node-1"))
			cpu, disk := e.incidentOf("HighCPU", "node-1"), e.incidentOf("DiskFull", "node-1")
			if joined := cpu.GroupID == disk.GroupID; joined != tc.wantJoin {
				t.Fatalf("joined = %v, want %v (groups %d and %d)", joined, tc.wantJoin, cpu.GroupID, disk.GroupID)
			}
			if old := e.group(cpu.ID); old.EndedAt != nil {
				t.Fatalf("the old group ended while its alert is still firing: %+v", old)
			}
		})
	}
}

// Different objects firing the same rule are different incidents, and one recovering does not get
// reopened by the other, even when the sender groups by alert name only.
func TestSameRuleOnOtherObjectsDoesNotReopen(t *testing.T) {
	e := newEnv(t, testToken)
	checkout := firing("ErrorRate", "fp1", t0, "service", "checkout", "severity", "warning")
	e.mustSend(checkout)
	e.mustSend(resolved(checkout))
	e.mustSend(firing("ErrorRate", "fp2", t0.Add(time.Hour), "service", "cart"))
	if len(e.all()) != 2 || e.incidentOf("ErrorRate", "checkout").Status != StatusResolved {
		t.Fatalf("incidents: %+v", e.all())
	}

	// The same rule on the same object firing again reopens it, with the title and severity of now.
	again := firing("ErrorRate", "fp1", t0.Add(5*time.Minute), "service", "checkout", "severity", "critical")
	again.Annotations["summary"] = "错误率很高"
	e.mustSend(again)
	inc := e.incidentOf("ErrorRate", "checkout")
	if inc.Status != StatusFiring || inc.Severity != "P1" || inc.Title != "错误率很高" {
		t.Fatalf("reopened: %+v", inc)
	}
}

func TestCallerJoinsCalleeAndCalleeBecomesPrimary(t *testing.T) {
	e := newEnv(t, testToken)
	e.service.UseTopology(topoOf(link(LinkCalls, "frontend", "orders")))
	// The caller's alert arrives first; the callee's a little later, though it started earlier.
	e.mustSend(firing("ErrorRate", "fp1", t0.Add(time.Minute), "service", "frontend"))
	e.mustSend(firing("Latency", "fp2", t0, "service", "orders"))
	front, orders := e.incidentOf("ErrorRate", "frontend"), e.incidentOf("Latency", "orders")
	g := e.group(front.ID)
	if !slices.Equal(memberIDs(g), []int64{front.ID, orders.ID}) || g.PrimaryID != orders.ID {
		t.Fatalf("group: %+v", g)
	}
	m := memberOf(g, orders.ID)
	if m.RelatedTo == nil || *m.RelatedTo != front.ID || m.Reasons[0].Code != LinkCalls {
		t.Fatalf("membership: %+v", m)
	}
	// The change of primary is logged with why.
	var changed bool
	for _, entry := range g.Log {
		if entry.Kind == "primary" && entry.IncidentID != nil && *entry.IncidentID == orders.ID {
			reason, _ := entry.Detail["reason"].(map[string]any)
			changed = reason["code"] == "primary_cause" && entry.Detail["from"] == float64(front.ID)
		}
	}
	if !changed {
		t.Fatalf("log: %+v", g.Log)
	}
}

func TestHostFailureTakesItsServicesAlong(t *testing.T) {
	e := newEnv(t, testToken)
	e.service.UseTopology(topoOf(link(LinkRunsOn, "svc-a", "node-1"), link(LinkRunsOn, "svc-b", "node-1"),
		link(LinkRunsOn, "cache", "node-1"), coLocated(ObjectHost, "svc-a", "svc-b", "node-1")).hosts("node-1"))
	e.mustSend(firing("ServiceDown", "fp1", t0.Add(30*time.Second), "service", "svc-a", "severity", "critical"))
	e.mustSend(firing("ServiceDown", "fp2", t0.Add(40*time.Second), "service", "svc-b", "severity", "critical"))
	e.mustSend(firing("CacheDown", "fp3", t0.Add(50*time.Second), "instance", "cache:6379"))
	e.mustSend(firing("NodeDown", "fp4", t0, "instance", "node-1:9100", "severity", "warning"))
	items := e.all()
	if len(items) != 4 {
		t.Fatalf("incidents: %+v", items)
	}
	g := e.group(items[0].ID)
	node := e.incidentOf("NodeDown", "node-1:9100")
	if g.MemberCount != 4 || g.PrimaryID != node.ID || g.Members[0].ID != node.ID || g.Severity != "P1" {
		t.Fatalf("group: %+v", g)
	}
}

// An alert only bounds when its anomaly began, so a host alert that fires after the fault still
// joins it. A host condition that already held long before (its rule's pending duration counted)
// is not tied to the fault by the host alone.
func TestHostAlertJoinsByItsEventTime(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fires   time.Duration // when NodeDown fires
		pending time.Duration // NodeDown's rule `for`
		joined  bool
	}{
		{"on time", time.Minute, 0, true},
		{"later", 6 * time.Minute, 0, true},
		{"there long before", time.Minute, time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, testToken)
			e.service.UseRuleDelays(map[string]time.Duration{"NodeDown": tc.pending})
			e.service.UseTopology(topoOf(link(LinkRunsOn, "cache", "node-1")).hosts("node-1"))
			e.mustSend(firing("CacheDown", "fp1", t0, "instance", "cache:6379", "severity", "critical"))
			e.mustSend(firing("NodeDown", "fp3", t0.Add(tc.fires), "instance", "node-1:9100", "severity", "warning"))
			cache, node := e.incidentOf("CacheDown", "cache:6379"), e.incidentOf("NodeDown", "node-1:9100")
			if joined := cache.GroupID == node.GroupID; joined != tc.joined {
				t.Fatalf("joined %v, cache %d, node %d", joined, cache.GroupID, node.GroupID)
			}
		})
	}
}

// A dependency alerting minutes after its caller may have been degraded below its threshold all
// along: it still belongs to the caller's fault.
func TestLaterDependencyJoinsItsCallersFault(t *testing.T) {
	e := newEnv(t, testToken)
	e.service.UseTopology(topoOf(link(LinkCalls, "frontend", "orders")))
	e.mustSend(firing("Latency", "fp1", t0, "service", "frontend", "severity", "warning"))
	e.mustSend(firing("Latency", "fp2", t0.Add(4*time.Minute), "service", "orders", "severity", "critical"))
	front, orders := e.incidentOf("Latency", "frontend"), e.incidentOf("Latency", "orders")
	if orders.GroupID != front.GroupID {
		t.Fatalf("frontend %d, orders %d", front.GroupID, orders.GroupID)
	}
}

// F-05: a backlog the anomaly rule pack reports names its component, not a service; it is the same
// fault as the exporter's alert on that service's consumer group.
func TestAnomalyBacklogJoinsTheServicesAlert(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("AnomalyKafkaConsumerLag", "fp1", t0, "component", "kafka", "consumergroup", "fraud-detection",
		"topic", "orders", "picus_rule_pack", "anomaly", "severity", "warning"))
	e.mustSend(firing("KafkaConsumerLagHigh", "fp2", t0.Add(90*time.Second), "service", "kafka", "consumergroup", "fraud-detection",
		"topic", "orders", "severity", "warning"))
	items := e.all()
	if len(items) != 2 || items[0].GroupID != items[1].GroupID {
		t.Fatalf("incidents: %+v", items)
	}
}

// F-06: the database alert is placed by its host. Sharing that host only shows weak evidence
// in concurrent alerts, so it is kept out of the application's group.
func TestComponentSharingAHostAppearsOutsideTheGroup(t *testing.T) {
	e := newEnv(t, testToken)
	e.service.UseTopology(topoOf(link(LinkRunsOn, "web-app", "node-2")).hosts("node-2"))
	e.mustSend(firing("HighLatency", "fp1", t0, "service", "web-app", "severity", "warning"))
	e.mustSend(firing("RowLockWaitsHigh", "fp2", t0.Add(4*time.Minute), "service", "database", "host", "node-2",
		"instance", "192.0.2.2:9104", "job", "database", "severity", "warning"))
	app, locks := e.incidentOf("HighLatency", "web-app"), e.incidentOf("RowLockWaitsHigh", "database")
	if app.GroupID == locks.GroupID {
		t.Fatalf("application %d, row locks %d", app.GroupID, locks.GroupID)
	}
	c, err := e.service.Concurrent(context.Background(), app.ID, t0.Add(-time.Minute), t0.Add(5*time.Minute), 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range c.Outside {
		if it.ID == locks.ID {
			if it.Score != 0 || len(it.Reasons) != 1 || it.Reasons[0].Code != LinkCoLocated || it.Reasons[0].Params["weak"] != true {
				t.Fatalf("concurrent row locks: %+v", it)
			}
			return
		}
	}
	t.Fatalf("row locks not found outside the group: %+v", c.Outside)
}

// A group records how it reaches its users: a host alert where a service runs that an entry service
// calls (drill F-04: CPU on the machine of the shop's frontend), not a host nothing of the kind uses.
func TestGroupRecordsHowItReachesUsers(t *testing.T) {
	e := newEnv(t, testToken)
	topo := topoOf(link(LinkRunsOn, "web-frontend", "node-1"), link(LinkCalls, "web-gateway", "web-frontend"),
		link(LinkRunsOn, "batch", "node-3")).hosts("node-1", "node-3")
	topo.entries = map[string]bool{"web-gateway": true}
	e.service.UseTopology(topo)
	e.mustSend(firing("HostHighCpuUsage", "fp1", t0, "host", "node-1", "instance", "192.0.2.1:9100", "severity", "warning"))
	e.mustSend(firing("HostHighCpuUsage", "fp2", t0, "host", "node-3", "instance", "192.0.2.3:9100", "severity", "warning"))
	busy := e.group(e.incidentOf("HostHighCpuUsage", "node-1").ID)
	if busy.Impact == nil || busy.Impact.Member != busy.PrimaryID || !slices.Equal(busy.Impact.Path, []string{"node-1", "web-frontend", "web-gateway"}) {
		t.Fatalf("impact of the frontend's machine: %+v", busy.Impact)
	}
	if quiet := e.group(e.incidentOf("HostHighCpuUsage", "node-3").ID); quiet.Impact != nil {
		t.Fatalf("impact of the batch machine: %+v", quiet.Impact)
	}
}

// H-01: a VIP move is a symptom of the proxy fault. An unrelated service's error rate cannot
// make the VIP move the primary or make the group appear to reach users.
func TestSevereFaultOutranksMinorCause(t *testing.T) {
	e := newEnv(t, testToken)
	network := [2]any{[2]string{"node-1", "node-2"}, Link{Kind: LinkNetwork, Hops: 1, Path: []string{"node-1", "node-2"}}}
	topo := topoOf(network, link(LinkCalls, "web-proxy", "web-app"), link(LinkRunsOn, "web-app", "node-2"),
		link(LinkRunsOn, "feature-flags", "node-1")).hosts("node-1", "node-2")
	topo.entries = map[string]bool{"feature-flags": true}
	e.service.UseTopology(topo)
	e.mustSend(firing("VIPOwnerChanged", "fp1", t0, "instance", "node-2:9165", "job", "vip-manager", "severity", "warning"))
	e.mustSend(firing("ProxyDown", "fp2", t0.Add(30*time.Second), "host", "node-1", "job", "web-proxy", "severity", "critical"))
	e.mustSend(firing("HighLatency", "fp3", t0.Add(9*time.Minute), "service", "web-proxy", "severity", "warning"))
	e.mustSend(firing("HighLatency", "fp4", t0.Add(9*time.Minute), "service", "web-app", "severity", "warning"))
	e.mustSend(firing("ErrorRate", "fp5", t0.Add(12*time.Minute), "service", "feature-flags", "severity", "critical"))
	proxy := e.incidentOf("ProxyDown", "node-1")
	flags := e.incidentOf("ErrorRate", "feature-flags")
	g := e.group(proxy.ID)
	if g.MemberCount != 4 || g.PrimaryID != proxy.ID || flags.GroupID == g.ID || (g.Impact != nil && g.Impact.Member == flags.ID) {
		t.Fatalf("group: %+v", g)
	}
}

func TestNetworkLinkDoesNotVoteForPrimary(t *testing.T) {
	// H-01 (rc.4): the topology returned a network link with a direction. The VIP event
	// used to receive a vote, inherit P1 severity, and become primary.
	e := newEnv(t, testToken)
	network := [2]any{[2]string{"node-1", "node-2"}, Link{
		Kind: LinkNetwork, Hops: 2, Toward: 1, Path: []string{"node-1", "network-hop", "node-2"},
	}}
	e.service.UseTopology(topoOf(network).hosts("node-1", "node-2"))
	e.mustSend(firing("VIPOwnerChanged", "fp1", t0, "instance", "node-2:9165", "job", "vip-manager", "severity", "warning"))
	e.mustSend(firing("ProxyDown", "fp2", t0.Add(14*time.Second), "host", "node-1", "job", "web-proxy", "severity", "critical"))
	vip, proxy := e.incidentOf("VIPOwnerChanged", "node-2:9165"), e.incidentOf("ProxyDown", "node-1")
	g := e.group(vip.ID)
	if !slices.Equal(memberIDs(g), []int64{vip.ID, proxy.ID}) || g.PrimaryID != proxy.ID {
		t.Fatalf("group: %+v", g)
	}
	if codes := reasonCodes(memberOf(g, proxy.ID)); !slices.Contains(codes, LinkNetwork) {
		t.Fatalf("membership reasons: %v", codes)
	}
	for _, entry := range g.Log {
		if entry.Kind == "primary" && entry.IncidentID != nil && *entry.IncidentID == proxy.ID {
			reason, _ := entry.Detail["reason"].(map[string]any)
			if reason["code"] == "primary_severity" {
				return
			}
		}
	}
	t.Fatalf("log: %+v", g.Log)
}

func TestDirectedDependencyStillPicksTheCause(t *testing.T) {
	e := newEnv(t, testToken)
	e.service.UseTopology(topoOf(link(LinkCalls, "orders", "orders-db")))
	e.mustSend(firing("DatabaseDown", "fp1", t0, "service", "orders-db", "severity", "warning"))
	e.mustSend(firing("ErrorRate", "fp2", t0.Add(30*time.Second), "service", "orders", "severity", "critical"))
	db, orders := e.incidentOf("DatabaseDown", "orders-db"), e.incidentOf("ErrorRate", "orders")
	g := e.group(db.ID)
	if !slices.Equal(memberIDs(g), []int64{db.ID, orders.ID}) || g.PrimaryID != db.ID || g.Severity != "P1" {
		t.Fatalf("group: %+v", g)
	}

	// The existing primary stays in place, so no new primary log entry records the reason.
	ctx := context.Background()
	members, err := loadItems(ctx, e.pool, `m.group_id = $1`, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := e.service.fuser(ctx)
	f.locate(members)
	if primary, why := f.primary(members); primary.ID != db.ID || why.Code != "primary_cause" {
		t.Fatalf("primary = %d (%+v), want database %d with primary_cause", primary.ID, why, db.ID)
	}
}

// What depends on a cause through another member makes it as serious: the host is still the primary
// when the severe alert is about a caller of a service on it.
func TestSeverityFlowsThroughDependents(t *testing.T) {
	e := newEnv(t, testToken)
	e.service.UseTopology(topoOf(link(LinkRunsOn, "svc-a", "node-1"), link(LinkRunsOn, "svc-b", "node-1"),
		link(LinkCalls, "front", "svc-a"), coLocated(ObjectHost, "svc-a", "svc-b", "node-1")).hosts("node-1"))
	e.mustSend(firing("NodeDown", "fp1", t0, "instance", "node-1:9100", "severity", "warning"))
	e.mustSend(firing("ServiceDown", "fp2", t0.Add(10*time.Second), "service", "svc-a", "severity", "warning"))
	e.mustSend(firing("ServiceDown", "fp3", t0.Add(20*time.Second), "service", "svc-b", "severity", "warning"))
	e.mustSend(firing("ErrorRate", "fp4", t0.Add(30*time.Second), "service", "front", "severity", "critical"))
	node := e.incidentOf("NodeDown", "node-1:9100")
	if g := e.group(node.ID); g.MemberCount != 4 || g.PrimaryID != node.ID {
		t.Fatalf("group: %+v", g)
	}
}

func fusionAlert(id int64, rule string, labels ...string) *fusionItem {
	alert := firing(rule, "", t0, labels...)
	it := &fusionItem{
		ID: id, Object: objectOf(alert.Labels), Labels: alert.Labels, Status: StatusFiring, StartedAt: t0,
		Service: cmp.Or(alert.Labels["service"], alert.Labels["job"]),
	}
	it.derive()
	return it
}

func TestHostComponentAlertIsPlacedAtItsInstance(t *testing.T) {
	topo := topoOf(link(LinkCalls, "web-app", "mysql@node-2")).hosts("node-2").
		withComponent("node-2", "mysql", "mysql@node-2")
	f := fuser{cfg: config.Defaults().Fusion, view: topo}
	locks := fusionAlert(1, "MysqlRowLockWaitsHigh", "host", "node-2", "instance", "192.0.2.2:9104", "job", "mysql")
	app := fusionAlert(2, "ServiceHighLatency", "service", "web-app")
	other := fusionAlert(3, "VIPOwnerChanged", "host", "node-2", "job", "keepalived")
	cpu := fusionAlert(4, "HostHighCpuUsage", "host", "node-2", "job", "mysql")
	db := fusionAlert(5, "ServiceHighLatency", "service", "mysql")
	items := []*fusionItem{locks, app, other, cpu, db}
	f.locate(items)
	f.locate(items) // Reusing the item must preserve its first placement.
	if !slices.Equal(locks.nodes, []int64{nodeID("mysql@node-2")}) || locks.onHost || !locks.hostNamed {
		t.Fatalf("row locks placement: %+v", locks)
	}
	if rel := f.pair(app, locks); rel.score < f.cfg.Threshold || len(rel.reasons) == 0 || rel.reasons[0].Code != LinkCalls {
		t.Fatalf("application and row locks: %+v", rel)
	}
	if rel := f.pair(db, locks); rel.score < f.cfg.Threshold || len(rel.reasons) == 0 || rel.reasons[0].Code != "same_service" {
		t.Fatalf("service and relocated component: %+v", rel)
	}
	for _, it := range []*fusionItem{other, cpu} {
		if !slices.Equal(it.nodes, []int64{nodeID("node-2")}) || !it.onHost || !it.hostNamed {
			t.Fatalf("host placement: %+v", it)
		}
	}
	if f.hostTieOnly(locks, other, Link{Kind: LinkRunsOn}) {
		t.Fatal("both alerts were placed by their host before component lookup")
	}
}

func TestHostPlacementOnlyScoresForHostFaultsOrTheSameService(t *testing.T) {
	f := fuser{cfg: config.Defaults().Fusion, view: topoOf(link(LinkRunsOn, "feature-flags", "node-1")).hosts("node-1")}
	flags := fusionAlert(1, "ErrorRate", "service", "feature-flags")
	for _, tt := range []struct {
		rule   string
		labels []string
		strong bool
	}{
		{rule: "VIPOwnerChanged", labels: []string{"job", "vip-manager"}},
		{rule: "SentinelMasterChanged"},
		{rule: "HostHighCpuUsage", labels: []string{"job", "node"}, strong: true},
		{rule: "hostHighCpuUsage", labels: []string{"job", "node"}},
		{rule: "EdgeCheckFailed", labels: []string{"source", "host_security", "host_security_category", "fault"}, strong: true},
		{rule: "EdgeCheckAnomaly", labels: []string{"source", "host_security", "host_security_category", "anomaly"}, strong: true},
		{rule: "EdgeSecurityCheck", labels: []string{"source", "host_security", "host_security_category", "security"}},
		{rule: "ComponentDown", labels: []string{"job", " Feature-Flags "}, strong: true},
	} {
		t.Run(tt.rule, func(t *testing.T) {
			host := fusionAlert(2, tt.rule, append([]string{"host", "node-1"}, tt.labels...)...)
			f.locate([]*fusionItem{flags, host})
			rel := f.pair(flags, host)
			if tt.strong {
				if rel.score < f.cfg.Threshold || rel.toward != 1 || len(rel.reasons) == 0 || rel.reasons[0].Code != LinkRunsOn {
					t.Fatalf("expected runs-on evidence: %+v", rel)
				}
			} else if rel.score != 0 || rel.toward != 0 || len(rel.reasons) != 1 ||
				rel.reasons[0].Code != LinkCoLocated || rel.reasons[0].Params["weak"] != true {
				t.Fatalf("expected only weak host evidence: %+v", rel)
			}
		})
	}
}

func TestServicesMeetingOnAHostOrContainer(t *testing.T) {
	for _, tt := range []struct {
		name, kind, services string
		strong               bool
	}{
		{name: "host", kind: ObjectHost},
		{name: "container", kind: ObjectContainer, strong: true},
		{name: "same service", kind: ObjectHost, services: "checkout", strong: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := fusionAlert(1, "Latency", "service", "svc-a")
			b := fusionAlert(2, "Latency", "service", "svc-b")
			if tt.services != "" {
				a.Service, b.Service = tt.services, tt.services
			}
			f := fuser{cfg: config.Defaults().Fusion, view: topoOf(coLocated(tt.kind, "svc-a", "svc-b", "shared"))}
			f.locate([]*fusionItem{a, b})
			rel := f.pair(a, b)
			if len(rel.reasons) == 0 || rel.reasons[0].Code != LinkCoLocated {
				t.Fatalf("expected co-location: %+v", rel)
			}
			if tt.strong {
				if rel.score < f.cfg.Threshold || rel.reasons[0].Params["weak"] == true {
					t.Fatalf("expected scoring co-location: %+v", rel)
				}
			} else if rel.score != 0 || rel.reasons[0].Params["weak"] != true {
				t.Fatalf("expected weak co-location: %+v", rel)
			}
		})
	}
}

func TestSameServiceLinksServiceAlertToItsHostComponent(t *testing.T) {
	topo := topoOf().hosts("node-1", "node-2")
	topo.entries = map[string]bool{"web-proxy": true}
	f := fuser{cfg: config.Defaults().Fusion, view: topo}
	service := fusionAlert(1, "ServiceHighLatency", "service", "web-proxy")
	component := fusionAlert(2, "ProxyDown", "host", "node-1", "job", " WEB-PROXY ")
	nodeA := fusionAlert(3, "NodeNotReady", "service", "kubelet", "node", "node-1")
	nodeB := fusionAlert(4, "NodeNotReady", "service", "kubelet", "node", "node-2")
	f.locate([]*fusionItem{service, component, nodeA, nodeB})
	if rel := f.pair(service, component); rel.score < f.cfg.Threshold || len(rel.reasons) == 0 || rel.reasons[0].Code != "same_service" {
		t.Fatalf("same service with no topology link: %+v", rel)
	}
	if rel := f.pair(nodeA, nodeB); rel.score != 0 {
		t.Fatalf("exporter label shared across hosts: %+v", rel)
	}
}

func TestAlternateHostLinkDoesNotOverrideCalls(t *testing.T) {
	host := coLocated(ObjectHost, "svc-a", "svc-b", "node-1")[1].(Link)
	calls := Link{Kind: LinkCalls, Hops: 2, Toward: 1, Host: &host}
	f := fuser{cfg: config.Defaults().Fusion, view: topoOf([2]any{[2]string{"svc-a", "svc-b"}, calls})}
	a := fusionAlert(1, "Latency", "service", "svc-a")
	b := fusionAlert(2, "Latency", "service", "svc-b")
	f.locate([]*fusionItem{a, b})
	if rel := f.pair(a, b); rel.toward != 1 || len(rel.reasons) == 0 || rel.reasons[0].Code != LinkCalls {
		t.Fatalf("host tie should leave calls as the scoring evidence: %+v", rel)
	}
}

func TestPrimaryOnlyCountsVotesThatCanJoinTheGroup(t *testing.T) {
	network := [2]any{[2]string{"node-1", "node-2"}, Link{Kind: LinkNetwork, Hops: 1}}
	topo := topoOf(network, link(LinkRunsOn, "feature-flags", "node-2")).hosts("node-1", "node-2")
	f := fuser{cfg: config.Defaults().Fusion, view: topo}
	for _, tt := range []struct {
		name, rule string
		lag        time.Duration
	}{
		{name: "weak host tie", rule: "VIPOwnerChanged", lag: time.Minute},
		{name: "below threshold", rule: "NodeDown", lag: f.cfg.Window + time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			proxy := fusionAlert(1, "ProxyDown", "host", "node-1", "job", "web-proxy")
			vip := fusionAlert(2, tt.rule, "host", "node-2", "job", "vip-manager")
			flags := fusionAlert(3, "ErrorRate", "service", "feature-flags")
			proxy.Severity, vip.Severity, flags.Severity = "P1", "P3", "P1"
			proxy.StartedAt, flags.StartedAt = t0.Add(30*time.Second), t0.Add(tt.lag)
			members := []*fusionItem{proxy, vip, flags}
			f.locate(members)
			if primary, why := f.primary(members); primary != proxy {
				t.Fatalf("primary = %d (%+v), want proxy %d", primary.ID, why, proxy.ID)
			}
		})
	}
}

func TestPrimaryIgnoresNetworkDirection(t *testing.T) {
	network := [2]any{[2]string{"node-1", "node-2"}, Link{
		Kind: LinkNetwork, Hops: 2, Toward: 1, Path: []string{"node-1", "network-hop", "node-2"},
	}}
	f := fuser{cfg: config.Defaults().Fusion, view: topoOf(network).hosts("node-1", "node-2")}
	vip := fusionAlert(1, "VIPOwnerChanged", "instance", "node-2:9165", "job", "vip-manager")
	proxy := fusionAlert(2, "ProxyDown", "host", "node-1", "job", "web-proxy")
	vip.Severity, proxy.Severity = "P3", "P1"
	proxy.StartedAt = t0.Add(14 * time.Second)
	members := []*fusionItem{vip, proxy}
	f.locate(members)
	if primary, why := f.primary(members); primary != proxy || why.Code != "primary_severity" {
		t.Fatalf("primary = %d (%+v), want proxy %d with primary_severity", primary.ID, why, proxy.ID)
	}
}

func TestImpactMembersReachOnlyScoringTiesFromTheSeeds(t *testing.T) {
	topo := topoOf(link(LinkRunsOn, "feature-flags", "node-1"),
		link(LinkCalls, "web-proxy", "web-app")).hosts("node-1")
	topo.entries = map[string]bool{"feature-flags": true}
	f := fuser{cfg: config.Defaults().Fusion, view: topo}
	primary := fusionAlert(1, "ProxyDown", "host", "node-1", "job", "web-proxy")
	proxy := fusionAlert(2, "Latency", "service", "web-proxy")
	flags := fusionAlert(3, "ErrorRate", "service", "feature-flags")
	investigated := fusionAlert(4, "InvestigationAlert", "service", "investigated")
	app := fusionAlert(5, "Latency", "service", "web-app")
	manual := fusionAlert(6, "ManualAlert", "service", "manual")
	primary.Source, proxy.Source, flags.Source, app.Source = SourceAuto, SourceAuto, SourceAuto, SourceAuto
	investigated.Source, manual.Source = SourceInvestigation, SourceManual
	members := []*fusionItem{app, flags, investigated, primary, proxy, manual}
	f.locate(members)
	want := []*fusionItem{app, investigated, primary, proxy, manual}
	if got := f.impactMembers(primary, members); !slices.Equal(got, want) {
		t.Fatalf("impact members = %v, want %v", ids(got), ids(want))
	}
}

func TestClusterMemberFailureAndFailover(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("InstanceDown", "fp1", t0, "instance", "db-1:5432", "replicaset", "main-db", "namespace", "data", "severity", "critical"))
	e.mustSend(firing("RoleChanged", "fp2", t0.Add(30*time.Second), "instance", "db-2:5432", "replicaset", "main-db", "namespace", "data", "severity", "warning"))
	// The same replica set name in another namespace is another replica set.
	e.mustSend(firing("RoleChanged", "fp3", t0.Add(40*time.Second), "instance", "db-9:5432", "replicaset", "main-db", "namespace", "other", "severity", "warning"))
	down, failover := e.incidentOf("InstanceDown", "db-1:5432"), e.incidentOf("RoleChanged", "db-2:5432")
	g := e.group(down.ID)
	if !slices.Equal(memberIDs(g), []int64{down.ID, failover.ID}) || g.PrimaryID != down.ID {
		t.Fatalf("group: %+v", g)
	}
	codes := reasonCodes(memberOf(g, failover.ID))
	if codes[0] != "peer_label" {
		t.Fatalf("reasons: %v", codes)
	}
	if r := memberOf(g, failover.ID).Reasons[1]; r.Code != "shared_labels" || fmt.Sprint(r.Params["labels"]) != "[namespace]" {
		t.Fatalf("shared labels: %+v", r)
	}
}

// Labels saying only where two objects are (one cluster, one namespace) do not make their alerts one fault.
func TestSameClusterAndNamespaceAloneStayApart(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("ErrorRate", "fp1", t0, "service", "payments", "cluster", "prod", "namespace", "shop"))
	e.mustSend(firing("Latency", "fp2", t0.Add(10*time.Second), "service", "search", "cluster", "prod", "namespace", "shop"))
	if a, b := e.incidentOf("ErrorRate", "shop/payments"), e.incidentOf("Latency", "shop/search"); a.GroupID == b.GroupID {
		t.Fatalf("unrelated faults share group %d", a.GroupID)
	}
}

// An object is named within its cluster and namespace, and by every kind of object its alert names:
// alerts that differ in any of them are about different objects, whatever the sender groups by.
func TestObjectsAreScoped(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(
		firing("ErrorRate", "fp1", t0, "service", "checkout", "namespace", "shop"),
		firing("ErrorRate", "fp2", t0, "service", "checkout", "namespace", "staging"),
		firing("PodCrash", "fp3", t0, "pod", "api-0", "namespace", "web", "cluster", "east"),
		firing("PodCrash", "fp4", t0, "pod", "api-0", "namespace", "web", "cluster", "west"),
		// An exporter putting its own service label on the alerts of every machine it watches.
		firing("NodeNotReady", "fp5", t0, "service", "kubelet", "node", "node-1"),
		firing("NodeNotReady", "fp6", t0, "service", "kubelet", "node", "node-2"),
	)
	items := e.all()
	if len(items) != 6 {
		t.Fatalf("want an incident per object: %+v", items)
	}
	groups := map[int64]bool{}
	for _, inc := range items {
		groups[inc.GroupID] = true
	}
	if len(groups) != 6 {
		t.Fatalf("different objects taken for one: %+v", items)
	}
	if inc := e.incidentOf("ErrorRate", "shop/checkout"); inc.ObjectKind != ObjectService {
		t.Fatalf("object: %+v", inc)
	}
}

func TestUnrelatedFaultsStayApart(t *testing.T) {
	e := newEnv(t, testToken)
	e.service.UseTopology(topoOf(link(LinkCalls, "orders", "payments"), link(LinkCalls, "search", "index")))
	e.mustSend(firing("ErrorRate", "fp1", t0, "service", "payments", "namespace", "shop"))
	e.mustSend(firing("ErrorRate", "fp2", t0.Add(10*time.Second), "service", "index", "namespace", "shop"))
	a, b := e.incidentOf("ErrorRate", "shop/payments"), e.incidentOf("ErrorRate", "shop/index")
	if a.GroupID == b.GroupID {
		t.Fatalf("unrelated faults share group %d", a.GroupID)
	}
}

// Without the topology, or when it does not know an object, nothing is linked by guesswork.
func TestUnknownTopologyLinksNothing(t *testing.T) {
	for name, topology := range map[string]Topology{"none": nil, "unknown objects": topoOf(link(LinkCalls, "x", "y"))} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, testToken)
			e.service.UseTopology(topology)
			e.mustSend(firing("ErrorRate", "fp1", t0, "service", "frontend", "namespace", "shop"))
			e.mustSend(firing("Latency", "fp2", t0, "service", "orders", "namespace", "shop"))
			if a, b := e.incidentOf("ErrorRate", "shop/frontend"), e.incidentOf("Latency", "shop/orders"); a.GroupID == b.GroupID {
				t.Fatalf("linked without knowing how: group %d", a.GroupID)
			}
		})
	}
	f := fuser{cfg: config.Defaults().Fusion}
	r := f.pair(&fusionItem{ObjectKey: "service:a", StartedAt: t0}, &fusionItem{ObjectKey: "service:b", StartedAt: t0})
	if r.score != 0 || len(r.reasons) != 1 || r.reasons[0].Code != "topology_unknown" {
		t.Fatalf("pair: %+v", r)
	}
}

// snapshot is what fault groups came out of a run: each incident by rule and object with its alert
// count, and each group as the sorted names of its members with its primary.
func (e *testEnv) snapshot() string {
	e.t.Helper()
	groups := map[int64][]string{}
	primary := map[int64]string{}
	for _, inc := range e.all() {
		name := fmt.Sprintf("%s@%s×%d", inc.Rule, inc.Object, inc.AlertCount)
		groups[inc.GroupID] = append(groups[inc.GroupID], name)
		if g := e.group(inc.ID); g.PrimaryID == inc.ID {
			primary[inc.GroupID] = name
		}
	}
	var out []string
	for id, names := range groups {
		sort.Strings(names)
		out = append(out, strings.Join(names, ",")+" primary "+primary[id])
	}
	sort.Strings(out)
	return strings.Join(out, " | ")
}

// The sender's group_by does not change the incidents and groups: by alert name only, or by every label.
func TestCoarseAndFineSenderGroupingAgree(t *testing.T) {
	alerts := []webhookAlert{
		firing("NodeDown", "fp1", t0, "instance", "node-1:9100", "job", "node"),
		firing("ServiceDown", "fp2", t0.Add(20*time.Second), "service", "svc-a", "pod", ""),
		firing("ServiceDown", "fp3", t0.Add(25*time.Second), "service", "svc-b"),
		firing("ServiceDown", "fp4", t0.Add(30*time.Second), "service", "billing"),
		firing("ErrorRate", "fp5", t0.Add(40*time.Second), "service", "svc-a", "path", "/x"),
		firing("ErrorRate", "fp6", t0.Add(41*time.Second), "service", "svc-a", "path", "/y"),
	}
	topology := topoOf(link(LinkRunsOn, "svc-a", "node-1"), link(LinkRunsOn, "svc-b", "node-1"),
		coLocated(ObjectHost, "svc-a", "svc-b", "node-1")).hosts("node-1")
	run := func(send func(e *testEnv)) string {
		e := newEnv(t, testToken)
		e.service.UseTopology(topology)
		send(e)
		return e.snapshot()
	}
	coarse := run(func(e *testEnv) {
		byName := map[string][]webhookAlert{}
		var names []string
		for _, a := range alerts {
			if byName[a.Labels["alertname"]] == nil {
				names = append(names, a.Labels["alertname"])
			}
			byName[a.Labels["alertname"]] = append(byName[a.Labels["alertname"]], a)
		}
		for _, name := range names {
			e.mustSend(byName[name]...)
		}
	})
	fine := run(func(e *testEnv) {
		for _, a := range alerts {
			body, _ := json.Marshal(webhookPayload{GroupLabels: a.Labels, CommonLabels: a.Labels, Alerts: []webhookAlert{a}})
			if rec := e.do("POST", "/api/v1/incidents/alertmanager", string(body), map[string]string{"Authorization": "Bearer " + testToken}); rec.Code != http.StatusOK {
				t.Fatalf("webhook: %d %s", rec.Code, rec.Body)
			}
		}
	})
	if coarse != fine {
		t.Fatalf("coarse grouping gave\n  %s\nfine grouping gave\n  %s", coarse, fine)
	}
	want := "ErrorRate@svc-a×2,NodeDown@node-1:9100×1,ServiceDown@svc-a×1,ServiceDown@svc-b×1 primary NodeDown@node-1:9100×1 | ServiceDown@billing×1 primary ServiceDown@billing×1"
	if coarse != want {
		t.Fatalf("got\n  %s\nwant\n  %s", coarse, want)
	}
}

func TestFlappingIncidentIsNeverPrimary(t *testing.T) {
	e := newEnv(t, testToken)
	// The same alert fires and clears within a minute again and again within the lookback, which
	// runs back from now.
	base := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Hour)
	for i := range 3 {
		a := firing("ConnTrack", "fp1", base.Add(time.Duration(i)*time.Hour), "host", "node-9")
		e.mustSend(a)
		e.mustSend(resolved(a))
	}
	e.mustSend(firing("ConnTrack", "fp1", base.Add(4*time.Hour), "host", "node-9"))
	e.mustSend(firing("HostDown", "fp2", base.Add(4*time.Hour+time.Minute), "host", "node-9"))
	flap, down := e.incidentOf("ConnTrack", "node-9"), e.incidentOf("HostDown", "node-9")
	g := e.group(down.ID)
	if !slices.Equal(memberIDs(g), []int64{flap.ID, down.ID}) || g.PrimaryID != down.ID {
		t.Fatalf("group: %+v", g)
	}
	// The round going on is not one of them.
	if f := memberOf(g, flap.ID).Flapping; !f.Flapping || f.Count != 3 || f.TypicalSeconds != 60 {
		t.Fatalf("flapping: %+v", f)
	}
	if memberOf(g, down.ID).Flapping.Flapping {
		t.Fatal("a first firing is not flapping")
	}
}

// An alert whose labels name nothing (a host rule summed into one series without host_name) does not
// lead a group that has an incident on a machine, however early it started; alone, it still does.
// Its title, rendered from an empty label, comes without the doubled space.
func TestIncidentPointingAtNothingDoesNotLeadAGroup(t *testing.T) {
	f := fuser{cfg: config.Defaults().Fusion}
	nothing := &fusionItem{ID: 1, Labels: map[string]string{"alertname": "HostHighCpuUsage", "severity": "warning"}, Severity: "P3", StartedAt: t0}
	host := &fusionItem{ID: 2, Object: Object{Kind: ObjectHost, Name: "hadoop101"}, Service: "node", Severity: "P3", StartedAt: t0.Add(45 * time.Second),
		Labels: map[string]string{"alertname": "HostHighCpuUsage", "host": "hadoop101", "instance": "192.168.10.101:9100", "job": "node", "severity": "warning"}}
	nothing.derive()
	host.derive()
	if top, _ := f.primary([]*fusionItem{nothing, host}); top != host {
		t.Fatalf("primary %d, want the host's incident", top.ID)
	}
	if top, why := f.primary([]*fusionItem{nothing}); top != nothing || why.Code != "primary_only" {
		t.Fatalf("alone: %d %+v", top.ID, why)
	}
	alert := webhookAlert{Labels: nothing.Labels, Annotations: map[string]string{"summary": "主机  CPU 使用率过高 "}}
	if title := (webhookPayload{}).title(alertGroup{}, alert); title != "主机 CPU 使用率过高" {
		t.Fatalf("title %q", title)
	}
}

func TestCorrectionsAreRespected(t *testing.T) {
	e := newEnv(t, testToken)
	operator := e.login("ops", "operator")
	viewer := e.login("viewer", "viewer")
	cpu := firing("HighCPU", "fp1", t0, "host", "node-1")
	disk := firing("DiskFull", "fp2", t0.Add(time.Minute), "host", "node-1")
	e.mustSend(cpu)
	e.mustSend(disk)
	a, b := e.incidentOf("HighCPU", "node-1"), e.incidentOf("DiskFull", "node-1")
	original := a.GroupID
	if b.GroupID != original {
		t.Fatalf("not grouped: %+v", e.all())
	}
	path := func(id int64, action string) string { return fmt.Sprintf("/api/v1/incidents/%d/group/%s", id, action) }
	if rec := e.do("POST", path(b.ID, "remove"), `{}`, viewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer remove: %d", rec.Code)
	}
	rec := e.do("POST", path(b.ID, "remove"), `{}`, operator)
	if rec.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	var detail struct {
		Group Group `json:"group"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || detail.Group.ID == original || detail.Group.MemberCount != 1 {
		t.Fatalf("after remove: %s", rec.Body)
	}
	if rec := e.do("POST", path(b.ID, "remove"), `{}`, operator); rec.Code != http.StatusConflict {
		t.Fatalf("remove again: %d", rec.Code)
	}

	// Reopening inside the fusion window keeps the operator's correction.
	e.mustSend(resolved(disk))
	e.mustSend(firing("DiskFull", "fp2", t0.Add(3*time.Minute), "host", "node-1"))
	if got := e.incidentOf("DiskFull", "node-1"); got.ID != b.ID || got.GroupID != detail.Group.ID || got.Status != StatusFiring {
		t.Fatalf("reopening did not keep the incident in its corrected group: %+v", got)
	}
	// A new incident on the same host still joins the original group.
	e.mustSend(firing("MemoryHigh", "fp3", t0.Add(2*time.Minute), "host", "node-1"))
	if got := e.incidentOf("MemoryHigh", "node-1").GroupID; got != original {
		t.Fatalf("new incident in group %d, want %d", got, original)
	}

	// Moving it back by hand, then pinning the primary.
	if rec := e.do("POST", path(b.ID, "move"), fmt.Sprintf(`{"group_id":%d}`, original), operator); rec.Code != http.StatusOK {
		t.Fatalf("move: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do("POST", path(b.ID, "move"), `{"group_id":999999}`, operator); rec.Code != http.StatusNotFound {
		t.Fatalf("move to nothing: %d", rec.Code)
	}
	if rec := e.do("POST", path(b.ID, "primary"), `{}`, operator); rec.Code != http.StatusOK {
		t.Fatalf("primary: %d %s", rec.Code, rec.Body)
	}
	e.mustSend(firing("Load", "fp4", t0.Add(-time.Hour), "host", "node-1", "severity", "critical"))
	g := e.group(b.ID)
	if g.ID != original || g.PrimaryID != b.ID || !g.PrimaryPinned || g.MemberCount != 4 {
		t.Fatalf("group: %+v", g)
	}
	var audits int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action LIKE 'incident.group_%'`).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("audits: %d %v", audits, err)
	}
	// The audit names the group it came from and the one it went to.
	var target string
	if err := e.pool.QueryRow(context.Background(), `SELECT target FROM audit_log WHERE action = 'incident.group_remove'`).Scan(&target); err != nil ||
		target != fmt.Sprintf("incident:%d group:%d->%d", b.ID, original, detail.Group.ID) {
		t.Fatalf("audit target: %q %v", target, err)
	}
}

// Repeats keep a manually resolved object incident resolved until its alert fires again.
func TestObjectIncidentResolvedByHandKeepsItsAlert(t *testing.T) {
	e := newEnv(t, testToken)
	operator := e.login("ops", "operator")
	alert := firing("CPU", "fp1", t0, "host", "node-1")
	e.mustSend(alert)
	id := e.only().ID
	if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/resolve", id), `{"confirm_firing":true}`, operator); rec.Code != http.StatusOK {
		t.Fatalf("resolve: %d %s", rec.Code, rec.Body)
	}
	e.mustSend(alert)
	e.mustSend(alert)
	if inc := e.only(); inc.ID != id || inc.Status != StatusResolved {
		t.Fatalf("repeat reopened: %+v", inc)
	}
	e.mustSend(resolved(alert))
	e.mustSend(firing("CPU", "fp1", t0.Add(time.Hour), "host", "node-1"))
	if inc := e.only(); inc.ID != id || inc.Status != StatusFiring {
		t.Fatalf("new firing did not reopen: %+v", inc)
	}
}

// A relation in the topology between incidents that started far apart counts half: an incident going
// on for long does not draw in what starts alerting near it later. The same object always counts.
func TestFarApartRelationsCountHalf(t *testing.T) {
	f := fuser{cfg: config.Defaults().Fusion, view: topoOf(link(LinkCalls, "frontend", "orders"))}
	near := func(d time.Duration) relation {
		a := &fusionItem{ID: 1, Object: Object{Kind: ObjectService, Name: "frontend"}, StartedAt: t0}
		b := &fusionItem{ID: 2, Object: Object{Kind: ObjectService, Name: "orders"}, StartedAt: t0.Add(d)}
		a.derive()
		b.derive()
		f.locate([]*fusionItem{a, b})
		return f.pair(a, b)
	}
	if r := near(time.Minute); r.score != 80 {
		t.Fatalf("near: %+v", r)
	}
	if r := near(time.Hour); r.score != 35 {
		t.Fatalf("far: %+v", r)
	}
	a := &fusionItem{Object: Object{Kind: ObjectHost, Name: "node-1"}, StartedAt: t0}
	b := &fusionItem{Object: Object{Kind: ObjectHost, Name: "node-1"}, StartedAt: t0.Add(time.Hour)}
	a.derive()
	b.derive()
	if r := f.pair(a, b); r.score != 100 {
		t.Fatalf("same object far apart: %+v", r)
	}

	// End to end: a caller alerting an hour into its callee's incident is a fault of its own.
	e := newEnv(t, testToken)
	e.service.UseTopology(topoOf(link(LinkCalls, "frontend", "orders")))
	e.mustSend(firing("Latency", "fp1", t0, "service", "orders"))
	e.mustSend(firing("ErrorRate", "fp2", t0.Add(time.Hour), "service", "frontend"))
	if a, b := e.incidentOf("Latency", "orders"), e.incidentOf("ErrorRate", "frontend"); a.GroupID == b.GroupID {
		t.Fatalf("drawn into a long-running group %d", a.GroupID)
	}
}

// An incident related to two groups merges the second into the first only when it relates to it
// strongly enough.
func TestMergeNeedsAStrongTie(t *testing.T) {
	for name, c := range map[string]struct {
		toB    Link
		merged bool
	}{
		"strong": {Link{Kind: LinkCalls, Hops: 1, Toward: 1, Path: []string{"cart", "stock"}}, true},
		"weak":   {Link{Kind: LinkNetwork, Hops: 2, Path: []string{"cart", "sw", "stock"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, testToken)
			topo := topoOf(link(LinkCalls, "cart", "pricing"))
			topo.links[[2]string{"cart", "stock"}] = c.toB
			e.service.UseTopology(topo)
			e.mustSend(firing("Latency", "fp1", t0, "service", "pricing"))
			e.mustSend(firing("Latency", "fp2", t0.Add(10*time.Second), "service", "stock"))
			e.mustSend(firing("ErrorRate", "fp3", t0.Add(20*time.Second), "service", "cart"))
			a, b, n := e.incidentOf("Latency", "pricing"), e.incidentOf("Latency", "stock"), e.incidentOf("ErrorRate", "cart")
			if n.GroupID != a.GroupID {
				t.Fatalf("joined %d, want the strongest group %d", n.GroupID, a.GroupID)
			}
			if got := b.GroupID == a.GroupID; got != c.merged {
				t.Fatalf("merged %v, want %v: %+v", got, c.merged, e.all())
			}
		})
	}
}

// Taking an incident out of a group keeps it apart from each member there, whichever groups they
// are in later: a new incident related to both does not bring them together again.
func TestRemovedIncidentStaysApartFromItsFormerGroup(t *testing.T) {
	// on says which of the two the new incident shares an extra label with, so which group it joins.
	for _, on := range []string{"former", "removed"} {
		t.Run(on, func(t *testing.T) {
			e := newEnv(t, testToken)
			operator := e.login("ops", "operator")
			first, removed := []string{"host", "node-1"}, []string{"host", "node-1"}
			if on == "former" {
				first = append(first, "env", "prod")
			} else {
				removed = append(removed, "env", "prod")
			}
			e.mustSend(firing("HighCPU", "fp1", t0, first...))
			e.mustSend(firing("DiskFull", "fp2", t0.Add(time.Minute), removed...))
			a, x := e.incidentOf("HighCPU", "node-1"), e.incidentOf("DiskFull", "node-1")
			if a.GroupID != x.GroupID {
				t.Fatalf("not grouped: %+v", e.all())
			}
			if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/group/remove", x.ID), `{}`, operator); rec.Code != http.StatusOK {
				t.Fatalf("remove: %d %s", rec.Code, rec.Body)
			}
			e.mustSend(firing("MemoryHigh", "fp3", t0.Add(2*time.Minute), "host", "node-1", "env", "prod"))
			a, x, n := e.incidentOf("HighCPU", "node-1"), e.incidentOf("DiskFull", "node-1"), e.incidentOf("MemoryHigh", "node-1")
			if a.GroupID == x.GroupID {
				t.Fatalf("put together again in group %d: %+v", a.GroupID, e.all())
			}
			if want := map[string]int64{"former": a.GroupID, "removed": x.GroupID}[on]; n.GroupID != want {
				t.Fatalf("new incident in %d, want %d", n.GroupID, want)
			}
		})
	}
}

// Episodes a person ended say nothing of how long the condition lasts: they count as firings but
// not toward the typical duration.
func TestManualEndsDoNotMakeFlapping(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Hour)
	for i := range 3 {
		a := firing("ConnTrack", "fp1", base.Add(time.Duration(i)*time.Hour), "host", "node-9")
		e.mustSend(a)
		if err := e.service.act(ctx, e.incidentOf("ConnTrack", "node-9").ID, "resolve", auth.User{Username: "ops"}, "", false, true); err != nil {
			t.Fatal(err)
		}
		e.mustSend(resolved(a))
	}
	e.mustSend(firing("ConnTrack", "fp1", base.Add(4*time.Hour), "host", "node-9"))
	inc := e.incidentOf("ConnTrack", "node-9")
	// Rounds a person ended say nothing of how long the condition lasts: none counts.
	if f := memberOf(e.group(inc.ID), inc.ID).Flapping; f.Count != 0 || f.Flapping || f.TypicalSeconds != 0 {
		t.Fatalf("flapping: %+v", f)
	}
}

func TestGroupListFoldsMembers(t *testing.T) {
	e := newEnv(t, testToken)
	viewer := e.login("viewer", "viewer")
	e.mustSend(firing("HighCPU", "fp1", t0, "host", "node-1"))
	e.mustSend(firing("DiskFull", "fp2", t0.Add(time.Minute), "host", "node-1", "severity", "critical"))
	e.mustSend(firing("Other", "fp3", t0, "host", "node-7"))
	rec := e.do("GET", "/api/v1/incidents/groups?status=firing,acknowledged", "", viewer)
	var body struct {
		Items []Group `json:"items"`
		Total int     `json:"total"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Total != 2 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if g := body.Items[0]; g.MemberCount != 2 || g.Severity != "P1" || g.Status != StatusFiring || g.EndedAt != nil || len(g.Members) != 2 {
		t.Fatalf("first group: %+v", g)
	}
	ctx := context.Background()
	overview, err := e.service.Overview(ctx, 8, 10)
	if err != nil || overview.Total != body.Total || len(overview.Items) != body.Total || overview.AlertTotal != 3 ||
		overview.BySeverity["P1"] != 1 || overview.BySeverity["P3"] != 1 ||
		overview.Items[0].GroupID != body.Items[0].ID || overview.Items[1].GroupID != body.Items[1].ID {
		t.Fatalf("overview = %+v, active groups = %+v, err = %v", overview, body, err)
	}
	if total, err := e.service.ActiveGroupCount(ctx); err != nil || total != body.Total {
		t.Fatalf("active group count = %d, want %d, err = %v", total, body.Total, err)
	}
	rec = e.do("GET", "/api/v1/incidents/groups?severity=P3", "", viewer)
	if json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Total != 1 || body.Items[0].Members[0].Rule != "Other" {
		t.Fatalf("by severity: %s", rec.Body)
	}
}

func TestRelatedIsDeterministic(t *testing.T) {
	f := fuser{cfg: config.Defaults().Fusion}
	self := &fusionItem{ID: 9, ObjectKey: "host:a", StartedAt: t0}
	candidates := []*fusionItem{
		{ID: 3, GroupID: 30, ObjectKey: "host:a", StartedAt: t0},
		{ID: 2, GroupID: 20, ObjectKey: "host:a", StartedAt: t0},
		{ID: 4, GroupID: 40, ObjectKey: "host:a", StartedAt: t0.Add(time.Hour)},
	}
	starts := map[int64]time.Time{20: t0, 30: t0, 40: t0}
	want := [][2]int64{{20, 2}, {30, 3}, {40, 4}}
	for range 5 {
		got := f.related(self, candidates, starts, nil)
		if len(got) != len(want) {
			t.Fatalf("related: %+v, want %d groups", got, len(want))
		}
		for i, pick := range got {
			if pair := [2]int64{pick.groupID, pick.relatedTo}; pair != want[i] {
				t.Fatalf("related[%d]: group and incident %v, want %v", i, pair, want[i])
			}
		}
		slices.Reverse(candidates)
	}
}

// A reopened incident shows in the concurrent alerts with the episode of the window, not its first
// firing, and how many times it fired.
func TestConcurrentShowsTheEpisodeOfTheWindow(t *testing.T) {
	e := newEnv(t, testToken)
	a := firing("ErrorRate", "fp1", t0, "service", "checkout")
	e.mustSend(a)
	e.mustSend(resolved(a))
	later := t0.Add(5 * time.Minute)
	e.mustSend(firing("ErrorRate", "fp1", later, "service", "checkout"))
	inc := e.incidentOf("ErrorRate", "checkout")
	c, err := e.service.Concurrent(context.Background(), inc.ID, later.Add(-30*time.Minute), later.Add(10*time.Minute), 30)
	if err != nil || len(c.InGroup) != 1 {
		t.Fatalf("concurrent: %+v %v", c, err)
	}
	if it := c.InGroup[0]; !it.EpisodeStart.Equal(later.Truncate(time.Microsecond)) || it.Episodes != 2 {
		t.Fatalf("episode: start %v, %d episodes", it.EpisodeStart, it.Episodes)
	}
}

// An investigation does not move an incident a person placed.
func TestInvestigationDoesNotMoveAPlacedIncident(t *testing.T) {
	e := newEnv(t, testToken)
	operator := e.login("ops", "operator")
	e.mustSend(firing("HighCPU", "fp1", t0, "host", "node-1"))
	e.mustSend(firing("DiskFull", "fp2", t0.Add(time.Minute), "host", "node-1"))
	e.mustSend(firing("Other", "fp3", t0, "host", "node-9"))
	cpu, disk, other := e.incidentOf("HighCPU", "node-1"), e.incidentOf("DiskFull", "node-1"), e.incidentOf("Other", "node-9")
	if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/group/remove", disk.ID), `{}`, operator); rec.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	attached, err := e.service.AttachByInvestigation(context.Background(), disk.ID, other.GroupID, 1, "cause", nil, noThen)
	if err != nil || attached {
		t.Fatalf("placed incident moved: %v %v", attached, err)
	}
	if attached, err := e.service.AttachByInvestigation(context.Background(), other.ID, cpu.GroupID, 1, "cause",
		&Reason{Code: EvidenceObserved, Params: map[string]any{"ref": "E1"}}, noThen); err != nil || !attached {
		t.Fatalf("automatic incident not attached: %v %v", attached, err)
	}
}

// The scraping endpoint is not the target: one pod seen by two exporters is one incident; one
// service in two environments is two.
func TestTargetIdentityIgnoresTheScraperButKeepsTheEnvironment(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("PodCrash", "fp1", t0, "cluster", "prod", "namespace", "shop", "pod", "api-0", "instance", "ksm-a:8080"))
	e.mustSend(firing("PodCrash", "fp2", t0, "cluster", "prod", "namespace", "shop", "pod", "api-0", "instance", "ksm-b:8080"))
	e.mustSend(firing("ErrorRate", "fp3", t0, "service", "checkout", "deployment_environment", "prod"))
	e.mustSend(firing("ErrorRate", "fp4", t0, "service", "checkout", "deployment_environment", "staging"))
	byRule := map[string]int{}
	for _, inc := range e.all() {
		byRule[inc.Rule]++
	}
	if byRule["PodCrash"] != 1 || byRule["ErrorRate"] != 2 {
		t.Fatalf("incidents by rule: %v", byRule)
	}
}

// A late redelivery of a recovered firing leaves its object incident resolved.
func TestLateRedeliveryLeavesObjectIncidentResolved(t *testing.T) {
	e := newEnv(t, testToken)
	alert := firing("CPU", "fp1", t0, "host", "node-1")
	e.mustSend(alert)
	id := e.only().ID
	e.mustSend(resolved(alert))
	e.mustSend(alert)
	if inc := e.only(); inc.ID != id || inc.Status != StatusResolved {
		t.Fatalf("late delivery reopened: %+v", inc)
	}
}

func noThen(pgx.Tx, bool, int64, Reason) error { return nil }

// A person's move of an incident between groups goes to the regroup hooks, never to the change hooks
// (it is no news to notify); setting the primary goes to neither.
func TestRegroupHooks(t *testing.T) {
	e := newEnv(t, testToken)
	operator := e.login("ops", "operator")
	var regrouped []Change
	e.service.OnRegroup(func(_ context.Context, _ pgx.Tx, c Change) error { regrouped = append(regrouped, c); return nil })
	defer func() { e.service.regroupHooks = nil }()
	e.mustSend(firing("HighCPU", "fp1", t0, "host", "node-1"))
	e.mustSend(firing("DiskFull", "fp2", t0.Add(time.Minute), "host", "node-1"))
	disk := e.incidentOf("DiskFull", "node-1")
	before := len(e.changes.kinds())
	for _, action := range []string{"remove", "primary"} {
		if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/group/%s", disk.ID, action), `{}`, operator); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", action, rec.Code, rec.Body)
		}
	}
	if len(regrouped) != 1 || regrouped[0].Kind != ChangeRegrouped || regrouped[0].Incident.ID != disk.ID || regrouped[0].Incident.GroupID == 0 {
		t.Fatalf("regroup hooks: %+v", regrouped)
	}
	if len(e.changes.kinds()) != before {
		t.Fatal("a regroup reached the change hooks")
	}
}

// An alert about a whole service, naming no object (a cluster-level aggregate), joins the fault of
// that service going on instead of making a group of its own.
func TestServiceWideAlertJoinsItsServicesFault(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("NodeDown", "fp1", t0, "host", "node-1", "job", "quorum"))
	e.mustSend(firing("QuorumLost", "fp2", t0.Add(time.Minute), "job", "quorum"))
	down := e.incidentOf("NodeDown", "node-1")
	var lost Incident
	for _, inc := range e.all() {
		if inc.ID != down.ID {
			lost = inc
		}
	}
	g := e.group(down.ID)
	if !slices.Contains(memberIDs(g), lost.ID) || !slices.Contains(reasonCodes(memberOf(g, lost.ID)), "same_service") {
		t.Fatalf("group: %+v", g)
	}
}

// Sharing a host with an ended fault is not enough to join it.
func TestEndedGroupTakesNoNewMember(t *testing.T) {
	e := newEnv(t, testToken)
	cpu := firing("HighCPU", "fp1", t0, "host", "node-1")
	e.mustSend(cpu)
	e.mustSend(resolved(cpu))
	e.mustSend(firing("DiskFull", "fp2", t0.Add(2*time.Minute), "host", "node-1"))
	a, b := e.incidentOf("HighCPU", "node-1"), e.incidentOf("DiskFull", "node-1")
	if e.group(a.ID).ID == e.group(b.ID).ID {
		t.Fatalf("joined an ended group: %+v", e.group(b.ID))
	}
}

func TestDelayedCallerJoinsRecentlyRecoveredDependency(t *testing.T) {
	for _, tt := range []struct {
		name string
		kind string
		lag  time.Duration
		join bool
	}{
		{name: "direct call", kind: LinkCalls, lag: 7 * time.Minute, join: true},
		{name: "only shared dependency", kind: LinkSharedDependency, lag: 7 * time.Minute},
		{name: "too long since recovery", kind: LinkCalls, lag: 12 * time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, testToken)
			rel := Link{Kind: tt.kind, Hops: 1, Toward: 1, Path: []string{"caller", "dependency"}}
			if tt.kind == LinkSharedDependency {
				rel.Hops, rel.Toward, rel.Path = 2, 0, []string{"caller", "shared", "dependency"}
			}
			e.service.UseTopology(topoOf([2]any{[2]string{"caller", "dependency"}, rel}))
			a := firing("Latency", "dep", t0, "service", "dependency")
			e.mustSend(a)
			e.mustSend(resolved(a))
			e.mustSend(firing("Latency", "caller", t0.Add(tt.lag), "service", "caller"))
			dep, caller := e.incidentOf("Latency", "dependency"), e.incidentOf("Latency", "caller")
			if got := caller.GroupID == dep.GroupID; got != tt.join {
				t.Fatalf("caller joined the recovered dependency: %v, want %v", got, tt.join)
			}
			if tt.join && !slices.Contains(reasonCodes(memberOf(e.group(dep.ID), caller.ID)), LinkCalls) {
				t.Fatal("membership lacks the directed call evidence")
			}
		})
	}
}

func TestDelayedCallerJoinsOngoingDependencyBeyondWindow(t *testing.T) {
	e := newEnv(t, testToken)
	topo := topoOf(link(LinkCalls, "entry-service", "producer"))
	topo.links[[2]string{"producer", "broker-instance"}] = Link{
		Kind: LinkCalls, Hops: 2, Toward: 1, Path: []string{"producer", "producer-process", "broker-instance"},
	}
	topo.hosts("broker-node").withComponent("broker-node", "queue", "broker-instance")
	e.service.UseTopology(topo)
	e.mustSend(firing("Backlog", "aggregate", t0, "service", "queue"))
	e.mustSend(firing("BacklogGrowing", "instance", t0.Add(3*time.Minute), "service", "queue", "host", "broker-node"))
	e.mustSend(firing("Latency", "producer", t0.Add(15*time.Minute+30*time.Second), "service", "producer"))
	e.mustSend(firing("Latency", "entry", t0.Add(17*time.Minute), "service", "entry-service"))
	group := e.group(e.incidentOf("Backlog", "queue").ID)
	producer := e.incidentOf("Latency", "producer")
	if group.MemberCount != 4 || producer.GroupID != group.ID || e.incidentOf("Latency", "entry-service").GroupID != group.ID {
		t.Fatalf("expected one group covering the dependency and its callers: %+v", e.all())
	}
	if m := memberOf(group, producer.ID); m.Score != 55 || !slices.Equal(reasonCodes(m), []string{LinkCalls}) {
		t.Fatalf("producer membership lacks the two-hop call score: %+v", m)
	}
}

// A quick recurrence reopens the incident; an expired one gets a new incident and fault group.
func TestReopenWindowUsesEpisodeEndAndKeepsHistory(t *testing.T) {
	e := newEnv(t, testToken)
	slow := firing("HighLatency", "fp1", t0, "service", "web-proxy")
	e.mustSend(slow)
	original := e.only()
	first := original.GroupID
	e.mustSend(resolved(slow))
	again := slow
	again.StartsAt = t0.Add(5 * time.Minute)
	e.mustSend(again)
	if inc := e.only(); inc.ID != original.ID || inc.GroupID != first || inc.Status != StatusFiring {
		t.Fatalf("quick recurrence did not reopen the existing incident: %+v", inc)
	}
	later := slow
	later.StartsAt = t0.Add(40 * time.Minute)
	// A sender can deliver the old recovery and the new firing in one body.
	e.mustSend(resolved(again), later)
	e.mustSend(again, resolved(again), later)
	items := e.all()
	if len(items) != 2 || items[0].Status != StatusFiring || items[0].GroupID == first || items[0].AlertCount != 1 ||
		items[1].ID != original.ID || items[1].Status != StatusResolved || items[1].GroupID != first || items[1].AlertCount != 2 {
		t.Fatalf("expired recurrence or redelivery changed history: %+v", items)
	}
}

// Alerts of different services that only name their host share a group while they fail together: a
// cache primary going down on a host brings its proxy, sentinel and replica alerts there, and a proxy
// going down moves the virtual address its keepalived holds on that host.
func TestServicesFailingTogetherOnAHostShareAGroup(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("ProxyMasterChanged", "fp1", t0, "host", "node-2", "job", "cache-proxy", "env", "lab", "severity", "info"))
	e.mustSend(firing("SentinelMasterChanged", "fp2", t0.Add(10*time.Second), "host", "node-2", "severity", "warning"))
	e.mustSend(firing("CacheDown", "fp3", t0.Add(time.Minute), "host", "node-2", "job", "cache", "env", "lab", "severity", "critical"))
	e.mustSend(firing("SentinelReplicasMissing", "fp4", t0.Add(190*time.Second), "host", "node-2", "job", "cache-sentinel", "env", "lab", "severity", "error"))
	cache := e.group(e.incidentOf("CacheDown", "node-2").ID)
	if cache.MemberCount != 4 || cache.PrimaryID != e.incidentOf("CacheDown", "node-2").ID {
		t.Fatalf("cache group: %+v", cache)
	}

	e.mustSend(firing("ProxyDown", "fp5", t0.Add(time.Hour), "host", "node-1", "job", "web-proxy", "env", "lab", "severity", "critical"))
	e.mustSend(firing("VIPOwnerChanged", "fp6", t0.Add(time.Hour+285*time.Second), "host", "node-1", "job", "keepalived", "env", "lab", "severity", "warning"))
	if down, vip := e.incidentOf("ProxyDown", "node-1"), e.incidentOf("VIPOwnerChanged", "node-1"); down.GroupID != vip.GroupID || down.GroupID == cache.ID {
		t.Fatalf("proxy %d, vip %d, cache %d", down.GroupID, vip.GroupID, cache.ID)
	}
}

// A host alone does not tie a service's fault to another service's that ended there before it began,
// even while the earlier fault's group is still going elsewhere.
func TestHostAloneDoesNotTieAnEndedFaultOfAnotherService(t *testing.T) {
	e := newEnv(t, testToken)
	first := firing("OlapNodeDown", "fp1", t0, "host", "node-1", "job", "olap", "replicaset", "olap", "env", "lab", "severity", "critical")
	e.mustSend(first)
	e.mustSend(firing("OlapNodeDown", "fp2", t0.Add(30*time.Second), "host", "node-2", "job", "olap", "replicaset", "olap", "env", "lab", "severity", "critical"))
	e.mustSend(resolved(first))
	e.mustSend(firing("ReplicationStopped", "fp3", t0.Add(5*time.Minute), "host", "node-1", "job", "database", "env", "lab", "severity", "critical"))
	olap, repl := e.incidentOf("OlapNodeDown", "node-2"), e.incidentOf("ReplicationStopped", "node-1")
	if olap.GroupID != e.incidentOf("OlapNodeDown", "node-1").GroupID || repl.GroupID == olap.GroupID {
		t.Fatalf("olap %d, replication %d", olap.GroupID, repl.GroupID)
	}
}

// A new incident of an expired aggregate still joins the current fault when it names the service.
func TestExpiredAggregateJoinsTheCurrentFault(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := context.Background()
	byAlert := func(name string) Incident {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(ctx, `SELECT incident_id FROM incident_alerts WHERE labels->>'alertname' = $1 ORDER BY starts_at DESC LIMIT 1`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for _, inc := range e.all() {
			if inc.ID == id {
				return inc
			}
		}
		t.Fatalf("no incident %d", id)
		return Incident{}
	}
	leader := firing("LeaderLost", "fp1", t0, "job", "quorum")
	degraded := firing("QuorumDegraded", "fp2", t0.Add(time.Minute))
	e.mustSend(leader)
	e.mustSend(degraded)
	old, agg := byAlert("LeaderLost"), byAlert("QuorumDegraded")
	if attached, err := e.service.AttachByInvestigation(ctx, agg.ID, old.GroupID, 1, "symptom",
		&Reason{Code: EvidenceObserved, Params: map[string]any{"ref": "E1"}}, noThen); err != nil || !attached {
		t.Fatalf("attach: %v %v", attached, err)
	}
	e.mustSend(resolved(leader))
	e.mustSend(resolved(degraded))
	if _, err := e.pool.Exec(ctx, `UPDATE incidents SET resolved_at = now() - interval '1 day' WHERE id = ANY($1)`, []int64{old.ID, agg.ID}); err != nil {
		t.Fatal(err)
	}

	later := t0.Add(24 * time.Hour)
	e.mustSend(firing("NodeDown", "fp3", later, "host", "node-1", "job", "quorum"))
	e.mustSend(firing("QuorumDegraded", "fp2", later.Add(time.Minute), "job", "quorum"))
	down, again := e.incidentOf("NodeDown", "node-1"), byAlert("QuorumDegraded")
	if again.ID == agg.ID || again.GroupID != down.GroupID {
		t.Fatalf("new incident %d in group %d, old %d, fault group %d", again.ID, again.GroupID, agg.ID, down.GroupID)
	}
}

// An incident the system resolved (its object removed) has ended: it is not concurrent with what
// fires after.
func TestSystemResolvedIncidentLeavesLaterWindows(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := context.Background()
	now := time.Now()
	e.mustSend(firing("ContainerRestarting", "fp1", now.Add(-6*time.Hour), "host", "node-1"))
	old := e.incidentOf("ContainerRestarting", "node-1")
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.service.ResolveSystem(ctx, tx, old.ID, "removed_by_test", nil, true); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	e.mustSend(firing("ErrorRate", "fp2", now, "service", "checkout"))
	inc := e.incidentOf("ErrorRate", "checkout")
	c, err := e.service.Concurrent(ctx, inc.ID, now.Add(time.Minute), now.Add(40*time.Minute), 30)
	if err != nil || slices.ContainsFunc(c.Outside, func(it ConcurrentItem) bool { return it.ID == old.ID }) {
		t.Fatalf("concurrent: %+v %v", c.Outside, err)
	}
}

func TestInvestigationAttachNeedsEvidence(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("HighCPU", "fp1", t0, "host", "node-1"))
	e.mustSend(firing("ErrorRate", "fp2", t0, "service", "billing"))
	cpu, billing := e.incidentOf("HighCPU", "node-1"), e.incidentOf("ErrorRate", "billing")
	called := false
	attached, err := e.service.AttachByInvestigation(context.Background(), billing.ID, cpu.GroupID, 1, "cause", nil,
		func(_ pgx.Tx, attached bool, fromGroup int64, evidence Reason) error {
			called = true
			if attached || fromGroup != 0 || evidence.Code != "" {
				t.Errorf("callback: attached %v, from group %d, evidence %+v", attached, fromGroup, evidence)
			}
			return nil
		})
	if err != nil || attached || !called {
		t.Fatalf("attach: attached %v, callback called %v, error %v", attached, called, err)
	}
	if group := e.group(billing.ID).ID; group != billing.GroupID {
		t.Fatalf("billing moved to group %d from %d", group, billing.GroupID)
	}
}

func TestInvestigationAttachesWithFusionEvidence(t *testing.T) {
	e := newEnv(t, testToken)
	// Keep same-object incidents in separate automatic groups when they arrive.
	e.service.fusion.Threshold = 1000
	e.mustSend(firing("HighCPU", "fp1", t0, "host", "node-1"))
	e.mustSend(firing("DiskFull", "fp2", t0, "host", "node-1"))
	cpu, disk := e.incidentOf("HighCPU", "node-1"), e.incidentOf("DiskFull", "node-1")
	if cpu.GroupID == disk.GroupID {
		t.Fatal("incidents were fused on arrival")
	}
	var got Reason
	attached, err := e.service.AttachByInvestigation(context.Background(), disk.ID, cpu.GroupID, 1, "symptom", nil,
		func(_ pgx.Tx, attached bool, fromGroup int64, evidence Reason) error {
			got = evidence
			if !attached || fromGroup != disk.GroupID {
				t.Errorf("callback: attached %v, from group %d, want %d", attached, fromGroup, disk.GroupID)
			}
			return nil
		})
	if err != nil || !attached || got.Code != "same_object" {
		t.Fatalf("attach: attached %v, evidence %+v, error %v", attached, got, err)
	}
	member := memberOf(e.group(cpu.ID), disk.ID)
	if codes := reasonCodes(member); !slices.Equal(codes, []string{"same_object", "investigation"}) ||
		member.RelatedTo == nil || *member.RelatedTo != cpu.ID || member.Score <= 0 {
		t.Fatalf("member: %+v", member)
	}
}

func TestImpactRanksDistinctEntriesAndPreservesLegacyPath(t *testing.T) {
	topo := topoOf()
	topo.entries = map[string]bool{}
	f := fuser{cfg: config.Defaults().Fusion, view: topo}
	db := &fusionItem{ID: 7, nodes: []int64{nodeID("shared-db")}}
	if got := f.impact([]*fusionItem{db}); got != nil {
		t.Fatalf("unknown impact: %+v", got)
	}
	first := nodeID("edge-0")
	for i := 0; i <= MaxImpactEntries; i++ {
		name := fmt.Sprintf("edge-%d", i)
		nodeID(name)
		topo.entries[name] = true
		key, l := dependsOn(LinkCalls, name, "shared-db")
		topo.links[key] = l
		if i == MaxImpactEntries-1 {
			got := f.impact([]*fusionItem{db})
			if got == nil || len(got.Entries) != MaxImpactEntries || got.Truncated || got.Entries[0].NodeID != first {
				t.Fatalf("at limit: %+v", got)
			}
		}
	}
	direct := &fusionItem{ID: 12, nodes: []int64{first}}
	tie := &fusionItem{ID: 3, nodes: db.nodes}
	got := f.impact([]*fusionItem{db, direct, tie})
	if got == nil || !got.Truncated || len(got.Entries) != MaxImpactEntries || got.Member != direct.ID || !slices.Equal(got.Path, []string{"edge-0"}) {
		t.Fatalf("ranking: %+v", got)
	}
	for i, e := range got.Entries[1:] {
		if e.Member != tie.ID || e.NodeID <= got.Entries[i].NodeID {
			t.Fatalf("shared destination: %+v", got)
		}
	}
	var legacy Impact
	if err := json.Unmarshal([]byte(`{"member":7,"path":["shared-db","edge"]}`), &legacy); err != nil || legacy.Member != 7 || len(legacy.Path) != 2 || legacy.Truncated {
		t.Fatalf("legacy row: %+v", legacy)
	}
}
