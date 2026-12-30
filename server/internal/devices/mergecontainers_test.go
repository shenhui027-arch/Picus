package devices

import (
	"errors"
	"testing"

	"picus/internal/edgeproto"
)

func containerIDs(list []edgeproto.Container) []string {
	ids := make([]string, 0, len(list))
	for _, c := range list {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestMergeContainersJoinsBothRuntimes(t *testing.T) {
	obs := edgeproto.HostObservation{
		Containers: []edgeproto.Container{{ID: "docker-ruoyi", Runtime: "docker"}, {ID: "shared"}},
		Truncated:  map[string]int{"containers": 1},
	}
	cluster := edgeproto.HostObservation{
		Containers: []edgeproto.Container{{ID: "k3s-coredns", Runtime: "containerd"}, {ID: "shared"}},
		Truncated:  map[string]int{"containers": 2},
		Incomplete: map[string]string{"containers": "partial"},
	}
	mergeContainers(&obs, cluster, nil)
	got := containerIDs(obs.Containers)
	if len(got) != 3 || got[0] != "k3s-coredns" || got[1] != "shared" || got[2] != "docker-ruoyi" {
		t.Fatalf("containers = %v", got)
	}
	if obs.Truncated["containers"] != 3 || obs.Incomplete["containers"] != "partial" || obs.Missing["containers"] != "" {
		t.Fatalf("sections = %v %v %v", obs.Truncated, obs.Incomplete, obs.Missing)
	}
}

func TestMergeContainersKeepsHostWhenClusterFails(t *testing.T) {
	obs := edgeproto.HostObservation{Containers: []edgeproto.Container{{ID: "docker-ruoyi"}}}
	mergeContainers(&obs, edgeproto.HostObservation{}, errors.New("timeout"))
	if got := containerIDs(obs.Containers); len(got) != 1 || got[0] != "docker-ruoyi" {
		t.Fatalf("containers = %v", got)
	}
	if _, missing := obs.Missing["containers"]; missing || obs.Incomplete["containers"] != edgeproto.MissingReadFailed+": timeout" {
		t.Fatalf("missing %v incomplete %v", obs.Missing, obs.Incomplete)
	}

	none := edgeproto.HostObservation{Missing: map[string]string{"containers": edgeproto.MissingNotEnabled}}
	mergeContainers(&none, edgeproto.HostObservation{}, errors.New("timeout"))
	if none.Missing["containers"] != edgeproto.MissingReadFailed+": timeout" {
		t.Fatalf("missing = %v", none.Missing)
	}
}

func TestMergeContainersMissingOnOneSide(t *testing.T) {
	obs := edgeproto.HostObservation{Containers: []edgeproto.Container{{ID: "docker-ruoyi"}}}
	mergeContainers(&obs, edgeproto.HostObservation{Missing: map[string]string{"containers": edgeproto.MissingRuntimeNotFound}}, nil)
	if got := containerIDs(obs.Containers); len(got) != 1 || obs.Missing["containers"] != "" || obs.Incomplete["containers"] != edgeproto.MissingRuntimeNotFound {
		t.Fatalf("containers %v missing %v", got, obs.Missing)
	}

	both := edgeproto.HostObservation{Missing: map[string]string{"containers": edgeproto.MissingNotEnabled}}
	mergeContainers(&both, edgeproto.HostObservation{Missing: map[string]string{"containers": edgeproto.MissingRuntimeNotFound}}, nil)
	if both.Containers != nil || both.Missing["containers"] != edgeproto.MissingRuntimeNotFound {
		t.Fatalf("containers %v missing %v", both.Containers, both.Missing)
	}

	hostOff := edgeproto.HostObservation{
		Containers: []edgeproto.Container{{ID: "stale"}},
		Missing:    map[string]string{"containers": edgeproto.MissingNotEnabled},
	}
	mergeContainers(&hostOff, edgeproto.HostObservation{Containers: []edgeproto.Container{}}, nil)
	if hostOff.Containers == nil || len(hostOff.Containers) != 0 || hostOff.Missing["containers"] != "" {
		t.Fatalf("containers %v missing %v", hostOff.Containers, hostOff.Missing)
	}
}

func TestPartialContainerInventoryNeverClaimsAnEmptyRuntime(t *testing.T) {
	const key = "containers"
	missing := edgeproto.HostObservation{Missing: map[string]string{key: edgeproto.MissingReadFailed}}
	for _, tc := range []struct {
		name          string
		host, cluster edgeproto.HostObservation
		want          string
	}{
		{"missing host", missing, edgeproto.HostObservation{Containers: []edgeproto.Container{}}, edgeproto.MissingReadFailed},
		{"legacy peer", edgeproto.HostObservation{Containers: []edgeproto.Container{}}, edgeproto.HostObservation{}, edgeproto.MissingReadFailed},
		{"explicit peer opt-out", edgeproto.HostObservation{Containers: []edgeproto.Container{}}, edgeproto.HostObservation{Missing: map[string]string{key: edgeproto.MissingNotEnabled}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mergeContainers(&tc.host, tc.cluster, nil)
			if tc.host.Containers == nil || tc.host.Missing[key] != "" || tc.host.Incomplete[key] != tc.want {
				t.Fatalf("merged coverage = %+v", tc.host)
			}
		})
	}
}

func TestContainerNotFound(t *testing.T) {
	if !containerNotFound(&EdgeError{Code: edgeproto.ReasonNotApplicable, Message: "container_not_found"}) {
		t.Fatal("container_not_found not recognized")
	}
	if containerNotFound(&EdgeError{Code: edgeproto.ReasonNotApplicable, Message: "container_ambiguous"}) || containerNotFound(errors.New("container_not_found")) {
		t.Fatal("other errors recognized")
	}
}
