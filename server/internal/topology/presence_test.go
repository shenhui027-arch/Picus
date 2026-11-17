package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/topology/discover"
)

// presenceEnv is a machine with an Edge reporting Redis, with the windows production uses: one
// minute between runs, three runs of freshness, five minutes between SNMP walks.
func presenceEnv(t *testing.T) (*env, int64, int64) {
	t.Helper()
	e := setup(t)
	e.mod.staleAfter, e.mod.interval, e.mod.snmpInterval, e.mod.freshnessFactor = 0, time.Minute, 5*time.Minute, 3
	e.devices.list = []devices.Device{{ID: 7, Name: "db-01", Status: "online"}}
	e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 7, Name: "db-01"}, edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 9, Process: "redis-server"}},
	}, nil))
	e.run("edge", "7", "db-01", 0, true)
	host := e.keyNode("device:7")
	var redis int64
	if err := e.pool.QueryRow(context.Background(), `SELECT id FROM topology_nodes WHERE kind = 'middleware' AND key = 'tcp/6379'`).Scan(&redis); err != nil {
		t.Fatal(err)
	}
	return e, host, redis
}

// run records a run of source in scope that finished ago, ok or failed.
func (e *env) run(source, scope, label string, ago time.Duration, ok bool) {
	e.t.Helper()
	code := ""
	if !ok {
		code = "failed"
	}
	e.exec(`INSERT INTO topology_runs (source, scope, label, started_at, finished_at, ok, error_code)
		VALUES ($1, $2, $3, now() - $4::double precision * interval '1 second', now() - $4::double precision * interval '1 second', $5, $6)
		ON CONFLICT (source, scope) DO UPDATE SET finished_at = EXCLUDED.finished_at, ok = EXCLUDED.ok, error_code = EXCLUDED.error_code`,
		source, scope, label, ago.Seconds(), ok, code)
}

