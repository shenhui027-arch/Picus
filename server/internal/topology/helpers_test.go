package topology

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/secrets"
	"picus/internal/telemetry"
	"picus/internal/testdb"
	"picus/internal/topology/discover"
)

var testDatabase = testdb.New("topology")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

const (
	adminName    = "topotest-admin"
	operatorName = "topotest-operator"
	viewerName   = "topotest-viewer"
	password     = "topotest-password"
)

type fakeDevices struct {
	mu    sync.Mutex
	list  []devices.Device
	err   error
	call  func(ctx context.Context, id int64, method string, params any) (json.RawMessage, error)
	calls []int64
}

func (f *fakeDevices) TopologyDevices(context.Context) ([]devices.Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]devices.Device(nil), f.list...), f.err
}

func (f *fakeDevices) Call(ctx context.Context, id int64, method string, params any) (json.RawMessage, error) {
	f.mu.Lock()
	f.calls = append(f.calls, id)
	call := f.call
	f.mu.Unlock()
	if call == nil {
		return nil, devices.ErrNotConnected
	}
	return call(ctx, id, method, params)
}

type fakeTelemetry struct {
	mu             sync.Mutex
	services       []telemetry.ServiceState
	edges          []telemetry.GraphEdge
	handoffs       []telemetry.GraphEdge
	handoffErrors  map[string]error
	handoffQueries []string
	hosts          []telemetry.ServiceHost
	active         []telemetry.ServiceID
	relations      []telemetry.ExporterRelation
	targets        []telemetry.ScrapeTarget
	windows        []time.Duration // the service graph windows asked for
	err            error
}

func (f *fakeTelemetry) Services(context.Context) ([]telemetry.ServiceState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return f.services, nil
}

func (f *fakeTelemetry) ExporterRelations(context.Context) ([]telemetry.ExporterRelation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.relations, f.err
}

func (f *fakeTelemetry) ScrapeTargets(context.Context) ([]telemetry.ScrapeTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.targets, f.err
}

func (f *fakeTelemetry) ActiveServices(context.Context, time.Duration) ([]telemetry.ServiceID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active, f.err
}

func (f *fakeTelemetry) ServiceGraph(_ context.Context, window time.Duration) ([]telemetry.GraphEdge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.windows = append(f.windows, window)
	return f.edges, f.err
}

func (f *fakeTelemetry) TraceChildren(_ context.Context, service string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handoffQueries = append(f.handoffQueries, service)
	if err := f.handoffErrors[service]; err != nil {
		return nil, err
	}
	var children []string
	for _, edge := range f.handoffs {
		if edge.Client == service {
			children = append(children, edge.Server)
		}
	}
	return children, f.err
}

func (f *fakeTelemetry) ServiceHosts(context.Context) ([]telemetry.ServiceHost, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hosts, f.err
}

func (f *fakeTelemetry) ServiceWorkloads(context.Context) ([]telemetry.ServiceWorkload, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil, f.err
}

type fakeIncidents map[int64]incidents.Incident

func (f fakeIncidents) Incident(_ context.Context, id int64) (incidents.Incident, error) {
	inc, ok := f[id]
	if !ok {
		return inc, incidents.ErrNotFound
	}
	return inc, nil
}

func (f fakeIncidents) Active(_ context.Context, limit int) (incidents.ActiveList, error) {
	list := incidents.ActiveList{Items: []incidents.Incident{}}
	for _, inc := range f {
		if inc.Status == "firing" || inc.Status == "acknowledged" {
			list.Items = append(list.Items, inc)
		}
	}
	return list, nil
}

type env struct {
	t         *testing.T
	pool      *pgxpool.Pool
	mod       *Module
	srv       *httptest.Server
	devices   *fakeDevices
	telemetry *fakeTelemetry
	incidents fakeIncidents
	cookies   map[string]string // by role
}

