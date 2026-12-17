package edge

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

func tcp(status, local string, lport uint16, remote string, rport uint16, pid int32) sock {
	s := sock{proto: "tcp", status: status, local: netip.MustParseAddr(local), lport: lport, pid: pid}
	if remote != "" {
		s.remote, s.rport, s.hasRemoteEntry = netip.MustParseAddr(remote), rport, true
	}
	return s
}

func names(m map[int32]string) func(int32) string {
	return func(pid int32) string { return m[pid] }
}

func TestFoldConnections(t *testing.T) {
	procs := map[int32]string{10: "nginx", 11: "app", 12: "worker"}
	socks := []sock{
		tcp("LISTEN", "0.0.0.0", 80, "", 0, 10),
		// Three inbound connections from one peer fold into one entry, whatever the peer's ports.
		tcp("ESTABLISHED", "10.0.0.5", 80, "10.0.0.9", 50001, 10),
		tcp("ESTABLISHED", "10.0.0.5", 80, "10.0.0.9", 50002, 10),
		tcp("ESTABLISHED", "10.0.0.5", 80, "10.0.0.9", 50003, 10),
		// Outbound: folded by peer, peer port and process.
		tcp("ESTABLISHED", "10.0.0.5", 44000, "10.0.0.20", 5432, 11),
		tcp("ESTABLISHED", "10.0.0.5", 44001, "10.0.0.20", 5432, 11),
		tcp("ESTABLISHED", "10.0.0.5", 44002, "10.0.0.20", 5432, 12), // another process: its own entry
		tcp("ESTABLISHED", "10.0.0.5", 44003, "10.0.0.20", 6379, 11), // another port: its own entry
		tcp("ESTABLISHED", "10.0.0.5", 44004, "10.0.0.21", 22, 0),    // owner unreadable
		// Both ends on this machine: kept, marked Local.
		tcp("ESTABLISHED", "127.0.0.1", 33000, "127.0.0.1", 5432, 11),
		tcp("ESTABLISHED", "::1", 33001, "::1", 5432, 11),
		tcp("ESTABLISHED", "10.0.0.5", 33002, "10.0.0.5", 5432, 11), // an address talking to itself
		tcp("ESTABLISHED", "10.0.0.5", 80, "10.0.0.5", 33003, 10),   // the same, seen by the listener
		// Not connections.
		tcp("TIME_WAIT", "10.0.0.5", 44100, "10.0.0.30", 80, 11),
		tcp("SYN_SENT", "10.0.0.5", 44101, "10.0.0.31", 80, 11),
		{proto: "udp", status: "NONE", local: netip.MustParseAddr("10.0.0.5"), lport: 5000, remote: netip.MustParseAddr("10.0.0.40"), rport: 5000, hasRemoteEntry: true},
	}
	got, dropped := foldConnections(socks, names(procs), 100)
	if dropped != 0 {
		t.Fatalf("dropped %d", dropped)
	}
	type k struct {
		inbound bool
		lport   uint16
		remote  string
		rport   uint16
		process string
		local   bool
	}
	want := map[k]int{
		{true, 80, "10.0.0.9", 0, "nginx", false}:      3,
		{false, 0, "10.0.0.20", 5432, "app", false}:    2,
		{false, 0, "10.0.0.20", 5432, "worker", false}: 1,
		{false, 0, "10.0.0.20", 6379, "app", false}:    1,
		{false, 0, "10.0.0.21", 22, "", false}:         1,
		{false, 0, "127.0.0.1", 5432, "app", true}:     1,
		{false, 0, "::1", 5432, "app", true}:           1,
		{false, 0, "10.0.0.5", 5432, "app", true}:      1,
		{true, 80, "10.0.0.5", 0, "nginx", true}:       1,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries: %+v", len(got), got)
	}
	for _, c := range got {
		if c.LocalAddr == "" {
			t.Errorf("no local address: %+v", c)
		}
		key := k{c.Inbound, c.LocalPort, c.RemoteAddr, c.RemotePort, c.Process, c.Local}
		if want[key] != c.Count {
			t.Errorf("entry %+v has count %d, want %d", c, c.Count, want[key])
		}
		if c.Process == "" && c.PID != 0 {
			t.Errorf("an unreadable process must have PID 0 and no name: %+v", c)
		}
	}
	// Busiest first.
	if got[0].Count != 3 || !got[0].Inbound {
		t.Errorf("first entry %+v", got[0])
	}
}

