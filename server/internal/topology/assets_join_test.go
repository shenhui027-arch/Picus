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

	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

// When a middleware node known from traces is shown as the instance an Edge found listening
// (Assets.joinTraced), and every way it is not. Each instance reads "name host=<host>
// joined=<n> deps=<names>". A traced node is one per peer name, kind, address and port, so each
// address called is a node of its own and is joined, or not, on its own.
func TestTracedInstanceJoin(t *testing.T) {
	orders := discover.Service{Name: "orders", Environment: "prod"}
	billing := discover.Service{Name: "billing", Environment: "prod"}
	call := func(from discover.Service, peer, system, address string, port int) discover.Call {
		return discover.Call{Client: from.Name, ClientEnvironment: from.Environment, Server: peer, ConnectionType: "database",
			DBSystem: system, ServerAddress: address, ServerPort: port, Rate: 1}
	}
	joinedN := func(n int, deps string, traced ...string) []string {
		return append(traced, fmt.Sprintf("mysql@db-01:3306 host=db-01 joined=%d deps=%s", n, deps), "redis@db-02:6379 host=db-02 joined=0 deps=")
	}
	joined := func(deps string) []string { return joinedN(1, deps) }
	apart := func(traced ...string) []string {
		return append(traced, "mysql@db-01:3306 host=db-01 joined=0 deps=", "redis@db-02:6379 host=db-02 joined=0 deps=")
	}
	// 21 addresses of db-01 on 3306 (an alias each).
	var manyAddresses []discover.Call
	for i := range 21 {
		manyAddresses = append(manyAddresses, call(orders, "mysql-orders", "mysql", fmt.Sprintf("10.0.1.%d", i+1), 3306))
	}
	for _, c := range []struct {
		name  string
		calls []discover.Call
		// twoHosts gives 10.0.0.5 to a second host; stale makes db-01's listener one its Edge no longer
		// sees; staleTraced does the same to the traced node; bound is the address mysqld listens on
		// ("" for 0.0.0.0).
		twoHosts, stale, staleTraced bool
		bound                        string
		want                         []string
	}{
		{name: "IP and port of a host's listener, same type",
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306), call(billing, "mysql-orders", "mysql", "10.0.0.5", 3306)},
			want:  joined("billing,orders")},
		{name: "host name alias and IP of that host, same port",
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "DB-01.corp.", 3306), call(billing, "mysql-orders", "mysql", "10.0.0.5", 3306)},
			want:  joinedN(2, "billing,orders")},
		{name: "no address", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "", 0)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "some calls without an address",
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306), call(billing, "mysql-orders", "mysql", "", 0)},
			want:  joinedN(1, "orders", "mysql-orders host= joined=0 deps=billing")},
		{name: "loopback", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "127.0.0.1", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "short name", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "db-01", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "cluster DNS name", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "db-01.shop.svc.cluster.local", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "Docker bridge address", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "172.17.0.5", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "a pod IP no host has", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.244.1.17", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "addresses of two hosts",
			calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306), call(billing, "mysql-orders", "mysql", "10.0.0.6", 3306)},
			want:  joinedN(1, "orders", "mysql-orders host= joined=0 deps=billing")},
		{name: "another port", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3307)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "an address two hosts have", twoHosts: true, calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306)},
			want: append(apart("mysql-orders host= joined=0 deps=orders"), "mysql@db-09:3306 host=db-09 joined=0 deps=")},
		{name: "another type", calls: []discover.Call{call(orders, "cache", "memcached", "10.0.0.6", 6379)},
			want: apart("cache host= joined=0 deps=orders")},
		{name: "no db.system", calls: []discover.Call{call(orders, "mysql-orders", "", "10.0.0.5", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "a listener the Edge no longer sees", stale: true, calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "an IPv4-mapped IPv6 address of the host", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "::ffff:10.0.0.5", 3306)},
			want: joined("orders")},
		{name: "a listener bound to the address called", bound: "10.0.0.5", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306)},
			want: joined("orders")},
		{name: "IPv6 loopback", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "::1", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "IPv6 link-local", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "fe80::1", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
		{name: "many addresses of the host, one node each", calls: manyAddresses,
			want: joinedN(21, "orders")},
		{name: "a traced node not seen lately still joins a current listener", staleTraced: true, calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306)},
			want: joined("orders")},
		{name: "a listener bound to loopback only", bound: "127.0.0.1", calls: []discover.Call{call(orders, "mysql-orders", "mysql", "10.0.0.5", 3306)},
			want: apart("mysql-orders host= joined=0 deps=orders")},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture()
			processes := map[string]string{"mysql": "mysqld", "redis": "redis-server"}
			listener := func(hostID, id int64, host, subtype string, port int) {
				f.node(hostID, "host", host, 0)
				address := "0.0.0.0"
				if c.bound != "" && subtype == "mysql" {
					address = c.bound
				}
				f.snap.nodes[len(f.snap.nodes)-1].Attrs["listeners"] = []any{
					map[string]any{"protocol": "tcp", "address": address, "port": float64(port), "process": processes[subtype], "role": "middleware", "subtype": subtype},
				}
				f.node(id, "middleware", fmt.Sprintf("%s@%s:%d", subtype, host, port), hostID)
				n := &f.snap.nodes[len(f.snap.nodes)-1]
				n.Key, n.Attrs["subtype"] = subtype, subtype
				n.Attrs["scope"], n.Attrs["protocol"], n.Attrs["port"] = "host", "tcp", port
				f.edge(id*10, id, hostID, "runs_on", map[string]any{"via": "listen"}, 0)
			}
			listener(1, 2, "db-01", "mysql", 3306)
			if c.stale {
				f.snap.nodes[1].Sources[0].LastSeen = testNow.Add(-time.Hour)
			}
			listener(3, 4, "db-02", "redis", 6379)
			// db-01 also answers to names and addresses that only mean something locally, so the rules
			// that ignore them are what keeps those cases apart.
			aliases := []aliasRow{{1, "ip", "10.0.0.5"}, {1, "hostname", "db-01.corp"}, {1, "hostname", "db-01"},
				{1, "hostname", "db-01.shop.svc.cluster.local"}, {1, "ip", "172.17.0.5"}, {1, "ip", "fe80::1"}, {3, "ip", "10.0.0.6"}}
			for i := range 21 {
				aliases = append(aliases, aliasRow{1, "ip", fmt.Sprintf("10.0.1.%d", i+1)})
			}
			if c.twoHosts {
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
				seen := testNow
				if c.staleTraced && n.Kind == discover.KindMiddleware {
					seen = testNow.Add(-time.Hour)
				}
				f.snap.nodes = append(f.snap.nodes, nodeRow{ID: id, Kind: string(n.Kind), Key: n.Key, Name: n.Name, Attrs: attrs,
					Sources: []sourceSeen{{Source: "traces", LastSeen: seen}}})
			}
			for i, e := range o.Edges {
				f.edge(int64(200+i), ids[e.From], ids[e.To], string(e.Relation), e.Detail, 0)
			}

			f.snap.aliases = aliases // as loadIn reads them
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
				got = append(got, fmt.Sprintf("%s host=%s joined=%d deps=%s", m.Name, host, len(m.Joined), strings.Join(deps, ",")))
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

