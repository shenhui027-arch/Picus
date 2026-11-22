package topology

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

func TestAgentView(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	viewer := auth.User{Username: "v", Role: "viewer"}
	svc := func(ref, namespace, name string) discover.Node {
		return discover.Node{Ref: ref, Kind: discover.KindService, Key: discover.ServiceKey(namespace, "", name), Name: name}
	}
	// web -> api -> db, plus two services that share a name.
	e.apply(obs(discover.SourceTraces, []discover.Node{svc("w", "", "web"), svc("a", "", "api"), svc("d", "", "db"), svc("x", "one", "dup"), svc("y", "two", "dup")},
		edge("w", "a", discover.Calls), edge("a", "d", discover.Calls)))
	e.telemetry.services = []telemetry.ServiceState{{Name: "api", Status: "down", ErrorRate: ptr(0.3)}}

	var overview struct {
		TotalNodes int            `json:"total_nodes"`
		Kinds      map[string]int `json:"kinds"`
		Abnormal   []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Reason string `json:"reason_code"`
		} `json:"abnormal"`
	}
	decode(t, must(e.mod.Query(ctx, viewer, agent.TopologyQuery{})), &overview)
	if overview.TotalNodes != 5 || overview.Kinds["service"] != 5 ||
		len(overview.Abnormal) != 1 || overview.Abnormal[0].Name != "api" || overview.Abnormal[0].Reason != "error_rate" {
		t.Fatalf("overview: %+v", overview)
	}

	// By name (any case) and by id reach the same node.
	type sub struct {
		Node  struct{ ID int64 } `json:"node"`
		Nodes []struct{ Name string }
		Edges []struct{ From, To, Relation string }
	}
	var byName, byID sub
	decode(t, must(e.mod.Query(ctx, viewer, agent.TopologyQuery{Node: "API", Direction: "both", Hops: 1})), &byName)
	decode(t, must(e.mod.Query(ctx, viewer, agent.TopologyQuery{Node: strconv.FormatInt(byName.Node.ID, 10), Direction: "both", Hops: 1})), &byID)
	if len(byName.Nodes) != 3 || len(byName.Edges) != 2 || len(byID.Nodes) != 3 || byID.Node.ID != byName.Node.ID {
		t.Fatalf("subgraph: %+v / %+v", byName, byID)
	}
	var depthOne sub
	decode(t, must(e.mod.Query(ctx, viewer, agent.TopologyQuery{Node: "web", Direction: "both", Hops: 1})), &depthOne)
	if len(depthOne.Nodes) != 2 {
		t.Fatalf("web at depth 1: %+v", depthOne)
	}

	// Impact lists the nearest first: db going down hits api, then web.
	var impact struct {
		Counts map[string]int `json:"counts"`
		Items  []struct {
			Name      string   `json:"name"`
			Hops      int      `json:"hops"`
			Via       string   `json:"via"`
			PathNames []string `json:"path_names"`
		} `json:"items"`
	}
	decode(t, must(e.mod.Impact(ctx, viewer, "db")), &impact)
	if len(impact.Items) != 2 || impact.Items[0].Name != "api" || impact.Items[1].Name != "web" || impact.Items[1].Hops != 2 ||
		impact.Items[1].Via != "calls" || strings.Join(impact.Items[1].PathNames, ">") != "db>api>web" || impact.Counts["service"] != 2 {
		t.Fatalf("impact: %+v", impact)
	}

	// Errors the model reads: a shared name lists the candidates, an unknown one says so, and a
	// caller below viewer is refused.
	var userErr *agent.UserError
	var ambiguous *AmbiguousNodeError
	_, err := e.mod.Impact(ctx, viewer, "dup")
	if !errors.As(err, &userErr) || !errors.As(err, &ambiguous) || len(ambiguous.Candidates) != 2 {
		t.Fatalf("ambiguous: %v", err)
	}
	if _, err := e.mod.Query(ctx, viewer, agent.TopologyQuery{Node: "nope", Direction: "both", Hops: 1}); !errors.As(err, &userErr) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := e.mod.Query(ctx, auth.User{}, agent.TopologyQuery{}); !errors.As(err, &userErr) {
		t.Fatalf("no role: %v", err)
	}
}

