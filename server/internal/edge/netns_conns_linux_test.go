//go:build linux

package edge

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// tcpRow is one line of a /proc/<pid>/net/tcp{,6} table.
type tcpRow struct {
	local, remote string // "ip:port"
	state, inode  string
}

// procHex writes an address the way /proc/net/tcp does: each 32-bit word in host (little-endian) order.
func procHex(ap string) string {
	a := netip.MustParseAddrPort(ap)
	raw := a.Addr().AsSlice()
	var b strings.Builder
	for w := 0; w < len(raw); w += 4 {
		fmt.Fprintf(&b, "%08X", binary.LittleEndian.Uint32(raw[w:w+4]))
	}
	return fmt.Sprintf("%s:%04X", b.String(), a.Port())
}

func socketTable(rows ...tcpRow) string {
	var b strings.Builder
	b.WriteString("  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n")
	for i, r := range rows {
		fmt.Fprintf(&b, "%4d: %s %s %s 00000000:00000000 00:00000000 00000000     0        0 %s 1 0 20 4 30 10 -1\n",
			i, procHex(r.local), procHex(r.remote), r.state, r.inode)
	}
	return b.String()
}

func cgroupOf(id string) string { return "0::/system.slice/docker-" + id + ".scope\n" }

func cid(c byte) string { return strings.Repeat(string(c), 64) }

// labHost is one machine: a bare process, a container on the host's network, a bridge container
// with an outbound connection through a VIP, a pod of two containers sharing one namespace, a
// second bridge namespace reusing the first one's address, and a container the Edge may not inspect.
func labHost() *fakeProc {
	p := newFakeProc(hostNS)
	p.add(fakeProcess{pid: 100, ns: hostNS, cgroup: "0::/system.slice/kafka.service\n"})
	p.add(fakeProcess{pid: 200, ns: hostNS, cgroup: cgroupOf(cid('a'))}) // host network
	// Bridge container b: listens on 8090, talks to the VIP's 6380, is reached through the
	// bridge gateway (docker-proxy) and straight from a client (DNAT without the proxy), and talks to
	// itself over loopback.
	p.add(fakeProcess{pid: 300, ns: "net:[5]", cgroup: cgroupOf(cid('b')),
		sockets: map[int]string{3: "9001", 4: "9002", 5: "9003", 6: "9004", 7: "9005", 8: "9006"}})
	p.add(fakeProcess{pid: 301, ns: "net:[5]", cgroup: cgroupOf(cid('b'))})
	bridge := socketTable(
		tcpRow{"0.0.0.0:8090", "0.0.0.0:0", "0A", "9001"},
		tcpRow{"172.18.0.2:41000", "192.168.10.100:6380", "01", "9002"},
		tcpRow{"172.18.0.2:8090", "172.18.0.1:52000", "01", "9003"},
		tcpRow{"172.18.0.2:8090", "192.168.10.50:61000", "01", "9004"},
		tcpRow{"127.0.0.1:41500", "127.0.0.1:8090", "01", "9005"},
		tcpRow{"127.0.0.1:8090", "127.0.0.1:41500", "01", "9006"},
		tcpRow{"172.18.0.2:41001", "192.168.10.100:6380", "06", "0"}, // TIME_WAIT, nobody holds it
	)
	p.files["300/net/tcp"], p.files["301/net/tcp"] = bridge, bridge
	// Pod: app (c) and sidecar (d) in one namespace, the sidecar reaching the app over ::1.
	p.add(fakeProcess{pid: 400, ns: "net:[7]", cgroup: cgroupOf(cid('c')), sockets: map[int]string{3: "9101", 4: "9102", 5: "9105"}})
	p.add(fakeProcess{pid: 401, ns: "net:[7]", cgroup: cgroupOf(cid('d')), sockets: map[int]string{3: "9103", 4: "9104"}})
	pod4 := socketTable(
		tcpRow{"0.0.0.0:8080", "0.0.0.0:0", "0A", "9101"},
		tcpRow{"10.244.1.5:8080", "10.244.2.9:33000", "01", "9102"},
		tcpRow{"10.244.1.5:39000", "10.96.0.10:53", "01", "9103"},
	)
	pod6 := socketTable(
		tcpRow{"[::1]:15000", "[::1]:8080", "01", "9104"},
		tcpRow{"[::1]:8080", "[::1]:15000", "01", "9105"},
	)
	p.files["400/net/tcp"], p.files["401/net/tcp"] = pod4, pod4
	p.files["400/net/tcp6"], p.files["401/net/tcp6"] = pod6, pod6
	// Another bridge namespace with the same address as b's.
	p.add(fakeProcess{pid: 450, ns: "net:[11]", cgroup: cgroupOf(cid('f')), sockets: map[int]string{3: "9201"}})
	p.files["450/net/tcp"] = socketTable(tcpRow{"172.18.0.2:41000", "192.168.10.100:6380", "01", "9201"})
	// A container whose fd directory the Edge may not read.
	p.add(fakeProcess{pid: 500, ns: "net:[9]", cgroup: cgroupOf(cid('e')), sockets: map[int]string{3: "9301"}})
	p.files["500/net/tcp"] = socketTable(tcpRow{"172.19.0.2:40000", "192.168.10.101:9092", "01", "9301"})
	p.deny["500/fd"] = true
	return p
}

