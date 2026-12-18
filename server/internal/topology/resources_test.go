package topology

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

func TestResourceSeriesReplicas(t *testing.T) {
	m := &Module{interval: time.Minute, freshnessFactor: 3}
	a := resourceKey{1, "docker", "same-id"}
	b := resourceKey{2, "docker", "same-id"}
	keys := map[resourceKey]time.Time{a: {}, b: {}}
	record := func(key resourceKey, at time.Time, cpu *float64, memory uint64) {
		t.Helper()
		m.recordResources(key.device, []edgeproto.Container{{ID: key.id, Runtime: key.runtime, State: "running",
			SampledAt: &at, CPUCores: cpu, MemoryBytes: &memory}}, testNow)
	}
	zero, cpu := 0.0, 1.25
	record(a, testNow.Add(-2*time.Minute), nil, 0)
	record(b, testNow.Add(-2*time.Minute), &zero, 100)
	record(a, testNow.Add(-55*time.Second), &cpu, 200)
	record(a, testNow.Add(-50*time.Second), &zero, 250)
	record(a, testNow.Add(-51*time.Second), &cpu, 999)
	record(b, testNow.Add(-5*time.Second), &zero, 300)
	record(a, testNow, &cpu, 0)
	record(resourceKey{2, "podman", "same-id"}, testNow, &cpu, 400)
	got := m.resourceSeries(keys, testNow)
	if got.Total != 2 || got.Covered != 1 || len(got.Points) != 3 {
		t.Fatalf("coverage: %+v", got)
	}
	first, second, last := got.Points[0], got.Points[1], got.Points[2]
	if first.CPUCores != nil || first.MemoryBytes == nil || *first.MemoryBytes != 100 ||
		second.CPUCores == nil || *second.CPUCores != 0 || second.MemoryBytes == nil || *second.MemoryBytes != 550 ||
		!second.At.Equal(testNow.Add(-5*time.Second)) || last.CPUCores != nil || last.MemoryBytes != nil {
		t.Fatalf("partial or cross-bucket sum: %+v", got.Points)
	}
	if point := m.latestResource(a, time.Time{}, testNow); point == nil || !point.At.Equal(testNow) || *point.CPUCores != cpu || *point.MemoryBytes != 0 {
		t.Fatalf("latest container sample: %+v", point)
	}
	record(b, testNow, &cpu, 0)
	got = m.resourceSeries(keys, testNow)
	if got.Covered != 2 || *got.Points[2].CPUCores != 2.5 || *got.Points[2].MemoryBytes != 0 {
		t.Fatalf("complete bucket: %+v", got)
	}
	if out, err := json.Marshal(m.resourceSeries(nil, testNow)); err != nil || string(out) != `{"total":0,"covered":0,"points":[]}` {
		t.Fatalf("unbound response %s, %v", out, err)
	}
	if got := m.resourceSeries(keys, testNow.Add(4*time.Minute)); got.Covered != 0 || len(got.Points) != 0 {
		t.Fatal("expired series reported as current")
	}
}