// setup connects to the test database, empties the topology tables and starts a server. It skips
// the test when PICUS_TEST_DATABASE_URL is not set.
func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	pool := testDatabase.Pool(t)
	reset := func() {
		for _, sql := range []string{
			`DELETE FROM topology_nodes`, `DELETE FROM topology_runs`, `DELETE FROM topology_presence`,
			`DELETE FROM topology_presence_changes`, `DELETE FROM topology_removals`,
			`DELETE FROM topology_snmp_profiles`, `DELETE FROM topology_overrides`, `DELETE FROM topology_layouts`,
			`DELETE FROM audit_log WHERE action LIKE 'topology.%'`,
			`DELETE FROM users WHERE username LIKE 'topotest-%'`,
			`DELETE FROM devices WHERE name LIKE 'topotest-device-%'`,
		} {
			if _, err := pool.Exec(context.Background(), sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
	}
	reset()
	mustExec(t, pool, `INSERT INTO devices (id, name) OVERRIDING SYSTEM VALUE
		SELECT i, 'topotest-device-' || i FROM (
			SELECT generate_series(1, 20) UNION ALL SELECT unnest(ARRAY[21, 30, 40, 41, 42, 43])
		) AS ids(i) ON CONFLICT (id) DO NOTHING`)
	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, pool, `INSERT INTO users (username, password_hash, role) VALUES ($1, $4, 'admin'), ($2, $4, 'operator'), ($3, $4, 'viewer')`,
		adminName, operatorName, viewerName, string(hashed))

	authService := auth.NewService(pool)
	box, err := secrets.New("topology-test-master-key-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, pool: pool, devices: &fakeDevices{}, telemetry: &fakeTelemetry{}, incidents: fakeIncidents{}, cookies: map[string]string{}}
	cfg := config.Config{Server: config.Server{SiteName: "测试", Timezone: "Asia/Shanghai"},
		Topology: config.Topology{Interval: 0, SNMPInterval: 5 * time.Minute,
			EdgeIdleAfter: 7 * 24 * time.Hour, EdgeRetention: 30 * 24 * time.Hour, TraceOnlySilence: 30 * time.Minute}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.mod = New(pool, authService, box, e.devices, e.telemetry, e.incidents, cfg, log)
	e.mod.interval = time.Minute // as configured in production; New was told 0 so no loop runs
	e.mod.observeTimeout, e.mod.probeTimeout, e.mod.walkTimeout = 2*time.Second, 2*time.Second, 2*time.Second
	e.srv = httptest.NewServer(httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, pool.Ping, e.mod))
	t.Cleanup(func() {
		e.srv.Close()
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		e.mod.Stop(stopCtx)
		reset()
	})
	for role, name := range map[string]string{"admin": adminName, "operator": operatorName, "viewer": viewerName} {
		token, _, err := authService.Login(ctx, name, password, "test")
		if err != nil {
			t.Fatalf("login %s: %v", name, err)
		}
		e.cookies[role] = "picus_session=" + token
	}
	return e
}

func mustExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	mustExec(e.t, e.pool, sql, args...)
	// Direct fixture writes bypass the normal end-of-round invalidation.
	e.mod.assets.invalidate()
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (e *env) apply(obs discover.Observation) applied {
	e.t.Helper()
	res, err := e.mod.store.apply(context.Background(), obs)
	if err != nil {
		e.t.Fatalf("apply %s: %v", obs.Source, err)
	}
	e.mod.assets.invalidate()
	return res
}

func (e *env) removeDevice(id int64) {
	e.t.Helper()
	ctx := context.Background()
	if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM devices WHERE id = $1`, id); err != nil {
			return err
		}
		return e.mod.ForgetDevice(ctx, tx, "admin", id)
	}); err != nil {
		e.t.Fatalf("remove device %d: %v", id, err)
	}
}

// do sends a request as role; a non-nil body is sent as JSON. It decodes a JSON answer into out when given.
func (e *env) do(method, path, role string, body any, out any) int {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Cookie", e.cookies[role])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatalf("%s %s: decode %s: %v", method, path, data, err)
		}
	}
	return res.StatusCode
}

// waitIdle waits for the discovery round in progress to finish.
func (e *env) waitIdle() {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for e.mod.isRunning() {
		if time.Now().After(deadline) {
			e.t.Fatal("discovery round did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// nodeID returns the id of the one machine (host or network device) holding alias type=value.
func (e *env) aliasNode(typ, value string) int64 {
	e.t.Helper()
	var id int64
	if err := e.pool.QueryRow(context.Background(), `SELECT node_id FROM topology_aliases WHERE type = $1 AND value = $2`, typ, value).Scan(&id); err != nil {
		e.t.Fatalf("alias %s=%s: %v", typ, value, err)
	}
	return id
}

type storedNode struct {
	ID         int64
	Kind, Key  string
	Name       string
	Discovered bool
}

func (e *env) node(id int64) storedNode {
	e.t.Helper()
	var n storedNode
	err := e.pool.QueryRow(context.Background(),
		`SELECT id, kind, key, name, COALESCE(attrs->'discovered' = 'true'::jsonb, false) FROM topology_nodes WHERE id = $1`, id,
	).Scan(&n.ID, &n.Kind, &n.Key, &n.Name, &n.Discovered)
	if err != nil {
		e.t.Fatalf("node %d: %v", id, err)
	}
	return n
}

var errBoom = errors.New("连接 Prometheus 异常：连接被拒绝")

// Builders for observations.

func mac(v string) discover.Alias  { return discover.Alias{Type: discover.AliasMAC, Value: v} }
func ip(v string) discover.Alias   { return discover.Alias{Type: discover.AliasIP, Value: v} }
func host(v string) discover.Alias { return discover.Alias{Type: discover.AliasHostname, Value: v} }

func managed(ref string, id int64, name string, aliases ...discover.Alias) discover.Node {
	return discover.Node{Ref: ref, Kind: discover.KindHost, Key: discover.DeviceKey(id), Name: name, Aliases: aliases,
		Attrs: map[string]any{discover.AttrDeviceID: id}}
}

func weakHost(ref string, aliases ...discover.Alias) discover.Node {
	return discover.Node{Ref: ref, Kind: discover.KindHost, Aliases: aliases, Weak: true}
}

func obs(source discover.Source, nodes []discover.Node, edges ...discover.Edge) discover.Observation {
	return discover.Observation{Source: source, Nodes: nodes, Edges: edges}
}

func edge(from, to string, rel discover.Relation) discover.Edge {
	return discover.Edge{From: from, To: to, Relation: rel, Detail: map[string]any{"via": "test"}}
}

// keyNode returns the id of the top-level node stored under key.
func (e *env) keyNode(key string) int64 {
	e.t.Helper()
	var id int64
	if err := e.pool.QueryRow(context.Background(), `SELECT id FROM topology_nodes WHERE key = $1 AND owner_id IS NULL`, key).Scan(&id); err != nil {
		e.t.Fatalf("key %s: %v", key, err)
	}
	return id
}