func TestNamespaceConnections(t *testing.T) {
	p := labHost()
	ctx := context.Background()
	scan := scanProcesses(ctx, p)
	if scan.containerOf[200] != cid('a') || scan.containerOf[100] != "" {
		t.Errorf("containers of host processes: %v", scan.containerOf)
	}
	if _, ok := scan.scopes[cid('a')]; ok {
		t.Errorf("a host-network container has a scope of its own: %v", scan.scopes)
	}
	if scan.scopes[cid('b')] != "netns:5" || scan.scopes[cid('c')] != "netns:7" || scan.scopes[cid('d')] != "netns:7" {
		t.Errorf("scopes %v", scan.scopes)
	}
	if got := scan.members[cid('b')]; len(got) != 2 || got[0] != 300 || got[1] != 301 {
		t.Errorf("members of b: %v", got)
	}

	names := map[int32]string{300: "java", 400: "app", 401: "envoy", 450: "worker", 600: "docker-proxy", 200: "nginx"}
	listeners, socks := namespaceSockets(ctx, p, scan, func(pid int32) string { return names[pid] })
	if scan.denied == nil {
		t.Error("the unreadable fd directory is not reported")
	}
	// Each namespace's tables are read once, whichever member they are read through.
	if n := p.reads["300/net/tcp"] + p.reads["301/net/tcp"]; n != 1 {
		t.Errorf("bridge namespace read %d times", n)
	}
	if n := p.reads["400/net/tcp"] + p.reads["401/net/tcp"]; n != 1 {
		t.Errorf("pod namespace read %d times", n)
	}
	type lk struct {
		container, scope string
		port             uint16
	}
	gotL := map[lk]bool{}
	for _, l := range listeners {
		gotL[lk{l.Container, l.NetScope, l.Port}] = true
	}
	if len(listeners) != 2 || !gotL[lk{cid('b'), "netns:5", 8090}] || !gotL[lk{cid('c'), "netns:7", 8080}] {
		t.Errorf("listeners %+v", listeners)
	}

	// The host's own sockets, as gopsutil gives them: docker-proxy forwarding a published port to
	// b, and the host-network container a talking to the VIP.
	host := []sock{
		tcp("LISTEN", "0.0.0.0", 8091, "", 0, 600),
		tcp("ESTABLISHED", "172.18.0.1", 52000, "172.18.0.2", 8090, 600),
		tcp("ESTABLISHED", "192.168.10.101", 45000, "192.168.10.100", 3307, 200),
	}
	for i := range host {
		host[i].container = scan.containerOf[host[i].pid]
	}
	conns, dropped := foldConnections(append(host, socks...), func(pid int32) string { return names[pid] }, 100)
	if dropped != 0 {
		t.Fatalf("dropped %d", dropped)
	}
	type ck struct {
		inbound          bool
		scope, container string
		local            string
		lport            uint16
		remote           string
		rport            uint16
		isLocal          bool
	}
	want := map[ck]bool{
		{false, "", "", "172.18.0.1", 0, "172.18.0.2", 8090, false}:                   true, // docker-proxy
		{false, "", cid('a'), "192.168.10.101", 0, "192.168.10.100", 3307, false}:     true, // host network container
		{false, "netns:5", cid('b'), "172.18.0.2", 0, "192.168.10.100", 6380, false}:  true, // through the VIP
		{true, "netns:5", cid('b'), "172.18.0.2", 8090, "172.18.0.1", 0, false}:       true, // via docker-proxy
		{true, "netns:5", cid('b'), "172.18.0.2", 8090, "192.168.10.50", 0, false}:    true, // DNAT keeps the client
		{false, "netns:5", cid('b'), "127.0.0.1", 0, "127.0.0.1", 8090, true}:         true,
		{true, "netns:5", cid('b'), "127.0.0.1", 8090, "127.0.0.1", 0, true}:          true,
		{true, "netns:7", cid('c'), "10.244.1.5", 8080, "10.244.2.9", 0, false}:       true, // another pod
		{false, "netns:7", cid('d'), "10.244.1.5", 0, "10.96.0.10", 53, false}:        true,
		{false, "netns:7", cid('d'), "::1", 0, "::1", 8080, true}:                     true, // sidecar to app
		{true, "netns:7", cid('c'), "::1", 8080, "::1", 0, true}:                      true,
		{false, "netns:11", cid('f'), "172.18.0.2", 0, "192.168.10.100", 6380, false}: true, // same address, other scope
	}
	got := map[ck]bool{}
	for _, c := range conns {
		got[ck{c.Inbound, c.NetScope, c.Container, c.LocalAddr, c.LocalPort, c.RemoteAddr, c.RemotePort, c.Local}] = true
	}
	for k := range want {
		if !got[k] {
			t.Errorf("missing %+v", k)
		}
	}
	for k := range got {
		if !want[k] {
			t.Errorf("unexpected %+v", k)
		}
	}
	for _, c := range conns {
		if strings.Contains(c.RemoteAddr, "192.168.10.101") && c.RemotePort == 9092 {
			t.Errorf("a socket of the uninspectable container was reported: %+v", c)
		}
	}
}

