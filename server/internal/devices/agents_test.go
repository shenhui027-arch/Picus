package devices

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

func hostAgent() agentRow {
	return agentRow{ID: 1, Runtime: edgeproto.EdgeRuntimeHost, Online: true, Facts: edgeproto.HostFacts{
		Hostname: "node", EdgeRuntime: edgeproto.EdgeRuntimeHost,
		Interfaces: []edgeproto.Interface{{Name: "interface"}}, Disks: []edgeproto.Disk{{Mountpoint: "/"}},
		Scope: &actioncatalog.Scope{Actions: true}, Terminal: &edgeproto.TerminalScope{Enabled: true},
		Managed:    []edgeproto.ManagedPath{{Target: "config"}},
		Containers: &edgeproto.ContainerScope{Enabled: true, Runtime: "host"},
		SkillTools: &edgeproto.SkillToolScope{Enabled: true, Scripts: true,
			Connections:     []edgeproto.SkillConnection{{Name: "shared", Address: "host"}},
			LocalComponents: []edgeproto.SkillConnection{{Name: "local", Address: "host"}}},
	}}
}

func k8sAgent() agentRow {
	return agentRow{ID: 2, Runtime: edgeproto.EdgeRuntimeK8s, Online: true, Facts: edgeproto.HostFacts{
		Hostname: "pod", EdgeRuntime: edgeproto.EdgeRuntimeK8s, KubeAPI: "https://example.invalid",
		Scope: &actioncatalog.Scope{}, Terminal: &edgeproto.TerminalScope{},
		Containers: &edgeproto.ContainerScope{Enabled: true, Runtime: "k8s"},
		SkillTools: &edgeproto.SkillToolScope{
			Connections:     []edgeproto.SkillConnection{{Name: "shared", Address: "pod"}, {Name: "cluster", Address: "pod"}},
			LocalComponents: []edgeproto.SkillConnection{{Name: "local", Address: "pod"}, {Name: "cluster-local"}},
		},
	}}
}

func assertOwners(t *testing.T, agents []agentRow, want ...int64) {
	t.Helper()
	got := assignCapabilities(agents)
	all := []Capability{CapabilityHost, CapabilityTerminal, CapabilityAction, CapabilitySkill, CapabilityContainers, CapabilityKube}
	if len(got) != len(all) {
		t.Fatalf("capabilities = %v, want six", got)
	}
	for i, c := range all {
		if got[c] != want[i] {
			t.Errorf("%s owner = %d, want %d", c, got[c], want[i])
		}
	}
}

func TestAssignCapabilitiesBothEdges(t *testing.T) {
	h, k := hostAgent(), k8sAgent()
	assertOwners(t, []agentRow{h, k}, 1, 1, 1, 1, 2, 2)
	assertOwners(t, []agentRow{k, h}, 1, 1, 1, 1, 2, 2)
}

func TestContainerPeerTracksOfflineRuntimeAcrossFallback(t *testing.T) {
	h, k := hostAgent(), k8sAgent()
	for _, pair := range [][2]agentRow{{h, k}, {k, h}} {
		observer, peer := pair[0], pair[1]
		live := map[int64]bool{observer.ID: true}
		if got := containerPeer([]agentRow{observer, peer}, live, observer.ID); got != peer.ID {
			t.Fatalf("observer %d lost runtime %d, got %d", observer.ID, peer.ID, got)
		}
		peer.Facts.Containers.Enabled = false
		if got := containerPeer([]agentRow{observer, peer}, live, observer.ID); got != 0 {
			t.Fatalf("opted-out peer %d was still required", got)
		}
		peer.Facts.Containers.Enabled = true
	}
}

func TestAssignCapabilitiesDaemonSetOnly(t *testing.T) {
	for _, a := range []agentRow{hostAgent(), k8sAgent()} {
		assertOwners(t, []agentRow{a}, a.ID, a.ID, a.ID, a.ID, a.ID, a.ID)
	}
}

func TestAssignCapabilitiesContainersFollowGrant(t *testing.T) {
	h, k := hostAgent(), k8sAgent()
	k.Facts.Containers.Enabled = false
	h.Facts.KubeAPI, k.Facts.KubeAPI = k.Facts.KubeAPI, ""
	assertOwners(t, []agentRow{h, k}, 1, 1, 1, 1, 1, 1)
	h.Facts.Containers.Enabled = false
	assertOwners(t, []agentRow{h, k}, 1, 1, 1, 1, 2, 1)
}

func TestAssignCapabilitiesIgnoresOnline(t *testing.T) {
	h, k := hostAgent(), k8sAgent()
	h.Online = false
	assertOwners(t, []agentRow{h, k}, 1, 1, 1, 1, 2, 2)
	old := h
	old.ID, old.Online = 3, false
	first, last := time.Unix(1, 0), time.Unix(2, 0)
	old.LastSeenAt, h.LastSeenAt = &first, &last
	assertOwners(t, []agentRow{old, h, k}, 1, 1, 1, 1, 2, 2)
	old.LastSeenAt = &last
	assertOwners(t, []agentRow{k, h, old}, 3, 3, 3, 3, 2, 2)
	old.PendingReplacement = true
	assertOwners(t, []agentRow{k, h, old}, 1, 1, 1, 1, 2, 2)
}

