package edge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	psnet "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"

	"picus/internal/edgeproto"
)

// What a host sees of its own network, for the topology map: which ports it serves, who talks to
// it, which neighbors its ARP table has and what the switch next to it announced over LLDP.
//
// Everything here is read-only and answers the "topology.observe" request, which takes no
// parameters: the server cannot steer what is read. The Edge does not execute commands from the
// server. The only external program it starts is lldpcli, with fixed arguments and no shell, to
// read what the local lldpd already knows. Each section is collected on its own; one that cannot
// be read is left nil and named in HostObservation.Missing with the reason.
const (
	observeDeadline = 15 * time.Second
	lldpcliDeadline = 5 * time.Second
	procARPPath     = "/proc/net/arp"
)

// collectTopology reads this machine's listeners, connections, ARP table, LLDP neighbors and, when
// the owner allows it, containers under one overall deadline. The encoded result does not exceed
// edgeproto.MaxObservationBytes.
func collectTopology(ctx context.Context, containers ContainerConfig, results *outcomes, history *tcpRTTHistory) edgeproto.HostObservation {
	ctx, cancel := context.WithTimeout(ctx, observeDeadline)
	defer cancel()
	obs := edgeproto.HostObservation{At: time.Now().UTC()}
	c := &collector{obs: &obs, outcomes: results, proc: hostProc}
	c.ids = newServiceIdentities(c.proc)
	c.scan = scanProcesses(ctx, c.proc)

	c.sockets(ctx)
	c.arp()
	c.lldp(ctx)
	if history != nil {
		obs.TCPRTTHistory = history.observations(time.Now().UTC(), c.scan)
		for len(obs.TCPRTTHistory) > 0 {
			data, _ := json.Marshal(obs)
			if len(data) <= edgeproto.MaxObservationBytes {
				break
			}
			obs.TCPRTTHistory = obs.TCPRTTHistory[:len(obs.TCPRTTHistory)-1]
		}
	}
	c.containers(ctx, containers)
	if c.ids.denied != nil {
		c.incomplete("services", edgeproto.IncompletePermissionDenied+": "+c.ids.denied.Error())
	}
	return obs
}

type collector struct {
	obs      *edgeproto.HostObservation
	outcomes *outcomes
	// proc, scan and ids are shared by the socket tables and the containers section.
	proc procReader
	scan *procScan
	ids  *serviceIdentities
}

func (c *collector) missing(section, why string) {
	if c.obs.Missing == nil {
		c.obs.Missing = map[string]string{}
	}
	c.obs.Missing[section] = why
}

func (c *collector) incomplete(section, why string) {
	if c.obs.Incomplete == nil {
		c.obs.Incomplete = map[string]string{}
	}
	c.obs.Incomplete[section] = why
}

func (c *collector) truncated(section string, dropped int) {
	if dropped <= 0 {
		return
	}
	if c.obs.Truncated == nil {
		c.obs.Truncated = map[string]int{}
	}
	c.obs.Truncated[section] = dropped
}

// sock is one socket in the shape the folding rules need.
type sock struct {
	proto          string // "tcp" or "udp"
	status         string // "LISTEN", "ESTABLISHED", ...
	local, remote  netip.Addr
	lport, rport   uint16
	pid            int32
	hasRemoteEntry bool
	// scope is the socket's NetScope; container the container of its holder, if any.
	scope, container string
}

