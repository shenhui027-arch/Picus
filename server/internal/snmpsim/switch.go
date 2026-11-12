package snmpsim

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// Switch describes a simulated switch or router in plain Go values; Device() turns it into the
// OID table an agent serves. Only the parts that are set are served: a switch without LLDP
// neighbors and without a ChassisMAC has no LLDP-MIB, one with Bridge false has no BRIDGE-MIB, and
// so on, which is how "this device does not implement that table" is simulated.
type Switch struct {
	Name     string
	Descr    string
	ObjectID string // sysObjectID, dotted
	Services int    // sysServices: 2 = layer 2, 4 = layer 3 (bit values add up)

	// ChassisMAC is the device's own LLDP chassis id (chassisId subtype macAddress). Empty with no
	// LLDP neighbors means the LLDP-MIB is not served at all.
	ChassisMAC string

	Interfaces []Interface
	Addresses  []Address // ipAddrTable
	ARP        []ARPEntry

	LLDP []LLDPNeighbor
	CDP  []CDPNeighbor

	// Bridge serves BRIDGE-MIB's port table and the forwarding table. LegacyFDB serves the FDB in
	// dot1dTpFdbTable only (a VLAN-unaware bridge) instead of Q-BRIDGE-MIB's.
	Bridge    bool
	LegacyFDB bool
	FDB       []FDBEntry
}

// Interface is one row of ifTable / ifXTable. BridgePort is the BRIDGE-MIB port number, 0 when the
// interface is not a bridge port. Bridge port numbers and ifIndex values deliberately differ, as on
// real switches.
type Interface struct {
	Index      int
	Name       string
	Descr      string
	Alias      string
	Type       int // ifType; 6 = ethernetCsmacd, 53 = propVirtual
	MAC        string
	Up         bool
	SpeedMbps  int
	BridgePort int
}

type Address struct {
	IP      string
	IfIndex int
}

type ARPEntry struct {
	IP      string
	MAC     string
	IfIndex int
}

// FDBEntry is a MAC learned on a bridge port, in a VLAN (0 means 1).
type FDBEntry struct {
	MAC  string
	Port int
	VLAN int
}

// LLDPNeighbor is what the neighbor on interface LocalIf announced. Types use the names of
// edgeproto.LLDPNeighbor: "mac", "ip", "ifname", "ifalias", "local", ... ; a "mac" id is given as
// text and encoded as 6 bytes, an "ip" id as an LLDP network address.
type LLDPNeighbor struct {
	LocalIf       string
	ChassisIDType string
	ChassisID     string
	PortIDType    string
	PortID        string
	PortDescr     string
	SysName       string
	SysDescr      string
	MgmtAddrs     []string
}

type CDPNeighbor struct {
	LocalIf    string
	DeviceID   string
	DevicePort string
	Platform   string
	Address    string // IPv4
}

// Device builds the agent for s. Community is what the agent answers to.
func (s Switch) Device(community string) *Device {
	d := NewDevice(s.Name, community)
	s.system(d)
	s.interfaces(d)
	s.ipTables(d)
	if s.Bridge {
		s.bridge(d)
	}
	if s.ChassisMAC != "" || len(s.LLDP) > 0 {
		s.lldp(d)
	}
	s.cdp(d)
	return d
}

func (s Switch) system(d *Device) {
	d.Set(".1.3.6.1.2.1.1.1.0", Str(s.Descr))
	d.Set(".1.3.6.1.2.1.1.2.0", OID(s.ObjectID))
	d.Set(".1.3.6.1.2.1.1.3.0", TimeTicks(86400*100*12)) // up 12 days
	d.Set(".1.3.6.1.2.1.1.5.0", Str(s.Name))
	d.Set(".1.3.6.1.2.1.1.7.0", Int(s.Services))
}

