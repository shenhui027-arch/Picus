package snmp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"

	"picus/internal/edgeproto"
	"picus/internal/edgeproto/snmpprofile"
)

const (
	defaultWalkWait = 3 * time.Second
	walkRetries     = 1
	// ifSpeedSaturated is what ifSpeed reports for anything of 4.29 Gbit/s or more.
	ifSpeedSaturated = 4294967295
)

// Walk reads the tables of one device. The system group must be readable or the device counts as
// unreachable and Walk returns an error. After that every table stands alone: a table the device
// does not implement is an empty list, and one that failed (timeout, error) is nil and named in
// Missing, so the caller can tell "nothing there" from "could not read". Walk is snmp.walk: it reads
// the tables of the built-in generic profile and leaves Profile empty, as Edges before 1.0.5 did.
func Walk(ctx context.Context, p edgeproto.SNMPWalkParams) (edgeproto.SNMPDevice, error) {
	dev, err := walk(ctx, p.Address, p.Credential, p.TimeoutMillis, []edgeproto.SNMPProfile{snmpprofile.GenericWire()})
	dev.Profile = ""
	if err == nil {
		fit(&dev)
	}
	return dev, err
}

// WalkProfile reads the system group and walks the tables of the matching profile.
func WalkProfile(ctx context.Context, p edgeproto.SNMPWalkProfileParams) (edgeproto.SNMPDevice, error) {
	if err := snmpprofile.CheckWire(p.Profiles); err != nil {
		return edgeproto.SNMPDevice{}, fmt.Errorf("档案格式不对：%w", err)
	}
	dev, err := walk(ctx, p.Address, p.Credential, p.TimeoutMillis, p.Profiles)
	if err == nil {
		fit(&dev)
	}
	return dev, err
}

func walk(ctx context.Context, address string, credential edgeproto.SNMPCredential, timeoutMillis int, profiles []edgeproto.SNMPProfile) (edgeproto.SNMPDevice, error) {
	dev := edgeproto.SNMPDevice{Address: address}
	host, port, err := splitHostPort(address)
	if err != nil {
		return dev, err
	}
	timeout := defaultWalkWait
	if timeoutMillis > 0 {
		timeout = time.Duration(timeoutMillis) * time.Millisecond
	}
	c, err := dial(ctx, host, port, credential, timeout, walkRetries)
	if err != nil {
		return dev, err
	}
	defer c.close()
	w := &walker{client: c, ctx: ctx}

	if err := w.system(&dev); err != nil {
		return dev, err
	}

	// No profile matches: the platform's generic (it may carry site overrides), else the built-in one.
	picked := snmpprofile.GenericWire()
	if i := snmpprofile.NewMatcher(profiles).Select(dev.SysObjectID, dev.SysDescr); i >= 0 {
		picked = profiles[i]
	} else if j := slices.IndexFunc(profiles, func(p edgeproto.SNMPProfile) bool { return p.Name == snmpprofile.Generic }); j >= 0 {
		picked = profiles[j]
	}
	dev.Profile = picked.Name

	for _, name := range edgeproto.SNMPTables {
		table, ok := picked.Tables[name]
		if !ok {
			continue
		}
		w.truncated = false
		switch name {
		case edgeproto.SNMPTableInterfaces:
			dev.Interfaces, err = w.interfaces(table)
		case edgeproto.SNMPTableAddresses:
			dev.Addresses, err = w.addresses(table)
		case edgeproto.SNMPTableLLDP:
			err = w.lldp(&dev, table)
		case edgeproto.SNMPTableCDP:
			dev.CDPNeighbors, err = w.cdp(table)
		case edgeproto.SNMPTableBridge:
			dev.BridgePorts, err = w.bridgePorts(table)
		case edgeproto.SNMPTableFDB:
			dev.FDB, err = w.fdb(table)
		case edgeproto.SNMPTableARP:
			dev.ARP, err = w.arp(table)
		}
		if err != nil {
			if ctx.Err() != nil {
				return dev, ctx.Err()
			}
			if dev.Missing == nil {
				dev.Missing = map[string]string{}
			}
			dev.Missing[name] = limitString(err.Error())
		}
		if w.truncated {
			dev.Truncated = append(dev.Truncated, name)
		}
	}
	return dev, nil
}

