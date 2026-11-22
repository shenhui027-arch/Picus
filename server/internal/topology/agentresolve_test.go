package topology

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
)

// Three hosts each run a middleware of the same name: on h1 and h2 it is owned by the host, on h3
// by a container that folds into the host. Two services of one name run_on different hosts.
func sameNameOnHosts() *graph {
	f := newFixture()
	f.node(1, "host", "h1", 0)
	f.node(2, "host", "h2", 0)
	f.node(3, "host", "h3", 0)
	f.node(4, "container", "redis-ct", 3)
	f.node(11, "middleware", "redis@redis:6379", 1)
	f.node(12, "middleware", "redis@redis:6379", 2)
	f.node(13, "middleware", "redis@redis:6379", 4)
	f.node(21, "middleware", "mysql", 1)
	f.node(31, "service", "api", 0)
	f.node(32, "service", "api", 0)
	f.edge(41, 31, 1, "runs_on", nil, 0)
	f.edge(42, 32, 2, "runs_on", nil, 0)
	return build(f.snap, staleAfter, true, false)
}

func TestResolveNodeListsSameNameCandidatesWithHosts(t *testing.T) {
	g := sameNameOnHosts()
	_, err := g.resolveNode("redis@redis:6379", "")
	var ambiguous *AmbiguousNodeError
	if !errors.As(err, &ambiguous) {
		t.Fatalf("want an ambiguous-node error, got %v", err)
	}
	var userErr *agent.UserError
	if !errors.As(err, &userErr) {
		t.Fatalf("an ambiguous name must reach the model as a user error: %v", err)
	}
	hosts := map[int64]string{}
	for _, c := range ambiguous.Candidates {
		hosts[c.ID] = c.Host
	}
	if ambiguous.Total != 3 || len(hosts) != 3 || hosts[11] != "h1" || hosts[12] != "h2" || hosts[13] != "h3" {
		t.Fatalf("candidates: %+v", ambiguous)
	}
	for _, want := range []string{"ID 11", "ID 12", "ID 13", "h1", "h2", "h3", "@"} {
		if !strings.Contains(userErr.Message, want) {
			t.Errorf("message %q lacks %q", userErr.Message, want)
		}
	}
}

func TestResolveNodeByNameAtHost(t *testing.T) {
	g := sameNameOnHosts()
	for node, want := range map[string]int64{
		"redis@redis:6379@h2": 12,
		"redis@redis:6379@H3": 13, // through the folded container, any case
		"api@h2":              32, // no owner: the host it runs_on
		"mysql":               21, // a unique name resolves as before
		"21":                  21,
	} {
		if id, err := g.resolveNode(node, ""); err != nil || id != want {
			t.Errorf("resolve %q = %d, %v; want %d", node, id, err, want)
		}
	}
	var missing *NodeNotFoundError
	for _, node := range []string{"redis@redis:6379@h9", "mysql@h2", "nope"} {
		if _, err := g.resolveNode(node, ""); !errors.As(err, &missing) || missing.Name != node {
			t.Errorf("resolve %q: %v, want not found", node, err)
		}
	}
}

// A name@host query tells a node confirmed on the host, nodes of that name whose host is unknown or
// conflicting, and no such node at all (#349): only the last is not found.
func TestResolveNodeAtHostWithUnknownOwnership(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "host-a", 0)
	f.node(2, "host", "host-b", 0)
	f.node(3, "host", "host-c", 0)
	f.node(11, "middleware", "cache", 1) // confirmed on host-a
	f.node(12, "middleware", "cache", 0) // host never collected
	f.node(13, "service", "cache", 0)    // runs_on two hosts: conflicting
	f.node(21, "middleware", "db", 1)    // confirmed on host-a only
	f.edge(41, 13, 2, "runs_on", nil, 0)
	f.edge(42, 13, 3, "runs_on", nil, 0)
	g := build(f.snap, staleAfter, true, false)

	if id, err := g.resolveNode("cache@host-a", ""); err != nil || id != 11 {
		t.Errorf("confirmed on the host: %d, %v; want 11", id, err)
	}

	_, err := g.resolveNode("cache@host-b", "")
	var unknown *NodeHostUnknownError
	var missing *NodeNotFoundError
	if errors.As(err, &missing) || !errors.As(err, &unknown) {
		t.Fatalf("unknown ownership: %v, want host unknown and not not-found", err)
	}
	var ids []int64
	for _, c := range unknown.Candidates {
		ids = append(ids, c.ID)
	}
	if unknown.Total != 2 || !slices.Contains(ids, 12) || !slices.Contains(ids, 13) || slices.Contains(ids, 11) {
		t.Errorf("candidates: %+v", unknown)
	}
	var userErr *agent.UserError
	if !errors.As(err, &userErr) || !strings.Contains(userErr.Message, "ID 12") || !strings.Contains(userErr.Message, "ID 13") {
		t.Errorf("message: %v", err)
	}

	for _, node := range []string{"nope@host-a", "db@host-b"} {
		if _, err := g.resolveNode(node, ""); !errors.As(err, &missing) || missing.Name != node {
			t.Errorf("resolve %q: %v, want not found", node, err)
		}
	}
}

func TestResolveNodeCapsCandidates(t *testing.T) {
	f := newFixture()
	for i := int64(1); i <= 12; i++ {
		f.node(i, "host", fmt.Sprintf("h%02d", i), 0)
		f.node(100+i, "middleware", "kafka", i)
	}
	_, err := build(f.snap, staleAfter, true, false).resolveNode("kafka", "")
	var ambiguous *AmbiguousNodeError
	if !errors.As(err, &ambiguous) || ambiguous.Total != 12 || len(ambiguous.Candidates) != agentMaxAmbiguous {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(ambiguous.Error(), "12") {
		t.Errorf("message %q does not say how many matched", ambiguous.Error())
	}
}