func (s Switch) interfaces(d *Device) {
	d.Set(".1.3.6.1.2.1.2.1.0", Int(len(s.Interfaces)))
	for _, i := range s.Interfaces {
		ix := fmt.Sprint(i.Index)
		oper := 2
		if i.Up {
			oper = 1
		}
		speed := uint32(0)
		if i.SpeedMbps > 0 {
			speed = uint32(min(int64(i.SpeedMbps)*1_000_000, 4294967295))
		}
		d.Set(".1.3.6.1.2.1.2.2.1.1."+ix, Int(i.Index))
		d.Set(".1.3.6.1.2.1.2.2.1.2."+ix, Str(i.Descr))
		d.Set(".1.3.6.1.2.1.2.2.1.3."+ix, Int(i.Type))
		d.Set(".1.3.6.1.2.1.2.2.1.5."+ix, Gauge(speed))
		d.Set(".1.3.6.1.2.1.2.2.1.6."+ix, Bytes(mustMAC(i.MAC)))
		d.Set(".1.3.6.1.2.1.2.2.1.7."+ix, Int(1))
		d.Set(".1.3.6.1.2.1.2.2.1.8."+ix, Int(oper))
		d.Set(".1.3.6.1.2.1.31.1.1.1.1."+ix, Str(i.Name))
		d.Set(".1.3.6.1.2.1.31.1.1.1.15."+ix, Gauge(uint32(i.SpeedMbps)))
		d.Set(".1.3.6.1.2.1.31.1.1.1.18."+ix, Str(i.Alias))
	}
}

func (s Switch) ipTables(d *Device) {
	for _, a := range s.Addresses {
		d.Set(".1.3.6.1.2.1.4.20.1.1."+a.IP, IP(a.IP))
		d.Set(fmt.Sprintf(".1.3.6.1.2.1.4.20.1.2.%s", a.IP), Int(a.IfIndex))
	}
	for _, e := range s.ARP {
		k := fmt.Sprintf("%d.%s", e.IfIndex, e.IP)
		d.Set(".1.3.6.1.2.1.4.22.1.1."+k, Int(e.IfIndex))
		d.Set(".1.3.6.1.2.1.4.22.1.2."+k, Bytes(mustMAC(e.MAC)))
		d.Set(".1.3.6.1.2.1.4.22.1.3."+k, IP(e.IP))
		d.Set(".1.3.6.1.2.1.4.22.1.4."+k, Int(3)) // dynamic
	}
}

func (s Switch) bridge(d *Device) {
	for _, i := range s.Interfaces {
		if i.BridgePort > 0 {
			d.Set(fmt.Sprintf(".1.3.6.1.2.1.17.1.4.1.1.%d", i.BridgePort), Int(i.BridgePort))
			d.Set(fmt.Sprintf(".1.3.6.1.2.1.17.1.4.1.2.%d", i.BridgePort), Int(i.Index))
		}
	}
	for _, f := range s.FDB {
		mac := macIndex(f.MAC)
		if s.LegacyFDB {
			d.Set(".1.3.6.1.2.1.17.4.3.1.1."+mac, Bytes(mustMAC(f.MAC)))
			d.Set(".1.3.6.1.2.1.17.4.3.1.2."+mac, Int(f.Port))
			d.Set(".1.3.6.1.2.1.17.4.3.1.3."+mac, Int(3)) // learned
			continue
		}
		vlan := max(f.VLAN, 1)
		d.Set(fmt.Sprintf(".1.3.6.1.2.1.17.7.1.2.2.1.2.%d.%s", vlan, mac), Int(f.Port))
		d.Set(fmt.Sprintf(".1.3.6.1.2.1.17.7.1.2.2.1.3.%d.%s", vlan, mac), Int(3))
	}
}

// lldpPortNum is the lldpLocPortNum of an interface: its bridge port number, else its ifIndex.
func (s Switch) lldpPortNum(ifName string) int {
	for _, i := range s.Interfaces {
		if i.Name == ifName {
			if i.BridgePort > 0 {
				return i.BridgePort
			}
			return i.Index
		}
	}
	panic("snmpsim: unknown interface " + ifName + " on " + s.Name)
}

