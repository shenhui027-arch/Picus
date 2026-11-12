package edge

import (
	"context"
	"net"
	"net/netip"
	"os"
	"runtime"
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
		// Not network facts.
		tcp("ESTABLISHED", "127.0.0.1", 33000, "127.0.0.1", 5432, 11),
		tcp("ESTABLISHED", "::1", 33001, "::1", 5432, 11),
		tcp("ESTABLISHED", "10.0.0.5", 33002, "10.0.0.5", 5432, 11), // an address talking to itself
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
	}
	want := map[k]int{
		{true, 80, "10.0.0.9", 0, "nginx"}:      3,
		{false, 0, "10.0.0.20", 5432, "app"}:    2,
		{false, 0, "10.0.0.20", 5432, "worker"}: 1,
		{false, 0, "10.0.0.20", 6379, "app"}:    1,
		{false, 0, "10.0.0.21", 22, ""}:         1,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries: %+v", len(got), got)
	}
	for _, c := range got {
		key := k{c.Inbound, c.LocalPort, c.RemoteAddr, c.RemotePort, c.Process}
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

func TestCollectTopologyOnThisMachine(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := uint16(l.Addr().(*net.TCPAddr).Port)
	// One established connection to the listener; loopback to loopback must not be reported.
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	obs := CollectTopology(context.Background())
	if obs.At.IsZero() {
		t.Error("no timestamp")
	}
	if runtime.GOOS == "linux" {
		var found *edgeproto.Listener
		for i := range obs.Listeners {
			if obs.Listeners[i].Port == port && obs.Listeners[i].Protocol == "tcp" {
				found = &obs.Listeners[i]
			}
		}
		if obs.Listeners == nil || found == nil {
			t.Fatalf("listener on %d not found (missing: %v)", port, obs.Missing)
		}
		// Only claim an owner when it was readable; if it was, it must be this process.
		if found.PID != 0 && found.PID != int32(os.Getpid()) {
			t.Errorf("PID = %d, want %d", found.PID, os.Getpid())
		}
		if found.PID == 0 && found.Process != "" {
			t.Errorf("a process name without a PID: %+v", found)
		}
		if obs.Connections == nil {
			t.Error("connections nil without a Missing entry")
		}
		for _, cn := range obs.Connections {
			if cn.RemoteAddr == "127.0.0.1" {
				t.Errorf("loopback connection reported: %+v", cn)
			}
		}
		if obs.ARP == nil && obs.Missing["arp"] == "" {
			t.Error("ARP is nil and not explained")
		}
	} else if obs.Missing["arp"] == "" {
		t.Error("ARP should be reported missing on this OS")
	}
	// Every nil section is explained, and nothing explained is present.
	for name, nilList := range map[string]bool{
		"listeners": obs.Listeners == nil, "connections": obs.Connections == nil, "arp": obs.ARP == nil, "lldp": obs.LLDP == nil,
	} {
		if nilList != (obs.Missing[name] != "") {
			t.Errorf("section %s: nil=%v missing=%q", name, nilList, obs.Missing[name])
		}
	}
}
