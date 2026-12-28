package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"picus/internal/edgeproto"
)

func TestPresent(t *testing.T) {
	seen := func(ago time.Duration) *time.Time { v := time.Now().Add(-ago); return &v }
	pct := func(v float64) *float64 { return &v }
	metrics := func(cpu, mem, disk float64) *edgeproto.Metrics {
		return &edgeproto.Metrics{CPUPercent: pct(cpu), MemoryPercent: pct(mem), DiskPercent: pct(disk)}
	}

	cases := []struct {
		name         string
		row          row
		wantStatus   string
		wantHealth   string
		wantWarnings []string
	}{
		{"never connected", row{}, "offline", "offline", nil},
		{"recent without metrics", row{Online: true, LastSeenAt: seen(time.Second), MetricsStatus: "missing"}, "online", "unknown", nil},
		{"recent and healthy", row{Online: true, MetricsStatus: "fresh", Metrics: metrics(10, 20, 30)}, "online", "ok", nil},
		{"offline hides warnings", row{LastSeenAt: seen(time.Hour), MetricsStatus: "fresh", Metrics: metrics(99, 99, 99)}, "offline", "offline", nil},
		{"stale hides warnings", row{Online: true, MetricsStatus: "stale", Metrics: metrics(99, 99, 99)}, "online", "unknown", nil},
		{"cpu at threshold", row{Online: true, MetricsStatus: "fresh", Metrics: metrics(WarnPercent, 0, 0)}, "online", "warn", []string{"CPU"}},
		{"just under threshold", row{Online: true, MetricsStatus: "fresh", Metrics: metrics(89.9, 89.9, 89.9)}, "online", "ok", nil},
		{"memory and disk", row{Online: true, MetricsStatus: "fresh", Metrics: metrics(5, 95, 91)}, "online", "warn", []string{"内存", "磁盘"}},
		{"all three", row{Online: true, MetricsStatus: "fresh", Metrics: metrics(100, 100, 100)}, "online", "warn", []string{"CPU", "内存", "磁盘"}},
		{"all unreadable", row{Online: true, MetricsStatus: "missing", Metrics: &edgeproto.Metrics{}}, "online", "unknown", nil},
		{"partial cannot prove health", row{Online: true, MetricsStatus: "fresh", Metrics: &edgeproto.Metrics{MemoryPercent: pct(0)}}, "online", "unknown", nil},
		{"a single readable disk warns", row{Online: true, MetricsStatus: "fresh", Metrics: &edgeproto.Metrics{DiskPercent: pct(97)}}, "online", "warn", []string{"磁盘"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := present(c.row)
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
		d := present(row{LastSeenAt: ls, MetricsStatus: "stale", Metrics: metrics(7, 8, 9)})
		if d.Metrics == nil || *d.Metrics.CPUPercent != 7 || d.LastSeenAt == nil || !d.LastSeenAt.Equal(*ls) {
			t.Fatalf("snapshot or last seen lost: %+v", d)
		}
	})

	t.Run("unreadable figures are null in the JSON", func(t *testing.T) {
		d := present(row{Online: true, MetricsStatus: "fresh", Metrics: &edgeproto.Metrics{MemoryPercent: pct(0)}})
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Metrics map[string]any `json:"metrics"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if v, ok := out.Metrics["cpu_percent"]; !ok || v != nil {
			t.Errorf("cpu_percent = %v (present %v), want null", v, ok)
		}
		if v, ok := out.Metrics["disk_percent"]; !ok || v != nil {
			t.Errorf("disk_percent = %v (present %v), want null", v, ok)
		}
		if v, ok := out.Metrics["memory_percent"]; !ok || v != 0.0 {
			t.Errorf("memory_percent = %v, want a real zero", v)
		}
	})
}

func TestSameNameDeviceListItemsHaveDistinctIDsAndRuntimes(t *testing.T) {
	items := []Device{
		present(row{ID: 41, Name: "same", Facts: edgeproto.HostFacts{EdgeRuntime: edgeproto.EdgeRuntimeHost}}),
		present(row{ID: 42, Name: "same", Facts: edgeproto.HostFacts{EdgeRuntime: edgeproto.EdgeRuntimeK8s}}),
		present(row{ID: 43, Name: "same"}),
	}
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	type listItem struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Runtime string `json:"edge_runtime"`
	}
	var got []listItem
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := []listItem{{41, "same", "host"}, {42, "same", "k8s"}, {43, "same", "unknown"}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("device %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCleanHostname(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "web-01.example.com", "web-01.example.com"},
		{"trimmed", "  web-01 \t", "web-01"},
		{"newline and escape dropped", "web\n-01\x1b[31m", "web-01[31m"},
		{"forged log line", "evil\r\n2026-01-01 admin device.remove", "evil2026-01-01 admin device.remove"},
		{"only controls", "\n\t\x00\x1b\u0085", ""},
		{"only spaces", "   ", ""},
		{"unicode kept", "主机-01", "主机-01"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cleanHostname(c.in); got != c.want {
				t.Fatalf("cleanHostname(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}

	t.Run("long names are cut to 253 bytes", func(t *testing.T) {
		got := cleanHostname(strings.Repeat("a", 5000))
		if len(got) != 253 {
			t.Fatalf("len = %d, want 253", len(got))
		}
	})
	t.Run("the cut never splits a character", func(t *testing.T) {
		// 252 ASCII bytes then a 3-byte character straddling the limit.
		got := cleanHostname(strings.Repeat("a", 252) + "主主")
		if !utf8.ValidString(got) || len(got) != 252 {
			t.Fatalf("len = %d, valid = %v", len(got), utf8.ValidString(got))
		}
		got = cleanHostname(strings.Repeat("主", 200))
		if !utf8.ValidString(got) || len(got) > 253 {
			t.Fatalf("len = %d, valid = %v", len(got), utf8.ValidString(got))
		}
	})
	t.Run("space exposed by the cut is trimmed", func(t *testing.T) {
		got := cleanHostname(strings.Repeat("a", 252) + " b")
		if got != strings.Repeat("a", 252) {
			t.Fatalf("got %q", got)
		}
	})
}

func TestOutcomeOf(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want outcome
	}{
		{"bad frame", fmt.Errorf("%w: decode hello", errBadFrame), closeBadFrame},
		{"device gone", ErrNotFound, closeRemoved},
		{"device gone, wrapped", fmt.Errorf("save: %w", ErrNotFound), closeRemoved},
		{"database failure keeps the tunnel", errors.New("connection reset by peer"), keepTunnel},
		{"cancelled context keeps the tunnel", fmt.Errorf("save: %w", context.Canceled), keepTunnel},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := outcomeOf(c.err); got != c.want {
				t.Fatalf("outcomeOf(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}

func TestFillChecksums(t *testing.T) {
	script := []byte("A=__SHA256_AMD64__\nB=__SHA256_ARM64__\nA2=__SHA256_AMD64__\n")
	got := string(fillChecksums(script, "aa11", ""))
	if got != "A=aa11\nB=\nA2=aa11\n" {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(string(fillChecksums(script, "x", "y")), "__SHA256_") {
		t.Fatal("placeholder left behind")
	}
}

func TestChecksums(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "picus-edge-linux-amd64")
	c := newChecksums(dir)

	if got := c.of("amd64"); got != "" {
		t.Fatalf("missing file hashed as %q", got)
	}
	if err := os.WriteFile(path, []byte("one"), 0o755); err != nil {
		t.Fatal(err)
	}
	// sha256("one")
	const one = "7692c3ad3540bb803c020b3aee66cd8887123234ea0c6e7143c0add73ff431ed"
	if got := c.of("amd64"); got != one {
		t.Fatalf("hash = %q, want %q", got, one)
	}

	// Unchanged size and time: served from the cache, which a corrupted cache entry would reveal.
	info, _ := os.Stat(path)
	c.mu.Lock()
	c.cache["amd64"] = cachedSum{size: info.Size(), modTime: info.ModTime(), sum: "cached"}
	c.mu.Unlock()
	if got := c.of("amd64"); got != "cached" {
		t.Fatalf("file was read again although it did not change: %q", got)
	}

	// A replaced file (same size, new time) is hashed again.
	if err := os.WriteFile(path, []byte("two"), 0o755); err != nil {
		t.Fatal(err)
	}
	later := info.ModTime().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	// sha256("two")
	const two = "3fc4ccfe745870e2c0d99f71f30ff0656c8dedd41cc1d7d3d376b0dbe685e2f3"
	if got := c.of("amd64"); got != two {
		t.Fatalf("stale hash after the file was replaced: %q", got)
	}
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
