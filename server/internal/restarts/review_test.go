package restarts

import (
	"context"
	"slices"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/kube"
)

// A clean exit the restart policy brought back is abnormal; one a person or a timer ran is not.
func TestAbnormalCleanExit(t *testing.T) {
	for _, c := range []struct {
		trigger string
		want    bool
	}{{"auto", true}, {"unknown", false}, {"manual", false}} {
		if got := abnormal(Record{Reason: "success", Trigger: c.trigger}); got != c.want {
			t.Errorf("success/%s: abnormal %v, want %v", c.trigger, got, c.want)
		}
	}
}

// A pod recreated under the same name starts its counter again; a truncated list forgets nobody.
func TestKubeRecordsPodUIDAndTruncation(t *testing.T) {
	up := time.Now().UTC().Add(-time.Minute)
	item := kube.ContainerRestarts{Namespace: "ns", Pod: "db-0", Container: "main", PodUID: "uid-2", Restarts: 2, State: "running", StartedAt: &up}
	prev := kubeCursor{Containers: map[string]kubeSeen{"ns/db-0/main": {Restarts: 12, UID: "uid-1", Open: true}, "ns/other/main": {Restarts: 1}}}
	out, next := kubeRecords(kube.ClusterRestarts{ClusterID: 1, Containers: []kube.ContainerRestarts{item}}, prev, true)
	if len(out) != 1 || *out[0].Restarts != 2 || out[0].Missed != 1 || next.Containers["ns/db-0/main"].UID != "uid-2" {
		t.Fatalf("records %+v, next %+v", out, next)
	}
	if _, kept := next.Containers["ns/other/main"]; kept {
		t.Fatal("a complete list forgets containers no longer listed")
	}
	// A counter that went back is a recreated pod too (cursors from before the UID was kept).
	legacy := kubeCursor{Containers: map[string]kubeSeen{"ns/db-0/main": {Restarts: 12}}}
	if out, _ := kubeRecords(kube.ClusterRestarts{ClusterID: 1, Containers: []kube.ContainerRestarts{item}}, legacy, true); len(out) != 1 || *out[0].Restarts != 2 {
		t.Fatalf("legacy cursor: %+v", out)
	}
	_, next = kubeRecords(kube.ClusterRestarts{ClusterID: 1, Truncated: true, Containers: []kube.ContainerRestarts{item}}, prev, true)
	if _, kept := next.Containers["ns/other/main"]; !kept {
		t.Fatal("a truncated list keeps the counters it did not return")
	}
}

// A recent pull does not prove observation. Only confirmed progress within the retained
// window counts, and overlapping interruptions must not create duplicate covered time.
func TestFormCoverageIntervals(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return from.Add(time.Duration(minutes) * time.Minute) }
	first, to := at(3), at(60)
	form := FormCoverage{Host: "device:1", Form: FormProcess, FirstObservedAt: &first}
	o := Observer{Observable: true}
	unknown, gaps := formCoverage(form, o, time.Time{}, to, from, to, from, nil)
	if unknown.Through != nil || unknown.State != CoverageUnobservable || len(unknown.Intervals) != 0 ||
		len(gaps) != 2 || gaps[1].Reason != "not_pulled" {
		t.Fatalf("legacy Edge without progress: %+v, gaps %+v", unknown, gaps)
	}
	gap := func(a, b int) CoverageGap {
		start, end := at(a), at(b)
		return CoverageGap{From: &start, To: &end, Reason: "gap:read_failed"}
	}
	got, gaps := formCoverage(form, o, at(55), to, from, to, at(5), []CoverageGap{
		gap(-1, 2), gap(10, 15), gap(12, 20), gap(25, 27), gap(50, 70),
	})
	want := []CoverageInterval{{at(5), at(10)}, {at(20), at(25)}, {at(27), at(50)}}
	if got.State != CoveragePartial || !slices.Equal(got.Intervals, want) || !gaps[2].From.Equal(from) ||
		!gaps[len(gaps)-2].To.Equal(to) || gaps[len(gaps)-1].Reason != "not_pulled" {
		t.Fatalf("covered %+v, gaps %+v", got, gaps)
	}
	if complete, gaps := formCoverage(form, o, to, to, first, to, from, nil); complete.State != CoverageObserved ||
		len(gaps) != 0 || !slices.Equal(complete.Intervals, []CoverageInterval{{first, to}}) {
		t.Fatalf("complete observation: %+v, gaps %+v", complete, gaps)
	}
}