func (c *collector) sockets(ctx context.Context) {
	stats, err := psnet.ConnectionsWithContext(ctx, "inet")
	if err != nil {
		why := edgeproto.MissingReadFailed + ": " + err.Error()
		c.missing("listeners", why)
		c.missing("connections", why)
		return
	}
	socks := make([]sock, 0, len(stats))
	for _, s := range stats {
		if sk, ok := toSock(s); ok {
			socks = append(socks, sk)
		}
	}
	names := newProcessNames(ctx)
	// Only attach containers whose processes were verified in the host network namespace.
	for i := range socks {
		socks[i].container = c.scan.hostContainerOf[socks[i].pid]
	}
	listeners, hostDropped := buildListeners(socks, names.name, edgeproto.MaxListeners)
	// The host's own listeners first, then those inside its containers; one cap over both.
	nsListeners, nsSocks := namespaceSockets(ctx, c.proc, c.scan, names.name)
	listeners = append(listeners, nsListeners...)
	if c.scan.denied != nil {
		c.outcomes.fail(edgeproto.CapTopologyProcesses, edgeproto.StateDegraded, edgeproto.ReasonPermissionDenied, c.scan.denied.Error())
	} else if ctx.Err() == nil {
		c.outcomes.ok(edgeproto.CapTopologyProcesses)
	}
	for _, section := range []string{"listeners", "connections"} {
		switch {
		case c.scan.cut:
			c.incomplete(section, edgeproto.IncompleteDeadline)
		case c.scan.socketLimited || section == "listeners" && c.scan.udpLimited:
			c.incomplete(section, edgeproto.IncompleteSocketTableLimit)
		case c.scan.denied != nil:
			c.incomplete(section, edgeproto.IncompletePermissionDenied+": "+c.scan.denied.Error())
		}
	}
	listeners, dropped := capList(listeners, edgeproto.MaxListeners)
	for i := range listeners {
		listeners[i].Service = c.ids.listener(listeners[i].PID)
	}
	c.obs.Listeners = listeners
	c.truncated("listeners", hostDropped+dropped)
	conns, dropped := foldConnections(append(socks, nsSocks...), names.name, edgeproto.MaxConnections)
	// Destinations describe a placement. Repeating them on every outbound
	// connection can crowd unrelated peers out of the observation budget.
	identities := make(map[int32]*edgeproto.ServiceIdentity)
	for i := range conns {
		pid := conns[i].PID
		id, known := identities[pid]
		if !known {
			id = c.ids.of(pid)
			if id != nil && id.OTLPTargets != [3]edgeproto.OTLPTarget{} {
				bare := *id
				bare.OTLPTargets = [3]edgeproto.OTLPTarget{}
				id = &bare
			}
			identities[pid] = id
		}
		conns[i].Service = id
	}
	conns, cut := capConnectionBytes(conns, edgeproto.MaxConnectionsBytes)
	c.obs.Connections = conns
	c.truncated("connections", dropped+cut)
}

func toSock(s psnet.ConnectionStat) (sock, bool) {
	var proto string
	switch s.Type {
	case 1: // SOCK_STREAM
		proto = "tcp"
	case 2: // SOCK_DGRAM
		proto = "udp"
	default:
		return sock{}, false
	}
	local, err := netip.ParseAddr(s.Laddr.IP)
	if err != nil || s.Laddr.Port > 65535 || s.Raddr.Port > 65535 {
		return sock{}, false
	}
	sk := sock{
		proto: proto, status: strings.ToUpper(s.Status), local: local.Unmap(),
		lport: uint16(s.Laddr.Port), rport: uint16(s.Raddr.Port), pid: s.Pid,
	}
	if remote, err := netip.ParseAddr(s.Raddr.IP); err == nil {
		sk.remote = remote.Unmap()
		sk.hasRemoteEntry = true
	}
	return sk, true
}

// buildListeners keeps LISTEN TCP sockets and UDP sockets bound to a port without a peer. The same
// socket can show up several times (SO_REUSEPORT workers), so entries are folded by protocol,
// address and port, keeping the lowest known PID. The result is sorted and cut at max; dropped
// says how many entries the cut removed.
func buildListeners(socks []sock, procName func(pid int32) string, max int) ([]edgeproto.Listener, int) {
	type key struct {
		proto string
		addr  netip.Addr
		port  uint16
	}
	seen := map[key]int{}
	out := []edgeproto.Listener{}
	for _, s := range socks {
		switch {
		case s.proto == "tcp" && s.status == "LISTEN":
		case s.proto == "udp" && s.lport != 0 && s.rport == 0:
		default:
			continue
		}
		k := key{s.proto, s.local, s.lport}
		i, dup := seen[k]
		if !dup {
			i = len(out)
			seen[k] = i
			out = append(out, edgeproto.Listener{Protocol: s.proto, Address: s.local.String(), Port: s.lport})
		}
		if l := &out[i]; s.pid > 0 && (l.PID == 0 || s.pid < l.PID) {
			l.PID, l.Process = s.pid, procName(s.pid)
			l.Container, l.NetScope = s.container, s.scope
			l.HostNetwork = s.container != "" && s.scope == edgeproto.NetScopeHost
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		return a.Address < b.Address
	})
	return capList(out, max)
}

