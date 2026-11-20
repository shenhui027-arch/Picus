package restarts

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/kube"
	"picus/internal/store"
	"picus/internal/topology"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) { os.Exit(run(m)) }

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_restarts"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	if testPool, err = store.Open(ctx, parsed.String()); err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

// edge stands in for one online Edge: answer gives what restarts.list returns for the params.
type edge struct {
	device devices.Device
	answer func(p edgeproto.RestartsListParams) (edgeproto.RestartsList, error)
	asked  []edgeproto.RestartsListParams
}

func (e *edge) Devices(context.Context) ([]devices.Device, error) {
	return []devices.Device{e.device}, nil
}

func (e *edge) Call(_ context.Context, _ int64, method string, params any) (json.RawMessage, error) {
	if method != edgeproto.MethodRestartsList {
		return nil, fmt.Errorf("%w: %s", devices.ErrEdgeOutdated, method)
	}
	var p edgeproto.RestartsListParams
	raw, _ := json.Marshal(params)
	_ = json.Unmarshal(raw, &p)
	e.asked = append(e.asked, p)
	list, err := e.answer(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(list)
}

type noNodes struct{}

func (noNodes) RestartScopes(context.Context, []int64) (map[int64]topology.RestartScope, error) {
	return map[int64]topology.RestartScope{}, nil
}

func (noNodes) ResolveNodes(context.Context, []topology.NodeRef) (map[topology.NodeRef]int64, error) {
	return map[topology.NodeRef]int64{}, nil
}

type clusters struct{ answers [][]kube.ClusterRestarts }

func (c *clusters) Restarts(context.Context) ([]kube.ClusterRestarts, error) {
	next := c.answers[0]
	if len(c.answers) > 1 {
		c.answers = c.answers[1:]
	}
	return next, nil
}

type env struct {
	m        *Module
	deviceID int64
	incs     *incidents.Service
}

func setup(t *testing.T) env {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `TRUNCATE restart_records, restart_observers, restart_gaps, restart_cursors, incidents, devices, kube_clusters CASCADE`); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := testPool.QueryRow(ctx, `INSERT INTO devices (name) VALUES ('host-a') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Defaults()
	incs := incidents.New(testPool, auth.NewService(testPool), cfg, log)
	m := New(testPool, nil, noNodes{}, incs, Options{Config: cfg.Restarts, Location: time.UTC}, log)
	return env{m: m, deviceID: id, incs: incs}
}

func (e env) online(answer func(edgeproto.RestartsListParams) (edgeproto.RestartsList, error)) *edge {
	f := &edge{device: devices.Device{ID: e.deviceID, Name: "host-a", Status: "online", EdgeVersion: "1.2.0"}, answer: answer}
	e.m.devices = f
	return f
}

func ago(d time.Duration) *time.Time {
	v := time.Now().UTC().Add(-d).Truncate(time.Microsecond)
	return &v
}

var observedAll = []edgeproto.RestartObserver{
	{Form: edgeproto.FormContainer, Observable: true}, {Form: edgeproto.FormProcess, Observable: true}, {Form: edgeproto.FormSystemd, Observable: true},
}

func crash(seq uint64, down, up *time.Time) edgeproto.RestartRecord {
	return edgeproto.RestartRecord{Seq: seq, Form: edgeproto.FormSystemd, Object: "app.service", Name: "app.service", DownAt: down, UpAt: up,
		Signal: "KILL", Reason: edgeproto.ReasonSignal, Trigger: edgeproto.TriggerAuto, Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionExact}
}

func (e env) records(t *testing.T) []Record {
	t.Helper()
	items, _, err := e.m.List(context.Background(), Query{Objects: []ObjectRef{{DeviceID: e.deviceID}}, From: time.Now().Add(-48 * time.Hour), To: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func (e env) incident(t *testing.T, r Record) incidents.Incident {
	t.Helper()
	if r.IncidentID == nil {
		t.Fatalf("record %+v raised no incident", r)
	}
	inc, err := e.incs.Incident(context.Background(), *r.IncidentID)
	if err != nil {
		t.Fatal(err)
	}
	return inc
}

// A crash brought back within seconds is one record and one low, already resolved incident, however
// often it is reported: the Edge restarted and read the journal back under a new epoch.
func TestQuickCrashIsRecordedOnceWithAnIncident(t *testing.T) {
	e := setup(t)
	down, up := ago(time.Minute), ago(time.Minute-8*time.Second)
	epoch := "e1"
	e.online(func(edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		return edgeproto.RestartsList{Epoch: epoch, Records: []edgeproto.RestartRecord{crash(1, down, up)}, Observers: observedAll}, nil
	})
	ctx := context.Background()
	for _, next := range []string{"e1", "e2"} {
		epoch = next
		if err := e.m.pullEdge(ctx, e.m.devices.(*edge).device); err != nil {
			t.Fatal(err)
		}
	}
	got := e.records(t)
	if len(got) != 1 || !got[0].Abnormal || got[0].DowntimeMS == nil || *got[0].DowntimeMS != 8000 || got[0].IncidentKind != "single" {
		t.Fatalf("records = %+v", got)
	}
	inc := e.incident(t, got[0])
	if inc.Severity != "P4" || inc.Status != incidents.StatusResolved {
		t.Errorf("incident %s %s, want P4 resolved", inc.Severity, inc.Status)
	}
	var n int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM incidents`).Scan(&n); err != nil || n != 1 {
		t.Errorf("incidents = %d (%v), want 1", n, err)
	}
}