// Through moves only once every page is in, and coverage reports it; a window before the retained
// history is a gap.
func TestThroughAndRetention(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	first, last := *ago(10 * time.Minute), *ago(time.Minute)
	f := e.online(func(p edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		if p.After == 0 {
			return edgeproto.RestartsList{Epoch: "e1", Records: []edgeproto.RestartRecord{crash(1, ago(30*time.Minute), ago(29*time.Minute))},
				More: true, Through: first, Observers: observedAll}, nil
		}
		return edgeproto.RestartsList{Epoch: "e1", Records: []edgeproto.RestartRecord{}, Through: last, Observers: observedAll}, nil
	})
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	var cursor edgeCursor
	if _, _, err := loadCursor(ctx, testPool, deviceHost(e.deviceID), &cursor); err != nil || !cursor.Through.Equal(last) || cursor.After != 1 {
		t.Fatalf("cursor %+v, %v", cursor, err)
	}
	c, err := e.m.Coverage(ctx, time.Now().Add(-time.Hour), time.Now(), []ObjectRef{{DeviceID: e.deviceID}})
	if err != nil || c.Through == nil || !c.Through.Equal(last) {
		t.Fatalf("coverage %+v, %v", c, err)
	}
	old := time.Now().Add(-time.Duration(e.m.opts.Config.RetentionDays+1) * 24 * time.Hour)
	c, err = e.m.Coverage(ctx, old, old.Add(time.Hour), []ObjectRef{{DeviceID: e.deviceID}})
	if err != nil {
		t.Fatal(err)
	}
	retention := false
	for _, g := range c.Missing {
		retention = retention || g.Reason == "retention"
	}
	if !retention || c.State == CoverageObserved {
		t.Fatalf("coverage before the retention: %+v", c)
	}
}

// The counter check (up time = State.StartedAt) and the event (up time = its publication) of one
// container run are one record, whichever arrives first, and raise one incident.
func TestContainerCountAndEventAreOneRestart(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	started := ago(time.Minute)
	event := started.Add(300 * time.Millisecond)
	count := 4
	byCount := edgeproto.RestartRecord{Seq: 1, Form: edgeproto.FormContainer, Object: "c1", Name: "web", UpAt: started, Restarts: &count,
		Reason: edgeproto.ReasonUnknown, Trigger: edgeproto.TriggerAuto, Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionCountOnly}
	byEvent := edgeproto.RestartRecord{Seq: 2, Form: edgeproto.FormContainer, Object: "c1", Name: "web", DownAt: ago(2 * time.Minute), UpAt: &event,
		Signal: "KILL", Reason: edgeproto.ReasonSignal, Trigger: edgeproto.TriggerAuto, Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionExact}
	f := e.online(func(p edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		return edgeproto.RestartsList{Epoch: "e1", Records: []edgeproto.RestartRecord{byCount, byEvent}[p.After:], Observers: observedAll}, nil
	})
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	got := e.records(t)
	if len(got) != 1 || got[0].Precision != edgeproto.PrecisionExact || got[0].Signal != "KILL" || got[0].Restarts == nil || *got[0].Restarts != 4 {
		t.Fatalf("records %+v", got)
	}
}

// A container the runtime deleted settles the incidents its restarts raised.
func TestRemovedContainerResolvesItsIncidents(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	removed := false
	rec := edgeproto.RestartRecord{Seq: 1, Form: edgeproto.FormContainer, Object: "c9", Name: "tmp", DownAt: ago(time.Minute),
		Signal: "KILL", Reason: edgeproto.ReasonSignal, Trigger: edgeproto.TriggerAuto, GaveUp: true,
		Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionExact}
	f := e.online(func(p edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		answer := edgeproto.RestartsList{Epoch: "e1", Observers: observedAll, Records: []edgeproto.RestartRecord{rec}[p.After:]}
		if removed {
			answer.Removed = []edgeproto.RestartRemoved{{Form: edgeproto.FormContainer, Object: "c9", At: time.Now().UTC()}}
		}
		return answer, nil
	})
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	got := e.records(t)
	if len(got) != 1 || e.incident(t, got[0]).Status != incidents.StatusFiring {
		t.Fatalf("records %+v", got)
	}
	removed = true
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	if inc := e.incident(t, e.records(t)[0]); inc.Status != incidents.StatusResolved {
		t.Fatalf("incident %s, want resolved once the container is gone", inc.Status)
	}
}

