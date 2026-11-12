package discover

import (
	"encoding/hex"
	"net"
	"net/netip"
	"slices"
	"strings"
)

// normMAC returns a MAC address in the canonical form (lower case, colon separated), accepting
// "aa:bb:cc:dd:ee:ff", "AA-BB-CC-DD-EE-FF", "aabb.ccdd.eeff", "aabbccddeeff" and single-digit
// groups ("0:1b:..."). It reports false for anything that is not a MAC, and for MACs no machine
// can be identified by: all zeros, broadcast, multicast and shared VRRP / HSRP identities.
func normMAC(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", false
	}
	var digits string
	switch {
	case strings.ContainsAny(s, ":-"):
		parts := strings.Split(strings.ReplaceAll(s, "-", ":"), ":")
		if len(parts) != 6 {
			return "", false
		}
		var b strings.Builder
		for _, p := range parts {
			switch len(p) {
			case 1:
				b.WriteByte('0')
				b.WriteString(p)
			case 2:
				b.WriteString(p)
			default:
				return "", false
			}
		}
		digits = b.String()
	case strings.Contains(s, "."):
		parts := strings.Split(s, ".")
		if len(parts) != 3 {
			return "", false
		}
		for _, p := range parts {
			if len(p) != 4 {
				return "", false
			}
		}
		digits = strings.Join(parts, "")
	default:
		digits = s
	}
	if len(digits) != 12 {
		return "", false
	}
	raw, err := hex.DecodeString(digits)
	if err != nil {
		return "", false
	}
	if raw[0]&1 == 1 { // group bit: multicast and broadcast
		return "", false
	}
	zero := true
	for _, c := range raw {
		if c != 0 {
			zero = false
			break
		}
	}
	if zero {
		return "", false
	}
	// Redundancy protocols share these identities across different physical devices.
	for _, prefix := range []string{"00005e0001", "00005e0002", "00000c07ac", "00000c9ff"} {
		if strings.HasPrefix(digits, prefix) {
			return "", false
		}
	}
	return net.HardwareAddr(raw).String(), true
}

// parseIP reads an IP address, also from CIDR notation ("10.0.0.5/24") and with a zone, and
// unmaps IPv4-mapped IPv6 addresses to IPv4 so one machine has one textual form.
func parseIP(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	var a netip.Addr
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Addr{}, false
		}
		a = p.Addr()
	} else {
		var err error
		if a, err = netip.ParseAddr(s); err != nil {
			return netip.Addr{}, false
		}
	}
	return a.Unmap().WithZone(""), true
}

// usableIP reports whether an address can identify one machine: loopback, link-local,
// unspecified, multicast and limited broadcast addresses are the same on every machine.
func usableIP(a netip.Addr) bool {
	if !a.IsValid() || a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() ||
		a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	return a != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

// normIP returns the canonical text of an address that can identify a machine.
func normIP(s string) (string, bool) {
	a, ok := parseIP(s)
	if !ok || !usableIP(a) {
		return "", false
	}
	return a.String(), true
}

// normHostname lower-cases a host name and trims blanks and the trailing dot of a fully qualified
// name. Names every machine answers to ("localhost") identify nobody.
func normHostname(s string) (string, bool) {
	s = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	switch s {
	case "", "localhost", "localhost.localdomain", "localhost6", "localhost6.localdomain6":
		return "", false
	}
	return s, true
}

// shortHost is the first label of a host name.
func shortHost(s string) string {
	if i := strings.IndexByte(s, '.'); i > 0 {
		return s[:i]
	}
	return s
}

// sameHost compares two normalized host names; a bare name matches the first label of a fully
// qualified one ("sw1" and "sw1.corp.example"), two fully qualified names must be equal.
func sameHost(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if strings.Contains(a, ".") && strings.Contains(b, ".") {
		return false
	}
	return shortHost(a) == shortHost(b)
}

// hostOf is the host part of "ip:port", "[v6]:port", "host:port" or a bare address.
func hostOf(addr string) string {
	addr = strings.TrimSpace(addr)
	if ap, err := netip.ParseAddrPort(addr); err == nil {
		return ap.Addr().String()
	}
	if h, _, err := net.SplitHostPort(addr); err == nil {
		return h
	}
	return addr
}

// virtualIface reports interfaces whose addresses are the same on many machines: loopback,
// container and virtual-machine bridges and their veth pairs, CNI overlays. Docker gives every
// host 172.17.0.1 on docker0, so such an address would merge unrelated machines.
func virtualIface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "lo" || n == "docker0" || n == "kube-ipvs0" || n == "docker_gwbridge" || strings.HasPrefix(n, "lo:") {
		return true
	}
	for _, p := range []string{"br-", "veth", "virbr", "cni", "flannel", "cali", "lxcbr", "lxdbr", "podman", "vxlan", "tun", "tap"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// sortAliases removes duplicate aliases and orders them by type, then value.
func sortAliases(as []Alias) []Alias {
	if len(as) == 0 {
		return nil
	}
	slices.SortFunc(as, func(a, b Alias) int {
		if c := strings.Compare(string(a.Type), string(b.Type)); c != 0 {
			return c
		}
		return strings.Compare(a.Value, b.Value)
	})
	return slices.Compact(as)
}

// sortedSet returns the keys of a set in order; an empty set gives an empty, non-nil list.
func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