func TestResourceContainerOwnership(t *testing.T) {
	f := newFixture()
	for _, id := range []int64{1, 2} {
		f.node(id, "host", "same", 0)
		f.attr(id, discover.AttrDeviceID, float64(id))
	}
	f.node(3, "service", "web", 0)
	f.node(4, "service", "other", 0)
	for _, id := range []int64{5, 6, 7, 8, 9, 10} {
		host := int64(1)
		key := "container-" + strconv.FormatInt(id, 10)
		if id == 5 || id == 6 {
			key = "0123456789abcdef"
			host = id - 4
		}
		f.node(id, "container", "web", host)
		f.snap.nodes[len(f.snap.nodes)-1].Key = key
		f.attr(id, discover.AttrContainerState, "running")
		f.attr(id, discover.AttrRuntime, "docker")
	}
	f.edge(1, 3, 5, relationRunsOn, nil, 0)
	f.edge(2, 5, 3, relationBelongsTo, nil, 0)
	f.edge(3, 3, 6, relationRunsOn, nil, 0)
	f.edge(4, 3, 7, relationRunsOn, nil, time.Hour)
	f.edge(5, 3, 8, relationRunsOn, map[string]any{"via": "container_name"}, 0)
	f.edge(6, 3, 9, relationRunsOn, nil, 0)
	f.edge(7, 4, 9, relationRunsOn, nil, 0)
	f.edge(8, 3, 1, relationRunsOn, nil, 0)
	f.node(11, "middleware", "redis", 1)
	f.attr(11, discover.AttrContainerID, "0123456789abcdef")
	f.node(12, "middleware", "redis", 2)
	f.attr(12, discover.AttrContainerID, "0123456789ab")
	g := build(f.snap, staleAfter, false, true)
	a, b := resourceKey{1, "docker", "0123456789abcdef"}, resourceKey{2, "docker", "0123456789abcdef"}
	for id, want := range map[int64][]resourceKey{1: nil, 3: {a, b}, 4: nil, 5: {a}, 6: {b}, 11: {a}, 12: nil} {
		got := g.resourceContainers(g.nodes[id])
		if len(got) != len(want) {
			t.Fatalf("node %d targets: %v, want %v", id, got, want)
		}
		for key := range got {
			if !slices.Contains(want, key) {
				t.Fatalf("node %d borrowed container %v", id, key)
			}
		}
	}
}

func TestResourceHistoryBoundsAndValidity(t *testing.T) {
	m := &Module{interval: time.Minute, freshnessFactor: 3}
	key := resourceKey{1, "docker", "first"}
	invalid, memory := math.NaN(), uint64(17)
	at := testNow
	c := edgeproto.Container{ID: key.id, Runtime: key.runtime, State: "running", CPUCores: &invalid, SampledAt: &at}
	m.recordResources(1, []edgeproto.Container{c}, testNow)
	c.MemoryBytes = &memory
	for _, delta := range []time.Duration{-time.Hour, time.Hour} {
		at = testNow.Add(delta)
		m.recordResources(1, []edgeproto.Container{c}, testNow)
	}
	if len(m.resources.series) != 0 {
		t.Fatal("retained non-finite, expired or future samples")
	}
	for i := 0; i < resourceBuckets+2; i++ {
		at = testNow.Add(time.Duration(i) * time.Minute)
		m.recordResources(1, []edgeproto.Container{c}, at)
	}
	memory = 0
	if got := m.resources.series[key]; len(got) != resourceBuckets || got[0].CPUCores != nil || *got[0].MemoryBytes != 17 || !got[0].At.Equal(testNow.Add(2*time.Minute)) {
		t.Fatalf("unbounded or mutable series: %d", len(got))
	}
	if m.latestResource(key, at.Add(time.Second), at) != nil || m.latestResource(key, time.Time{}, at.Add(4*time.Minute)) != nil {
		t.Fatal("returned a sample from an earlier start or an expired sample")
	}
	var wg sync.WaitGroup
	for device := int64(2); device <= 10; device++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < edgeproto.MaxContainers; i++ {
				next := c
				next.ID = strconv.Itoa(i)
				m.recordResources(device, []edgeproto.Container{next}, at)
				m.latestResource(key, time.Time{}, at)
			}
		}()
	}
	wg.Wait()
	if len(m.resources.series) != resourceCapacity || m.latestResource(key, time.Time{}, at) == nil {
		t.Fatal("capacity displaced a current series or grew without a bound")
	}
	at = at.Add(4 * time.Minute)
	m.recordResources(42, []edgeproto.Container{c}, at)
	if len(m.resources.series) != 1 || m.latestResource(key, time.Time{}, at) != nil {
		t.Fatal("capacity was not reclaimed by expiry")
	}
}
