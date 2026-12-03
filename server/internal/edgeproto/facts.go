package edgeproto

import (
	"encoding/json"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	MaxFactDisks          = 256
	MaxFactInterfaces     = 256
	MaxFactInterfaceAddrs = 16
	MaxFactString         = 255
	MaxFactsBytes         = 512 << 10
	maxFactSectionBytes   = 32 << 10
)

var virtualFactPrefixes = []string{
	"veth", "cali", "cni", "flannel", "docker", "br-", "lxc", "tap", "tun",
}

var runtimeMountRoots = []string{"/var/lib/docker", "/var/lib/containerd", "/var/lib/kubelet/pods", "/run"}

// Fit applies the caps in place. It leaves an already fitting report in its original order and
// preserves the identity, grants and the address the platform uses as its primary IP.
func (f *HostFacts) Fit() {
	f.fitOptionalFacts()
	if !f.assetsOverLimit() && factSize(f) <= MaxFactsBytes {
		return
	}

	primaryName, primaryAddr := f.primaryFactAddr()
	diskRank := func(d Disk) int {
		switch d.FSType {
		case "overlay", "tmpfs", "squashfs", "devtmpfs", "nsfs":
			return 1
		}
		for _, root := range runtimeMountRoots {
			if d.Mountpoint == root || strings.HasPrefix(d.Mountpoint, root+"/") {
				return 1
			}
		}
		return 0
	}
	interfaceRank := func(i Interface) int {
		switch {
		case primaryAddr != "" && i.Name == primaryName:
			return 0
		case slices.ContainsFunc(virtualFactPrefixes, func(prefix string) bool { return strings.HasPrefix(i.Name, prefix) }):
			return 4
		case len(i.Addrs) != 0 && i.Up:
			return 1
		case len(i.Addrs) != 0:
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(f.Disks, func(i, j int) bool {
		a, b := f.Disks[i], f.Disks[j]
		if ar, br := diskRank(a), diskRank(b); ar != br {
			return ar < br
		}
		return a.Mountpoint < b.Mountpoint
	})
	sort.SliceStable(f.Interfaces, func(i, j int) bool {
		a, b := f.Interfaces[i], f.Interfaces[j]
		if ar, br := interfaceRank(a), interfaceRank(b); ar != br {
			return ar < br
		}
		return a.Name < b.Name
	})

	if n := len(f.Disks) - MaxFactDisks; n > 0 {
		f.cutFacts("disks", n)
		f.Disks = f.Disks[:MaxFactDisks]
	}
	if n := len(f.Interfaces) - MaxFactInterfaces; n > 0 {
		f.cutFacts("interfaces", n)
		f.Interfaces = f.Interfaces[:MaxFactInterfaces]
	}
	for i := range f.Disks {
		d := &f.Disks[i]
		for _, s := range []*string{&d.Mountpoint, &d.Device, &d.FSType} {
			f.fitFactString(s, "disk_strings")
		}
	}
	for i := range f.Interfaces {
		iface := &f.Interfaces[i]
		if n := len(iface.Addrs) - MaxFactInterfaceAddrs; n > 0 {
			if i == 0 && primaryAddr != "" && !slices.Contains(iface.Addrs[:MaxFactInterfaceAddrs], primaryAddr) {
				iface.Addrs[MaxFactInterfaceAddrs-1] = primaryAddr
			}
			f.cutFacts("interface_addrs", n)
			iface.Addrs = iface.Addrs[:MaxFactInterfaceAddrs]
		}
		f.fitFactString(&iface.Name, "interface_strings")
	}

	disks := f.Disks
	f.fitFactsBudget("disks", len(disks), 0, func(n int) { f.Disks = disks[:n] })
	ifaces := f.Interfaces
	keep := 0
	if primaryAddr != "" {
		keep = 1
	}
	f.fitFactsBudget("interfaces", len(ifaces), keep, func(n int) { f.Interfaces = ifaces[:n] })
}

func (f *HostFacts) assetsOverLimit() bool {
	if len(f.Disks) > MaxFactDisks || len(f.Interfaces) > MaxFactInterfaces {
		return true
	}
	for _, d := range f.Disks {
		if len(d.Mountpoint) > MaxFactString || len(d.Device) > MaxFactString || len(d.FSType) > MaxFactString {
			return true
		}
	}
	for _, i := range f.Interfaces {
		if len(i.Name) > MaxFactString || len(i.Addrs) > MaxFactInterfaceAddrs {
			return true
		}
	}
	return false
}

// primaryFactAddr uses the device view's address selection: first global IPv4, else first IPv6.
func (f *HostFacts) primaryFactAddr() (name, address string) {
	for _, iface := range f.Interfaces {
		for _, cidr := range iface.Addrs {
			p, err := netip.ParsePrefix(cidr)
			if err != nil || !p.Addr().IsGlobalUnicast() {
				continue
			}
			if p.Addr().Is4() {
				return iface.Name, cidr
			}
			if address == "" {
				name, address = iface.Name, cidr
			}
		}
	}
	return name, address
}

func (f *HostFacts) fitOptionalFacts() {
	if f.Containers != nil && factSize(f.Containers) > maxFactSectionBytes {
		f.Containers = nil
		f.cutFacts("containers", 1)
	}
	f.Managed = fitFactList(f, "managed", f.Managed)
	if s := f.SkillTools; s != nil {
		s.Connections = fitFactList(f, "skill_connections", s.Connections)
		s.LocalComponents = fitFactList(f, "skill_local_components", s.LocalComponents)
		if factSize(s.BuiltinScriptHashes) > maxFactSectionBytes {
			f.cutFacts("skill_builtin_script_hashes", len(s.BuiltinScriptHashes))
			s.BuiltinScriptHashes = nil
		}
		if factSize(s.ConnectionsError) > maxFactSectionBytes {
			s.ConnectionsError = ""
			f.cutFacts("skill_connections_error", 1)
		}
	}
}

func fitFactList[T any](f *HostFacts, section string, items []T) []T {
	if factSize(items) <= maxFactSectionBytes {
		return items
	}
	n := sort.Search(len(items), func(n int) bool { return factSize(items[:n+1]) > maxFactSectionBytes })
	f.cutFacts(section, len(items)-n)
	return items[:n]
}

func (f *HostFacts) fitFactsBudget(section string, length, keep int, resize func(int)) {
	if length <= keep || factSize(f) <= MaxFactsBytes {
		return
	}
	if f.Truncated == nil {
		f.Truncated = make(map[string]int)
	}
	before := f.Truncated[section]
	// Find the largest prefix that fits, including the truncation count in every size check.
	fit := sort.Search(length-keep, func(i int) bool {
		n := keep + i
		resize(n)
		f.Truncated[section] = before + length - n
		return factSize(f) > MaxFactsBytes
	})
	n := keep + max(0, fit-1)
	resize(n)
	f.Truncated[section] = before + length - n
}

func (f *HostFacts) fitFactString(s *string, section string) {
	if len(*s) > MaxFactString {
		n := MaxFactString
		for n > 0 && !utf8.RuneStart((*s)[n]) {
			n--
		}
		*s = (*s)[:n]
		f.cutFacts(section, 1)
	}
}

func (f *HostFacts) cutFacts(section string, n int) {
	if f.Truncated == nil {
		f.Truncated = make(map[string]int)
	}
	f.Truncated[section] += n
}

func factSize(value any) int {
	raw, _ := json.Marshal(value)
	return len(raw)
}