// A node made after the cached reading is found by reading again, once for the askers together;
// ids that do not exist force at most one reading per gap, however many there are; and a forced
// reading that fails leaves the one it was to replace in place.
func TestAssetsCacheReadsAgainForAMissingNode(t *testing.T) {
	var loads atomic.Int32
	var fail atomic.Bool
	load := func(context.Context) (*Assets, error) {
		nodes := map[int64]*gnode{1: {}}
		if loads.Add(1) > 1 {
			nodes[2] = &gnode{} // made after the first reading
		}
		time.Sleep(10 * time.Millisecond)
		if fail.Load() {
			return nil, errors.New("down")
		}
		return &Assets{g: &graph{nodes: nodes}}, nil
	}
	const gap = 100 * time.Millisecond
	c := &assetsCache{ttl: time.Minute, gap: gap}
	ctx := context.Background()
	if _, err := c.get(ctx, load); err != nil {
		t.Fatal(err)
	}
	// A reading younger than the gap is not read again.
	if a, err := c.getHaving(ctx, 2, load); err != nil || a.g.nodes[2] != nil || loads.Load() != 1 {
		t.Fatalf("within the gap: err %v, loads %d", err, loads.Load())
	}
	time.Sleep(gap)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if a, err := c.getHaving(ctx, 2, load); err != nil || a.g.nodes[2] == nil {
				t.Errorf("new node: err %v, found %v", err, err == nil && a.g.nodes[2] != nil)
			}
		}()
	}
	wg.Wait()
	if n := loads.Load(); n != 2 {
		t.Fatalf("loads = %d, want 2: the first and one for the new node", n)
	}
	time.Sleep(gap)
	for id := int64(90); id < 100; id++ { // ten ids that do not exist, one after another
		if _, err := c.getHaving(ctx, id, load); err != nil {
			t.Fatal(err)
		}
	}
	if n := loads.Load(); n != 3 {
		t.Fatalf("loads = %d, want 3: one more for all the missing ids", n)
	}
	time.Sleep(gap)
	fail.Store(true)
	if a, err := c.getHaving(ctx, 100, load); err != nil || a.g.nodes[2] == nil {
		t.Fatalf("failed forced reading: err %v", err)
	}
	if a, err := c.get(ctx, load); err != nil || a.g.nodes[2] == nil || loads.Load() != 4 {
		t.Fatalf("after a failed forced reading: err %v, loads %d, want the earlier reading kept", err, loads.Load())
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

// An instance that listens only inside a container is not judged by the host's listening ports,
// whatever they hold. Its declared scope and protocol come from the observed socket facts.
func TestMiddlewareInContainerLiveness(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "docker-01", 0)
	f.node(2, "middleware", "mysql@db:3306", 1)
	n := &f.snap.nodes[len(f.snap.nodes)-1]
	n.Key, n.Attrs["subtype"] = "mysql/ct/db", "mysql"
	n.Attrs["scope"], n.Attrs["protocol"], n.Attrs["port"] = "container", "tcp", 3306
	f.edge(20, 2, 1, "runs_on", map[string]any{"via": "listen", "process": "mysqld"}, 0)
	a := newAssets(build(f.snap, staleAfter, true, false), nil, func(string, int) (string, string) { return "ok", "" }, statusData{})
	m, ok := a.MiddlewareByID(2)
	if !ok || m.Port != 3306 || m.Protocol != "tcp" || m.Host == nil || m.Liveness != LivenessUnknown || m.LivenessReason != LivenessInContainer || m.Process != "mysqld" {
		t.Errorf("in-container instance = %+v", m)
	}
}

