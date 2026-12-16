package sourcewatch

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/datasources"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/testdb"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	db := testdb.New("sourcewatch")
	defer db.Close()
	testPool = db.Open()
	m.Run()
}

type fixed []config.Component

func (f fixed) Components() []config.Component                           { return f }
func (f fixed) ConfirmDiscovery(context.Context, config.Component) error { return nil }

// watch runs rounds on a clock the test moves; down says whether Loki fails its probe.
type watch struct {
	m    *Module
	at   time.Time
	down bool
}

func setup(t *testing.T) *watch {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(), `TRUNCATE incidents CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	incs := incidents.New(testPool, auth.NewService(testPool), config.Defaults(), log)
	sources := fixed{{Name: "Loki", Role: "日志", URL: "http://loki:3100"}, {Name: "Tempo", Role: "调用链", URL: "http://tempo:3200"}, {Name: "Grafana"}}
	w := &watch{at: time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)}
	w.m = New(testPool, sources, incs, log)
	w.m.now = func() time.Time { return w.at }
	w.m.probe = func(_ context.Context, c config.Component) httpapi.ComponentStatus {
		if c.URL == "" {
			t.Errorf("probed %s, which has no address", c.Name)
		}
		if c.Name == "Loki" && w.down {
			return httpapi.ComponentStatus{Name: c.Name, Status: "down", Detail: "没有响应", Code: "no_response"}
		}
		return httpapi.ComponentStatus{Name: c.Name, Status: "ok", Code: "ready"}
	}
	return w
}

func (w *watch) round(t *testing.T) {
	t.Helper()
	if err := w.m.Round(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.at = w.at.Add(Interval)
}

type row struct {
	key, status, service, title string
}

func incidentRows(t *testing.T) []row {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `SELECT group_key, status, service, title FROM incidents ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var out []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.key, &r.status, &r.service, &r.title); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestWatchOnlyDeclaredOrPreviouslyReachableSources(t *testing.T) {
	load := func(yaml string) httpapi.ComponentSource {
		t.Helper()
		cfg, err := config.Parse([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		return datasources.New(nil, nil, cfg, slog.Default())
	}
	w := &watch{at: time.Now().UTC(), down: true}
	w.m = New(nil, load("database: {host: localhost}"), nil, slog.Default())
	w.m.now = func() time.Time { return w.at }
	w.m.probe = func(_ context.Context, c config.Component) httpapi.ComponentStatus {
		if c.URL == "" {
			t.Errorf("probed disabled source %s", c.Name)
		}
		if c.Name == "Loki" && !w.down {
			return httpapi.ComponentStatus{Status: "ok"}
		}
		return httpapi.ComponentStatus{Status: "down"}
	}
	for range 9 { // through minute eight, past RaiseAfter
		w.round(t)
		if len(w.m.states) != 0 {
			t.Fatal("an undeclared fallback started an outage before its first successful probe")
		}
	}
	w.down = false
	w.round(t)
	w.down = true
	checkNewOutage := func(count int) {
		t.Helper()
		start := w.at
		w.round(t)
		if s := w.m.states["Loki"]; len(w.m.states) != count || s == nil || !s.downSince.Equal(start) {
			t.Fatalf("expected %d monitored sources and a fresh Loki outage at %v, got %+v", count, start, w.m.states)
		}
	}
	checkNewOutage(1) // the previously reachable fallback
	w.m.sources = load("datasources: {loki: {url: 'http://loki:3100'}}")
	checkNewOutage(1) // an explicit source even if its URL equals the fallback
	w.m.sources = load("deploy: {observability: {bundled: false}}")
	w.round(t)
	if len(w.m.states) != 0 {
		t.Fatal("disabled source retained its failure streak")
	}
	w.m.sources = load("deploy: {observability: {bundled: false}}\ndatasources: {loki: {url: 'http://loki:3100'}}")
	checkNewOutage(1)
	w.m.sources = load("datasources: {loki: {url: 'http://external:3100'}}")
	checkNewOutage(1)
	w.m.sources = load("deploy: {observability: {bundled: true}}")
	checkNewOutage(5)
	w.m.sources = load("")
	w.round(t)
	if len(w.m.states) != 0 {
		t.Fatal("returning to unconfirmed fallbacks kept the declared stack's failure streak")
	}
	w.m.sources = load("deploy: {observability: {grafana_admin_password: test}}")
	checkNewOutage(5) // existing Compose deployment without an explicit bundled key
}

func TestDiscoveredFallbackDownAtRestartStillRaisesAndRecovers(t *testing.T) {
	w := setup(t)
	ctx := t.Context()
	if _, err := testPool.Exec(ctx, "TRUNCATE datasource_discovery, datasources"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	restart := func() {
		t.Helper()
		sources := datasources.New(testPool, nil, cfg, w.m.log)
		if err := sources.Load(ctx); err != nil {
			t.Fatal(err)
		}
		next := New(testPool, sources, w.m.incidents, w.m.log)
		next.now = w.m.now
		next.probe = func(_ context.Context, c config.Component) httpapi.ComponentStatus {
			if c.Name == "Loki" && !w.down {
				return httpapi.ComponentStatus{Status: "ok", Code: "ready"}
			}
			return httpapi.ComponentStatus{Status: "down", Code: "no_response"}
		}
		w.m = next
	}
	restart()
	w.round(t) // only Loki answers
	w.down = true
	restart()
	for range 4 {
		w.round(t)
	}
	restart()
	for range 4 {
		w.round(t)
	}
	if got := incidentRows(t); len(got) != 1 || got[0].service != "loki" || got[0].status != incidents.StatusFiring {
		t.Fatalf("expected one outage for the known fallback only: %+v", got)
	}
	w.down = false
	w.round(t)
	if got := incidentRows(t); len(got) != 1 || got[0].status != incidents.StatusFiring {
		t.Fatalf("resolved on the first good probe: %+v", got)
	}
	w.round(t)
	if got := incidentRows(t); len(got) != 1 || got[0].status != incidents.StatusResolved {
		t.Fatalf("expected recovery on the second good probe: %+v", got)
	}
}

func TestOutageOpensOneIncidentAndRecoveryResolvesIt(t *testing.T) {
	w := setup(t)
	w.down = true
	for range 3 { // failures at 0, 1 and 2 minutes: not yet RaiseAfter
		w.round(t)
	}
	if got := incidentRows(t); len(got) != 0 {
		t.Fatalf("raised before %v: %+v", RaiseAfter, got)
	}
	for range 3 { // at 3 minutes it opens; later rounds keep it as it is
		w.round(t)
	}
	got := incidentRows(t)
	if len(got) != 1 || got[0].key != "datasource:loki:1796544000" || got[0].status != incidents.StatusFiring ||
		got[0].service != "loki" || got[0].title != "数据源 Loki 不可用" {
		t.Fatalf("incidents = %+v", got)
	}

	w.down = false
	w.round(t) // one good probe is not yet a recovery
	if got := incidentRows(t); got[0].status != incidents.StatusFiring {
		t.Fatalf("resolved after one good probe: %+v", got)
	}
	w.round(t)
	if got := incidentRows(t); len(got) != 1 || got[0].status != incidents.StatusResolved {
		t.Fatalf("incidents after recovery = %+v", got)
	}

	// The next outage is an incident of its own, not a line on the resolved one.
	w.down = true
	for range 4 {
		w.round(t)
	}
	if got := incidentRows(t); len(got) != 2 || got[1].status != incidents.StatusFiring || got[1].key == got[0].key {
		t.Fatalf("incidents after a second outage = %+v", got)
	}
}

func TestManualResolveDuringOutageIsLeftAlone(t *testing.T) {
	w := setup(t)
	w.down = true
	for range 4 {
		w.round(t)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE incidents SET status = 'resolved'`); err != nil {
		t.Fatal(err)
	}
	var before int
	_ = testPool.QueryRow(context.Background(), `SELECT count(*) FROM incident_timeline`).Scan(&before)
	for range 3 {
		w.round(t)
	}
	var after int
	_ = testPool.QueryRow(context.Background(), `SELECT count(*) FROM incident_timeline`).Scan(&after)
	if got := incidentRows(t); len(got) != 1 || after != before {
		t.Fatalf("incidents = %+v, timeline lines %d -> %d", got, before, after)
	}
}

func TestOpenIncidentFromBeforeARestartIsResolved(t *testing.T) {
	w := setup(t)
	w.down = true
	for range 4 {
		w.round(t)
	}
	// Disabling a source does not prove recovery, even after a restart.
	w.m.sources = fixed{{Name: "Loki"}}
	w.round(t)
	cfg, err := config.Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	next := New(testPool, fixed{cfg.Component("Loki")}, w.m.incidents, w.m.log)
	next.now, next.probe = w.m.now, w.m.probe
	w.m = next
	w.round(t) // the fallback still fails
	w.down = false
	w.round(t)
	if got := incidentRows(t); len(got) != 1 || got[0].status != incidents.StatusFiring {
		t.Fatalf("incident closed before two successful probes: %+v", got)
	}
	w.round(t)
	if got := incidentRows(t); len(got) != 1 || got[0].status != incidents.StatusResolved {
		t.Fatalf("incidents = %+v", got)
	}
}

type failingRecovery struct {
	Incidents
	attempts int
}

func (f *failingRecovery) ResolveSystem(ctx context.Context, tx pgx.Tx, id int64, code string, params map[string]any, quiet bool) error {
	f.attempts++
	if err := f.Incidents.ResolveSystem(ctx, tx, id, code, params, quiet); err != nil {
		return err
	}
	if f.attempts <= 2 {
		return errors.New("simulated recovery failure after timeline write")
	}
	return nil
}

func TestRecoveryRetriesUntilCommitted(t *testing.T) {
	for _, mode := range []string{"healthy", "relapse", "restart"} {
		t.Run(mode, func(t *testing.T) {
			w := setup(t)
			f := &failingRecovery{Incidents: w.m.incidents}
			w.m.incidents = f
			w.down = true
			for range 4 {
				w.round(t)
			}
			w.down = false
			w.round(t)
			for i := 1; i <= 2; i++ {
				if err := w.m.Round(context.Background()); err == nil || f.attempts != i {
					t.Fatalf("recovery %d: attempts=%d err=%v", i, f.attempts, err)
				}
				w.at = w.at.Add(Interval)
				if rows := incidentRows(t); len(rows) != 1 || rows[0].status != incidents.StatusFiring {
					t.Fatalf("failed recovery did not roll back: %+v", rows)
				}
			}
			switch mode {
			case "relapse":
				w.down = true
				w.round(t)
				w.down = false
				w.round(t)
			case "restart":
				next := New(testPool, w.m.sources, f, w.m.log)
				next.now, next.probe = w.m.now, w.m.probe
				w.m = next
				w.round(t)
			}
			if f.attempts != 2 {
				t.Fatal("recovered before a fresh streak of good probes")
			}
			w.round(t)
			if rows := incidentRows(t); len(rows) != 1 || rows[0].status != incidents.StatusResolved {
				t.Fatalf("next eligible round did not resolve: %+v", rows)
			}
			before := testPool.Stat().AcquireCount()
			w.round(t)
			if testPool.Stat().AcquireCount() != before {
				t.Fatal("steady healthy probes kept checking for incidents after recovery")
			}
			var lines int
			if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM incident_timeline WHERE code = $1`, TimelineRecovered).Scan(&lines); err != nil {
				t.Fatal(err)
			}
			if f.attempts != 3 || lines != 1 {
				t.Fatalf("attempts=%d, recovery entries=%d", f.attempts, lines)
			}
		})
	}
}
