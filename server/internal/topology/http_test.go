package topology

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

type graphBody struct {
	Nodes []struct {
		ID     int64   `json:"id"`
		Name   string  `json:"name"`
		Status string  `json:"status"`
		Stale  bool    `json:"stale"`
		Reason *reason `json:"reason"`
	} `json:"nodes"`
	Edges []struct {
		ID    string  `json:"id"`
		IDs   []int64 `json:"ids"`
		Stale bool    `json:"stale"`
	} `json:"edges"`
	Incident *struct {
		Matched []int64 `json:"matched"`
		Reason  string  `json:"reason"`
	} `json:"incident"`
	Warnings []reason `json:"warnings"`
}

func TestGraphStaleNodesStayAndStatuses(t *testing.T) {
	e := setup(t)
	svc := func(ref, name string) discover.Node {
		return discover.Node{Ref: ref, Kind: discover.KindService, Key: discover.ServiceKey("", "", name), Name: name}
	}
	e.apply(obs(discover.SourceTraces, []discover.Node{svc("a", "order-api"), svc("b", "pay")}, edge("a", "b", discover.Calls)))
	rps, ratio := 3.0, 0.2
	e.telemetry.services = []telemetry.ServiceState{{Name: "order-api", Status: "down", RPS: &rps, ErrorRate: &ratio}}

	var body graphBody
	if status := e.do("GET", "/api/v1/topology/graph", "viewer", nil, &body); status != http.StatusOK {
		t.Fatalf("graph: %d", status)
	}
	if len(body.Nodes) != 2 || body.Nodes[0].Status != "bad" || body.Nodes[0].Reason.Code != "error_rate" || body.Nodes[0].Stale || body.Edges[0].Stale {
		t.Fatalf("fresh graph: %+v", body)
	}

	e.exec(`UPDATE topology_node_sources SET last_seen_at = now() - interval '1 hour'`)
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '1 hour'`)
	e.telemetry.err = errBoom
	body = graphBody{}
	e.do("GET", "/api/v1/topology/graph", "viewer", nil, &body)
	if len(body.Nodes) != 2 || !body.Nodes[0].Stale || !body.Edges[0].Stale || body.Nodes[0].Status != "unknown" || len(body.Warnings) != 1 || body.Warnings[0].Params["source"] != "prometheus" {
		t.Fatalf("stale graph: %+v", body)
	}
}

func TestIncidentView(t *testing.T) {
	e := setup(t)
	e.apply(obs(discover.SourceDevices, []discover.Node{managed("h", 1, "db-host", host("db-host"), ip("10.0.0.5"))}))
	e.apply(obs(discover.SourceDevices, []discover.Node{managed("x", 2, "elsewhere", host("elsewhere"))}))
	e.incidents[5] = incidents.Incident{ID: 5, Title: "磁盘满", Labels: map[string]string{"instance": "10.0.0.5:9100"}}
	e.incidents[6] = incidents.Incident{ID: 6, Title: "无关", Labels: map[string]string{"job": "nothing"}}

	var body graphBody
	e.do("GET", "/api/v1/topology/graph?incident=5", "viewer", nil, &body)
	if len(body.Nodes) != 1 || body.Nodes[0].Name != "db-host" || len(body.Incident.Matched) != 1 {
		t.Fatalf("incident 5: %+v", body)
	}
	body = graphBody{}
	e.do("GET", "/api/v1/topology/graph?incident=6", "viewer", nil, &body)
	if len(body.Nodes) != 0 || body.Incident.Reason != "no_match" {
		t.Fatalf("incident 6: %+v", body)
	}
	body = graphBody{}
	e.do("GET", "/api/v1/topology/graph?incident=7", "viewer", nil, &body)
	if len(body.Nodes) != 0 || body.Incident.Reason != "not_found" {
		t.Fatalf("unknown incident: %+v", body)
	}
}

func TestManualNodesAndEdges(t *testing.T) {
	e := setup(t)
	if status := e.do("POST", "/api/v1/topology/nodes", "viewer", map[string]any{"kind": "host", "name": "x"}, nil); status != http.StatusForbidden {
		t.Fatalf("viewer create: %d", status)
	}
	var a, b struct {
		ID     int64 `json:"id"`
		Manual bool  `json:"manual"`
	}
	if status := e.do("POST", "/api/v1/topology/nodes", "operator", map[string]any{"kind": "external", "name": "支付网关"}, &a); status != http.StatusCreated || !a.Manual {
		t.Fatalf("create node: %d %+v", status, a)
	}
	e.do("POST", "/api/v1/topology/nodes", "operator", map[string]any{"kind": "service", "name": "checkout"}, &b)
	if status := e.do("POST", "/api/v1/topology/nodes", "operator", map[string]any{"kind": "robot", "name": "x"}, nil); status != http.StatusBadRequest {
		t.Fatalf("bad kind: %d", status)
	}
	var created struct {
		IDs []int64 `json:"ids"`
	}
	if status := e.do("POST", "/api/v1/topology/edges", "operator", map[string]any{"from": b.ID, "to": a.ID, "relation": "depends_on"}, &created); status != http.StatusCreated {
		t.Fatalf("create edge: %d", status)
	}
	if status := e.do("POST", "/api/v1/topology/edges", "operator", map[string]any{"from": b.ID, "to": a.ID, "relation": "depends_on"}, nil); status != http.StatusConflict {
		t.Fatalf("duplicate edge: %d", status)
	}
	if status := e.do("DELETE", "/api/v1/topology/edges/"+strconv.FormatInt(created.IDs[0], 10), "operator", nil, nil); status != http.StatusNoContent {
		t.Fatalf("delete edge: %d", status)
	}
	if status := e.do("DELETE", "/api/v1/topology/nodes/"+strconv.FormatInt(a.ID, 10), "operator", nil, nil); status != http.StatusNoContent {
		t.Fatalf("delete node: %d", status)
	}
	for _, action := range []string{"topology.node.create", "topology.edge.create", "topology.edge.delete", "topology.node.delete"} {
		if e.count(`SELECT count(*) FROM audit_log WHERE action = $1 AND actor = $2`, action, operatorName) == 0 {
			t.Errorf("no audit row for %s", action)
		}
	}
}

func TestSNMPProfileKeepsCredentialsSecret(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{{ID: 7, Name: "edge-7", Status: "online"}}
	const community = "very-secret-community"
	var created map[string]any
	status := e.do("POST", "/api/v1/topology/snmp-profiles", "admin", map[string]any{
		"name": "机房", "edge_device_id": 7, "targets": []string{"10.0.0.0/24", "10.1.1.1:1161"}, "version": "2c", "community": community, "enabled": true,
	}, &created)
	if status != http.StatusCreated || created["has_secret"] != true || created["edge_device_name"] != "edge-7" {
		t.Fatalf("create: %d %v", status, created)
	}
	id := int64(created["id"].(float64))
	path := "/api/v1/topology/snmp-profiles/" + strconv.FormatInt(id, 10)
	// An update without the community keeps it.
	if status := e.do("PUT", path, "admin", map[string]any{"name": "机房", "edge_device_id": 7, "targets": []string{"10.0.0.1"}, "version": "2c", "enabled": true}, nil); status != http.StatusOK {
		t.Fatalf("update: %d", status)
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	raw := &bytes.Buffer{}
	e.do("GET", "/api/v1/topology/snmp-profiles", "admin", nil, &list)
	_ = json.NewEncoder(raw).Encode(list)
	if strings.Contains(raw.String(), community) || len(list.Items) != 1 {
		t.Fatalf("list leaks the credential or is wrong: %s", raw)
	}
	var sealed []byte
	if err := e.pool.QueryRow(context.Background(), `SELECT secret FROM topology_snmp_profiles WHERE id = $1`, id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(community)) {
		t.Fatal("secret stored in plain text")
	}
	profiles, _ := e.mod.store.profiles(context.Background(), id)
	if cred, err := e.mod.credential(profiles[0]); err != nil || cred.Community != community {
		t.Fatalf("stored credential: %v %q", err, cred.Community)
	}
	for _, target := range []string{"10.0.0.0/16", "127.0.0.1", "169.254.169.254", "8.8.8.8"} {
		if status := e.do("POST", "/api/v1/topology/snmp-profiles", "admin", map[string]any{
			"name": "拒绝", "edge_device_id": 7, "targets": []string{target}, "version": "2c", "community": "x",
		}, nil); status != http.StatusBadRequest {
			t.Fatalf("target %s: %d, want it refused", target, status)
		}
	}
	if status := e.do("DELETE", path, "admin", nil, nil); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if got := e.count(`SELECT count(*) FROM audit_log WHERE action LIKE 'topology.snmp_profile.%' AND target NOT LIKE '%' || $1 || '%'`, community); got != 3 {
		t.Fatalf("audit rows %d, want 3 without the credential", got)
	}
}

// TestDiscoveryRound: a failing source records why, the others run anyway, and a second
// request while a round runs is refused.
func TestDiscoveryRound(t *testing.T) {
	e := setup(t)
	e.telemetry.err = errBoom
	e.devices.list = []devices.Device{
		{ID: 1, Name: "old-edge", Status: "online"},
		{ID: 2, Name: "gone", Status: "online"},
		{ID: 3, Name: "off", Status: "offline"},
	}
	e.devices.call = func(_ context.Context, id int64, method string, _ any) (json.RawMessage, error) {
		if id == 1 {
			return nil, fmt.Errorf("%w: %s", devices.ErrEdgeOutdated, method)
		}
		return nil, devices.ErrNotConnected
	}
	e.mod.running = true
	if status := e.do("POST", "/api/v1/topology/discovery/run", "operator", nil, nil); status != http.StatusConflict {
		t.Fatalf("while running: %d", status)
	}
	e.mod.running = false
	if status := e.do("POST", "/api/v1/topology/discovery/run", "operator", nil, nil); status != http.StatusAccepted {
		t.Fatalf("run: %d", status)
	}
	e.waitIdle()

	var body struct {
		Sources []struct {
			Source string `json:"source"`
			Runs   []run  `json:"runs"`
		} `json:"sources"`
	}
	e.do("GET", "/api/v1/topology/discovery", "viewer", nil, &body)
	runs := map[string]run{}
	for _, s := range body.Sources {
		for _, r := range s.Runs {
			runs[s.Source+"/"+r.Scope] = r
		}
	}
	want := map[string]struct {
		ok   bool
		code string
	}{
		"traces/":  {false, "upstream_unreachable"},
		"metrics/": {false, "upstream_unreachable"},
		"devices/": {true, ""},
		"edge/1":   {false, "edge_outdated"},
		"edge/2":   {false, "device_offline"},
	}
	if len(runs) != len(want) {
		t.Fatalf("runs %+v", runs)
	}
	for key, w := range want {
		if r := runs[key]; r.OK != w.ok || (r.Error == nil) != w.ok || (r.Error != nil && r.Error.Code != w.code) || r.FinishedAt == nil {
			t.Errorf("%s: %+v %+v, want ok=%v %q", key, r, r.Error, w.ok, w.code)
		}
	}
	if got := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'host'`); got != 3 {
		t.Errorf("hosts from the devices source: %d, want 3", got)
	}
	for _, id := range e.devices.calls {
		if id == 3 {
			t.Error("an offline Edge was asked")
		}
	}
}

