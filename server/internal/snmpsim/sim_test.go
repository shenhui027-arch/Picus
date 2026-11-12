package snmpsim

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
)

func startSim(t *testing.T, d *Device) (host string, port uint16) {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, conn, d) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Serve did not stop after its context ended")
		}
	})
	addr := conn.LocalAddr().(*net.UDPAddr)
	return "127.0.0.1", uint16(addr.Port)
}

func client(t *testing.T, host string, port uint16, community string) *gosnmp.GoSNMP {
	t.Helper()
	g := &gosnmp.GoSNMP{Target: host, Port: port, Community: community, Version: gosnmp.Version2c, Timeout: 300 * time.Millisecond, Retries: 0}
	if err := g.Connect(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Conn.Close() })
	return g
}

func TestServeAnswersGetNextAndBulk(t *testing.T) {
	d := NewDevice("t", "public")
	d.Set(".1.3.6.1.2.1.1.5.0", Str("name"))
	d.Set(".1.3.6.1.2.1.2.2.1.2.2", Str("two"))
	d.Set(".1.3.6.1.2.1.2.2.1.2.1", Str("one")) // out of order on purpose
	d.Set(".1.3.6.1.2.1.2.2.1.2.10", Str("ten"))
	d.Set(".1.3.6.1.2.1.2.2.1.2.1", Str("uno")) // replaces
	d.Set(".1.3.6.1.2.1.2.2.1.5.1", Gauge(1000))
	d.Set(".1.3.6.1.2.1.4.20.1.1.10.0.0.1", IP("10.0.0.1"))
	host, port := startSim(t, d)
	g := client(t, host, port, "public")

	r, err := g.Get([]string{".1.3.6.1.2.1.1.5.0", ".1.3.6.1.2.1.1.6.0"})
	if err != nil {
		t.Fatal(err)
	}
	if string(r.Variables[0].Value.([]byte)) != "name" || r.Variables[1].Type != gosnmp.NoSuchObject {
		t.Errorf("GET = %+v", r.Variables)
	}

	r, err = g.GetNext([]string{".1.3.6.1.2.1.2.2.1.2.2", ".1.3.6.1.2.1.4.20.1.1.10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	// Numeric order: .2 is followed by .10, not by .5.1.
	if r.Variables[0].Name != ".1.3.6.1.2.1.2.2.1.2.10" || r.Variables[1].Type != gosnmp.EndOfMibView {
		t.Errorf("GETNEXT = %+v", r.Variables)
	}

	var got []string
	err = g.BulkWalk(".1.3.6.1.2.1.2.2.1.2", func(p gosnmp.SnmpPDU) error {
		got = append(got, string(p.Value.([]byte)))
		return nil
	})
	if err != nil || strings.Join(got, ",") != "uno,two,ten" {
		t.Errorf("BulkWalk = %v, %v", got, err)
	}

	ip, err := g.Get([]string{".1.3.6.1.2.1.4.20.1.1.10.0.0.1"})
	if err != nil || ip.Variables[0].Value != "10.0.0.1" {
		t.Errorf("IpAddress = %+v, %v", ip, err)
	}
}

func TestServeIgnoresWrongCommunityAndMutedPrefixes(t *testing.T) {
	d := NewDevice("t", "public")
	d.Set(".1.3.6.1.2.1.1.5.0", Str("name"))
	d.Set(".1.3.6.1.2.1.2.2.1.2.1", Str("one"))
	d.Mute = []string{".1.3.6.1.2.1.2"}
	host, port := startSim(t, d)

	if _, err := client(t, host, port, "private").Get([]string{".1.3.6.1.2.1.1.5.0"}); err == nil {
		t.Error("wrong community got an answer")
	}
	g := client(t, host, port, "public")
	if _, err := g.Get([]string{".1.3.6.1.2.1.1.5.0"}); err != nil {
		t.Errorf("right community, unmuted: %v", err)
	}
	if _, err := g.Get([]string{".1.3.6.1.2.1.2.2.1.2.1"}); err == nil {
		t.Error("muted prefix got an answer")
	}
}

func TestBulkResponsesFitOneDatagram(t *testing.T) {
	d := NewDevice("t", "public")
	for i := 1; i <= 200; i++ {
		d.Set(".1.3.6.1.2.1.2.2.1.2."+strconv.Itoa(i), Str(strings.Repeat("x", 60)))
	}
	host, port := startSim(t, d)
	g := client(t, host, port, "public")
	g.MaxRepetitions = 50
	n := 0
	if err := g.BulkWalk(".1.3.6.1.2.1.2.2.1.2", func(gosnmp.SnmpPDU) error { n++; return nil }); err != nil || n != 200 {
		t.Fatalf("walked %d rows, err %v", n, err)
	}
}