func TestMiddlewarePrivateListenerEvidence(t *testing.T) {
	listeners := []edgeproto.Listener{
		{Container: "pg1", NetScope: "netns:11", PID: 10, Protocol: "tcp", Port: 5432, Process: "postgres"},
		{Container: "pg2", NetScope: "netns:12", PID: 20, Protocol: "tcp", Port: 5432, Process: "postgres"},
		{Container: "cache", NetScope: "netns:13", PID: 30, Protocol: "tcp", Port: 6379, Process: "valkey-server"},
	}
	host := discover.ManagedHost{DeviceID: 1, Name: "docker"}
	seen := edgeproto.HostObservation{Listeners: listeners}
	obs := discover.FromHost(host, seen, nil)
	f := newFixture()
	f.node(1, "host", host.Name, 0)
	ids := map[string]int64{"pg1": 2, "pg2": 3, "cache": 4}
	for _, n := range obs.Nodes {
		if n.Kind == discover.KindMiddleware {
			container := n.Attrs[discover.AttrContainerID].(string)
			id := ids[container]
			f.node(id, "middleware", n.Name, 1)
			row := &f.snap.nodes[len(f.snap.nodes)-1]
			row.Key, row.Attrs = n.Key, n.Attrs
			for _, e := range obs.Edges {
				if e.From == n.Ref && e.To == n.Owner && e.Relation == discover.RunsOn {
					f.edge(id*10, id, 1, "runs_on", e.Detail, 0)
				}
			}
		}
	}
	check := func(up ...string) {
		t.Helper()
		for _, n := range discover.FromHost(host, seen, nil).Nodes {
			if n.Kind == discover.KindHost {
				// Mimic JSONB merging facts into the same host on each observation.
				raw, err := json.Marshal(n.Attrs)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(raw, &f.snap.nodes[0].Attrs); err != nil {
					t.Fatal(err)
				}
			}
		}
		a := newAssets(build(f.snap, staleAfter, true, false), nil, nil, statusData{})
		for container, id := range ids {
			m, ok := a.MiddlewareByID(id)
			want, reason := LivenessUnknown, LivenessInContainer
			if slices.Contains(up, container) {
				want, reason = LivenessUp, ""
			}
			if !ok || m.Liveness != want || m.LivenessReason != reason {
				t.Errorf("%s: got %s/%s, want %s/%s", container, m.Liveness, m.LivenessReason, want, reason)
			}
		}
	}
	check("pg1", "pg2", "cache")
	seen.Listeners = listeners[1:]
	seen.Incomplete = map[string]string{"listeners": "permission_denied"}
	check("pg2", "cache")
	seen.Listeners = nil // previous attributes survive a failed read
	check()
	seen.Listeners = listeners
	f.snap.now = testNow.Add(time.Hour)
	check()
}

