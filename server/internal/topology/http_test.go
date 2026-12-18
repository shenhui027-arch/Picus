package topology

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/telemetry"
	"picus/internal/topology/catalog"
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

func TestCatalogViewer(t *testing.T) {
	e := setup(t)
	var body struct {
		Families []catalogFamilyView `json:"families"`
	}
	if status := e.do("GET", "/api/v1/topology/catalog", "viewer", nil, &body); status != http.StatusOK {
		t.Fatalf("catalog: %d", status)
	}
	found := false
	for i, f := range body.Families {
		if i > 0 && body.Families[i-1].Family >= f.Family {
			t.Errorf("catalog is not sorted at %s", f.Family)
		}
		if f.Kind == "infra_daemon" {
			t.Errorf("catalog exposed infrastructure family %s", f.Family)
		}
		if f.Metrics == nil || f.Skills == nil {
			t.Errorf("%s: metrics and skills must be arrays", f.Family)
		}
		if f.Family != "starrocks" {
			continue
		}
		found = true
		if f.Display != "StarRocks" || f.Kind != "middleware" || f.Icon != "database" ||
			f.Subtype != "starrocks" || f.Aliases == nil || len(f.Ports) != 2 || f.Ports[0].Port != 9030 {
			t.Errorf("StarRocks family = %+v", f)
		}
		roles := make([]string, 0, len(f.Roles))
		for _, role := range f.Roles {
			roles = append(roles, role.Subtype)
			if role.Display != role.Role || len(role.Ports) == 0 {
				t.Errorf("StarRocks role = %+v", role)
			}
		}
		if !slices.Equal(roles, []string{"starrocks_fe", "starrocks_be", "starrocks_cn"}) {
			t.Errorf("StarRocks roles = %v", roles)
		}
		if !slices.ContainsFunc(f.Metrics, func(metric catalog.Metric) bool {
			return metric.ID == "disk_usage" && slices.Equal(metric.Roles, []string{"BE"}) && strings.Contains(metric.Query, "$sel")
		}) || !slices.Equal(f.Skills, []string{"starrocks-troubleshooting"}) {
			t.Errorf("StarRocks metrics = %+v, skills = %v", f.Metrics, f.Skills)
		}
	}
	if !found {
		t.Fatal("StarRocks is missing")
	}
}

func TestMiddlewareNodeMetricLabels(t *testing.T) {
	e := setup(t)
	e.apply(discover.FromHost(discover.ManagedHost{DeviceID: 1, Name: "metrics-host",
		Interfaces: []edgeproto.Interface{{Name: "eth0", Addrs: []string{"10.0.0.1/24"}, Up: true}}},
		edgeproto.HostObservation{Listeners: []edgeproto.Listener{
			{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, PID: 10, Process: "mysqld"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 9104, PID: 11, Process: "mysqld_exporter"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 9090, PID: 12, Process: "prometheus"},
		}}, nil))
	var id int64
	if err := e.pool.QueryRow(context.Background(), `SELECT id FROM topology_nodes WHERE kind = 'middleware' AND name = $1`,
		"mysql@metrics-host:3306").Scan(&id); err != nil {
		t.Fatal(err)
	}
	endpoint := fmt.Sprintf("/api/v1/topology/nodes/%d", id)
	check := func(want string, wantAmbiguous bool) {
		t.Helper()
		var body struct {
			Links struct {
				MetricLabels          map[string]string `json:"metric_labels"`
				MetricLabelsAmbiguous bool              `json:"metric_labels_ambiguous"`
			} `json:"links"`
		}
		if status := e.do(http.MethodGet, endpoint, "viewer", nil, &body); status != http.StatusOK {
			t.Fatalf("node detail: %d", status)
		}
		if body.Links.MetricLabelsAmbiguous != wantAmbiguous {
			t.Errorf("metric_labels_ambiguous = %t, want %t", body.Links.MetricLabelsAmbiguous, wantAmbiguous)
		}
		got := body.Links.MetricLabels
		if want == "" {
			if got != nil {
				t.Errorf("metric labels = %v, want absent", got)
			}
		} else if len(got) != 2 || got["job"] != "mysql" || got["instance"] != want {
			t.Errorf("metric labels = %v, want job=mysql, instance=%s", got, want)
		}
	}
	check("", false)
	e.mod.prometheusAddr = "10.0.0.1:9090"
	e.telemetry.targets = []telemetry.ScrapeTarget{
		{Job: "mysql", Instance: "db-label", ScrapeURL: "http://10.0.0.1:9104/metrics"},
		{Job: "mysql", Instance: "other-label", ScrapeURL: "http://10.0.0.1:9104/metrics"},
	}
	e.mod.runMetrics(context.Background())
	check("", true)
	e.telemetry.targets = e.telemetry.targets[:1]
	e.mod.runMetrics(context.Background())
	check("db-label", false)
	e.telemetry.targets = append(e.telemetry.targets, telemetry.ScrapeTarget{
		Job: "mysql", Instance: "db-label", ScrapeURL: "http://10.0.0.1:3306/metrics",
	})
	e.mod.runMetrics(context.Background())
	check("", true)
	e.telemetry.targets[1].Instance = "other-label"
	e.mod.runMetrics(context.Background())
	check("", true)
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
	if len(body.Nodes) != 1 || body.Nodes[0].Name != "db-host" || !slices.Equal(body.Incident.Matched, []int64{body.Nodes[0].ID}) || body.Incident.Reason != "" {
		t.Fatalf("incident 5: %+v", body)
	}
	body = graphBody{}
	e.do("GET", "/api/v1/topology/graph?incident=6", "viewer", nil, &body)
	if len(body.Nodes) != 0 || len(body.Incident.Matched) != 0 || body.Incident.Reason != "no_match" {
		t.Fatalf("incident 6: %+v", body)
	}
	body = graphBody{}
	e.do("GET", "/api/v1/topology/graph?incident=7", "viewer", nil, &body)
	if len(body.Nodes) != 0 || len(body.Incident.Matched) != 0 || body.Incident.Reason != "not_found" {
		t.Fatalf("unknown incident: %+v", body)
	}
}