// age moves every sighting of node (and of the relations touching it) by source back by ago.
func (e *env) age(node int64, source string, ago time.Duration) {
	e.t.Helper()
	e.exec(`UPDATE topology_node_sources SET last_seen_at = now() - $3::double precision * interval '1 second' WHERE node_id = $1 AND source = $2`, node, source, ago.Seconds())
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - $3::double precision * interval '1 second' WHERE (from_id = $1 OR to_id = $1) AND source = $2`, node, source, ago.Seconds())
}

type presenceGraph struct {
	Nodes []struct {
		ID       int64        `json:"id"`
		Presence presenceView `json:"presence"`
	} `json:"nodes"`
	Edges []struct {
		From     int64        `json:"from"`
		To       int64        `json:"to"`
		Presence presenceView `json:"presence"`
		Objects  []string     `json:"objects"`
	} `json:"edges"`
	Offline map[string]int `json:"offline"`
	Cursor  int64          `json:"presence_cursor"`
}

func (e *env) presence(id int64) (node presenceView, edge presenceView, counts map[string]int) {
	e.t.Helper()
	var g presenceGraph
	if code := e.do("GET", "/api/v1/topology/graph", "viewer", nil, &g); code != 200 {
		e.t.Fatalf("graph: %d", code)
	}
	for _, n := range g.Nodes {
		if n.ID == id {
			node = n.Presence
		}
	}
	for _, x := range g.Edges {
		if x.From == id || x.To == id {
			edge = x.Presence
		}
	}
	return node, edge, g.Offline
}

// Each source's window is its own: a few of its runs, or what is configured for it. Past it,
// what a working source no longer reports is disconnected at once.
func TestPresenceFollowsEachSourcesWindow(t *testing.T) {
	e, _, redis := presenceEnv(t)
	if n, edge, _ := e.presence(redis); n.State != presenceOnline || edge.State != presenceOnline || len(n.Sources) != 1 {
		t.Fatalf("just seen: %+v %+v", n, edge)
	}
	e.age(redis, "edge", 2*time.Minute)
	if n, _, _ := e.presence(redis); n.State != presenceOnline {
		t.Fatalf("two minutes, within three runs: %+v", n)
	}
	e.age(redis, "edge", 4*time.Minute)
	n, edge, counts := e.presence(redis)
	if n.State != presenceDisconnected || edge.State != presenceDisconnected || n.LastSeen == nil || len(n.Sources) != 1 || n.Sources[0] != "edge" {
		t.Fatalf("four minutes: %+v %+v", n, edge)
	}
	if counts["nodes"] != 1 || counts["edges"] != 0 {
		t.Errorf("waiting: %v (the relation goes with its node)", counts)
	}
	e.mod.freshness = map[string]time.Duration{"edge": 10 * time.Minute}
	if n, _, _ := e.presence(redis); n.State != presenceOnline {
		t.Errorf("with a 10 minute window for the Edge: %+v", n)
	}
	e.mod.freshness = nil

	// An SNMP walk every five minutes: fifteen minutes of freshness.
	e.apply(discover.Observation{Source: discover.SourceSNMP, Reporter: "core", Nodes: []discover.Node{{Ref: "sw", Kind: discover.KindNetworkDevice,
		Name: "sw-1", Aliases: []discover.Alias{{Type: discover.AliasIP, Value: "10.9.0.1"}}}}})
	e.run("snmp", "1", "core", 0, true)
	sw := e.aliasNode("ip", "10.9.0.1")
	e.age(sw, "snmp", 10*time.Minute)
	if n, _, _ := e.presence(sw); n.State != presenceOnline {
		t.Errorf("SNMP ten minutes ago: %+v", n)
	}
	e.age(sw, "snmp", 20*time.Minute)
	if n, _, _ := e.presence(sw); n.State != presenceDisconnected {
		t.Errorf("SNMP twenty minutes ago: %+v", n)
	}
}

// When the source cannot look, what it reported is unknown, never disconnected.
func TestPresenceUnknownWhenTheSourceCannotLook(t *testing.T) {
	e, _, redis := presenceEnv(t)
	e.age(redis, "edge", 10*time.Minute)
	for name, c := range map[string]struct {
		status string
		ago    time.Duration
		ok     bool
		reason string
	}{
		"the Edge is offline":          {"offline", 0, true, unknownEdgeOffline},
		"the Edge's run failed":        {"online", 0, false, unknownSourceFailed},
		"the Edge has not run in time": {"online", 10 * time.Minute, true, unknownSourceStalled},
	} {
		e.devices.mu.Lock()
		e.devices.list = []devices.Device{{ID: 7, Name: "db-01", Status: c.status}}
		e.devices.mu.Unlock()
		e.run("edge", "7", "db-01", c.ago, c.ok)
		n, edge, counts := e.presence(redis)
		if n.State != presenceUnknown || n.Reason != c.reason || edge.State != presenceUnknown {
			t.Errorf("%s: %+v %+v", name, n, edge)
		}
		if counts["nodes"] != 0 || counts["unknown"] == 0 {
			t.Errorf("%s: counts %v", name, counts)
		}
	}
}

type offlineList struct {
	Items  []offlineItem  `json:"items"`
	Counts map[string]int `json:"counts"`
}

// A person keeps a disconnected node as known offline, or removes it; either decision is checked,
// audited and on the presence timeline. Kept, it is not asked about again until it comes back;
// removed, it returns as new when it is found again.
func TestOfflineConfirmations(t *testing.T) {
	e, host, redis := presenceEnv(t)
	ctx := context.Background()
	e.incidents[5] = incidents.Incident{ID: 5, Title: "cache down", Severity: "P2", Status: "firing", Labels: map[string]string{"instance": "db-01"}}
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	e.age(redis, "edge", 5*time.Minute)
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	var list offlineList
	e.do("GET", "/api/v1/topology/offline", "viewer", nil, &list)
	object := nodeObject(redis)
	if len(list.Items) != 1 || list.Items[0].Object != object || list.Items[0].With != 1 || list.Items[0].Presence.LastSeen == nil {
		t.Fatalf("waiting: %+v", list.Items)
	}

	var answer struct {
		Done    []string         `json:"done"`
		Refused []confirmRefusal `json:"refused"`
	}
	if code := e.do("POST", "/api/v1/topology/offline/confirm", "viewer", confirmRequest{"keep", []string{object}}, nil); code != 403 {
		t.Fatalf("a viewer confirmed: %d", code)
	}
	e.do("POST", "/api/v1/topology/offline/confirm", "operator", confirmRequest{"keep", []string{object, nodeObject(host), "node:999999"}}, &answer)
	if fmt.Sprint(answer.Done) != fmt.Sprint([]string{object}) || len(answer.Refused) != 2 {
		t.Fatalf("keep: %+v", answer)
	}
	if n, edge, counts := e.presence(redis); n.State != presenceKnownOffline || edge.State != presenceKnownOffline || counts["nodes"] != 0 || counts["known_offline"] != 1 {
		t.Fatalf("kept: %+v %+v %v", n, edge, counts)
	}
	e.do("GET", "/api/v1/topology/offline?state=known_offline", "viewer", nil, &list)
	if len(list.Items) != 1 {
		t.Errorf("kept list: %+v", list.Items)
	}

	// Seen again it is online; lost again it waits again.
	e.age(redis, "edge", 0)
	if n, _, _ := e.presence(redis); n.State != presenceOnline {
		t.Fatalf("back: %+v", n)
	}
	e.age(redis, "edge", 4*time.Minute)
	if n, _, counts := e.presence(redis); n.State != presenceDisconnected || counts["nodes"] != 1 {
		t.Fatalf("lost again: %+v %v", n, counts)
	}

	// A managed machine is not removed here.
	e.age(host, "edge", 5*time.Minute)
	e.do("POST", "/api/v1/topology/offline/confirm", "operator", confirmRequest{"remove", []string{nodeObject(host)}}, &answer)
	if len(answer.Done) != 0 || len(answer.Refused) != 1 || answer.Refused[0].Reason != "managed" {
		t.Fatalf("removing a managed machine: %+v", answer)
	}
	e.age(host, "edge", 0)
	e.do("POST", "/api/v1/topology/offline/confirm", "operator", confirmRequest{"remove", []string{object}}, &answer)
	if len(answer.Done) != 1 || e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, redis) != 0 {
		t.Fatalf("remove: %+v", answer)
	}
	if n := e.count(`SELECT count(*) FROM audit_log WHERE action IN ('topology.offline.keep', 'topology.offline.remove') AND actor = $1`, operatorName); n != 2 {
		t.Errorf("%d audit rows", n)
	}

	// Found again: new.
	e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 7, Name: "db-01"}, edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 9, Process: "redis-server"}},
	}, nil))
	var again int64
	if err := e.pool.QueryRow(ctx, `SELECT id FROM topology_nodes WHERE kind = 'middleware' AND key = 'tcp/6379'`).Scan(&again); err != nil {
		t.Fatal(err)
	}
	if n, _, _ := e.presence(again); n.State != presenceOnline || !n.New {
		t.Errorf("found again: %+v", n)
	}

	// The timeline holds every step, the person's decisions with their name.
	var changes struct {
		Changes []presenceChange `json:"changes"`
		Cursor  int64            `json:"cursor"`
	}
	e.do("GET", "/api/v1/topology/presence/changes?object="+object, "viewer", nil, &changes)
	var steps []string
	for _, c := range changes.Changes {
		steps = append(steps, c.FromState+">"+c.ToState+"@"+c.Actor)
	}
	want := fmt.Sprint([]string{">online@", "online>disconnected@", "disconnected>known_offline@" + operatorName, "disconnected>removed@" + operatorName})
	if fmt.Sprint(steps) != want {
		t.Errorf("timeline %v\nwant     %s", steps, want)
	}
	// Polling from the cursor: nothing until a round records something.
	e.do("GET", fmt.Sprintf("/api/v1/topology/presence/changes?after=%d", changes.Cursor), "viewer", nil, &changes)
	if len(changes.Changes) != 0 {
		t.Errorf("after the cursor: %+v", changes.Changes)
	}
}

// The agent is told what is not online, and never given a disconnected relation as a dependency.
func TestAgentTopologyMarksWhatIsNotOnline(t *testing.T) {
	e, host, redis := presenceEnv(t)
	e.age(redis, "edge", 5*time.Minute)
	raw, err := e.mod.Subgraph(context.Background(), auth.User{Username: "v", Role: "viewer"}, fmt.Sprint(host), 1)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Nodes    []agentNode `json:"nodes"`
		Edges    []agentEdge `json:"edges"`
		Inactive []agentEdge `json:"inactive_edges"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Edges) != 0 || len(out.Inactive) != 1 || out.Inactive[0].Presence != presenceDisconnected || out.Inactive[0].LastSeen == nil {
		t.Fatalf("edges %+v, inactive %+v", out.Edges, out.Inactive)
	}
	for _, n := range out.Nodes {
		if n.ID == redis && n.Presence != presenceDisconnected {
			t.Errorf("redis %+v", n)
		}
	}
	raw, err = e.mod.Subgraph(context.Background(), auth.User{Username: "v", Role: "viewer"}, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	var overview struct {
		NotOnline []struct {
			Name     string `json:"name"`
			Presence string `json:"presence"`
		} `json:"not_online"`
	}
	if err := json.Unmarshal(raw, &overview); err != nil || len(overview.NotOnline) != 1 || overview.NotOnline[0].Presence != presenceDisconnected {
		t.Errorf("overview %s (%v)", raw, err)
	}
}