// A crash loop's incident settles once the service has run a full loop window since its last
// restart, watched the whole time and caught up; while the host is not watched it stays open.
func TestLoopIncidentSettlesWhenStable(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var batch []edgeproto.RestartRecord
	watched := true
	f := e.online(func(edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		observers := observedAll
		if !watched {
			observers = []edgeproto.RestartObserver{{Form: edgeproto.FormSystemd, Reason: edgeproto.ObserverJournalDenied}}
		}
		return edgeproto.RestartsList{Epoch: "e1", Records: batch, Observers: observers, Through: time.Now().UTC()}, nil
	})
	for i := range 4 {
		start := time.Duration(38-i) * time.Minute
		batch = []edgeproto.RestartRecord{crash(uint64(i+1), ago(start), ago(start-5*time.Second))}
		if err := e.m.pullEdge(ctx, f.device); err != nil {
			t.Fatal(err)
		}
	}
	batch = nil
	if _, err := testPool.Exec(ctx, `UPDATE restart_observers SET first_observed_at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	loop := e.records(t)[0]
	if loop.IncidentKind != "loop" || e.incident(t, loop).Status != incidents.StatusFiring {
		t.Fatalf("no open loop: %+v", loop)
	}
	watched = false
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	e.m.settleStable(ctx)
	if e.incident(t, loop).Status != incidents.StatusFiring {
		t.Fatal("a host that cannot be watched proves nothing")
	}
	watched = true
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	e.m.settleStable(ctx)
	if inc := e.incident(t, loop); inc.Status != incidents.StatusResolved {
		t.Fatalf("incident %s, want resolved after a stable window", inc.Status)
	}
}

// As on a real host: another object there still holds the Edge's whole-host watermark back, and the
// Edge restarted after the object came up. The object's own form caught up, and the Edge saw it
// running after that gap, so a full window since the gap settles the loop.
func TestStableAfterAGapAndBesideAnotherHeldObject(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	var batch []edgeproto.RestartRecord
	f := e.online(func(edgeproto.RestartsListParams) (edgeproto.RestartsList, error) {
		now := time.Now().UTC()
		return edgeproto.RestartsList{Epoch: "e1", Records: batch, Observers: observedAll,
			Through:     now.Add(-time.Hour),
			FormThrough: map[string]time.Time{edgeproto.FormSystemd: now},
			Gaps:        []edgeproto.RestartGap{{Form: edgeproto.FormSystemd, From: now.Add(-25 * time.Minute), To: now.Add(-20 * time.Minute), Reason: "edge_down"}},
			Pending:     []edgeproto.RestartPending{{Form: edgeproto.FormContainer, Object: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}},
			Running:     []edgeproto.RestartRunning{{Form: edgeproto.FormSystemd, Object: "app.service", At: now, Since: now.Add(-35 * time.Minute)}},
		}, nil
	})
	for i := range 4 {
		start := time.Duration(38-i) * time.Minute
		batch = []edgeproto.RestartRecord{crash(uint64(i+1), ago(start), ago(start-5*time.Second))}
		if err := e.m.pullEdge(ctx, f.device); err != nil {
			t.Fatal(err)
		}
	}
	batch = nil
	if _, err := testPool.Exec(ctx, `UPDATE restart_observers SET first_observed_at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	loop := e.records(t)[0]
	if err := e.m.pullEdge(ctx, f.device); err != nil {
		t.Fatal(err)
	}
	e.m.settleStable(ctx)
	if inc := e.incident(t, loop); inc.Status != incidents.StatusResolved {
		t.Fatalf("incident %s, want resolved", inc.Status)
	}
}
