package devices

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func TestPresentEdgeRuntime(t *testing.T) {
	for i, runtime := range []string{"host", "k8s", ""} {
		facts := edgeproto.HostFacts{Hostname: "shared-node", EdgeRuntime: runtime}
		raw, err := json.Marshal(facts)
		if err != nil {
			t.Fatal(err)
		}
		var stored edgeproto.HostFacts
		if err := json.Unmarshal(raw, &stored); err != nil {
			t.Fatal(err)
		}
		id := int64(i + 1)
		d := present(row{ID: id, Name: "shared-node", Facts: stored})
		want := runtime
		if want == "" {
			want = "unknown"
		}
		if d.ID != id || d.Name != "shared-node" || d.EdgeRuntime != want {
			t.Fatalf("device %d = %+v, want runtime %s", id, d, want)
		}
	}
}

func TestSelectToolHost(t *testing.T) {
	seen := time.Date(2026, 11, 25, 3, 4, 5, 0, time.UTC)
	host := ToolHost{ID: 41, Name: "shared-node", EdgeRuntime: "host", Online: true, LastSeenAt: &seen}
	kube := ToolHost{ID: 42, Name: host.Name, EdgeRuntime: "k8s", Online: true, LastSeenAt: &seen,
		SkillTools: &edgeproto.SkillToolScope{Connections: []edgeproto.SkillConnection{{Component: "redis", Name: "cache"}}}}
	registeredHost := host
	registeredHost.SkillTools = &edgeproto.SkillToolScope{Connections: []edgeproto.SkillConnection{
		{Component: "redis", Name: "other"}, {Component: "postgres", Name: "cache"},
	}}
	offline := host
	offline.ID, offline.Online = 43, false
	offlineKube := kube
	offlineKube.Online = false
	for _, tc := range []struct {
		name    string
		matches []ToolHost
		target  ToolHostTarget
		id      int64
		err     error
	}{
		{name: "local call prefers host", matches: []ToolHost{kube, host}, target: ToolHostTarget{PreferHost: true}, id: 41},
		{name: "registered component leads to k8s", matches: []ToolHost{host, kube}, target: ToolHostTarget{Component: "redis", PreferHost: true}, id: 42},
		{name: "explicit connection matches component and name", matches: []ToolHost{registeredHost, kube}, target: ToolHostTarget{Component: "redis", Connection: "cache", PreferHost: true}, id: 42},
		{name: "offline host excluded", matches: []ToolHost{offline, kube}, target: ToolHostTarget{PreferHost: true}, id: 42},
		{name: "all offline", matches: []ToolHost{offline, offlineKube}, err: ErrToolHostOffline},
		{name: "two registered devices", matches: []ToolHost{registeredHost, kube, offline}, target: ToolHostTarget{Component: "redis", PreferHost: true}, err: ErrAmbiguousHost},
		{name: "no matching named connection", matches: []ToolHost{host, kube, offline}, target: ToolHostTarget{Component: "redis", Connection: "missing", PreferHost: true}, err: ErrAmbiguousHost},
		{name: "container call keeps both runtimes", matches: []ToolHost{host, kube, offline}, err: ErrAmbiguousHost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectToolHost(host.Name, tc.matches, tc.target)
			if got.ID != tc.id || !errors.Is(err, tc.err) {
				t.Fatalf("host = %d, err = %v, want %d, %v", got.ID, err, tc.id, tc.err)
			}
			if errors.Is(err, ErrAmbiguousHost) {
				for _, want := range []string{"host=device:41", "host=device:42", "运行形态 host", "运行形态 k8s", "在线状态 online", seen.Format(time.RFC3339)} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("candidate list missing %q: %v", want, err)
					}
				}
				if strings.Contains(err.Error(), "device:43") {
					t.Errorf("offline device in candidates: %v", err)
				}
			}
		})
	}
}