// What held at a moment: by the sightings, overruled by the presence timeline, including a
// relation removed since.
func TestRelationsAt(t *testing.T) {
	e, host, redis := presenceEnv(t)
	ctx := context.Background()
	e.exec(`UPDATE topology_edges SET first_seen_at = now() - interval '2 hours', last_seen_at = now() - interval '1 hour'`)
	has := func(rels []Relation, from, to int64) bool {
		for _, r := range rels {
			if r.FromID == from && r.ToID == to {
				return true
			}
		}
		return false
	}
	at := func(ago time.Duration) []Relation {
		t.Helper()
		rels, err := e.mod.RelationsAt(ctx, time.Now().Add(-ago))
		if err != nil {
			t.Fatal(err)
		}
		return rels
	}
	if !has(at(61*time.Minute), redis, host) {
		t.Error("an hour ago, when it was last seen, it held")
	}
	if has(at(0), redis, host) || has(at(3*time.Hour), redis, host) {
		t.Error("before its first sighting or long after its last it did not")
	}
	// A disconnection older than the last sighting says nothing; one after it does.
	object := edgeObject(redis, host, "runs_on")
	e.exec(`INSERT INTO topology_presence_changes (object, from_id, to_id, relation, name, from_state, to_state, at)
		VALUES ($1, $2, $3, 'runs_on', 'redis → db-01', 'online', 'disconnected', now() - interval '70 minutes')`, object, redis, host)
	if !has(at(59*time.Minute), redis, host) {
		t.Error("a disconnection before the last sighting overruled it")
	}
	e.exec(`INSERT INTO topology_presence_changes (object, from_id, to_id, relation, name, from_state, to_state, at)
		VALUES ($1, $2, $3, 'runs_on', 'redis → db-01', 'online', 'disconnected', now() - interval '59 minutes')`, object, redis, host)
	if has(at(58*time.Minute), redis, host) {
		t.Error("the timeline had it disconnected after its last sighting")
	}
	// An old "online" on the timeline does not keep a relation alive past its sightings.
	e.exec(`INSERT INTO topology_presence_changes (object, from_id, to_id, relation, name, from_state, to_state, at)
		VALUES ($1, $2, $3, 'runs_on', 'redis → db-01', 'disconnected', 'online', now() - interval '30 minutes')`, object, redis, host)
	if has(at(0), redis, host) {
		t.Error("an old online record outlived the sightings")
	}
	// A relation removed since, online on the timeline then.
	e.exec(`INSERT INTO topology_presence_changes (object, from_id, to_id, relation, name, from_state, to_state, at) VALUES
		('edge:900:901:depends_on', 900, 901, 'depends_on', 'cart → orders', '', 'online', now() - interval '30 minutes'),
		('edge:900:901:depends_on', 900, 901, 'depends_on', 'cart → orders', 'disconnected', 'removed', now() - interval '10 minutes')`)
	rels := at(20 * time.Minute)
	if !has(rels, 900, 901) {
		t.Errorf("the removed relation at its time: %+v", rels)
	}
	for _, r := range rels {
		if r.FromID == 900 && (r.From != "cart" || r.To != "orders" || !r.Recorded) {
			t.Errorf("from the timeline: %+v", r)
		}
	}
	if has(at(5*time.Minute), 900, 901) {
		t.Error("after its removal")
	}
}

