package topology

import (
	"slices"
	"testing"

	"picus/internal/topology/discover"
)

func TestFusionComponentFindsMiddlewareOnItsHost(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "host-a", 0)
	f.node(2, "host", "host-b", 0)
	f.node(3, "container", "db-container", 1)
	f.node(4, "middleware", "db", 3)
	f.node(5, "middleware", "cache", 1)
	f.node(6, "middleware", "sentinel", 1)
	f.snap.nodes[3].Attrs[discover.AttrSubtype] = "MYSQL"
	f.snap.nodes[4].Attrs[discover.AttrSubtype] = "redis"
	f.snap.nodes[5].Attrs[discover.AttrSubtype] = "redis-sentinel"
	v := newFusionView(build(f.snap, staleAfter, true, true), nil)
	for _, tc := range []struct {
		host      int64
		component string
		want      []int64
	}{
		{1, "mysql", []int64{4}},
		{1, "mysqld_exporter", []int64{4}},
		{1, "redis", []int64{5}},
		{1, "redis-sentinel", []int64{6}},
		{1, "keepalived", nil},
		{1, "node", nil},
		{2, "mysql", nil},
	} {
		if got := v.Component([]int64{tc.host}, tc.component, "192.0.2.2:9104"); !slices.Equal(got, tc.want) {
			t.Errorf("host %d, component %q: got %v, want %v", tc.host, tc.component, got, tc.want)
		}
	}
}

func TestFusionComponentDisambiguatesSeveralInstances(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "host-a", 0)
	f.node(2, "middleware", "db-a", 1)
	f.node(3, "middleware", "db-b", 1)
	f.snap.nodes[1].Attrs = map[string]any{
		discover.AttrSubtype:     "mysql",
		discover.AttrAddress:     "192.0.2.2:3306",
		discover.AttrListenPorts: []int{13306, 23306},
	}
	f.snap.nodes[2].Attrs = map[string]any{
		discover.AttrSubtype:        "mysql",
		discover.AttrAddress:        "192.0.2.3",
		discover.AttrListenPorts:    []any{float64(3307), float64(23306)},
		discover.AttrContainerPorts: []float64{13307},
	}
	v := newFusionView(build(f.snap, staleAfter, true, true), nil)
	for _, tc := range []struct {
		instance string
		want     []int64
	}{
		{"host-a:3306", []int64{2}},
		{"host-a:3307", []int64{3}},
		{"host-a:13306", []int64{2}},
		{"host-a:13307", []int64{3}},
		{"192.0.2.3", []int64{3}},
		{"192.0.2.2:9104", nil},
		{"host-a:23306", nil},
		{"", nil},
	} {
		if got := v.Component([]int64{1}, "mysql", tc.instance); !slices.Equal(got, tc.want) {
			t.Errorf("instance %q: got %v, want %v", tc.instance, got, tc.want)
		}
	}
}

func TestFusionComponentDisambiguatesStarRocksRoles(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "hadoop103", 0)
	f.node(2, "middleware", "starrocks FE@hadoop103:8030", 1)
	f.node(3, "middleware", "starrocks BE@hadoop103:8040", 1)
	f.snap.nodes[1].Attrs = map[string]any{
		discover.AttrSubtype:     "starrocks_fe",
		discover.AttrAddress:     "192.0.2.103:8030",
		discover.AttrListenPorts: []int{8030, 9010, 9020, 9030},
	}
	f.snap.nodes[2].Attrs = map[string]any{
		discover.AttrSubtype:     "starrocks_be",
		discover.AttrAddress:     "192.0.2.103:8040",
		discover.AttrListenPorts: []int{8040, 8060, 9050, 9060},
	}
	v := newFusionView(build(f.snap, staleAfter, true, true), nil)
	for _, tc := range []struct {
		instance string
		want     []int64
	}{
		{"hadoop103:8030", []int64{2}},
		{"hadoop103:8040", []int64{3}},
		{"hadoop103:9060", []int64{3}},
		{"hadoop103", nil},
		{"", nil},
	} {
		if got := v.Component([]int64{1}, "starrocks", tc.instance); !slices.Equal(got, tc.want) {
			t.Errorf("instance %q: got %v, want %v", tc.instance, got, tc.want)
		}
	}
}

func TestComponentFamilyKeepsFamilyJobs(t *testing.T) {
	for _, job := range []string{"starrocks", "doris", "clickhouse", "hbase", "kafka"} {
		if got := componentFamily(job); got != job {
			t.Errorf("componentFamily(%q) = %q, want %q", job, got, job)
		}
	}
}