// A person's restart is kept, and opens nothing.
func TestManualRestartOpensNoIncident(t *testing.T) {
	e := setup(t)
	r := crash(1, ago(time.Minute), ago(50*time.Second))
	r.Trigger, r.Reason, r.Signal = edgeproto.TriggerManual, edgeproto.ReasonStopped, ""
	e.online(func(edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		return edgeproto.RestartsList{Epoch: "e1", Records: []edgeproto.RestartRecord{r}, Observers: observedAll}, nil
	})
	if err := e.m.pullEdge(context.Background(), e.m.devices.(*edge).device); err != nil {
		t.Fatal(err)
	}
	if got := e.records(t); len(got) != 1 || got[0].Abnormal || got[0].IncidentID != nil {
		t.Fatalf("records = %+v", got)
	}
}

// Three crashes within the loop window escalate to an open, high incident; later ones join it. A
// give-up does the same at once.
func TestCrashLoopAndGiveUpEscalate(t *testing.T) {
	e := setup(t)
	var batch []edgeproto.RestartRecord
	e.online(func(edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		return edgeproto.RestartsList{Epoch: "e1", Records: batch, Observers: observedAll}, nil
	})
	ctx := context.Background()
	for i := range 4 {
		start := time.Duration(8-i) * time.Minute
		batch = []edgeproto.RestartRecord{crash(uint64(i+1), ago(start), ago(start-5*time.Second))}
		if err := e.m.pullEdge(ctx, e.m.devices.(*edge).device); err != nil {
			t.Fatal(err)
		}
	}
	got := e.records(t) // newest first
	if len(got) != 4 || got[3].IncidentKind != "single" || got[1].IncidentKind != "loop" || got[0].IncidentKind != "loop" {
		t.Fatalf("records = %+v", got)
	}
	loop := e.incident(t, got[1])
	if loop.Severity != "P2" || loop.Status != incidents.StatusFiring || *got[0].IncidentID != loop.ID {
		t.Fatalf("loop incident %+v; the fourth crash went to %d", loop, *got[0].IncidentID)
	}

	gave := crash(9, ago(time.Minute), nil)
	gave.Object, gave.Name, gave.GaveUp, gave.Reason = "other.service", "other.service", true, edgeproto.ReasonStartLimit
	batch = []edgeproto.RestartRecord{gave}
	if err := e.m.pullEdge(ctx, e.m.devices.(*edge).device); err != nil {
		t.Fatal(err)
	}
	for _, r := range e.records(t) {
		if r.Name == "other.service" && (r.IncidentKind != "loop" || e.incident(t, r).Severity != "P2") {
			t.Fatalf("give-up = %+v", r)
		}
	}
}