// An Edge that answered but could not read the listening sockets has not seen the middleware go:
// unknown. A cluster that fails says nothing about what another one reports, and the other way round.
func TestPresenceUnknownWhenTheReadWasPartialOrAnotherReporterFailed(t *testing.T) {
	e, host, redis := presenceEnv(t)
	e.age(redis, "edge", 10*time.Minute)
	e.exec(`UPDATE topology_nodes SET attrs = attrs || '{"listeners_missing": true}' WHERE id = $1`, host)
	if n, _, _ := e.presence(redis); n.State != presenceUnknown || n.Reason != unknownSourcePartial {
		t.Errorf("listeners not read: %+v", n)
	}

	e.apply(discover.Observation{Source: discover.SourceKube, Reporter: "prod", Nodes: []discover.Node{{Ref: "w", Kind: discover.KindWorkload,
		Key: "kube:1/shop/Deployment/web", Name: "web", Attrs: map[string]any{discover.AttrKubeClusterID: 1}}}})
	var w int64
	if err := e.pool.QueryRow(context.Background(), `SELECT id FROM topology_nodes WHERE kind = 'workload'`).Scan(&w); err != nil {
		t.Fatal(err)
	}
	e.age(w, "kube", 10*time.Minute)
	e.run("kube", "1", "prod", 0, false)
	e.run("kube", "2", "test", 0, true)
	if n, _, _ := e.presence(w); n.State != presenceUnknown || n.Reason != unknownSourceFailed {
		t.Errorf("its cluster failing, another fine: %+v", n)
	}
	e.run("kube", "1", "prod", 0, true)
	if n, _, _ := e.presence(w); n.State != presenceDisconnected {
		t.Errorf("its cluster fine: %+v", n)
	}
}