func TestNavigationMiddlewareCount(t *testing.T) {
	// With no asset page open, navigation can count from the local view alone.
	// The four stored middleware nodes represent just two visible instances.
	f := joinFixture()
	list := newAssets(build(f.snap, staleAfter, true, false), f.snap.aliases, func(string, int) (string, string) { return "ok", "" }, statusData{})
	m := &Module{}
	if _, err := m.assets.readSnapshot(t.Context(), func(context.Context) (snapshot, error) { return f.snap, nil }, staleAfter); err != nil {
		t.Fatal(err)
	}
	if got, now, err := m.MiddlewareCount(t.Context()); err != nil || got != 2 || got != len(list.Middleware()) || !now.Equal(list.Now()) {
		t.Fatalf("navigation middleware = %d at %v, %v, list = %d, want 2", got, now, err, len(list.Middleware()))
	}

	// A newer asset reading takes precedence, including when the list is empty.
	empty := newAssets(build(snapshot{now: f.snap.now.Add(time.Second)}, staleAfter, true, false), nil, nil, statusData{})
	if _, err := m.assets.get(t.Context(), func(context.Context) (*Assets, error) { return empty, nil }); err != nil {
		t.Fatal(err)
	}
	if got, now, err := m.MiddlewareCount(t.Context()); err != nil || got != 0 || !now.Equal(empty.Now()) {
		t.Fatalf("empty asset list: got %d, %v", got, err)
	}

	// A failed refresh must not silently fall back to the old count.
	m.assets.entry.at = time.Now().Add(-assetsTTL)
	failure := errors.New("assets unavailable")
	_, _ = m.assets.get(t.Context(), func(context.Context) (*Assets, error) { return nil, failure })
	if _, _, err := m.MiddlewareCount(t.Context()); !errors.Is(err, failure) {
		t.Fatalf("asset read error = %v, want %v", err, failure)
	}
}

