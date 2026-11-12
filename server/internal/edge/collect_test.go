package edge

import (
	"context"
	"errors"
	"testing"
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

func TestCollectMetricsInRange(t *testing.T) {
	CollectMetrics(context.Background()) // baseline
	m := CollectMetrics(context.Background())
	for name, v := range map[string]float64{"cpu": m.CPUPercent, "memory": m.MemoryPercent, "disk": m.DiskPercent} {
		if v < 0 || v > 100 {
			t.Errorf("%s percent out of range: %v", name, v)
		}
	}
	if m.At.IsZero() {
		t.Error("metrics have no timestamp")
	}
}

func TestCredentialRoundTrip(t *testing.T) {
	dir := t.TempDir() + "/state"
	if _, err := LoadCredential(dir); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("want ErrNoCredential, got %v", err)
	}
	want := Credential{Server: "http://x", DeviceID: 7, Credential: "secret"}
	if err := SaveCredential(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadCredential(dir)
	if err != nil || got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
}