// Kept offline stays kept while nobody can look, and is not pruned; seen again, the keep is spent.
func TestKeptOfflineSurvivesUnknownAndPruning(t *testing.T) {
	e, host, redis := presenceEnv(t)
	ctx := context.Background()
	e.age(redis, "edge", 5*time.Minute)
	e.do("POST", "/api/v1/topology/offline/confirm", "operator", confirmRequest{"keep", []string{nodeObject(redis)}}, nil)
	e.devices.mu.Lock()
	e.devices.list = []devices.Device{{ID: 7, Name: "db-01", Status: "offline"}}
	e.devices.mu.Unlock()
	if n, edge, _ := e.presence(redis); n.State != presenceKnownOffline || edge.State != presenceKnownOffline {
		t.Fatalf("kept, Edge offline: %+v %+v", n, edge)
	}
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '30 days' WHERE from_id = $1`, redis)
	if _, _, err := e.mod.store.prune(ctx, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2`, redis, host) != 1 {
		t.Error("a kept relation was pruned")
	}
	e.devices.mu.Lock()
	e.devices.list = []devices.Device{{ID: 7, Name: "db-01", Status: "online"}}
	e.devices.mu.Unlock()
	e.age(redis, "edge", 0)
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	if e.count(`SELECT count(*) FROM topology_offline_acks WHERE object = $1`, nodeObject(redis)) != 0 {
		t.Error("the keep outlived the node being seen again")
	}
}