// foldConnections turns ESTABLISHED TCP sockets, of the host and of the containers' namespaces,
// into Connection entries. A socket whose local port a TCP socket of the same scope listens on is
// an inbound connection, folded by scope, local address, listening port and peer address; anything
// else is outbound, folded by scope, local address, peer address, peer port and process.
// Loopback-to-loopback connections and connections from an address to itself are kept and marked
// Local. Each entry carries LocalAddr, NetScope and the Container of the process it names. The
// busiest entries survive the cut at max.
func foldConnections(socks []sock, procName func(pid int32) string, max int) ([]edgeproto.Connection, int) {
	listening := map[string]map[uint16]bool{}
	for _, s := range socks {
		if s.proto == "tcp" && s.status == "LISTEN" {
			if listening[s.scope] == nil {
				listening[s.scope] = map[uint16]bool{}
			}
			listening[s.scope][s.lport] = true
		}
	}
	type key struct {
		inbound bool
		scope   string
		local   netip.Addr
		lport   uint16
		remote  netip.Addr
		rport   uint16
		pid     int32
	}
	index := map[key]int{}
	out := []edgeproto.Connection{}
	for _, s := range socks {
		if s.proto != "tcp" || s.status != "ESTABLISHED" || !s.hasRemoteEntry || s.remote.IsUnspecified() {
			continue
		}
		k := key{scope: s.scope, local: s.local, remote: s.remote}
		if listening[s.scope][s.lport] {
			k.inbound, k.lport = true, s.lport // the peer's ephemeral port and the worker's PID say nothing
		} else {
			k.rport, k.pid = s.rport, s.pid
		}
		if i, dup := index[k]; dup {
			out[i].Count++
			if c := &out[i]; k.inbound && s.pid > 0 && (c.PID == 0 || s.pid < c.PID) {
				c.PID, c.Process = s.pid, procName(s.pid)
				c.Container = s.container
			}
			continue
		}
		c := edgeproto.Connection{
			Inbound: k.inbound, LocalPort: k.lport, RemoteAddr: s.remote.String(), RemotePort: k.rport, Count: 1,
			LocalAddr: s.local.String(), NetScope: s.scope, Container: s.container,
			Local: s.local.IsLoopback() && s.remote.IsLoopback() || s.local == s.remote,
		}
		if s.pid > 0 {
			c.PID, c.Process = s.pid, procName(s.pid)
		}
		index[k] = len(out)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Count != b.Count:
			return a.Count > b.Count
		case a.Inbound != b.Inbound:
			return a.Inbound
		case a.LocalPort != b.LocalPort:
			return a.LocalPort < b.LocalPort
		case a.RemoteAddr != b.RemoteAddr:
			return a.RemoteAddr < b.RemoteAddr
		case a.RemotePort != b.RemotePort:
			return a.RemotePort < b.RemotePort
		case a.NetScope != b.NetScope:
			return a.NetScope < b.NetScope
		case a.LocalAddr != b.LocalAddr:
			return a.LocalAddr < b.LocalAddr
		}
		return a.PID < b.PID
	})
	return capList(out, max)
}