func TestImpactHandlerLimits(t *testing.T) {
	e := setup(t)
	const total = 105
	name := func(i int) string { return fmt.Sprintf("svc-%03d", i) }
	var nodes []discover.Node
	var edges []discover.Edge
	for i := total; i >= 0; i-- {
		n := name(i)
		nodes = append(nodes, discover.Node{Ref: n, Kind: discover.KindService, Key: discover.ServiceKey("", "", n), Name: n})
		if i > 0 {
			edges = append(edges, edge(n, name(0), discover.Calls))
		}
	}
	e.apply(obs(discover.SourceTraces, nodes, edges...))
	id := e.keyNode(discover.ServiceKey("", "", name(0)))
	endpoint := fmt.Sprintf("/api/v1/topology/nodes/%d/impact", id)
	var nearestEdges []string
	for i := 1; i <= 5; i++ {
		caller := e.keyNode(discover.ServiceKey("", "", name(i)))
		var edgeID int64
		if err := e.pool.QueryRow(context.Background(), `SELECT id FROM topology_edges WHERE from_id = $1 AND to_id = $2`, caller, id).Scan(&edgeID); err != nil {
			t.Fatal(err)
		}
		nearestEdges = append(nearestEdges, fmt.Sprintf("e%d", edgeID))
	}
	for _, tc := range []struct {
		query string
		limit int
	}{{"", 100}, {"?limit=5", 5}, {"?limit=100", 100}} {
		var result struct {
			NodeID int64 `json:"node_id"`
			Items  []struct {
				Node peerView `json:"node"`
				Hops int      `json:"hops"`
				Path []int64  `json:"path"`
				Via  string   `json:"via"`
			} `json:"items"`
			Counts  map[string]int `json:"counts"`
			Omitted map[string]int `json:"omitted"`
			EdgeIDs []string       `json:"edge_ids"`
			Limit   int            `json:"limit"`
		}
		status := e.do("GET", endpoint+tc.query, "viewer", nil, &result)
		kept := min(tc.limit, total)
		if status != http.StatusOK || result.NodeID != id || result.Limit != tc.limit ||
			len(result.Items) != kept || len(result.EdgeIDs) != kept ||
			result.Counts["total"] != total || result.Counts["service"] != total {
			t.Fatalf("%q: status %d, impact %+v", tc.query, status, result)
		}
		if omitted := total - kept; result.Omitted["service"] != omitted || (omitted == 0 && result.Omitted != nil) {
			t.Errorf("%q: omitted %v, want %d services", tc.query, result.Omitted, omitted)
		}
		for i, item := range result.Items {
			if item.Node.Name != name(i+1) || item.Hops != 1 || item.Via != relationCalls || !slices.Equal(item.Path, []int64{id, item.Node.ID}) {
				t.Errorf("%q: item %d = %+v", tc.query, i, item)
			}
		}
		if tc.limit == 5 && !slices.Equal(result.EdgeIDs, nearestEdges) {
			t.Errorf("edge_ids = %v, want %v", result.EdgeIDs, nearestEdges)
		}
	}
	for _, query := range []string{"?limit=0", "?limit=1000", "?limit=abc", "?limit="} {
		if status := e.do("GET", endpoint+query, "viewer", nil, nil); status != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", query, status)
		}
	}
}

