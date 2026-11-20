package topology

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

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
	_, err := e.mod.Impact(ctx, viewer, "dup")
	if !errors.As(err, &userErr) || !strings.Contains(userErr.Message, "ID") || strings.Count(userErr.Message, "service（ID") != 2 {
		t.Fatalf("ambiguous: %v", err)
	}
	if _, err := e.mod.Query(ctx, viewer, agent.TopologyQuery{Node: "nope", Direction: "both", Hops: 1}); !errors.As(err, &userErr) {
		t.Fatalf("unknown: %v", err)
	}
	if _, err := e.mod.Query(ctx, auth.User{}, agent.TopologyQuery{}); !errors.As(err, &userErr) {
		t.Fatalf("no role: %v", err)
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