type walker struct {
	*client
	ctx       context.Context
	truncated bool
}

func limitString(s string) string {
	if len(s) <= edgeproto.MaxSNMPStringBytes {
		return s
	}
	n := edgeproto.MaxSNMPStringBytes
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// fit accounts for JSON escaping and nested address lists, which row caps alone cannot bound.
func fit(dev *edgeproto.SNMPDevice) {
	for {
		raw, _ := json.Marshal(dev)
		if len(raw) <= edgeproto.MaxSNMPResponseBytes {
			break
		}
		tables := []struct {
			name  string
			value any
			cut   func()
		}{
			{"interfaces", dev.Interfaces, func() { dev.Interfaces = dev.Interfaces[:len(dev.Interfaces)/2] }},
			{"addresses", dev.Addresses, func() { dev.Addresses = dev.Addresses[:len(dev.Addresses)/2] }},
			{"lldp", dev.LLDPPorts, func() { dev.LLDPPorts = dev.LLDPPorts[:len(dev.LLDPPorts)/2] }},
			{"lldp", dev.LLDPNeighbors, func() { dev.LLDPNeighbors = dev.LLDPNeighbors[:len(dev.LLDPNeighbors)/2] }},
			{"cdp", dev.CDPNeighbors, func() { dev.CDPNeighbors = dev.CDPNeighbors[:len(dev.CDPNeighbors)/2] }},
			{"bridge", dev.BridgePorts, func() { dev.BridgePorts = dev.BridgePorts[:len(dev.BridgePorts)/2] }},
			{"fdb", dev.FDB, func() { dev.FDB = dev.FDB[:len(dev.FDB)/2] }},
			{"arp", dev.ARP, func() { dev.ARP = dev.ARP[:len(dev.ARP)/2] }},
		}
		longest, size := 0, 0
		for i, table := range tables {
			raw, _ := json.Marshal(table.value)
			if len(raw) > size {
				longest, size = i, len(raw)
			}
		}
		tables[longest].cut()
		if name := tables[longest].name; !slices.Contains(dev.Truncated, name) {
			dev.Truncated = append(dev.Truncated, name)
		}
	}
	slices.Sort(dev.Truncated)
}

// row is one cell of a walked column: Index is the rest of the OID after the column's.
type row struct {
	Index string
	PDU   gosnmp.SnmpPDU
}

// errStop ends a column walk early without it being an error.
var errStop = errors.New("stop")

// each walks one column with GETBULK and calls fn for every cell, in OID order.
func (w *walker) each(root string, limit int, fn func(row) error) error {
	root = dottedOID(root)
	n := 0
	err := w.g.BulkWalk(root, func(p gosnmp.SnmpPDU) error {
		if n >= limit {
			w.truncated = true
			return errStop
		}
		n++
		return fn(row{Index: strings.TrimPrefix(p.Name, root+"."), PDU: p})
	})
	switch {
	case err == nil, errors.Is(err, errStop):
		return nil
	case w.ctx.Err() != nil:
		return w.ctx.Err()
	}
	return w.fail(w.ctx, err)
}

// dottedOID matches the leading dot in gosnmp response OIDs.
func dottedOID(oid string) string { return "." + strings.TrimPrefix(oid, ".") }

// column bounds input before decoding, so malformed rows cannot make a walk unbounded.
func (w *walker) column(root string, limit int) ([]row, error) {
	var rows []row
	err := w.each(root, limit, func(r row) error { rows = append(rows, r); return nil })
	return rows, err
}

// columns reads several columns of one table into maps by row index, and returns the row indexes
// of the first column in OID order.
func (w *walker) columns(limit int, roots ...string) (order []string, cols []map[string]gosnmp.SnmpPDU, err error) {
	for i, root := range roots {
		rows, err := w.column(root, limit)
		if err != nil {
			return nil, nil, err
		}
		m := make(map[string]gosnmp.SnmpPDU, len(rows))
		for _, r := range rows {
			m[r.Index] = r.PDU
			if i == 0 {
				order = append(order, r.Index)
			}
		}
		cols = append(cols, m)
	}
	return order, cols, nil
}

func (w *walker) system(dev *edgeproto.SNMPDevice) error {
	pkt, err := w.g.Get([]string{oidSysDescr, oidSysObjectID, oidSysName, oidSysServices})
	if err != nil {
		return fmt.Errorf("设备没有应答：%w", w.fail(w.ctx, err))
	}
	if pkt.Error != gosnmp.NoError {
		return fmt.Errorf("设备拒绝读取系统组：%s", pkt.Error)
	}
	got := false
	for _, v := range pkt.Variables {
		switch v.Type {
		case gosnmp.NoSuchObject, gosnmp.NoSuchInstance, gosnmp.EndOfMibView, gosnmp.Null:
			continue
		}
		got = true
		switch v.Name {
		case oidSysDescr:
			dev.SysDescr = limitString(text(v))
		case oidSysObjectID:
			dev.SysObjectID = limitString(oidValue(v))
		case oidSysName:
			dev.SysName = limitString(text(v))
		case oidSysServices:
			if n, ok := integer(v); ok {
				s := int(n)
				dev.SysServices = &s
			}
		}
	}
	if !got {
		return errors.New("设备没有返回系统组")
	}
	return nil
}

// ---- interfaces ----

func (w *walker) interfaces(table edgeproto.SNMPProfileTable) ([]edgeproto.SNMPInterface, error) {
	order, cols, err := w.columns(edgeproto.MaxSNMPInterfaces, table.Columns["descr"], table.Columns["type"],
		table.Columns["phys_address"], table.Columns["oper_status"], table.Columns["speed"], table.Columns["name"],
		table.Columns["alias"], table.Columns["high_speed"])
	if err != nil {
		return nil, err
	}
	descr, typ, phys, oper, speed, name, alias, high := cols[0], cols[1], cols[2], cols[3], cols[4], cols[5], cols[6], cols[7]
	out := []edgeproto.SNMPInterface{}
	for _, idx := range order {
		n, err := strconv.Atoi(idx)
		if err != nil {
			continue
		}
		it := edgeproto.SNMPInterface{
			Index: n, Descr: limitString(text(descr[idx])), Name: limitString(text(name[idx])), Alias: limitString(text(alias[idx])),
			MAC: macText(octets(phys[idx])),
		}
		if v, ok := integer(typ[idx]); ok {
			it.Type = int(v)
		}
		if v, ok := integer(oper[idx]); ok {
			up := table.Enums["oper_status"][int(v)] == "up"
			it.OperUp = &up
		}
		it.SpeedMbps = speedMbps(high[idx], speed[idx])
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

// speedMbps prefers ifHighSpeed (Mbit/s). ifSpeed (bit/s) is the fallback for devices without
// ifXTable, unless it saturated. A speed of 0 on both is "not reported", not a 0 Mbit/s link.
func speedMbps(high, low gosnmp.SnmpPDU) *int64 {
	if v, ok := integer(high); ok && v > 0 {
		return &v
	}
	if v, ok := integer(low); ok && v > 0 && v < ifSpeedSaturated {
		m := v / 1_000_000
		return &m
	}
	return nil
}

func (w *walker) addresses(table edgeproto.SNMPProfileTable) ([]edgeproto.SNMPAddress, error) {
	rows, err := w.column(table.Columns["if_index"], edgeproto.MaxSNMPAddresses)
	if err != nil {
		return nil, err
	}
	out := []edgeproto.SNMPAddress{}
	for _, r := range rows {
		ip, ok := ipv4FromIndex(r.Index)
		ifi, ok2 := integer(r.PDU)
		if ok && ok2 {
			out = append(out, edgeproto.SNMPAddress{IP: ip, IfIndex: int(ifi)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return addrLess(out[i].IP, out[j].IP) })
	return out, nil
}

func (w *walker) arp(table edgeproto.SNMPProfileTable) ([]edgeproto.SNMPARPEntry, error) {
	out := []edgeproto.SNMPARPEntry{}
	err := w.each(table.Columns["phys_address"], edgeproto.MaxSNMPARPEntries, func(r row) error {
		// Index: ifIndex . a . b . c . d
		ifi, rest, ok := strings.Cut(r.Index, ".")
		ip, ok2 := ipv4FromIndex(rest)
		n, err := strconv.Atoi(ifi)
		mac := macText(octets(r.PDU)) // an incomplete entry has an empty address
		if !ok || !ok2 || err != nil || mac == "" {
			return nil
		}
		out = append(out, edgeproto.SNMPARPEntry{IP: ip, MAC: mac, IfIndex: n})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IP != out[j].IP {
			return addrLess(out[i].IP, out[j].IP)
		}
		return out[i].IfIndex < out[j].IfIndex
	})
	return out, nil
}

// ---- LLDP / CDP ----

func (w *walker) lldp(dev *edgeproto.SNMPDevice, table edgeproto.SNMPProfileTable) error {
	chassisTypes, portTypes := table.Enums["chassis_id_subtype"], table.Enums["port_id_subtype"]
	// Local chassis id: a plain GET of two scalars. A device without LLDP answers noSuchObject.
	chassis := ""
	pkt, err := w.g.Get([]string{
		dottedOID(table.Columns["loc_chassis_id_subtype"]) + ".0",
		dottedOID(table.Columns["loc_chassis_id"]) + ".0",
	})
	if err != nil {
		return w.fail(w.ctx, err)
	}
	if len(pkt.Variables) == 2 {
		if sub, ok := integer(pkt.Variables[0]); ok {
			if raw := octets(pkt.Variables[1]); raw != nil {
				_, chassis = decodeLLDPID(chassisTypes, int(sub), raw)
			}
		}
	}

	_, lp, err := w.columns(edgeproto.MaxSNMPInterfaces, table.Columns["loc_port_id_subtype"], table.Columns["loc_port_id"], table.Columns["loc_port_desc"])
	if err != nil {
		return err
	}
	ports := []edgeproto.SNMPLLDPPort{}
	for idx, sub := range lp[0] {
		n, err := strconv.Atoi(idx)
		if err != nil {
			continue
		}
		st, _ := integer(sub)
		typ, id := decodeLLDPID(portTypes, int(st), octets(lp[1][idx]))
		ports = append(ports, edgeproto.SNMPLLDPPort{PortNum: n, PortID: limitString(id), PortIDType: typ, PortDescr: limitString(text(lp[2][idx]))})
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].PortNum < ports[j].PortNum })

	order, rem, err := w.columns(edgeproto.MaxSNMPNeighbors, table.Columns["rem_chassis_id"], table.Columns["rem_chassis_id_subtype"], table.Columns["rem_port_id_subtype"],
		table.Columns["rem_port_id"], table.Columns["rem_port_desc"], table.Columns["rem_sys_name"], table.Columns["rem_sys_desc"])
	if err != nil {
		return err
	}
	mgmt, err := w.mgmtAddresses(table.Columns["rem_man_addr_if_subtype"])
	if err != nil {
		return err
	}
	neighbors := []edgeproto.SNMPLLDPNeighbor{}
	for _, idx := range order {
		// Index: lldpRemTimeMark . lldpRemLocalPortNum . lldpRemIndex
		parts := strings.Split(idx, ".")
		if len(parts) != 3 {
			continue
		}
		local, err := strconv.Atoi(parts[1])
		if err != nil {
			continue
		}
		cs, _ := integer(rem[1][idx])
		ps, _ := integer(rem[2][idx])
		n := edgeproto.SNMPLLDPNeighbor{
			LocalPortNum: local, PortDescr: limitString(text(rem[4][idx])), SysName: limitString(text(rem[5][idx])), SysDescr: limitString(text(rem[6][idx])),
			ManagementAddresses: []string{},
		}
		n.ChassisIDType, n.ChassisID = decodeLLDPID(chassisTypes, int(cs), octets(rem[0][idx]))
		n.PortIDType, n.PortID = decodeLLDPID(portTypes, int(ps), octets(rem[3][idx]))
		n.ChassisID, n.PortID = limitString(n.ChassisID), limitString(n.PortID)
		if a := mgmt[idx]; len(a) > 0 {
			n.ManagementAddresses = a
		}
		neighbors = append(neighbors, n)
	}
	sort.SliceStable(neighbors, func(i, j int) bool {
		if neighbors[i].LocalPortNum != neighbors[j].LocalPortNum {
			return neighbors[i].LocalPortNum < neighbors[j].LocalPortNum
		}
		return neighbors[i].ChassisID < neighbors[j].ChassisID
	})
	dev.LLDPChassisID, dev.LLDPPorts, dev.LLDPNeighbors = limitString(chassis), ports, neighbors
	return nil
}

// mgmtAddresses reads lldpRemManAddrTable. The address lives in the row index:
// timeMark . localPort . remIndex . addrSubtype . length . address bytes. Only IPv4 (1) and IPv6 (2)
// addresses are kept. The result is keyed by the neighbor's "timeMark.localPort.remIndex".
func (w *walker) mgmtAddresses(root string) (map[string][]string, error) {
	out := map[string][]string{}
	err := w.each(root, edgeproto.MaxSNMPNeighbors, func(r row) error {
		parts := strings.Split(r.Index, ".")
		if len(parts) < 5 {
			return nil
		}
		sub, err1 := strconv.Atoi(parts[3])
		length, err2 := strconv.Atoi(parts[4])
		if err1 != nil || err2 != nil || length < 0 || len(parts) != 5+length {
			return nil
		}
		raw := make([]byte, length)
		for i, s := range parts[5:] {
			b, err := strconv.ParseUint(s, 10, 8)
			if err != nil {
				return nil
			}
			raw[i] = byte(b)
		}
		if (sub == 1 && length == 4) || (sub == 2 && length == 16) {
			if ip, ok := netip.AddrFromSlice(raw); ok {
				key := strings.Join(parts[:3], ".")
				out[key] = append(out[key], ip.String())
			}
		}
		return nil
	})
	return out, err
}

func (w *walker) cdp(table edgeproto.SNMPProfileTable) ([]edgeproto.SNMPCDPNeighbor, error) {
	order, c, err := w.columns(edgeproto.MaxSNMPNeighbors, table.Columns["device_id"], table.Columns["device_port"],
		table.Columns["platform"], table.Columns["address_type"], table.Columns["address"])
	if err != nil {
		return nil, err
	}
	out := []edgeproto.SNMPCDPNeighbor{}
	for _, idx := range order {
		// Index: cdpCacheIfIndex . cdpCacheDeviceIndex
		ifs, _, _ := strings.Cut(idx, ".")
		n, err := strconv.Atoi(ifs)
		if err != nil {
			continue
		}
		out = append(out, edgeproto.SNMPCDPNeighbor{
			IfIndex: n, DeviceID: limitString(text(c[0][idx])), DevicePort: limitString(text(c[1][idx])), Platform: limitString(text(c[2][idx])),
			Address: cdpAddress(table.Enums["address_type"], c[3][idx], c[4][idx]),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].IfIndex < out[j].IfIndex })
	return out, nil
}

// cdpAddress decodes IPv4 and IPv6 addresses of the advertised type and length.
func cdpAddress(names map[int]string, typ, addr gosnmp.SnmpPDU) string {
	t, ok := integer(typ)
	if !ok {
		return ""
	}
	kind := names[int(t)]
	b := octets(addr)
	if (kind == "ipv4" && len(b) == 4) || (kind == "ipv6" && len(b) == 16) {
		if ip, ok := netip.AddrFromSlice(b); ok {
			return ip.String()
		}
	}
	return ""
}

// ---- bridge ----

func (w *walker) bridgePorts(table edgeproto.SNMPProfileTable) ([]edgeproto.SNMPBridgePort, error) {
	rows, err := w.column(table.Columns["port_if_index"], edgeproto.MaxSNMPBridgePorts)
	if err != nil {
		return nil, err
	}
	out := []edgeproto.SNMPBridgePort{}
	for _, r := range rows {
		port, err := strconv.Atoi(r.Index)
		ifi, ok := integer(r.PDU)
		if err == nil && ok {
			out = append(out, edgeproto.SNMPBridgePort{Port: port, IfIndex: int(ifi)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out, nil
}

// fdb reads the forwarding table: the VLAN-aware Q-BRIDGE table first, the VLAN-unaware BRIDGE one
// when that is empty. Only learned entries count; when the status column cannot be read every
// entry is taken. More than MaxFDBEntries are cut and flagged.
func (w *walker) fdb(table edgeproto.SNMPProfileTable) ([]edgeproto.SNMPFDBEntry, error) {
	status := table.Enums["status"]
	out, err := w.fdbTable(table.Columns["dot1q_port"], table.Columns["dot1q_status"], status, true)
	if err != nil || len(out) > 0 {
		return out, err
	}
	return w.fdbTable(table.Columns["dot1d_port"], table.Columns["dot1d_status"], status, false)
}

func (w *walker) fdbTable(portRoot, statusRoot string, names map[int]string, withVLAN bool) ([]edgeproto.SNMPFDBEntry, error) {
	// The status column is a filter only; failing to read it is not a reason to give up the table.
	status := map[string]int64{}
	if err := w.each(statusRoot, edgeproto.MaxFDBEntries, func(r row) error {
		if v, ok := integer(r.PDU); ok {
			status[r.Index] = v
		}
		return nil
	}); err != nil {
		if w.ctx.Err() != nil {
			return nil, err
		}
		status = map[string]int64{}
	}

	out := []edgeproto.SNMPFDBEntry{}
	err := w.each(portRoot, edgeproto.MaxFDBEntries, func(r row) error {
		if st, ok := status[r.Index]; ok && names[int(st)] != "learned" {
			return nil
		}
		port, ok := integer(r.PDU)
		if !ok || port <= 0 { // 0 = learned on no known port
			return nil
		}
		vlan, macParts := 0, strings.Split(r.Index, ".")
		if withVLAN {
			if len(macParts) != 7 {
				return nil
			}
			vlan, _ = strconv.Atoi(macParts[0])
			macParts = macParts[1:]
		}
		mac, ok := macFromIndex(macParts)
		if !ok {
			return nil
		}
		out = append(out, edgeproto.SNMPFDBEntry{MAC: mac, Port: int(port), VLAN: vlan})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].VLAN != out[j].VLAN {
			return out[i].VLAN < out[j].VLAN
		}
		return out[i].MAC < out[j].MAC
	})
	return out, nil
}

// ---- index helpers ----

func macFromIndex(parts []string) (string, bool) {
	if len(parts) != 6 {
		return "", false
	}
	b := make([]byte, 6)
	for i, s := range parts {
		v, err := strconv.ParseUint(s, 10, 8)
		if err != nil {
			return "", false
		}
		b[i] = byte(v)
	}
	return macText(b), true
}

func ipv4FromIndex(index string) (string, bool) {
	ip, err := netip.ParseAddr(index)
	if err != nil || !ip.Is4() {
		return "", false
	}
	return ip.String(), true
}

// addrLess orders dotted IPv4 strings numerically.
func addrLess(a, b string) bool {
	x, _ := netip.ParseAddr(a)
	y, _ := netip.ParseAddr(b)
	return x.Compare(y) < 0
}
