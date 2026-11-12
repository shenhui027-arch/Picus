package discover

import (
	"strconv"

	"picus/internal/edgeproto"
)

// ManagedHost is a machine running an Edge, as package devices knows it.
type ManagedHost struct {
	DeviceID   int64
	Name       string
	Platform   string // "ubuntu 24.04", for the node's description
	Interfaces []edgeproto.Interface
}

// DeviceKey is the identity of a managed host's node.
func DeviceKey(deviceID int64) string { return "device:" + strconv.FormatInt(deviceID, 10) }

// ManagedHostNode is the node of a managed host, with the aliases (MAC and IP addresses of its
// real interfaces, its host name) other sources recognize it by. ref is the node's Ref.
//
// Interfaces that look the same on every machine (loopback, container bridges, veth pairs; see
// virtualIface) contribute no aliases.
func ManagedHostNode(ref string, h ManagedHost) Node {
	n := Node{Ref: ref, Kind: KindHost, Key: DeviceKey(h.DeviceID), Name: h.Name}
	ips, macs := map[string]bool{}, map[string]bool{}
	for _, it := range h.Interfaces {
		if virtualIface(it.Name) {
			continue
		}
		if mac, ok := normMAC(it.MAC); ok {
			macs[mac] = true
		}
		for _, a := range it.Addrs {
			if ip, ok := normIP(a); ok {
				ips[ip] = true
			}
		}
	}
	if host, ok := normHostname(h.Name); ok {
		n.Aliases = append(n.Aliases, Alias{AliasHostname, host})
	}
	ipList, macList := sortedSet(ips), sortedSet(macs)
	for _, mac := range macList {
		n.Aliases = append(n.Aliases, Alias{AliasMAC, mac})
	}
	for _, ip := range ipList {
		n.Aliases = append(n.Aliases, Alias{AliasIP, ip})
	}
	n.Aliases = sortAliases(n.Aliases)
	n.Attrs = map[string]any{AttrDeviceID: h.DeviceID, AttrIPs: ipList, AttrMACs: macList}
	if h.Platform != "" {
		n.Attrs[AttrDescription] = h.Platform
	}
	return n
}

// FromDevices derives one host node per managed machine.
func FromDevices(hosts []ManagedHost) Observation {
	b := newBuilder(SourceDevices, "")
	for _, h := range hosts {
		b.node(ManagedHostNode(DeviceKey(h.DeviceID), h))
	}
	return b.finish()
}