func TestNavigationSharesAssetWindowAcrossDiscovery(t *testing.T) {
	f := newFixture()
	for id := int64(1); id <= 33; id++ {
		f.node(id, "middleware", fmt.Sprintf("db-%d", id), 0)
	}
	m := &Module{}
	m.fusion.view = newFusionView(build(f.snap, staleAfter, true, true), nil)
	m.fusion.built = time.Now() // the incident view is still within its 30-second window
	var reads int
	load := func(context.Context) (snapshot, error) {
		reads++
		return f.snap, nil
	}
	for _, want := range []int{33, 31} {
		if _, err := m.assets.readSnapshot(t.Context(), load, staleAfter); err != nil {
			t.Fatal(err)
		}
		// Navigation arrived first. The list must not restart the clock on the same reading.
		m.assets.storedAt = time.Now().Add(-2 * time.Second)
		got, now, err := m.MiddlewareCount(t.Context())
		if err != nil || got != want || !now.Equal(f.snap.now) {
			t.Fatalf("navigation = %d at %v, %v, want %d at %v", got, now, err, want, f.snap.now)
		}
		list, err := m.assets.get(t.Context(), func(ctx context.Context) (*Assets, error) {
			reading, err := m.assets.readSnapshot(ctx, load, staleAfter)
			if err != nil {
				return nil, err
			}
			return newAssets(build(reading.snapshot, staleAfter, true, false), nil, nil, statusData{}), nil
		})
		if err != nil || len(list.Middleware()) != got || !list.Now().Equal(now) || m.assets.entry.at != m.assets.storedAt {
			t.Fatalf("list and navigation did not share their reading or expiry: %v", err)
		}
		m.assets.storedAt = time.Now().Add(-assetsTTL)
		m.assets.entry.at = m.assets.storedAt
		f.snap.nodes = f.snap.nodes[:31]
		f.snap.now = f.snap.now.Add(assetsTTL)
	}
	if reads != 2 {
		t.Fatalf("stored graph reads = %d, want one per window", reads)
	}
}

func TestNavigationDoesNotWaitForAssetTelemetry(t *testing.T) {
	f := joinFixture()
	m := &Module{}
	loaded, release := make(chan struct{}), make(chan struct{})
	m.assets.mu.Lock()
	entry := m.assets.start(t.Context(), func(ctx context.Context) (*Assets, error) {
		reading, err := m.assets.readSnapshot(ctx, func(context.Context) (snapshot, error) { return f.snap, nil }, staleAfter)
		close(loaded)
		if err != nil {
			return nil, err
		}
		<-release
		return newAssets(build(reading.snapshot, staleAfter, true, false), nil, nil, statusData{}), nil
	}, nil)
	m.assets.mu.Unlock()
	<-loaded
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, now, err := m.MiddlewareCount(ctx)
	close(release)
	if _, loadErr := entry.wait(t.Context()); loadErr != nil {
		t.Fatal(loadErr)
	}
	if err != nil || got != 2 || !now.Equal(f.snap.now) {
		t.Fatalf("navigation while telemetry is pending = %d at %v, %v", got, now, err)
	}
}

func TestInvalidateSeparatesInflightSnapshots(t *testing.T) {
	c := &assetsCache{ttl: time.Minute}
	started, release := make(chan struct{}), make(chan struct{})
	old := make(chan error, 1)
	go func() {
		_, err := c.readSnapshot(t.Context(), func(context.Context) (snapshot, error) {
			close(started)
			<-release
			return snapshot{now: time.Unix(1, 0)}, nil
		}, nil)
		old <- err
	}()
	<-started
	c.invalidate()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	newer, err := c.readSnapshot(ctx, func(context.Context) (snapshot, error) {
		return snapshot{now: time.Unix(2, 0)}, nil
	}, nil)
	close(release)
	if oldErr := <-old; oldErr != nil {
		t.Fatal(oldErr)
	}
	if err != nil || newer.now.Unix() != 2 {
		t.Fatalf("read after invalidation reused stale flight: %v", err)
	}
	again, err := c.readSnapshot(ctx, func(context.Context) (snapshot, error) {
		return snapshot{}, errors.New("lost fresh cache entry")
	}, nil)
	if err != nil || again != newer {
		t.Fatalf("old read replaced fresh entry: %v", err)
	}
}