// The caps: the busiest entries survive the count, then the encoded size; both cuts are counted.
func TestConnectionCaps(t *testing.T) {
	var socks []sock
	for i := 0; i < 300; i++ {
		remote := netip.AddrFrom4([4]byte{10, 1, byte(i / 250), byte(i%250 + 1)}).String()
		for n := 0; n <= i%3; n++ {
			socks = append(socks, tcp("ESTABLISHED", "10.0.0.5", uint16(40000+i*3+n), remote, 9092, 11))
		}
	}
	got, dropped := foldConnections(socks, names(map[int32]string{11: "kafka.Kafka"}), 250)
	if len(got) != 250 || dropped != 50 || got[0].Count != 3 || got[len(got)-1].Count > got[0].Count {
		t.Fatalf("count cap: %d kept, %d dropped, first %+v", len(got), dropped, got[0])
	}
	kept, cut := capConnectionBytes(got, 4096)
	data, _ := json.Marshal(kept)
	if len(kept) == 0 || len(kept)+cut != 250 || len(data) > 4096 {
		t.Errorf("byte cap: %d kept, %d cut, %d bytes", len(kept), cut, len(data))
	}
	if kept, cut := capConnectionBytes(got, 1<<20); len(kept) != 250 || cut != 0 {
		t.Errorf("roomy budget: %d kept, %d cut", len(kept), cut)
	}
	if kept, cut := capConnectionBytes(got, 0); len(kept) != 0 || cut != 250 {
		t.Errorf("no budget: %d kept, %d cut", len(kept), cut)
	}
}

// Observations can omit optional fields, and a decoder can read common fields independently of
// the metadata it does not use.
func TestObservationMixedVersions(t *testing.T) {
	old := `{"at":"2026-11-20T08:00:00Z","listeners":[{"protocol":"tcp","address":"0.0.0.0","port":9092,"pid":7,"process":"kafka.Kafka"}],
		"connections":[{"inbound":false,"local_port":0,"remote_addr":"192.168.10.101","remote_port":2181,"pid":7,"process":"kafka.Kafka","count":2}],
		"arp":[],"lldp":[],"containers":[{"id":"x","name":"web","image":"nginx","runtime":"docker","state":"running","started_at":null,"ports":[]}]}`
	var obs edgeproto.HostObservation
	if err := json.Unmarshal([]byte(old), &obs); err != nil {
		t.Fatal(err)
	}
	c := obs.Connections[0]
	if c.LocalAddr != "" || c.NetScope != edgeproto.NetScopeHost || c.Container != "" || c.Local || c.Service != nil ||
		obs.Listeners[0].NetScope != "" || obs.Containers[0].Networks != nil || obs.Containers[0].Labels != nil || obs.Incomplete != nil {
		t.Errorf("old answer: %+v", obs)
	}

	type oldConnection struct {
		Inbound    bool   `json:"inbound"`
		LocalPort  uint16 `json:"local_port"`
		RemoteAddr string `json:"remote_addr"`
		RemotePort uint16 `json:"remote_port"`
		PID        int32  `json:"pid"`
		Process    string `json:"process"`
		Count      int    `json:"count"`
	}
	data, _ := json.Marshal(edgeproto.Connection{Inbound: true, LocalPort: 8090, RemoteAddr: "172.18.0.1", PID: 3, Process: "java", Count: 4,
		LocalAddr: "172.18.0.2", NetScope: "netns:5", Container: strings.Repeat("b", 64), Service: &edgeproto.ServiceIdentity{Name: "ruoyi"}})
	var seen oldConnection
	if err := json.Unmarshal(data, &seen); err != nil {
		t.Fatal(err)
	}
	if seen != (oldConnection{Inbound: true, LocalPort: 8090, RemoteAddr: "172.18.0.1", PID: 3, Process: "java", Count: 4}) {
		t.Errorf("an old platform reads %+v", seen)
	}
	// What the host's own sockets add stays small: empty fields are left out.
	host, _ := json.Marshal(edgeproto.Connection{RemoteAddr: "10.0.0.1", RemotePort: 22, Count: 1, LocalAddr: "10.0.0.5"})
	for _, field := range []string{"net_scope", "container", "local\"", "service"} {
		if strings.Contains(string(host), field) {
			t.Errorf("a host connection carries %s: %s", field, host)
		}
	}
}

const arpSample = `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.10     0x1         0x2         AA:BB:CC:DD:EE:0A     *        eth0
192.168.1.2      0x1         0x2         aa:bb:cc:dd:ee:02     *        eth0
192.168.1.3      0x1         0x0         00:00:00:00:00:00     *        eth0
192.168.1.4      0x1         0x0         aa:bb:cc:dd:ee:04     *        eth0
192.168.1.5      0x1         0x2         00:00:00:00:00:00     *        eth0
10.9.0.1         0x1         0x6         de:ad:be:ef:00:01     *        wg0
garbage
not-an-ip        0x1         0x2         aa:bb:cc:dd:ee:09     *        eth0
`

