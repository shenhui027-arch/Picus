package edgeproto

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"picus/internal/actioncatalog"
)

func TestHostFactsFit(t *testing.T) {
	scope := actioncatalog.Scope{Actions: true}
	base := HostFacts{
		Hostname: "host-01", MachineID: "machine", BootID: "boot",
		OS: "linux", KernelVersion: "6.1", Arch: "x86_64", Scope: &scope,
		KubeAPI: "https://127.0.0.1:6443", Terminal: &TerminalScope{Enabled: true},
		Capabilities: []Capability{{Name: CapAction, Granted: true, State: StateOK}},
	}
	t.Run("large host", func(t *testing.T) {
		f := base
		for i := range 2000 {
			f.Interfaces = append(f.Interfaces, Interface{Name: fmt.Sprintf("veth%04d", i), Up: true, Addrs: []string{"fe80::1/64"}})
		}
		for i := range 1500 {
			f.Disks = append(f.Disks, Disk{Mountpoint: fmt.Sprintf("/var/lib/docker/%04d", i), FSType: "overlay"})
		}
		for i := range 3 {
			f.Interfaces = append(f.Interfaces, Interface{Name: fmt.Sprintf("eth%d", i), Up: true, Addrs: []string{"fe80::2/64"}})
		}
		for i := range 5 {
			f.Disks = append(f.Disks, Disk{Mountpoint: fmt.Sprintf("/srv/disk%d", i), FSType: "ext4"})
		}
		// The primary address is past the per-interface cap and is on a low-priority interface.
		primary := &f.Interfaces[1999]
		for i := range 19 {
			primary.Addrs = append(primary.Addrs, fmt.Sprintf("fe80::%x/64", i+2))
		}
		primary.Addrs = append(primary.Addrs, "192.0.2.10/24")

		f.Fit()
		raw, err := json.Marshal(f)
		if err != nil || len(raw) > MaxFactsBytes {
			t.Fatalf("encoded facts: %d bytes, %v", len(raw), err)
		}
		if len(f.Interfaces) != MaxFactInterfaces || len(f.Disks) != MaxFactDisks {
			t.Fatalf("kept %d interfaces and %d disks", len(f.Interfaces), len(f.Disks))
		}
		wantCuts := map[string]int{"interfaces": 2003 - MaxFactInterfaces, "disks": 1505 - MaxFactDisks, "interface_addrs": 5}
		if !maps.Equal(f.Truncated, wantCuts) {
			t.Fatalf("truncated = %v, want %v", f.Truncated, wantCuts)
		}
		if got := f.Interfaces[0]; got.Name != "veth1999" || !slices.Contains(got.Addrs, "192.0.2.10/24") || len(got.Addrs) != MaxFactInterfaceAddrs {
			t.Fatalf("primary interface = %+v", got)
		}
		for i := range 3 {
			if got := f.Interfaces[i+1].Name; got != fmt.Sprintf("eth%d", i) {
				t.Fatalf("host interface %d = %q", i, got)
			}
		}
		for i, d := range f.Disks[:5] {
			if d.Mountpoint != fmt.Sprintf("/srv/disk%d", i) || d.FSType != "ext4" {
				t.Fatalf("real filesystems not kept first: %+v", f.Disks[:5])
			}
		}
		f.Disks, f.Interfaces, f.Truncated = nil, nil, nil
		got, _ := json.Marshal(f)
		want, _ := json.Marshal(base)
		if !bytes.Equal(got, want) {
			t.Fatalf("protected facts changed: %s", got)
		}
	})
	t.Run("small host stays byte for byte", func(t *testing.T) {
		f := base
		f.Interfaces = []Interface{{Name: "eth1"}, {Name: "eth0", Addrs: []string{"10.20.30.40/24"}}}
		f.Disks = []Disk{{Mountpoint: "/var", FSType: "tmpfs"}, {Mountpoint: "/", FSType: "ext4"}}
		before, _ := json.Marshal(f)
		f.Fit()
		after, _ := json.Marshal(f)
		if !bytes.Equal(before, after) {
			t.Fatalf("small facts changed: %s -> %s", before, after)
		}
	})
}

func TestHostFactsFitEncodedBudget(t *testing.T) {
	f := HostFacts{
		Disks:      []Disk{{Mountpoint: "/real", FSType: "ext4"}},
		Containers: &ContainerScope{Socket: strings.Repeat("x", maxFactSectionBytes)},
		Managed:    []ManagedPath{{Path: "/real"}, {Path: strings.Repeat("x", maxFactSectionBytes)}},
		SkillTools: &SkillToolScope{Enabled: true, Connections: []SkillConnection{{Address: strings.Repeat("x", maxFactSectionBytes)}}},
	}
	for i := range MaxFactInterfaces {
		// JSON escapes '<' as six bytes; the byte budget must use the encoded length.
		f.Interfaces = append(f.Interfaces, Interface{
			Name:  fmt.Sprintf("veth%03d", i) + strings.Repeat("<", MaxFactString),
			Addrs: []string{strings.Repeat(":", 700)},
		})
	}
	f.Interfaces[0].Addrs = append(f.Interfaces[0].Addrs, "10.1.2.3/24")
	f.Fit()
	if size := factSize(f); size > MaxFactsBytes {
		t.Fatalf("encoded facts: %d bytes", size)
	}
	if len(f.Disks) != 0 || len(f.Interfaces) == MaxFactInterfaces ||
		f.Truncated["disks"] != 1 || f.Truncated["interfaces"] != MaxFactInterfaces-len(f.Interfaces) {
		t.Fatalf("budget order or counters: %d disks, %d interfaces, %v", len(f.Disks), len(f.Interfaces), f.Truncated)
	}
	if !slices.Contains(f.Interfaces[0].Addrs, "10.1.2.3/24") || len(f.Interfaces[0].Name) != MaxFactString ||
		f.Truncated["interface_strings"] != MaxFactInterfaces {
		t.Fatalf("primary interface or capped names: %+v, %v", f.Interfaces[0], f.Truncated)
	}
	if f.Containers != nil || len(f.Managed) != 1 || len(f.SkillTools.Connections) != 0 || !f.SkillTools.Enabled ||
		f.Truncated["containers"] != 1 || f.Truncated["managed"] != 1 || f.Truncated["skill_connections"] != 1 {
		t.Fatalf("optional sections not capped: %v", f.Truncated)
	}
	f = HostFacts{Disks: []Disk{{Device: strings.Repeat("a", MaxFactString-1) + "盘"}}}
	f.Fit()
	if d := f.Disks[0].Device; !utf8.ValidString(d) || len(d) != MaxFactString-1 || f.Truncated["disk_strings"] != 1 {
		t.Fatalf("device string cap split a rune or missed a cut: %q, %v", d, f.Truncated)
	}
}