func TestAgentQueryDisambiguatesContainerAndServiceOnOneHost(t *testing.T) {
	e := setup(t)
	viewer := auth.User{Username: "v", Role: "viewer"}
	res := e.apply(obs(discover.SourceEdge, []discover.Node{
		managed("host", 7, "host-a"),
		{Ref: "container", Kind: discover.KindContainer, Owner: "host", Key: strings.Repeat("c", 64), Name: "worker"},
		{Ref: "service", Kind: discover.KindService, Key: discover.ServiceKey("", "", "worker"), Name: "worker"},
	}, edge("service", "container", discover.RunsOn)))
	q := agent.TopologyQuery{Node: "worker@host-a", Direction: "both", Hops: 1}
	var ambiguous *AmbiguousNodeError
	if _, err := e.mod.Query(t.Context(), viewer, q); !errors.As(err, &ambiguous) || ambiguous.Total != 2 {
		t.Fatalf("want two same-host candidates, got %v", err)
	}
	for _, c := range ambiguous.Candidates {
		want := res.ids[c.Kind]
		if c.Host != "host-a" || want == 0 || c.ID != want {
			t.Fatalf("candidate = %+v", c)
		}
		for _, query := range []agent.TopologyQuery{
			{Node: q.Node, NodeKind: c.Kind, Direction: q.Direction, Hops: q.Hops},
			{Node: strconv.FormatInt(c.ID, 10), Direction: q.Direction, Hops: q.Hops},
		} {
			var got struct {
				Node struct {
					ID   int64
					Kind string
				} `json:"node"`
			}
			decode(t, must(e.mod.Query(t.Context(), viewer, query)), &got)
			if got.Node.ID != want || got.Node.Kind != c.Kind {
				t.Errorf("query %+v matched %+v, want %+v", query, got.Node, c)
			}
		}
	}
}

func TestAgentQueryEdgeFields(t *testing.T) {
	f := newFixture()
	f.node(1, "service", "web", 0)
	f.node(2, "service", "api", 0)
	f.node(3, "service", "db", 0)
	f.edge(10, 1, 2, relationDependsOn, nil, 0)
	f.snap.edges[0].Source = string(discover.SourceManual)
	f.edge(11, 1, 2, relationCalls, nil, 0)
	f.edge(12, 1, 3, relationCalls, nil, 0)
	g := build(f.snap, staleAfter, true, true)
	lastTraffic := testNow.Add(-time.Hour)
	g.edges[0].presence.State = presenceOnline
	g.edges[1].presence.State, g.edges[1].LastTraffic = presenceOnline, &lastTraffic
	g.edges[2].presence.State, g.edges[2].LastTraffic = presencePending, &lastTraffic

	for _, detail := range []bool{false, true} {
		var result queryResult
		q := agent.TopologyQuery{Direction: "both", Hops: 1, Detail: detail}
		roundTrip(t, g.agentQuery(1, q, agentLimits{nodes: 3, edges: 3}, nil), &result)
		if len(result.Edges) != 2 || len(result.PendingEdges) != 1 {
			t.Fatalf("detail=%t: edges=%v, pending_edges=%v", detail, result.Edges, result.PendingEdges)
		}
		manual, online := result.Edges[0], result.Edges[1]
		if manual["manual"] != true {
			t.Errorf("detail=%t: manual edge missing manual=true: %v", detail, manual)
		}
		if _, ok := online["manual"]; ok {
			t.Errorf("detail=%t: automatic edge has manual field: %v", detail, online)
		}
		if _, ok := online["last_traffic_at"]; ok {
			t.Errorf("detail=%t: online edge has last_traffic_at: %v", detail, online)
		}
		if got := result.PendingEdges[0]["last_traffic_at"]; got != lastTraffic.Format(time.RFC3339Nano) {
			t.Errorf("detail=%t: pending edge last_traffic_at = %v, want %v", detail, got, lastTraffic)
		}
	}
}

func TestAgentQueryDormantEdges(t *testing.T) {
	f := stateFixture()
	const idle = 8 * 24 * time.Hour
	f.snap.edges = append(f.snap.edges, edgeRow{ID: 9, From: 1, To: 2, Relation: relationCalls, Source: string(discover.SourceManual)})
	f.call(10, 1, 2, idle)
	f.call(11, 2, 1, idle)
	g := judgeEdges(f)
	q := agent.TopologyQuery{Direction: "downstream", Hops: 1}
	limits := agentLimits{nodes: 2, edges: 2}

	var forward queryResult
	roundTrip(t, g.agentQuery(1, q, limits, nil), &forward)
	if len(forward.Nodes) != 2 || forward.Nodes[1].Name != "b" {
		t.Fatalf("downstream of a: nodes = %v, want a and b", forward.names())
	}
	if len(forward.Edges) != 1 || len(forward.PendingEdges) != 0 {
		t.Fatalf("downstream of a: edges = %v, pending_edges = %v, want only the declared edge", forward.Edges, forward.PendingEdges)
	}
	edge := forward.Edges[0]
	if edge["from"] != "a" || edge["to"] != "b" || edge["manual"] != true || edge["state"] != "dormant" ||
		edge["last_traffic_at"] != testNow.Add(-idle).Format(time.RFC3339Nano) {
		t.Errorf("downstream of a: edge = %v, want the dormant declared edge with its last traffic time", edge)
	}

	var reverse queryResult
	roundTrip(t, g.agentQuery(2, q, limits, nil), &reverse)
	if len(reverse.Nodes) != 1 || reverse.Nodes[0].Name != "b" {
		t.Errorf("downstream of b: nodes = %v, want only b", reverse.names())
	}
}

func ptr(v float64) *float64 { return &v }

func must(raw json.RawMessage, err error) json.RawMessage {
	if err != nil {
		panic(err)
	}
	return raw
}

func decode(t *testing.T, raw json.RawMessage, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}