func TestParseARP(t *testing.T) {
	got, err := parseARP(strings.NewReader(arpSample))
	if err != nil {
		t.Fatal(err)
	}
	want := []edgeproto.ARPEntry{
		{IP: "10.9.0.1", MAC: "de:ad:be:ef:00:01", Interface: "wg0"}, // flags 0x6 include "complete"
		{IP: "192.168.1.2", MAC: "aa:bb:cc:dd:ee:02", Interface: "eth0"},
		{IP: "192.168.1.10", MAC: "aa:bb:cc:dd:ee:0a", Interface: "eth0"}, // numeric order, lower case
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A lldpcli -f json0 document, shaped like lldpd's output: every element is wrapped in an array.
const lldpJSON0 = `{
  "lldp": [
    {
      "interface": [
        {
          "name": "eth1",
          "via": "LLDP",
          "rid": "1",
          "age": "0 day, 00:10:21",
          "chassis": [
            {
              "id": [{"type": "mac", "value": "02:D0:AC:11:00:00"}],
              "name": [{"value": "sw-access-11"}],
              "descr": [{"value": "Demo L2 switch"}],
              "mgmt-ip": [{"value": "10.99.0.11"}, {"value": "fe80::1"}, {"value": "not an ip"}],
              "capability": [{"type": "Bridge", "enabled": true}]
            }
          ],
          "port": [
            {
              "id": [{"type": "ifname", "value": "Gi0/3"}],
              "descr": [{"value": "GigabitEthernet0/3"}],
              "ttl": [{"value": "120"}]
            }
          ]
        },
        {
          "name": "eth0",
          "via": "LLDP",
          "chassis": [
            {
              "id": [{"type": "local", "value": "router-7"}],
              "descr": [{"value": "no name here"}]
            }
          ],
          "port": [
            {
              "id": [{"type": "unknown", "value": "x1"}]
            }
          ]
        }
      ]
    }
  ]
}`

func TestParseLLDPCLI(t *testing.T) {
	got, err := parseLLDPCLI([]byte(lldpJSON0))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	// Sorted by local interface.
	n := got[0]
	if n.LocalInterface != "eth0" || n.ChassisIDType != "local" || n.ChassisID != "router-7" || n.SystemName != "" ||
		n.SystemDescription != "no name here" || n.PortIDType != "" || n.PortID != "x1" || n.PortDescription != "" {
		t.Errorf("eth0 neighbor = %+v", n)
	}
	if n.ManagementAddresses == nil || len(n.ManagementAddresses) != 0 {
		t.Errorf("management addresses = %#v, want an empty non-nil list", n.ManagementAddresses)
	}
	n = got[1]
	if n.LocalInterface != "eth1" || n.ChassisIDType != "mac" || n.ChassisID != "02:d0:ac:11:00:00" ||
		n.SystemName != "sw-access-11" || n.SystemDescription != "Demo L2 switch" ||
		n.PortIDType != "ifname" || n.PortID != "Gi0/3" || n.PortDescription != "GigabitEthernet0/3" {
		t.Errorf("eth1 neighbor = %+v", n)
	}
	if strings.Join(n.ManagementAddresses, ",") != "10.99.0.11,fe80::1" {
		t.Errorf("management addresses = %v", n.ManagementAddresses)
	}
}

func TestListenerOwnershipAcrossNamespaces(t *testing.T) {
	proc := newFakeProc(hostNS)
	gateway, db := strings.Repeat("a", 64), strings.Repeat("b", 64)
	proc.add(fakeProcess{pid: 10, ns: hostNS, cgroup: "0::/docker/" + gateway})
	proc.add(fakeProcess{pid: 20, ns: "net:[72]", cgroup: "0::/docker/" + db, sockets: map[int]string{3: "901"}})
	proc.files["20/net/tcp"] = "header\n 0: 00000000:1538 00000000:0000 0A 0 0 0 1000 0 901\n"
	scan := scanProcesses(t.Context(), proc)
	procs := names(map[int32]string{10: "nginx", 20: "postgres"})
	worker := tcp("LISTEN", "0.0.0.0", 8081, "", 0, 11)
	master := worker
	master.pid, master.container = 10, scan.hostContainerOf[10]
	host, _ := buildListeners([]sock{worker, master}, procs, 10)
	if len(host) != 1 || host[0].PID != 10 || host[0].Container != gateway || !host[0].HostNetwork {
		t.Fatalf("folded host listener = %+v", host)
	}
	private, _ := namespaceSockets(t.Context(), proc, scan, procs)
	if len(private) != 1 || private[0].Container != db || private[0].NetScope != "netns:72" || private[0].HostNetwork || private[0].Port != 5432 {
		t.Fatalf("private listener = %+v", private)
	}
	proc.deny["10/ns/net"], proc.deny["20/fd"] = true, true
	scan = scanProcesses(t.Context(), proc)
	private, _ = namespaceSockets(t.Context(), proc, scan, procs)
	if scan.denied == nil || len(scan.hostContainerOf) != 0 || len(private) > 0 {
		t.Fatalf("unverified listeners = %+v, host owners = %v", private, scan.hostContainerOf)
	}
}