func TestCapabilitiesMoveWhenHostEdgeJoinsAndLeaves(t *testing.T) {
	agents := []agentRow{k8sAgent()}
	assertOwners(t, agents, 2, 2, 2, 2, 2, 2)
	agents = append(agents, hostAgent())
	assertOwners(t, agents, 1, 1, 1, 1, 2, 2)
	assertOwners(t, agents[:1], 2, 2, 2, 2, 2, 2)
}

func assertPick(t *testing.T, agents []agentRow, live map[int64]bool, method string, params any, want int64) {
	t.Helper()
	got, err := pickAgent(agents, live, method, hintOf(method, params))
	if err != nil || got != want {
		t.Errorf("%s routed to %d (%v), want %d", method, got, err, want)
	}
}

func TestPickAgentTerminalAndActionsGoToHostEdge(t *testing.T) {
	agents := []agentRow{hostAgent(), k8sAgent()}
	for _, live := range []map[int64]bool{{1: true, 2: true}, {2: true}} {
		for _, method := range []string{edgeproto.TypeTermOpen, edgeproto.TypeFileOpen, edgeproto.MethodActionRun,
			edgeproto.MethodManagedWrite, edgeproto.MethodSecurityScan, edgeproto.MethodRestartsList, edgeproto.MethodSkillToolRun} {
			assertPick(t, agents, live, method, nil, 1)
		}
	}
}

func TestPickAgentReadOnlyFallsBackWhileHostEdgeOffline(t *testing.T) {
	agents := []agentRow{hostAgent(), k8sAgent()}
	for _, method := range []string{edgeproto.MethodTopologyObserve, edgeproto.MethodInspectRun, edgeproto.MethodDiskUsage,
		edgeproto.MethodTCPInfo, edgeproto.MethodTCPInfoLocal} {
		assertPick(t, agents, map[int64]bool{2: true}, method, nil, 2)
		assertPick(t, agents, nil, method, nil, 1)
	}
	assertPick(t, agents, map[int64]bool{2: true}, edgeproto.MethodRestartsList, nil, 1)
}

func TestPickAgentClusterLayer(t *testing.T) {
	agents := []agentRow{hostAgent(), k8sAgent()}
	assertPick(t, agents, nil, edgeproto.MethodKubeGet, nil, 2)
	assertPick(t, agents, nil, edgeproto.MethodSkillToolRun, edgeproto.SkillToolRunParams{Container: "container"}, 2)
}

func TestPickAgentSkillToolByConnection(t *testing.T) {
	agents := []agentRow{hostAgent(), k8sAgent()}
	for _, c := range []struct {
		params any
		want   int64
	}{
		{edgeproto.SkillToolRunParams{Connection: "cluster"}, 2},
		{&edgeproto.SkillToolRunParams{Connection: "shared"}, 1},
		{json.RawMessage(`{"connection":"absent"}`), 1},
		{json.RawMessage(`{"connection":"cluster"}`), 2},
		{edgeproto.SkillToolRunParams{}, 1},
		{json.RawMessage(`{"connection":"cluster","container":"container"}`), 2},
	} {
		assertPick(t, agents, map[int64]bool{1: true}, edgeproto.MethodSkillToolRun, c.params, c.want)
	}
}

func TestPickAgentSingleEdge(t *testing.T) {
	for _, method := range []string{edgeproto.MethodPing, edgeproto.MethodActionRun, edgeproto.TypeTermOpen, edgeproto.MethodKubeGet} {
		assertPick(t, []agentRow{k8sAgent()}, nil, method, nil, 2)
	}
	if _, err := pickAgent(nil, nil, edgeproto.MethodPing, routeHint{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing agent error = %v", err)
	}
}

func TestMergeFactsTakesGrantsFromOwners(t *testing.T) {
	h, k := hostAgent(), k8sAgent()
	h.Facts.Truncated = map[string]int{"interfaces": 5, "containers": 1, "skill_connections": 2}
	k.Facts.Truncated = map[string]int{"interfaces": 6, "skill_connections": 3}
	h.Facts.SkillTools.Connections = append(make([]edgeproto.SkillConnection, 0, 2), h.Facts.SkillTools.Connections...)
	agents := []agentRow{k, h}
	got := mergeFacts(agents, assignCapabilities(agents))
	want := h.Facts
	want.Truncated = map[string]int{"interfaces": 5, "skill_connections": 5}
	want.Containers, want.KubeAPI = k.Facts.Containers, k.Facts.KubeAPI
	want.SkillTools = &edgeproto.SkillToolScope{Enabled: true, Scripts: true,
		Connections:     []edgeproto.SkillConnection{{Name: "shared", Address: "host"}, {Name: "cluster", Address: "pod"}},
		LocalComponents: []edgeproto.SkillConnection{{Name: "local", Address: "host"}, {Name: "cluster-local"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("merged facts = %#v, want %#v", got, want)
	}
	if h.Facts.Truncated["containers"] != 1 || h.Facts.Truncated["skill_connections"] != 2 {
		t.Errorf("input truncation counts were modified: %v", h.Facts.Truncated)
	}
	if n := h.Facts.SkillTools.Connections[:2][1]; n.Name != "" || n.Address != "" {
		t.Errorf("input backing array was modified: %#v", n)
	}
}
