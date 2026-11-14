package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/topology/discover"
)

// Which instances the resource pages list for calls carrying (or not) server.address, next to what
// the Edges found listening: one row per rule of discover.peerIdentity and Assets.joinTraced. Each
// instance reads "name host=<host> locality=<locality> joined=<n> deps=<names>".
func TestTracedInstanceIdentityAndJoin(t *testing.T) {
	orders := discover.Service{Name: "orders", Environment: "prod"}
	billing := discover.Service{Name: "billing", Environment: "prod"}
	call := func(from discover.Service, peer, system, address string, port int, host string) discover.Call {
		return discover.Call{Client: from.Name, ClientEnvironment: from.Environment, Server: peer, ConnectionType: "database",
			DBSystem: system, ServerAddress: address, ServerPort: port, ClientHost: host, Rate: 1}
	}
	mysql := "mysql@db-01:3306 host=db-01 locality= joined=0 deps="
	redis := "redis@db-02:6379 host=db-02 locality= joined=0 deps="
	apart := func(traced ...string) []string { return append(traced, mysql, redis) }
	for _, c := range []struct {
		name  string
		calls []discover.Call
		// ambiguous gives 10.0.0.5 to a second host that also has mysqld listening on 3306.
		ambiguous bool
		want      []string
	}{
		{name: "no address: kept apart",
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "", 0, "app-01")},
			want:  apart("mysql-orders host= locality= joined=0 deps=orders")},
		{name: "IP and port of a host's listener, same type: one instance",
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306, "app-01"), call(billing, "mysql-orders", "mysql", "10.0.0.5", 3306, "app-02")},
			want:  []string{"mysql@db-01:3306 host=db-01 locality= joined=1 deps=billing,orders", redis}},
		{name: "host name alias of that host: one instance",
			calls: []discover.Call{call(orders, "orders-db", "mysql", "DB-01.corp.", 3306, "app-01")},
			want:  []string{"mysql@db-01:3306 host=db-01 locality= joined=1 deps=orders", redis}},
		{name: "another port: kept apart",
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3307, "app-01")},
			want:  apart("mysql-orders host= locality= joined=0 deps=orders")},
		{name: "no port: kept apart",
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 0, "app-01")},
			want:  apart("mysql-orders host= locality= joined=0 deps=orders")},
		{name: "another type on that socket: kept apart",
			calls: []discover.Call{call(orders, "cache", "memcached", "10.0.0.6", 6379, "app-01")},
			want:  apart("cache host= locality= joined=0 deps=orders")},
		{name: "no db.system: kept apart",
			calls: []discover.Call{call(orders, "mysql-orders", "", "10.0.0.5", 3306, "app-01")},
			want:  apart("mysql-orders host= locality= joined=0 deps=orders")},
		{name: "address held by two hosts: kept apart", ambiguous: true,
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306, "app-01")},
			want:  apart("mysql-orders host= locality= joined=0 deps=orders", "mysql@db-09:3306 host=db-09 locality= joined=0 deps=")},
		{name: "localhost from two machines: one instance each, never joined",
			calls: []discover.Call{call(orders, "pg", "postgresql", "localhost", 5432, "app-01"), call(billing, "pg", "postgresql", "127.0.0.1", 5432, "app-02")},
			want:  apart("pg host= locality=caller_host joined=0 deps=orders", "pg host= locality=caller_host joined=0 deps=billing")},
		{name: "compose service name from two machines: one instance each",
			calls: []discover.Call{call(orders, "postgres", "postgresql", "postgres", 5432, "app-01"), call(billing, "postgres", "postgresql", "postgres", 5432, "app-02")},
			want:  apart("postgres host= locality=caller_host joined=0 deps=orders", "postgres host= locality=caller_host joined=0 deps=billing")},
		{name: "localhost from callers without host.name: marked indistinct",
			calls: []discover.Call{call(orders, "pg", "postgresql", "localhost", 5432, ""), call(billing, "pg", "postgresql", "localhost", 5432, "")},
			want:  apart("pg host= locality=indistinct joined=0 deps=billing,orders")},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture()
			listener := func(hostID, id int64, host, subtype string, port int) {
				f.node(hostID, "host", host, 0)
				f.node(id, "middleware", fmt.Sprintf("%s@%s:%d", subtype, host, port), hostID)
				n := &f.snap.nodes[len(f.snap.nodes)-1]
				n.Key, n.Attrs["subtype"] = fmt.Sprintf("tcp/%d", port), subtype
				f.edge(id*10, id, hostID, "runs_on", map[string]any{"via": "listen"}, 0)
			}
			listener(1, 2, "db-01", "mysql", 3306)
			listener(3, 4, "db-02", "redis", 6379)
			aliases := []aliasRow{{1, "ip", "10.0.0.5"}, {1, "hostname", "db-01.corp"}, {3, "ip", "10.0.0.6"}}
			if c.ambiguous {
				listener(5, 6, "db-09", "mysql", 3306)
				aliases = append(aliases, aliasRow{5, "ip", "10.0.0.5"})
			}

			// The traces' observation stored as the store would: refs become ids, attrs go through JSON.
			o := discover.FromServiceGraph(discover.ServiceGraph{Services: []discover.Service{orders, billing}, Calls: c.calls})
			ids := map[string]int64{}
			for i, n := range o.Nodes {
				id := int64(100 + i)
				ids[n.Ref] = id
				attrs := map[string]any{}
				raw, _ := json.Marshal(n.Attrs)
				_ = json.Unmarshal(raw, &attrs)
				f.snap.nodes = append(f.snap.nodes, nodeRow{ID: id, Kind: string(n.Kind), Key: n.Key, Name: n.Name, Attrs: attrs,
					Sources: []sourceSeen{{Source: "traces", LastSeen: testNow}}})
			}
			for i, e := range o.Edges {
				f.edge(int64(200+i), ids[e.From], ids[e.To], string(e.Relation), e.Detail, 0)
			}

			a := newAssets(build(f.snap, staleAfter, true, false), aliases, func(string, int) (string, string) { return "ok", "" }, statusData{})
			var got []string
			for _, m := range a.Middleware() {
				host := ""
				if m.Host != nil {
					host = m.Host.Name
				}
				var deps []string
				for _, d := range m.Dependents {
					deps = append(deps, d.Name)
				}
				got = append(got, fmt.Sprintf("%s host=%s locality=%s joined=%d deps=%s", m.Name, host, m.Locality, len(m.Joined), strings.Join(deps, ",")))
				for _, joined := range m.Joined {
					if again, _ := a.MiddlewareByID(joined.ID); again.ID != m.ID || again.Liveness != LivenessUp || again.Origins["dependents"] != "traces" {
						t.Errorf("traced id %d = %+v, want instance %d, up, dependents from traces", joined.ID, again, m.ID)
					}
				}
			}
			slices.Sort(got)
			if want := slices.Sorted(slices.Values(c.want)); !reflect.DeepEqual(got, want) {
				t.Errorf("instances\n got %q\nwant %q", got, want)
			}
		})
	}
}