// A rebuilt container is a new id in a new namespace: nothing of the old one stays.
func TestNamespaceRebuiltContainer(t *testing.T) {
	ctx := context.Background()
	p := newFakeProc(hostNS)
	p.add(fakeProcess{pid: 310, ns: "net:[6]", cgroup: cgroupOf(cid('9')), sockets: map[int]string{3: "1"}})
	p.files["310/net/tcp"] = socketTable(tcpRow{"0.0.0.0:8090", "0.0.0.0:0", "0A", "1"})
	scan := scanProcesses(ctx, p)
	listeners, _ := namespaceSockets(ctx, p, scan, func(int32) string { return "java" })
	if len(listeners) != 1 || listeners[0].Container != cid('9') || listeners[0].NetScope != "netns:6" {
		t.Errorf("listeners %+v", listeners)
	}
}

// Without readable namespace links (old kernels, or no CAP_SYS_PTRACE) only the host is seen, and
// containers on the host's network are still told apart.
func TestNamespaceUnreadable(t *testing.T) {
	ctx := context.Background()
	p := labHost()
	delete(p.links, "self/ns/net")
	scan := scanProcesses(ctx, p)
	if len(scan.namespaces) != 0 || scan.containerOf[200] != cid('a') || scan.containerOf[300] != cid('b') {
		t.Errorf("scan %+v", scan)
	}
	listeners, socks := namespaceSockets(ctx, p, scan, func(int32) string { return "" })
	if len(listeners) != 0 || len(socks) != 0 {
		t.Errorf("listeners %+v, sockets %+v", listeners, socks)
	}

	p = labHost()
	p.deny["300/cgroup"] = true
	if scan := scanProcesses(ctx, p); scan.denied == nil || scan.members[cid('b')][0] != 301 {
		t.Errorf("a process that may not be inspected: denied %v, members %v", scan.denied, scan.members)
	}
}

// The deadline stops the walk and says so.
func TestNamespaceDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	scan := scanProcesses(ctx, labHost())
	if !scan.cut {
		t.Error("cut not set")
	}
}

