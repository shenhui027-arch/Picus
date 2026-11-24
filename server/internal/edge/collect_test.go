package edge

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/shirou/gopsutil/v4/disk"
)

func TestCollectFacts(t *testing.T) {
	f, err := CollectFacts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if f.Hostname == "" || f.CPUCores <= 0 || f.MemoryBytes == 0 || f.Arch == "" {
		t.Fatalf("incomplete facts: %+v", f)
	}
}

func TestCollectFactsEdgeRuntime(t *testing.T) {
	for _, tc := range []struct{ marker, cluster, want string }{
		{"", "", "host"},
		{"k8s", "", "k8s"},
		{"", "10.96.0.1", "k8s"},
	} {
		t.Run(tc.marker+"/"+tc.cluster, func(t *testing.T) {
			t.Setenv("PICUS_EDGE_RUNTIME", tc.marker)
			t.Setenv("KUBERNETES_SERVICE_HOST", tc.cluster)
			f, err := CollectFacts(t.Context())
			if err != nil || f.EdgeRuntime != tc.want {
				t.Fatalf("edge runtime = %q, %v, want %q", f.EdgeRuntime, err, tc.want)
			}
		})
	}
}

func TestCollectMetricsInRange(t *testing.T) {
	CollectMetrics(context.Background()) // baseline
	m := CollectMetrics(context.Background())
	for name, v := range map[string]*float64{"cpu": m.CPUPercent, "memory": m.MemoryPercent, "disk": m.DiskPercent} {
		if v != nil && (*v < 0 || *v > 100) {
			t.Errorf("%s percent out of range: %v", name, *v)
		}
	}
	if (m.DiskPercent == nil) != (m.DiskMountpoint == "") {
		t.Errorf("disk percent and mountpoint disagree: %v %q", m.DiskPercent, m.DiskMountpoint)
	}
	if m.At.IsZero() {
		t.Error("metrics have no timestamp")
	}
}

func TestPctMissingIsNil(t *testing.T) {
	if pct(math.NaN()) != nil {
		t.Error("NaN must be no reading, not 0")
	}
	if v := pct(150); v == nil || *v != 100 {
		t.Errorf("pct(150) = %v", v)
	}
	if v := pct(-3); v == nil || *v != 0 {
		t.Errorf("pct(-3) = %v", v)
	}
}

func TestNormalizeServer(t *testing.T) {
	if _, err := NormalizeServer("http://10.0.0.1:8080", false); err == nil {
		t.Error("http accepted without allowInsecure")
	}
	if s, err := NormalizeServer("http://10.0.0.1:8080/", true); err != nil || s != "http://10.0.0.1:8080" {
		t.Errorf("got %q, %v", s, err)
	}
	if _, err := NormalizeServer("https://picus.example.com", false); err != nil {
		t.Error(err)
	}
}

func TestCredentialRoundTrip(t *testing.T) {
	dir := t.TempDir() + "/state"
	if _, err := LoadCredential(dir); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("want ErrNoCredential, got %v", err)
	}
	want := Credential{Server: "http://x", DeviceID: 7, Credential: "secret", Insecure: true}
	if err := SaveCredential(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadCredential(dir)
	if err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestOnePerDeviceKeepsShortestMount(t *testing.T) {
	got := onePerDevice([]disk.PartitionStat{
		{Device: "/dev/sda2", Mountpoint: "/var/lib/picus-edge"},
		{Device: "/dev/sda2", Mountpoint: "/"},
		{Device: "/dev/sdb1", Mountpoint: "/data"},
		{Device: "/dev/sda2", Mountpoint: "/home"},
	})
	if len(got) != 2 || got[0].Mountpoint != "/" || got[1].Mountpoint != "/data" {
		t.Fatalf("got %+v, want / and /data", got)
	}
	if got := onePerDevice(nil); len(got) != 1 || got[0].Mountpoint != "/" {
		t.Fatalf("no partitions: got %+v, want the root", got)
	}
}
