package devices

import (
	"testing"

	"picus/internal/edgeproto"
)

func TestDecideMergeHostAndDaemonSetOfOneMachine(t *testing.T) {
	host := agentRow{Runtime: "host", MachineID: "one", BootID: "boot", Hostname: "Node", Online: true}
	k8s := agentRow{Runtime: "k8s", MachineID: "one", BootID: "boot", Hostname: "node", Online: true}
	if got := decideMerge(identityOf(host), activeIdentities([]agentRow{k8s})); got != mergeSame {
		t.Errorf("shared boot: %v", got)
	}
	k8s.BootID = ""
	for _, pair := range [][2]agentRow{{host, k8s}, {k8s, host}} {
		for _, online := range []bool{false, true} {
			pair[1].Online = online
			if got := decideMerge(identityOf(pair[0]), activeIdentities(pair[1:])); got != mergeSame {
				t.Errorf("case-insensitive hostname, one missing boot, peer online %t: %v", online, got)
			}
		}
	}
	k8s.Hostname = "other"
	if got := decideMerge(identityOf(host), activeIdentities([]agentRow{k8s})); got != mergeConflict {
		t.Errorf("different hostnames with missing boot: %v", got)
	}
	host.BootID, k8s.Hostname = "", host.Hostname
	if got := decideMerge(identityOf(host), activeIdentities([]agentRow{k8s})); got != mergeNone {
		t.Errorf("both boot IDs missing: %v", got)
	}
}

func TestDecideMergeWithoutMachineIDKeepsApart(t *testing.T) {
	a := machineIdentity{Runtime: "host", MachineID: "one", Hostname: "node", BootID: "boot"}
	b := machineIdentity{Runtime: "k8s", Hostname: a.Hostname, BootID: a.BootID}
	for _, c := range [][2]machineIdentity{{a, b}, {b, a}} {
		if got := decideMerge(c[0], c[1:]); got != mergeNone {
			t.Errorf("missing machine ID: %v", got)
		}
	}
}

func TestDecideMergeClonedImageIsConflict(t *testing.T) {
	for _, pair := range [][2]string{{"host", "host"}, {"host", "k8s"}, {"k8s", "host"}} {
		incoming := machineIdentity{Runtime: pair[0], MachineID: "one", BootID: "boot", Hostname: "node"}
		peer := agentRow{Runtime: pair[1], MachineID: "one", Hostname: "node"}
		for _, c := range []struct {
			boot string
			want mergeDecision
		}{{"other", mergeConflict}, {"boot", mergeSame}} {
			for _, online := range []bool{false, true} {
				peer.BootID, peer.Online = c.boot, online
				if got := decideMerge(incoming, activeIdentities([]agentRow{peer})); got != c.want {
					t.Errorf("%s / %s, boot %q online %t: got %v, want %v",
						pair[0], pair[1], c.boot, online, got, c.want)
				}
			}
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