// The whole observation from fake processes: the identities ride with the sockets and the
// containers, and nothing else of any environment reaches the answer.
func TestObservationEnvironment(t *testing.T) {
	p := labHost()
	p.files["300/environ"] = "PATH=/usr/bin\x00DB_PASSWORD=hunter2\x00OTEL_SERVICE_NAME=ruoyi\x00" +
		"OTEL_RESOURCE_ATTRIBUTES=host.name=hadoop102,service.namespace=lab\x00SPRING_DATASOURCE_PASSWORD=s3cret\x00"
	p.files["400/environ"] = "OTEL_RESOURCE_ATTRIBUTES=service.name=cart,deployment.environment=demo\x00API_TOKEN=tok\x00"
	p.deny["401/environ"] = true
	ctx := context.Background()
	c := &collector{obs: &edgeproto.HostObservation{}, proc: p, ids: newServiceIdentities(p)}
	c.scan = scanProcesses(ctx, p)
	listeners, socks := namespaceSockets(ctx, p, c.scan, func(int32) string { return "" })
	conns, _ := foldConnections(socks, func(int32) string { return "" }, 100)
	for i := range listeners {
		listeners[i].Service = c.ids.of(listeners[i].PID)
	}
	for i := range conns {
		conns[i].Service = c.ids.of(conns[i].PID)
	}
	c.obs.Listeners, c.obs.Connections = listeners, conns
	c.obs.Containers = []edgeproto.Container{{ID: cid('b')}, {ID: cid('c')}, {ID: cid('d')}}
	for i := range c.obs.Containers {
		c.obs.Containers[i].Service = c.ids.container(c.scan.members[c.obs.Containers[i].ID])
	}

	ruoyi := edgeproto.ServiceIdentity{Name: "ruoyi", Namespace: "lab"}
	cart := edgeproto.ServiceIdentity{Name: "cart", Environment: "demo"}
	for _, l := range listeners {
		switch {
		case l.Container == cid('b') && (l.Service == nil || *l.Service != ruoyi):
			t.Errorf("listener of b: %+v", l.Service)
		case l.Container == cid('c') && (l.Service == nil || *l.Service != cart):
			t.Errorf("listener of c: %+v", l.Service)
		}
	}
	if s := c.obs.Containers[0].Service; s == nil || *s != ruoyi {
		t.Errorf("container b: %+v", s)
	}
	if s := c.obs.Containers[2].Service; s != nil {
		t.Errorf("container d, whose environ may not be read: %+v", s)
	}
	if c.ids.denied == nil {
		t.Error("the unreadable environ is not remembered")
	}
	data, _ := json.Marshal(c.obs)
	for _, secret := range []string{"PASSWORD", "hunter2", "s3cret", "PATH", "/usr/bin", "API_TOKEN", "tok\"", "hadoop102", "host.name"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("the answer carries %q: %s", secret, data)
		}
	}
}

// The real /proc: a process that names its service and holds a connection to itself over
// loopback shows up with both, and nothing else of its environment does.
func TestCollectTopologyReal(t *testing.T) {
	if os.Getenv("PICUS_TEST_LOOPBACK") == "serve" {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			os.Exit(1)
		}
		conn, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			os.Exit(1)
		}
		defer conn.Close()
		peer, _ := l.Accept()
		defer peer.Close()
		fmt.Println(l.Addr().(*net.TCPAddr).Port)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestCollectTopologyReal$")
	child.Env = append(os.Environ(), "PICUS_TEST_LOOPBACK=serve", "OTEL_SERVICE_NAME=probe", "PROBE_PASSWORD=hunter2")
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	line, _ := bufio.NewReader(out).ReadString('\n')
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("child: %q", line)
	}
	obs := collectTopology(context.Background(), ContainerConfig{}, &outcomes{}, nil)
	pid := int32(child.Process.Pid)
	var listened, inbound, outbound bool
	for _, l := range obs.Listeners {
		if l.PID == pid && int(l.Port) == port {
			listened = l.Service != nil && l.Service.Name == "probe"
		}
	}
	for _, c := range obs.Connections {
		if c.PID != pid || !c.Local || c.LocalAddr != "127.0.0.1" || c.Service == nil || c.Service.Name != "probe" {
			continue
		}
		inbound = inbound || c.Inbound && int(c.LocalPort) == port
		outbound = outbound || !c.Inbound && int(c.RemotePort) == port
	}
	if !listened || !inbound || !outbound {
		t.Errorf("listener %v, inbound %v, outbound %v: %+v", listened, inbound, outbound, obs.Connections)
	}
	if data, _ := json.Marshal(obs); strings.Contains(string(data), "hunter2") || strings.Contains(string(data), "PROBE_PASSWORD") {
		t.Error("the answer carries another variable of the environment")
	}
}