// No record means "no restart" only while the host is watched; otherwise the window is said to be blind.
func TestCoverageTellsQuietFromBlind(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	observers := []edgeproto.RestartObserver{
		{Form: edgeproto.FormContainer, Observable: true},
		{Form: edgeproto.FormProcess, Observable: true},
		{Form: edgeproto.FormSystemd, Observable: true, Mode: "properties"},
	}
	var answerErr error
	f := e.online(func(edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		return edgeproto.RestartsList{Epoch: "e1", Records: []edgeproto.RestartRecord{}, Observers: observers}, answerErr
	})
	host := []ObjectRef{{DeviceID: e.deviceID}}
	window := func() (time.Time, time.Time) { return time.Now().Add(-time.Hour), time.Now().Add(-time.Second) }
	coverage := func() Coverage {
		t.Helper()
		if err := e.m.pullEdge(ctx, f.device); err != nil {
			t.Fatal(err)
		}
		from, to := window()
		c, err := e.m.Coverage(ctx, from, to, host)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	assertSystemdMode := func(want string) {
		t.Helper()
		items, err := e.m.Observers(ctx, deviceHost(e.deviceID))
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range items {
			if o.Form == edgeproto.FormSystemd {
				if o.Mode != want {
					t.Fatalf("systemd observer mode = %q, want %q", o.Mode, want)
				}
				return
			}
		}
		t.Fatal("missing systemd observer")
	}
	// Watched from before the window: back-date the first observation.
	coverage()
	assertSystemdMode("properties")
	if _, err := testPool.Exec(ctx, `UPDATE restart_observers SET first_observed_at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	// An older Edge omits the mode while still reporting its observers.
	observers = observedAll
	if c := coverage(); c.State != CoverageObserved {
		t.Fatalf("watched host: %+v", c)
	}
	assertSystemdMode("")
	// The Edge may not read the journal: its services are not watched, its processes are.
	observers = []edgeproto.RestartObserver{{Form: edgeproto.FormContainer, Reason: edgeproto.ObserverNotApplicable},
		{Form: edgeproto.FormProcess, Observable: true}, {Form: edgeproto.FormSystemd, Reason: edgeproto.ObserverJournalDenied}}
	if c := coverage(); c.State != CoveragePartial || len(c.Missing) != 1 || c.Missing[0].Reason != edgeproto.ObserverJournalDenied {
		t.Fatalf("journal denied: %+v", c)
	}
	from, to := window()
	if c, _ := e.m.Coverage(ctx, from, to, []ObjectRef{{Key: FormSystemd + "/" + strconv.FormatInt(e.deviceID, 10) + "/app.service"}}); c.State != CoverageUnobservable {
		t.Fatalf("one service on that host: %+v", c)
	}
	// An Edge too old to know the method cannot observe anything.
	answerErr = devices.ErrEdgeOutdated
	if c := coverage(); c.State != CoverageUnobservable {
		t.Fatalf("old Edge: %+v", c)
	}
}

// The Edge dropped records from a full buffer and says which stretch they covered: that stretch is
// a gap, not a quiet one.
func TestLostRecordsAreAGap(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	lost := false
	f := e.online(func(edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		answer := edgeproto.RestartsList{Epoch: "e1", Records: []edgeproto.RestartRecord{}, Observers: observedAll, Lost: lost}
		if lost {
			for _, form := range []string{FormSystemd, FormContainer, FormProcess} {
				answer.Gaps = append(answer.Gaps, edgeproto.RestartGap{Form: form, From: *ago(50 * time.Minute), To: *ago(40 * time.Minute), Reason: "buffer_lost"})
			}
		}
		return answer, nil
	})
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE restart_observers SET first_observed_at = now() - interval '2 hours';
		UPDATE restart_cursors SET pulled_at = now() - interval '10 minutes'`); err != nil {
		t.Fatal(err)
	}
	lost = true
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	c, err := e.m.Coverage(ctx, time.Now().Add(-time.Hour), time.Now().Add(-time.Second), []ObjectRef{{DeviceID: e.deviceID}})
	if err != nil {
		t.Fatal(err)
	}
	if c.State != CoverageUnobservable || len(c.Missing) == 0 || c.Missing[0].Reason != "gap:buffer_lost" {
		t.Fatalf("coverage = %+v", c)
	}
}

// Pods: the first read only remembers the counters; a counter that goes up is a restart, recorded
// once with what Kubernetes says of the last run, and filled in when the container runs again.
func TestKubeRestarts(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var cluster int64
	if err := testPool.QueryRow(ctx, `INSERT INTO kube_clusters (name, mode, api_url, auth_type, credentials) VALUES ('prod', 'direct', 'https://k8s.example:6443', 'token', '\x00') RETURNING id`).Scan(&cluster); err != nil {
		t.Fatal(err)
	}
	finished, started := ago(2*time.Minute), ago(time.Minute)
	container := func(restarts int32, state string, last *time.Time) kube.ContainerRestarts {
		c := kube.ContainerRestarts{Namespace: "shop", Pod: "cart-7d9f-x2", Container: "cart", WorkloadKind: "Deployment", WorkloadName: "cart",
			Restarts: restarts, State: state}
		if last != nil {
			c.LastTermination = &kube.Termination{Reason: "OOMKilled", ExitCode: 137, FinishedAt: last}
		}
		if state == "running" {
			c.StartedAt = started
		} else {
			c.Waiting = "CrashLoopBackOff"
		}
		return c
	}
	read := func(c kube.ContainerRestarts) []kube.ClusterRestarts {
		return []kube.ClusterRestarts{{ClusterID: cluster, Cluster: "prod", Containers: []kube.ContainerRestarts{c}}}
	}
	k := &clusters{answers: [][]kube.ClusterRestarts{
		read(container(4, "running", ago(time.Hour))),
		read(container(6, "waiting", finished)),
		read(container(6, "running", finished)),
	}}
	var got []Record
	for range 3 {
		e.m.pullKube(ctx, k)
		items, _, err := e.m.List(ctx, Query{Objects: []ObjectRef{{ClusterID: cluster}}, From: time.Now().Add(-48 * time.Hour), To: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		got = items
	}
	if len(got) != 1 {
		t.Fatalf("records = %+v", got)
	}
	r := got[0]
	if r.Form != FormPod || r.Reason != edgeproto.ReasonOOMKill || r.Missed != 1 || r.Source != SourceKube || r.UpAt == nil || !r.UpAt.Equal(*started) ||
		!r.DownAt.Equal(*finished) || r.ExitCode == nil || *r.ExitCode != 137 {
		t.Fatalf("record = %+v", r)
	}
	// Raised while it was down, resolved once it ran again.
	if inc := e.incident(t, r); inc.Status != incidents.StatusResolved {
		t.Errorf("incident %s, want resolved once the container runs", inc.Status)
	}
}
