package devices

import (
	"testing"

	"picus/internal/edgeproto"
)

func TestDecideMergeHostAndDaemonSetOfOneMachine(t *testing.T) {
	host := machineIdentity{Runtime: "host", MachineID: "one", BootID: "boot", Hostname: "Node", Online: true}
	k8s := machineIdentity{Runtime: "k8s", MachineID: "one", BootID: "boot", Hostname: "node", Online: true}
	if got := decideMerge(host, []machineIdentity{k8s}); got != mergeSame {
		t.Errorf("shared boot: %v", got)
	}
	k8s.BootID = ""
	if got := decideMerge(host, []machineIdentity{k8s}); got != mergeSame {
		t.Errorf("case-insensitive hostname with missing boot: %v", got)
	}
	k8s.Hostname = "other"
	if got := decideMerge(host, []machineIdentity{k8s}); got != mergeConflict {
		t.Errorf("different hostnames with missing boot: %v", got)
	}
}

func TestDecideMergeWithoutMachineIDKeepsApart(t *testing.T) {
	a := machineIdentity{Runtime: "host", MachineID: "one", Hostname: "node", BootID: "boot", Online: true}
	b := machineIdentity{Runtime: "k8s", Hostname: a.Hostname, BootID: a.BootID, Online: true}
	for _, c := range [][2]machineIdentity{{a, b}, {b, a}} {
		if got := decideMerge(c[0], c[1:]); got != mergeNone {
			t.Errorf("missing machine ID: %v", got)
		}
	}
}

func TestDecideMergeClonedImageIsConflict(t *testing.T) {
	host := machineIdentity{Runtime: "host", MachineID: "one", BootID: "boot", Online: true}
	for _, c := range []struct {
		boot   string
		online bool
		want   mergeDecision
	}{{"other", true, mergeConflict}, {"boot", true, mergeSame}, {"other", false, mergeConflict}} {
		peer := host
		peer.BootID, peer.Online = c.boot, c.online
		if got := decideMerge(host, []machineIdentity{peer}); got != c.want {
			t.Errorf("boot %q online %t: got %v, want %v", c.boot, c.online, got, c.want)
		}
	}
}

func TestDecideMergeRespectsSplit(t *testing.T) {
	a := machineIdentity{MachineID: "one", BootID: "boot", Runtime: "host"}
	b := machineIdentity{MachineID: "one", BootID: "boot", Runtime: "k8s", MergeBlocked: true}
	for _, c := range [][2]machineIdentity{{a, b}, {b, a}} {
		if got := decideMerge(c[0], c[1:]); got != mergeNone {
			t.Errorf("split agent: %v", got)
		}
	}
}

func TestChooseSurvivor(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int64
	}{{"host", "k8s", 2}, {"k8s", "host", 1}, {"host", "host", 1}, {"k8s", "k8s", 1}} {
		a := []machineIdentity{{DeviceID: 2, Runtime: c.a}}
		b := []machineIdentity{{DeviceID: 1, Runtime: c.b}}
		for _, pair := range [][2][]machineIdentity{{a, b}, {b, a}} {
			if into, from := chooseSurvivor(pair[0], pair[1]); into != c.want || from != 3-c.want {
				t.Errorf("%s / %s: into %d from %d, want %d from %d", c.a, c.b, into, from, c.want, 3-c.want)
			}
		}
	}
}

func TestCleanMachineIdentity(t *testing.T) {
	const valid = "abcdef0123456789abcdef0123456789"
	for _, c := range []struct{ input, want string }{
		{"ABCDEF0123456789ABCDEF0123456789\n", valid},
		{"00000000000000000000000000000000", ""},
		{valid[:31], ""},
		{"z" + valid[1:], ""},
	} {
		facts := edgeproto.HostFacts{MachineID: c.input, BootID: "not-a-uuid"}
		cleanMachineIdentity(&facts)
		if facts.MachineID != c.want || facts.BootID != "" {
			t.Errorf("%q: machine ID %q and boot ID %q", c.input, facts.MachineID, facts.BootID)
		}
	}
}