// One reading serves every request inside the window, however many ask at once; after it, or
// after a failed load, the next ask loads again.
func TestAssetsCacheSharesOneLoad(t *testing.T) {
	var loads atomic.Int32
	var fail atomic.Bool
	load := func(context.Context) (*Assets, error) {
		loads.Add(1)
		time.Sleep(20 * time.Millisecond)
		if fail.Load() {
			return nil, errors.New("down")
		}
		return &Assets{}, nil
	}
	c := &assetsCache{ttl: 200 * time.Millisecond}
	var wg sync.WaitGroup
	for range 6 { // the blocks of one page asking together
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.get(context.Background(), load); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	_, _ = c.get(context.Background(), load)
	if n := loads.Load(); n != 1 {
		t.Fatalf("loads within the window = %d, want 1", n)
	}
	time.Sleep(250 * time.Millisecond)
	fail.Store(true)
	if _, err := c.get(context.Background(), load); err == nil {
		t.Fatal("a failed load answered without its error")
	}
	fail.Store(false)
	if _, err := c.get(context.Background(), load); err != nil || loads.Load() != 3 {
		t.Fatalf("after a failure: err %v, loads %d, want a fresh load", err, loads.Load())
	}
}

// A service's page reads who runs it, who calls it and what it calls from the graph; without a
// verdict from the metrics store its figures are missing, not zero.
func TestServiceByID(t *testing.T) {
	f := newFixture()
	f.node(1, "service", "orders", 0)
	f.node(2, "service", "web", 0)
	f.node(3, "middleware", "mysql-orders", 0)
	f.node(4, "host", "app-01", 0)
	f.node(5, "service", "unrelated", 0)
	f.edge(10, 2, 1, "calls", map[string]any{"via": "trace"}, 0)
	f.edge(11, 1, 3, "depends_on", map[string]any{"via": "trace"}, 0)
	f.edge(12, 1, 4, "runs_on", map[string]any{"via": "trace"}, 0)
	f.edge(13, 5, 4, "runs_on", map[string]any{"via": "trace"}, 0)
	a := newAssets(build(f.snap, staleAfter, true, false), nil, nil, statusData{tracesOK: true})
	s, ok := a.ServiceByID(1)
	names := func(list []AssetRelation) (out []string) {
		for _, r := range list {
			out = append(out, r.Node.Name)
		}
		return out
	}
	if !ok || s.Figures != nil || !reflect.DeepEqual(names(s.Hosts), []string{"app-01"}) ||
		!reflect.DeepEqual(names(s.Upstream), []string{"web"}) || !reflect.DeepEqual(names(s.Downstream), []string{"mysql-orders"}) {
		t.Errorf("service = %+v, %v", s, ok)
	}
	if _, ok := a.ServiceByID(3); ok {
		t.Error("a middleware node read as a service")
	}
}