// capConnectionBytes keeps the longest prefix of list (busiest first) whose JSON encoding fits
// budget bytes, as capContainers does; dropped is how many entries were cut.
func capConnectionBytes(list []edgeproto.Connection, budget int) (kept []edgeproto.Connection, dropped int) {
	if len(list) == 0 {
		return list, 0
	}
	if budget <= 0 {
		return list[:0], len(list)
	}
	if data, _ := json.Marshal(list); len(data) <= budget {
		return list, 0
	}
	low, high := 0, len(list)-1
	for low < high {
		mid := (low + high + 1) / 2
		data, _ := json.Marshal(list[:mid])
		if len(data) <= budget {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return list[:low], len(list) - low
}

func capList[T any](list []T, max int) ([]T, int) {
	if len(list) <= max {
		return list, 0
	}
	return list[:max], len(list) - max
}

// processNames resolves PIDs to process names once each. A process that cannot be read (gone, or
// owned by someone this user may not inspect) has an empty name: the name is never guessed.
type processNames struct {
	ctx   context.Context
	cache map[int32]string
}

func newProcessNames(ctx context.Context) *processNames {
	return &processNames{ctx: ctx, cache: map[int32]string{}}
}

func (p *processNames) name(pid int32) string {
	if n, ok := p.cache[pid]; ok {
		return n
	}
	var name string
	if pr, err := process.NewProcessWithContext(p.ctx, pid); err == nil {
		name, _ = pr.NameWithContext(p.ctx)
		// A JVM is named after what it runs; the rest of the command line is never kept.
		if name == "java" {
			if args, err := pr.CmdlineSliceWithContext(p.ctx); err == nil {
				if program := javaProgram(args); program != "" {
					name = program
				}
			}
		}
	}
	p.cache[pid] = name
	return name
}

func (c *collector) arp() {
	if runtime.GOOS != "linux" {
		c.missing("arp", edgeproto.MissingUnsupportedOS)
		return
	}
	f, err := os.Open(procARPPath)
	if err != nil {
		c.missing("arp", edgeproto.MissingReadFailed+": "+err.Error())
		return
	}
	defer f.Close()
	entries, err := parseARP(f)
	if err != nil {
		c.missing("arp", edgeproto.MissingParseFailed+": "+err.Error())
		return
	}
	entries, dropped := capList(entries, edgeproto.MaxARPEntries)
	c.obs.ARP = entries
	c.truncated("arp", dropped)
}

// parseARP reads the format of /proc/net/arp:
//
//	IP address       HW type     Flags       HW address            Mask     Device
//	192.168.1.1      0x1         0x2         aa:bb:cc:dd:ee:ff     *        eth0
//
// Only complete entries (flag 0x2) with a real MAC are kept; the result is sorted by IP.
func parseARP(r io.Reader) ([]edgeproto.ARPEntry, error) {
	const flagComplete = 0x2
	out := []edgeproto.ARPEntry{}
	seen := map[[2]string]bool{}
	sc := bufio.NewScanner(r)
	first := true
	for sc.Scan() {
		if first { // header
			first = false
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) < 6 {
			continue
		}
		flags, err := strconv.ParseUint(strings.TrimPrefix(f[2], "0x"), 16, 32)
		if err != nil || flags&flagComplete == 0 {
			continue
		}
		ip, err := netip.ParseAddr(f[0])
		if err != nil {
			continue
		}
		hw, err := net.ParseMAC(f[3])
		if err != nil || len(hw) != 6 || isZeroMAC(hw) {
			continue
		}
		e := edgeproto.ARPEntry{IP: ip.String(), MAC: hw.String(), Interface: f[5]}
		if k := [2]string{e.IP, e.Interface}; !seen[k] {
			seen[k] = true
			out = append(out, e)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := netip.ParseAddr(out[i].IP)
		b, _ := netip.ParseAddr(out[j].IP)
		if c := a.Compare(b); c != 0 {
			return c < 0
		}
		return out[i].Interface < out[j].Interface
	})
	return out, nil
}

func isZeroMAC(hw net.HardwareAddr) bool {
	for _, b := range hw {
		if b != 0 {
			return false
		}
	}
	return true
}

// ---- LLDP ----

func (c *collector) lldp(ctx context.Context) {
	path := theHost().Program("lldpcli")
	if path == "" {
		// systemd-networkd keeps neighbor frames under /run/systemd/netif/lldp, but reading them is
		// not implemented: the file format was not verified against the systemd source.
		c.missing("lldp", edgeproto.MissingLLDPNotFound)
		c.outcomes.fail(edgeproto.CapTopologyLLDP, edgeproto.StateUnavailable, edgeproto.ReasonMissingDependency, "找不到 lldpcli")
		return
	}
	round := ctx // the whole observation's deadline: running out of it says nothing about lldpd
	ctx, cancel := context.WithTimeout(ctx, lldpcliDeadline)
	defer cancel()
	// Fixed program, fixed arguments, no shell: nothing in here comes from the server.
	cmd := exec.CommandContext(ctx, path, "-f", "json0", "show", "neighbors", "details")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		detail := firstLine(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		reason := edgeproto.ReasonTemporaryFailure
		if errors.Is(err, os.ErrNotExist) {
			reason = edgeproto.ReasonMissingDependency
		}
		if round.Err() == nil {
			c.outcomes.fail(edgeproto.CapTopologyLLDP, edgeproto.StateUnavailable, reason, detail)
		}
		why := detail
		if ctx.Err() != nil {
			why = ctx.Err().Error()
		}
		c.missing("lldp", edgeproto.MissingCommandFailed+": "+why)
		return
	}
	neighbors, err := parseLLDPCLI(stdout.Bytes())
	if err != nil {
		c.missing("lldp", edgeproto.MissingParseFailed+": "+err.Error())
		c.outcomes.fail(edgeproto.CapTopologyLLDP, edgeproto.StateUnavailable, edgeproto.ReasonTemporaryFailure, err.Error())
		return
	}
	c.outcomes.ok(edgeproto.CapTopologyLLDP)
	c.obs.LLDP = neighbors
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	line, _, _ := strings.Cut(s, "\n")
	if len(line) > 200 {
		line = strings.ToValidUTF8(line[:200], "") + "…"
	}
	return line
}

// lldpdMany is a list in lldpd json0 output, where every element is wrapped in an array.
type lldpdMany[T any] []T

// lldpdValue is a {"type": ..., "value": ...} leaf; a bare string or number counts as a value.
type lldpdValue struct{ Type, Value string }

func (v *lldpdValue) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '{' {
		var o struct {
			Type  json.RawMessage `json:"type"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(b, &o); err != nil {
			return err
		}
		v.Type, v.Value = scalar(o.Type), scalar(o.Value)
		return nil
	}
	v.Value = scalar(b)
	return nil
}

func scalar(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	if raw[0] == '{' || raw[0] == '[' {
		return ""
	}
	return string(raw)
}

type lldpdDoc struct {
	LLDP lldpdMany[struct {
		Interface lldpdMany[lldpdIface] `json:"interface"`
	}] `json:"lldp"`
}

type lldpdIface struct {
	Name    string                  `json:"name"`
	Chassis lldpdMany[lldpdChassis] `json:"chassis"`
	Port    lldpdMany[lldpdPort]    `json:"port"`
}

type lldpdChassis struct {
	ID     lldpdMany[lldpdValue] `json:"id"`
	Name   lldpdMany[lldpdValue] `json:"name"`
	Descr  lldpdMany[lldpdValue] `json:"descr"`
	MgmtIP lldpdMany[lldpdValue] `json:"mgmt-ip"`
}

type lldpdPort struct {
	ID    lldpdMany[lldpdValue] `json:"id"`
	Descr lldpdMany[lldpdValue] `json:"descr"`
}

func (l lldpdMany[T]) first() (t T) {
	if len(l) > 0 {
		return l[0]
	}
	return t
}

// parseLLDPCLI reads the output of `lldpcli -f json0 show neighbors details`. The result is sorted
// by local interface and chassis id, and is never nil on success.
func parseLLDPCLI(data []byte) ([]edgeproto.LLDPNeighbor, error) {
	var doc lldpdDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	out := []edgeproto.LLDPNeighbor{}
	for _, group := range doc.LLDP {
		for _, iface := range group.Interface {
			for _, ch := range iface.Chassis {
				n := edgeproto.LLDPNeighbor{LocalInterface: iface.Name, ManagementAddresses: []string{}}
				id := ch.ID.first()
				n.ChassisIDType, n.ChassisID = normalizeLLDPID(id.Type, id.Value)
				n.SystemName = strings.TrimSpace(ch.Name.first().Value)
				n.SystemDescription = strings.TrimSpace(ch.Descr.first().Value)
				for _, m := range ch.MgmtIP {
					if ip, err := netip.ParseAddr(strings.TrimSpace(m.Value)); err == nil {
						n.ManagementAddresses = append(n.ManagementAddresses, ip.Unmap().String())
					}
				}
				if p := iface.Port.first(); len(iface.Port) > 0 {
					pid := p.ID.first()
					n.PortIDType, n.PortID = normalizeLLDPID(pid.Type, pid.Value)
					n.PortDescription = strings.TrimSpace(p.Descr.first().Value)
				}
				out = append(out, n)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].LocalInterface != out[j].LocalInterface {
			return out[i].LocalInterface < out[j].LocalInterface
		}
		return out[i].ChassisID < out[j].ChassisID
	})
	return out, nil
}

// lldpIDTypes maps lldpd's subtype names onto the names in edgeproto.LLDPNeighbor; anything else
// ("unknown") becomes the empty string.
var lldpIDTypes = map[string]string{
	"mac": "mac", "ifname": "ifname", "ifalias": "ifalias", "ip": "ip", "local": "local",
	"chassis": "chassis", "chassis-component": "chassis",
	"port": "port", "portcomp": "port", "port-component": "port",
	"agent": "agent", "agentid": "agent",
}

func normalizeLLDPID(typ, value string) (string, string) {
	value = strings.TrimSpace(value)
	name := lldpIDTypes[strings.ToLower(strings.TrimSpace(typ))]
	switch name {
	case "mac":
		if hw, err := net.ParseMAC(value); err == nil {
			value = hw.String()
		}
	case "ip":
		if ip, err := netip.ParseAddr(value); err == nil {
			value = ip.Unmap().String()
		}
	}
	return name, value
}