// TestSNMPRun walks devices through a fake Edge: probing is not repeated every round, a device
// that stops answering the probe is marked, and an Edge that is merely busy is not a device failure.
func TestSNMPRun(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{{ID: 7, Name: "edge-7", Status: "online"}}
	e.do("POST", "/api/v1/topology/snmp-profiles", "admin", map[string]any{
		"name": "机房", "edge_device_id": 7, "targets": []string{"10.0.0.0/30"}, "version": "2c", "community": "public",
	}, nil)
	services := 6
	answering := []string{"10.0.0.1:161", "10.0.0.2:161"}
	var probes, walks atomic.Int32
	busy := ""
	e.devices.call = func(_ context.Context, _ int64, method string, params any) (json.RawMessage, error) {
		switch method {
		case edgeproto.MethodSNMPProbe:
			probes.Add(1)
			var result edgeproto.SNMPProbeResult
			for _, a := range answering {
				result.Responders = append(result.Responders, edgeproto.SNMPResponder{Address: a})
			}
			result.Probed = 4
			return json.Marshal(result)
		case edgeproto.MethodSNMPWalk:
			walks.Add(1)
			address := params.(edgeproto.SNMPWalkParams).Address
			if address == busy {
				return nil, &devices.EdgeError{Message: "busy", Code: edgeproto.CodeBusy}
			}
			name := "sw-" + address[7:8]
			return json.Marshal(edgeproto.SNMPDevice{Address: address, SysName: name, SysDescr: "Cisco IOS Software", SysServices: &services,
				Interfaces: []edgeproto.SNMPInterface{{Index: 1, Name: "Gi0/1", MAC: "00:11:22:33:44:0" + address[7:8]}}})
		}
		return nil, errors.New("unexpected " + method)
	}
	polled := func(ok string) int {
		return e.count(`SELECT count(*) FROM topology_nodes n, jsonb_each(n.attrs->'snmp') p WHERE p.value->>'ok' = $1`, ok)
	}
	ctx := context.Background()

	e.mod.round(ctx, false, true, false)
	if polled("true") != 2 || probes.Load() != 1 {
		t.Fatalf("first round: %d polled ok, %d probes", polled("true"), probes.Load())
	}
	e.mod.round(ctx, false, true, false)
	if probes.Load() != 1 || walks.Load() != 4 {
		t.Fatalf("second round: %d probes, %d walks; want the known responders walked without probing", probes.Load(), walks.Load())
	}

	answering = answering[:1]
	e.mod.round(ctx, false, true, true)
	if probes.Load() != 2 || polled("false") != 1 {
		t.Fatalf("forced round: %d probes, %d polled failing", probes.Load(), polled("false"))
	}
	var body graphBody
	e.do("GET", "/api/v1/topology/graph?kinds=network_device", "viewer", nil, &body)
	statuses := map[string]string{}
	for _, n := range body.Nodes {
		statuses[n.Name] = n.Status
	}
	if statuses["sw-1"] != "ok" || statuses["sw-2"] != "offline" {
		t.Fatalf("statuses %v", statuses)
	}

	busy = "10.0.0.1:161"
	e.mod.round(ctx, false, true, false)
	if polled("false") != 1 || e.count(`SELECT count(*) FROM topology_runs WHERE notes::text LIKE '%walk_skipped%'`) != 1 {
		t.Fatalf("a busy Edge: %d polled failing, want sw-1 untouched and one walk_skipped note", polled("false"))
	}
}
