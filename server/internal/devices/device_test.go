package devices

import (
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func TestPresent(t *testing.T) {
	now := time.Now()
	seen := func(ago time.Duration) *time.Time { v := now.Add(-ago); return &v }
	metrics := func(cpu, mem, disk float64) *edgeproto.Metrics {
		return &edgeproto.Metrics{CPUPercent: cpu, MemoryPercent: mem, DiskPercent: disk}
	}

	cases := []struct {
		name         string
		row          row
		wantStatus   string
		wantHealth   string
		wantWarnings []string
	}{
		{"never connected", row{}, "offline", "offline", nil},
		{"recent without metrics", row{LastSeenAt: seen(time.Second)}, "online", "ok", nil},
		{"recent and healthy", row{LastSeenAt: seen(time.Second), Metrics: metrics(10, 20, 30)}, "online", "ok", nil},
		{"just inside the window", row{LastSeenAt: seen(edgeproto.OfflineAfter - time.Second), Metrics: metrics(1, 1, 1)}, "online", "ok", nil},
		{"past the window", row{LastSeenAt: seen(edgeproto.OfflineAfter + time.Second), Metrics: metrics(1, 1, 1)}, "offline", "offline", nil},
		{"offline hides warnings", row{LastSeenAt: seen(time.Hour), Metrics: metrics(99, 99, 99)}, "offline", "offline", nil},
		{"cpu at threshold", row{LastSeenAt: seen(0), Metrics: metrics(WarnPercent, 0, 0)}, "online", "warn", []string{"CPU"}},
		{"just under threshold", row{LastSeenAt: seen(0), Metrics: metrics(89.9, 89.9, 89.9)}, "online", "ok", nil},
		{"memory and disk", row{LastSeenAt: seen(0), Metrics: metrics(5, 95, 91)}, "online", "warn", []string{"内存", "磁盘"}},
		{"all three", row{LastSeenAt: seen(0), Metrics: metrics(100, 100, 100)}, "online", "warn", []string{"CPU", "内存", "磁盘"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := present(c.row, now)
			if d.Status != c.wantStatus || d.Health != c.wantHealth {
				t.Fatalf("status/health = %s/%s, want %s/%s", d.Status, d.Health, c.wantStatus, c.wantHealth)
			}
			if d.Warnings == nil {
				t.Fatal("warnings must be an empty list, not null, in the JSON")
			}
			if len(d.Warnings) != len(c.wantWarnings) {
				t.Fatalf("warnings = %v, want %v", d.Warnings, c.wantWarnings)
			}
			for i := range c.wantWarnings {
				if d.Warnings[i] != c.wantWarnings[i] {
					t.Fatalf("warnings = %v, want %v", d.Warnings, c.wantWarnings)
				}
			}
		})
	}

	t.Run("offline keeps last snapshot and last seen", func(t *testing.T) {
		ls := seen(time.Hour)
		d := present(row{LastSeenAt: ls, Metrics: metrics(7, 8, 9)}, now)
		if d.Metrics == nil || d.Metrics.CPUPercent != 7 || d.LastSeenAt == nil || !d.LastSeenAt.Equal(*ls) {
			t.Fatalf("snapshot or last seen lost: %+v", d)
		}
	})
}

func TestPrimaryIP(t *testing.T) {
	iface := func(addrs ...string) edgeproto.Interface { return edgeproto.Interface{Name: "x", Addrs: addrs} }
	cases := []struct {
		name       string
		interfaces []edgeproto.Interface
		want       string
	}{
		{"none", nil, ""},
		{"only loopback", []edgeproto.Interface{iface("127.0.0.1/8", "::1/128")}, ""},
		{"only link local", []edgeproto.Interface{iface("169.254.3.4/16", "fe80::1/64")}, ""},
		{"garbage skipped", []edgeproto.Interface{iface("not-an-address", "")}, ""},
		{"first ipv4", []edgeproto.Interface{iface("127.0.0.1/8", "10.0.0.5/24", "192.168.1.5/24")}, "10.0.0.5"},
		{"ipv4 beats earlier ipv6", []edgeproto.Interface{iface("2001:db8::1/64"), iface("10.1.1.1/24")}, "10.1.1.1"},
		{"ipv6 when no ipv4", []edgeproto.Interface{iface("fe80::1/64", "2001:db8::2/64", "2001:db8::3/64")}, "2001:db8::2"},
		{"skips loopback interface then finds address", []edgeproto.Interface{iface("127.0.0.1/8"), iface("172.16.0.9/12")}, "172.16.0.9"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := primaryIP(c.interfaces); got != c.want {
				t.Fatalf("primaryIP = %q, want %q", got, c.want)
			}
		})
	}
}