func TestImpactEntrypointsUseTheSameView(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{{ID: 7, Name: "host", Status: "online", Health: "ok"}}
	res := e.apply(obs(discover.SourceEdge, []discover.Node{
		managed("host", 7, "host"),
		{Ref: "interface", Kind: discover.KindInterface, Owner: "host", Key: "eth0", Name: "eth0"},
		{Ref: "container", Kind: discover.KindContainer, Owner: "host", Key: strings.Repeat("c", 64), Name: "container", Attrs: map[string]any{discover.AttrContainerState: "running"}},
		{Ref: "batch", Kind: discover.KindContainer, Owner: "host", Key: strings.Repeat("b", 64), Name: "batch-worker", Attrs: map[string]any{discover.AttrContainerState: "running"}},
		{Ref: "api", Kind: discover.KindService, Key: discover.ServiceKey("", "", "api"), Name: "api"},
		{Ref: "db", Kind: discover.KindService, Key: discover.ServiceKey("", "", "db"), Name: "db"},
		{Ref: "tcp", Kind: discover.KindService, Key: discover.ServiceKey("", "", "tcp"), Name: "tcp"},
	}, edge("interface", "host", discover.BelongsTo), edge("container", "host", discover.BelongsTo),
		edge("batch", "host", discover.BelongsTo), edge("api", "container", discover.RunsOn),
		edge("container", "tcp", discover.TalksTo), edge("container", "db", discover.DependsOn), edge("batch", "db", discover.DependsOn)))
	// Container-backed services require a successful collection for the owning host.
	e.run("edge", "7", "host", 0, true)
	var view struct {
		Edges []edgeView `json:"edges"`
	}
	if status := e.do("GET", "/api/v1/topology/graph", "viewer", nil, &view); status != http.StatusOK {
		t.Fatalf("default graph: %d", status)
	}
	var dependsOn, runsOn string
	for _, e := range view.Edges {
		switch e.Relation {
		case relationDependsOn:
			if len(e.IDs) != 2 {
				t.Fatalf("folded dependency edge = %+v, want two original rows", e)
			}
			dependsOn = e.ID
		case relationRunsOn:
			runsOn = e.ID
		}
	}
	if dependsOn == "" || runsOn == "" {
		t.Fatalf("default graph edges = %+v", view.Edges)
	}
	all := []int64{res.ids["batch"], res.ids["container"], res.ids["api"]}
	ctx, viewer := context.Background(), auth.User{Role: "viewer"}
	for _, tc := range []struct {
		request, start string
		want           []int64
		edges          []string
		containers     int
	}{
		{"db", "db", all, []string{dependsOn, runsOn}, 2},
		{"tcp", "tcp", nil, nil, 0},
		{"host", "host", all, []string{runsOn}, 2},
		{"interface", "host", all, []string{runsOn}, 2},
		{"container", "container", []int64{res.ids["api"]}, []string{runsOn}, 0},
	} {
		start := res.ids[tc.start]
		id := strconv.FormatInt(res.ids[tc.request], 10)
		var body struct {
			NodeID int64 `json:"node_id"`
			Items  []struct {
				Node      peerView `json:"node"`
				Path      []int64  `json:"path"`
				PathNames []string `json:"path_names"`
			} `json:"items"`
			Counts  map[string]int `json:"counts"`
			EdgeIDs []string       `json:"edge_ids"`
			Omitted map[string]int `json:"omitted"`
		}
		if status := e.do("GET", "/api/v1/topology/nodes/"+id+"/impact", "viewer", nil, &body); status != http.StatusOK {
			t.Fatalf("HTTP impact of %s: %d", tc.request, status)
		}
		if body.NodeID != res.ids[tc.request] || body.Counts["container"] != tc.containers || body.Omitted != nil || !slices.Equal(body.EdgeIDs, tc.edges) {
			t.Errorf("HTTP impact of %s: node_id %d, counts %v, omitted %v, edge_ids %v, want %v", tc.request, body.NodeID, body.Counts, body.Omitted, body.EdgeIDs, tc.edges)
		}
		if tc.start == "db" && (len(body.Items) != 3 || !slices.Equal(body.Items[2].Path, []int64{start, res.ids["container"], res.ids["api"]}) ||
			!slices.Equal(body.Items[2].PathNames, []string{"db", "container", "api"})) {
			t.Errorf("HTTP paths from db = %+v", body.Items)
		}
		var httpIDs []int64
		for _, item := range body.Items {
			httpIDs = append(httpIDs, item.Node.ID)
		}
		raw, err := e.mod.Impact(ctx, viewer, id)
		if err != nil {
			t.Fatal(err)
		}
		var impact struct {
			Items []struct {
				ID int64 `json:"id"`
			} `json:"items"`
		}
		roundTrip(t, raw, &impact)
		var agentIDs []int64
		for _, item := range impact.Items {
			agentIDs = append(agentIDs, item.ID)
		}
		raw, err = e.mod.Query(ctx, viewer, agent.TopologyQuery{Node: id, Direction: "upstream", Hops: 3})
		if err != nil {
			t.Fatal(err)
		}
		var query queryResult
		roundTrip(t, raw, &query)
		var queryIDs []int64
		for _, node := range query.Nodes {
			queryIDs = append(queryIDs, node.ID)
		}
		if !slices.Equal(httpIDs, tc.want) || !slices.Equal(agentIDs, tc.want) ||
			!slices.Equal(queryIDs, append([]int64{start}, tc.want...)) {
			t.Errorf("%s: HTTP %v, agent impact %v, upstream %v, want start %d and affected %v", tc.request, httpIDs, agentIDs, queryIDs, start, tc.want)
		}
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
		IDs       []int64 `json:"ids"`
		ManualIDs []int64 `json:"manual_ids"`
	}
	if status := e.do("POST", "/api/v1/topology/edges", "operator", map[string]any{"from": b.ID, "to": a.ID, "relation": "depends_on"}, &created); status != http.StatusCreated {
		t.Fatalf("create edge: %d", status)
	}
	if len(created.IDs) != 1 || !slices.Equal(created.ManualIDs, created.IDs) {
		t.Fatalf("created edge IDs: %+v", created)
	}
	if status := e.do("POST", "/api/v1/topology/edges", "operator", map[string]any{"from": b.ID, "to": a.ID, "relation": "depends_on"}, nil); status != http.StatusConflict {
		t.Fatalf("duplicate edge: %d", status)
	}
	var automaticID int64
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO topology_edges (from_id, to_id, relation, source) VALUES ($1, $2, 'depends_on', 'traces') RETURNING id`,
		b.ID, a.ID).Scan(&automaticID); err != nil {
		t.Fatal(err)
	}
	var detail struct {
		Relations []struct {
			Manual    bool    `json:"manual"`
			EdgeIDs   []int64 `json:"edge_ids"`
			ManualIDs []int64 `json:"manual_ids"`
		} `json:"relations"`
	}
	if status := e.do("GET", fmt.Sprintf("/api/v1/topology/nodes/%d", b.ID), "viewer", nil, &detail); status != http.StatusOK {
		t.Fatalf("node detail: %d", status)
	}
	if len(detail.Relations) != 1 || !detail.Relations[0].Manual ||
		!slices.Contains(detail.Relations[0].EdgeIDs, automaticID) || !slices.Equal(detail.Relations[0].ManualIDs, created.IDs) {
		t.Fatalf("node relations: %+v", detail.Relations)
	}
	if status := e.do("DELETE", fmt.Sprintf("/api/v1/topology/edges/%d", automaticID), "operator", nil, nil); status != http.StatusConflict {
		t.Fatalf("delete automatic edge: %d", status)
	}
	if e.count(`SELECT count(*) FROM topology_edges WHERE id = $1`, automaticID) != 1 {
		t.Fatal("automatic edge was deleted")
	}
	manualPath := fmt.Sprintf("/api/v1/topology/edges/%d", created.IDs[0])
	if status := e.do("DELETE", manualPath, "operator", nil, nil); status != http.StatusNoContent {
		t.Fatalf("delete edge: %d", status)
	}
	if status := e.do("DELETE", manualPath, "operator", nil, nil); status != http.StatusNotFound {
		t.Fatalf("delete missing edge: %d", status)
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
		case edgeproto.MethodSNMPWalkProfile:
			walks.Add(1)
			address := params.(edgeproto.SNMPWalkProfileParams).Address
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