func (s Switch) lldp(d *Device) {
	const base = ".1.0.8802.1.1.2.1."
	if s.ChassisMAC != "" {
		d.Set(base+"3.1.0", Int(4)) // macAddress
		d.Set(base+"3.2.0", Bytes(mustMAC(s.ChassisMAC)))
	}
	for _, i := range s.Interfaces {
		if i.BridgePort == 0 {
			continue
		}
		n := fmt.Sprint(i.BridgePort)
		d.Set(base+"3.7.1.2."+n, Int(5)) // interfaceName
		d.Set(base+"3.7.1.3."+n, Str(i.Name))
		d.Set(base+"3.7.1.4."+n, Str(i.Descr))
	}
	perPort := map[int]int{}
	for _, n := range s.LLDP {
		port := s.lldpPortNum(n.LocalIf)
		perPort[port]++
		idx := fmt.Sprintf("%d.%d.%d", remTimeMark, port, perPort[port])
		cs, craw := encodeLLDPID(chassisKind, n.ChassisIDType, n.ChassisID)
		ps, praw := encodeLLDPID(portKind, n.PortIDType, n.PortID)
		d.Set(base+"4.1.1.4."+idx, Int(cs))
		d.Set(base+"4.1.1.5."+idx, Bytes(craw))
		d.Set(base+"4.1.1.6."+idx, Int(ps))
		d.Set(base+"4.1.1.7."+idx, Bytes(praw))
		d.Set(base+"4.1.1.8."+idx, Str(n.PortDescr))
		d.Set(base+"4.1.1.9."+idx, Str(n.SysName))
		d.Set(base+"4.1.1.10."+idx, Str(n.SysDescr))
		for _, m := range n.MgmtAddrs {
			ip := netip.MustParseAddr(m)
			sub := 1
			if ip.Is6() {
				sub = 2
			}
			raw := ip.AsSlice()
			parts := make([]string, len(raw))
			for i, b := range raw {
				parts[i] = fmt.Sprint(b)
			}
			k := fmt.Sprintf("%s.%d.%d.%s", idx, sub, len(raw), strings.Join(parts, "."))
			d.Set(base+"4.2.1.3."+k, Int(2)) // lldpRemManAddrIfSubtype: ifIndex
			d.Set(base+"4.2.1.4."+k, Int(0))
			d.Set(base+"4.2.1.5."+k, OID("0.0"))
		}
	}
}

// remTimeMark is the lldpRemTimeMark index every simulated neighbor carries.
const remTimeMark = 1000

func (s Switch) cdp(d *Device) {
	perIf := map[int]int{}
	for _, c := range s.CDP {
		var ifIndex int
		for _, i := range s.Interfaces {
			if i.Name == c.LocalIf {
				ifIndex = i.Index
			}
		}
		if ifIndex == 0 {
			panic("snmpsim: unknown interface " + c.LocalIf + " on " + s.Name)
		}
		perIf[ifIndex]++
		idx := fmt.Sprintf("%d.%d", ifIndex, perIf[ifIndex])
		const base = ".1.3.6.1.4.1.9.9.23.1.2.1.1."
		d.Set(base+"3."+idx, Int(1)) // ip
		d.Set(base+"4."+idx, Bytes(netip.MustParseAddr(c.Address).AsSlice()))
		d.Set(base+"6."+idx, Str(c.DeviceID))
		d.Set(base+"7."+idx, Str(c.DevicePort))
		d.Set(base+"8."+idx, Str(c.Platform))
	}
}

type idKind int

const (
	chassisKind idKind = iota
	portKind
)

var chassisSubtypeNums = map[string]int{"chassis": 1, "ifalias": 2, "port": 3, "mac": 4, "ip": 5, "ifname": 6, "local": 7}
var portSubtypeNums = map[string]int{"ifalias": 1, "port": 2, "mac": 3, "ip": 4, "ifname": 5, "agent": 6, "local": 7}

// encodeLLDPID returns the subtype number and the octets a device reports for an id.
func encodeLLDPID(kind idKind, typ, value string) (int, []byte) {
	nums := chassisSubtypeNums
	if kind == portKind {
		nums = portSubtypeNums
	}
	sub, ok := nums[typ]
	if !ok {
		panic("snmpsim: unknown LLDP id type " + typ)
	}
	switch typ {
	case "mac":
		return sub, mustMAC(value)
	case "ip":
		ip := netip.MustParseAddr(value)
		family := byte(1)
		if ip.Is6() {
			family = 2
		}
		return sub, append([]byte{family}, ip.AsSlice()...)
	}
	return sub, []byte(value)
}

func mustMAC(s string) []byte {
	if s == "" {
		return nil
	}
	hw, err := net.ParseMAC(s)
	if err != nil {
		panic("snmpsim: bad MAC " + s)
	}
	return hw
}

// macIndex renders a MAC as the six decimal sub-identifiers used in FDB row indexes.
func macIndex(s string) string {
	hw := mustMAC(s)
	parts := make([]string, len(hw))
	for i, b := range hw {
		parts[i] = fmt.Sprint(b)
	}
	return strings.Join(parts, ".")
}
