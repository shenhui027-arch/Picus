package alertpush

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/alertmanager"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/testdb"
)

const webhookToken = "push-test-token"

var testDatabase = testdb.New("alertpush")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

func openPool(t *testing.T) *pgxpool.Pool { return testDatabase.Pool(t) }

// fakeAM is an Alertmanager: it keeps what is posted, answers GET /api/v2/alerts with each alert in
// the state set for it, and can deliver what it holds to Picus's webhook the way it would.
type fakeAM struct {
	*httptest.Server
	mu         sync.Mutex
	alerts     map[string]alertmanager.Alert // by fingerprint
	posts      int
	failPosts  bool
	failGroups bool                // answer /api/v2/alerts/groups with 503
	suppressed map[string][]string // fingerprint → silence ids
	muted      map[string][]string // fingerprint → time intervals muting its group
	config     string              // served at /api/v2/status; empty answers 500
	receiver   string              // the receiver of every group; "" means "picus"
}

func newFakeAM(t *testing.T) *fakeAM {
	f := &fakeAM{alerts: map[string]alertmanager.Alert{}, suppressed: map[string][]string{}, muted: map[string][]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/alerts":
			if f.failPosts {
				http.Error(w, "down", http.StatusServiceUnavailable)
				return
			}
			var posted []alertmanager.Alert
			if err := json.NewDecoder(r.Body).Decode(&posted); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f.posts++
			// Like Alertmanager: the valid alerts are taken, and any invalid one fails the post.
			var invalid []string
			for _, a := range posted {
				if !a.EndsAt.IsZero() && a.EndsAt.Before(a.StartsAt) {
					invalid = append(invalid, "start time must be before end time")
					continue
				}
				f.alerts[incidents.Fingerprint(a.Labels)] = a
			}
			if len(invalid) > 0 {
				http.Error(w, strings.Join(invalid, "; "), http.StatusBadRequest)
				return
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/alerts":
			var out []map[string]any
			for fp, a := range f.alerts {
				if !matches(r.URL.Query()["filter"], a.Labels) {
					continue
				}
				state, silenced := "active", f.suppressed[fp]
				if len(silenced) > 0 {
					state = "suppressed"
				}
				out = append(out, map[string]any{"fingerprint": fp, "labels": a.Labels, "startsAt": a.StartsAt, "endsAt": a.EndsAt,
					"status": map[string]any{"state": state, "silencedBy": silenced, "inhibitedBy": []string{}}})
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/alerts/groups" && f.failGroups:
			http.Error(w, "busy", http.StatusServiceUnavailable)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/alerts/groups":
			receiver := cmp.Or(f.receiver, "picus")
			var out []map[string]any
			for fp, a := range f.alerts {
				if !matches(r.URL.Query()["filter"], a.Labels) {
					continue
				}
				state, silenced, muted := "active", f.suppressed[fp], f.muted[fp]
				if len(silenced) > 0 || len(muted) > 0 {
					state = "suppressed"
				}
				out = append(out, map[string]any{"receiver": map[string]string{"name": receiver}, "labels": map[string]string{"alertname": a.Labels["alertname"]},
					"alerts": []map[string]any{{"fingerprint": fp, "labels": a.Labels, "startsAt": a.StartsAt, "endsAt": a.EndsAt,
						"status": map[string]any{"state": state, "silencedBy": silenced, "inhibitedBy": []string{}, "mutedBy": muted}}}})
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/status":
			if f.config == "" {
				http.Error(w, "no", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"config": map[string]string{"original": f.config}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// matches understands the name="value" filters the client sends.
func matches(filters []string, labels map[string]string) bool {
	for _, f := range filters {
		name, value, ok := strings.Cut(f, "=")
		if !ok || labels[name] != strings.Trim(value, `"`) {
			return false
		}
	}
	return true
}

func (f *fakeAM) held() []alertmanager.Alert {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []alertmanager.Alert
	for _, a := range f.alerts {
		out = append(out, a)
	}
	return out
}

type sources struct{ url string }

func (s *sources) Source(string) config.Component { return config.Component{URL: s.url} }

type env struct {
	t       *testing.T
	pool    *pgxpool.Pool
	incs    *incidents.Service
	handler http.Handler
	am      *fakeAM
	peer    *fakeAM
	src     *sources
	pusher  *Module
	mu      sync.Mutex
	created int // ChangeCreated: what queues an investigation
	opened  int // ChangeCycleOpened: what sends the alert card
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := openPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `TRUNCATE incidents, local_alerts RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authService := auth.NewService(pool)
	incs := incidents.New(pool, authService, config.Config{Security: config.Security{AlertWebhookToken: webhookToken}}, log)
	e := &env{t: t, pool: pool, incs: incs, am: newFakeAM(t), peer: newFakeAM(t)}
	incs.OnChange(func(_ context.Context, _ pgx.Tx, c incidents.Change) error {
		e.mu.Lock()
		defer e.mu.Unlock()
		switch c.Kind {
		case incidents.ChangeCreated:
			e.created++
		case incidents.ChangeCycleOpened:
			e.opened++
		}
		return nil
	})
	e.src = &sources{url: e.am.URL}
	client := alertmanager.New(e.src, []string{e.peer.URL})
	cfg := config.Alerting{Peers: []string{e.peer.URL}, ResendInterval: time.Minute, RouteTimeout: 2 * time.Minute}
	e.pusher = New(pool, client, incs, cfg, "https://picus.example.com", log)
	incs.UseAlertmanager(client.Configured, func() {})
	e.handler = httpapi.New(authService, config.Config{}, "test", fstest.MapFS{}, log, pool.Ping, incs)
	return e
}

func (e *env) counts() (created, opened int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.created, e.opened
}

func (e *env) wantCounts(created, opened int) {
	e.t.Helper()
	if c, o := e.counts(); c != created || o != opened {
		e.t.Fatalf("created %d, cycles opened %d; want %d, %d", c, o, created, opened)
	}
}

// open raises a host security style incident the way hostsec does.
func (e *env) open(key string) incidents.Incident {
	e.t.Helper()
	var inc incidents.Incident
	err := pgx.BeginFunc(context.Background(), e.pool, func(tx pgx.Tx) error {
		var err error
		inc, err = e.incs.Open(context.Background(), tx, incidents.NewIncident{
			GroupKey: key, Title: "SSH 允许 root 登录（web-01）", Severity: "P2", Alert: true, AlertName: "ssh_root_login",
			Labels: map[string]string{"source": "host_security", "host": "web-01", "device_id": "7", "empty": ""},
		})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return inc
}

func (e *env) resolve(id int64) {
	e.t.Helper()
	if err := pgx.BeginFunc(context.Background(), e.pool, func(tx pgx.Tx) error {
		return e.incs.ResolveSystem(context.Background(), tx, id, incidents.TimelineAutoResolved, nil, false)
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) round() {
	e.t.Helper()
	if err := e.pusher.Round(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

// deliver sends what am holds to the webhook as Alertmanager would (status by endsAt).
func (e *env) deliver(am *fakeAM, status string) {
	e.t.Helper()
	var alerts []map[string]any
	for _, a := range am.held() {
		alerts = append(alerts, map[string]any{"status": status, "labels": a.Labels, "annotations": a.Annotations,
			"startsAt": a.StartsAt, "endsAt": a.EndsAt, "fingerprint": incidents.Fingerprint(a.Labels)})
	}
	body, _ := json.Marshal(map[string]any{"groupLabels": map[string]string{"alertname": "ssh_root_login"}, "alerts": alerts})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/incidents/alertmanager", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+webhookToken)
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("webhook: %d %s", rec.Code, rec.Body)
	}
}

func (e *env) route(id int64) incidents.AlertRoute {
	e.t.Helper()
	r, err := e.incs.LocalRoute(context.Background(), id)
	if err != nil || r == nil {
		e.t.Fatalf("route of %d: %v %v", id, r, err)
	}
	return *r
}

// expire makes the pending wait of every local alert older than the route timeout.
func (e *env) expire() {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), `UPDATE local_alerts SET state_at = now() - interval '1 hour'`); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) incidentCount() int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM incidents`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// The normal road: held at Open, posted to every member, released once when routed back; repeats and
// recoveries delivered for it change nothing; its end is posted with endsAt and then it is done.
func TestLocalAlertIsRoutedBackOnce(t *testing.T) {
	e := newEnv(t)
	inc := e.open("hostsec:7:ssh_root_login")
	e.wantCounts(0, 0)
	if r := e.route(inc.ID); r.State != incidents.RoutePending {
		t.Fatalf("route = %+v", r)
	}

	before := time.Now()
	e.round()
	for _, am := range []*fakeAM{e.am, e.peer} {
		held := am.held()
		if len(held) != 1 {
			t.Fatalf("member %s holds %d alerts", am.URL, len(held))
		}
		a := held[0]
		if a.Labels["source"] != "picus" || a.Labels["picus_source"] != "host_security" || a.Labels["alertname"] != "ssh_root_login" ||
			a.Labels["severity"] != "error" || a.Labels["picus_key"] != "hostsec:7:ssh_root_login" || a.Labels["host"] != "web-01" {
			t.Fatalf("labels = %v", a.Labels)
		}
		if _, ok := a.Labels["empty"]; ok {
			t.Fatal("an empty label was posted")
		}
		if a.EndsAt.Before(before.Add(3*time.Minute)) || !strings.HasSuffix(a.GeneratorURL, "/incidents/1") {
			t.Fatalf("endsAt %s, generatorURL %q: firing alerts must outlive a few missed rounds", a.EndsAt, a.GeneratorURL)
		}
	}

	e.deliver(e.am, "firing")
	e.wantCounts(1, 1)
	if r := e.route(inc.ID); r.State != incidents.RouteRouted || r.AcceptedAt == nil {
		t.Fatalf("route = %+v", r)
	}
	// Alertmanager repeats, and its peer delivers the same alert: nothing new.
	e.deliver(e.am, "firing")
	e.deliver(e.peer, "firing")
	e.deliver(e.am, "resolved")
	e.wantCounts(1, 1)
	if got, err := e.incs.Incident(context.Background(), inc.ID); err != nil || got.Status != incidents.StatusFiring {
		t.Fatalf("a recovery Picus did not post resolved the incident: %+v %v", got, err)
	}

	e.resolve(inc.ID)
	e.round()
	for _, am := range []*fakeAM{e.am, e.peer} {
		if a := am.held()[0]; a.EndsAt.After(time.Now()) {
			t.Fatalf("the end was not posted: endsAt %s", a.EndsAt)
		}
	}
	var done bool
	if err := e.pool.QueryRow(context.Background(), `SELECT done FROM local_alerts`).Scan(&done); err != nil || !done {
		t.Fatalf("done = %v, %v", done, err)
	}
	posts := e.am.posts
	e.round()
	if e.am.posts != posts {
		t.Fatal("a done alert was posted again")
	}
}

func TestQuarantineRestored(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	ended := e.open("restore:ended")
	e.resolve(ended.ID)
	active := e.open("restore:active")
	for _, want := range []int64{1, 0} {
		var n int64
		if err := pgx.BeginFunc(ctx, e.pool, func(tx pgx.Tx) error {
			var err error
			n, err = QuarantineRestored(ctx, tx)
			return err
		}); err != nil || n != want {
			t.Fatalf("retired %d local alerts, want %d, err %v", n, want, err)
		}
	}
	e.round()
	if alerts := e.am.held(); len(alerts) != 1 || alerts[0].Labels[incidents.LabelPicusKey] != "restore:active" {
		t.Fatalf("posted after restore: %+v", alerts)
	}
	e.wantCounts(0, 0)
	e.deliver(e.am, "firing")
	e.src.url = ""
	e.round()
	e.wantCounts(1, 1)
	if e.route(ended.ID).State != incidents.RouteDropped || e.route(active.ID).State != incidents.RouteRouted {
		t.Fatal("unexpected restored routes")
	}
}

// An incident that started by a host clock running ahead of ours can end, by ours, before it started.
// Its end is still posted (no earlier than its start) and the alert is done, not posted again forever.
func TestEndBeforeStartIsStillPosted(t *testing.T) {
	e := newEnv(t)
	inc := e.open("hostsec:7:ssh_root_login")
	e.round()
	e.deliver(e.am, "firing")
	e.resolve(inc.ID)
	if _, err := e.pool.Exec(context.Background(), `UPDATE local_alerts SET starts_at = ends_at + interval '20 seconds'`); err != nil {
		t.Fatal(err)
	}
	e.round()
	var done bool
	var pushError string
	if err := e.pool.QueryRow(context.Background(), `SELECT done, push_error FROM local_alerts`).Scan(&done, &pushError); err != nil || !done || pushError != "" {
		t.Fatalf("done = %v, push error %q, %v", done, pushError, err)
	}
	for _, am := range []*fakeAM{e.am, e.peer} {
		if a := am.held()[0]; a.EndsAt.Before(a.StartsAt) || a.EndsAt.After(time.Now().Add(time.Minute)) {
			t.Fatalf("posted end %s for start %s", a.EndsAt, a.StartsAt)
		}
	}
}

// Without an Alertmanager the incident starts at once, as it always did.
func TestWithoutAlertmanagerTheIncidentStartsAtOnce(t *testing.T) {
	e := newEnv(t)
	e.src.url = ""
	inc := e.open("hostsec:7:ssh_root_login")
	e.wantCounts(1, 1)
	if r := e.route(inc.ID); r.State != incidents.RouteDirect || r.Reason != incidents.DirectNotConfigured {
		t.Fatalf("route = %+v", r)
	}
	e.resolve(inc.ID)
	e.round()
	if len(e.am.held()) != 0 {
		t.Fatal("posted without an Alertmanager")
	}
}

// Alertmanager down: after the route timeout the incident is raised directly and the post keeps
// being retried; once Alertmanager is back and delivers the same alert, nothing is raised twice.
func TestPushFailureFallsBackAndStaysIdempotent(t *testing.T) {
	e := newEnv(t)
	e.am.failPosts, e.peer.failPosts = true, true
	inc := e.open("hostsec:7:ssh_root_login")
	e.round()
	e.wantCounts(0, 0)
	if r := e.route(inc.ID); r.PushError == "" || r.AcceptedAt != nil {
		t.Fatalf("route = %+v", r)
	}
	e.expire()
	e.round()
	e.wantCounts(1, 1)
	if r := e.route(inc.ID); r.State != incidents.RouteDirect || r.Reason != incidents.DirectPushFailed {
		t.Fatalf("route = %+v", r)
	}

	e.am.failPosts, e.peer.failPosts = false, false
	e.round()
	if len(e.am.held()) != 1 {
		t.Fatal("the retry did not reach Alertmanager")
	}
	e.deliver(e.am, "firing")
	e.deliver(e.am, "firing")
	e.wantCounts(1, 1)
	if n := e.incidentCount(); n != 1 {
		t.Fatalf("%d incidents", n)
	}
}

// One member down: the alert still counts as handed over, and the error names what failed.
func TestOneMemberDownStillHandsOver(t *testing.T) {
	e := newEnv(t)
	e.peer.failPosts = true
	inc := e.open("hostsec:7:ssh_root_login")
	e.round()
	if r := e.route(inc.ID); r.AcceptedAt == nil || !strings.Contains(r.PushError, "503") {
		t.Fatalf("route = %+v", r)
	}
}

// Accepted but never routed back (Alertmanager does not route it to Picus): raised directly.
func TestNotRoutedBackFallsBack(t *testing.T) {
	e := newEnv(t)
	inc := e.open("hostsec:7:ssh_root_login")
	e.round()
	e.expire()
	e.round()
	e.wantCounts(1, 1)
	if r := e.route(inc.ID); r.State != incidents.RouteDirect || r.Reason != incidents.DirectNotRoutedBack {
		t.Fatalf("route = %+v", r)
	}
}

// Silenced in Alertmanager: held, past the route timeout too, until the silence ends and it comes back.
func TestSilencedAlertIsHeldUntilItComesBack(t *testing.T) {
	e := newEnv(t)
	inc := e.open("hostsec:7:ssh_root_login")
	e.round()
	for _, a := range e.am.held() {
		e.am.suppressed[incidents.Fingerprint(a.Labels)] = []string{"silence-1"}
	}
	e.expire()
	e.round()
	e.round()
	e.wantCounts(0, 0)
	r := e.route(inc.ID)
	if r.State != incidents.RouteSuppressed || len(r.SuppressedBy) != 1 || r.SuppressedBy[0] != "silence-1" {
		t.Fatalf("route = %+v", r)
	}

	e.am.suppressed = map[string][]string{}
	e.deliver(e.am, "firing")
	e.wantCounts(1, 1)
	if r := e.route(inc.ID); r.State != incidents.RouteRouted {
		t.Fatalf("route = %+v", r)
	}
}

// Out of order: a recovery delivered before the firing is ignored, the firing still releases it once;
// a resolve the module made before it was routed still opens and settles its cycle once it is.
func TestOutOfOrderDeliveries(t *testing.T) {
	e := newEnv(t)
	inc := e.open("hostsec:7:ssh_root_login")
	e.round()
	e.deliver(e.am, "resolved")
	e.wantCounts(0, 0)

	e.resolve(inc.ID) // ended before Alertmanager routed it: still posted firing so it is heard of
	e.round()
	if a := e.am.held()[0]; a.EndsAt.Before(time.Now()) {
		t.Fatal("a pending alert that ended was posted ended before it was routed")
	}
	e.deliver(e.am, "firing")
	e.wantCounts(1, 1)
	var status string
	if err := e.pool.QueryRow(context.Background(), `SELECT status FROM incident_alert_cycles WHERE incident_id = $1`, inc.ID).Scan(&status); err != nil || status != "resolving" {
		t.Fatalf("cycle status %q, %v", status, err)
	}
	e.round()
	if a := e.am.held()[0]; a.EndsAt.After(time.Now()) {
		t.Fatal("the end was not posted once it was routed")
	}
}

// A person ending the incident first: never raised, even when Alertmanager delivers it later; the
// next incident under the same group key gets an alert of its own.
func TestClosedFirstIsNeverRaised(t *testing.T) {
	e := newEnv(t)
	inc := e.open("hostsec:7:ssh_root_login")
	e.round()
	if err := e.incs.Act(context.Background(), inc.ID, "resolve", auth.User{Username: "ops"}); err != nil {
		t.Fatal(err)
	}
	if r := e.route(inc.ID); r.State != incidents.RouteDropped {
		t.Fatalf("route = %+v", r)
	}
	if _, err := e.pool.Exec(context.Background(), `UPDATE incidents SET status = 'closed', closed_at = now() WHERE id = $1`, inc.ID); err != nil {
		t.Fatal(err)
	}
	e.deliver(e.am, "firing")
	e.wantCounts(0, 0)

	next := e.open("hostsec:7:ssh_root_login")
	if next.ID == inc.ID {
		t.Fatal("a closed incident was reused")
	}
	e.round()
	if len(e.am.held()) != 2 {
		t.Fatalf("the second incident's alert shares the first one's fingerprint: %d held", len(e.am.held()))
	}
}

// age moves every local alert's wait clock back by d.
func (e *env) age(d time.Duration) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), `UPDATE local_alerts SET state_at = now() - make_interval(secs => $1)`, d.Seconds()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) heldFingerprint() string {
	e.t.Helper()
	held := e.am.held()
	if len(held) != 1 {
		e.t.Fatalf("Alertmanager holds %d alerts", len(held))
	}
	return incidents.Fingerprint(held[0].Labels)
}

// The Picus route waits 15s for a new group and 5m (Alertmanager's default) before a group already
// notified sends again, and is muted on Sunday nights: wait = 15s + 5m + 30s.
const fullModeConfig = `
route:
  receiver: picus
  group_by: [alertname]
  group_wait: 15s
  group_interval: 5m
  routes:
    - receiver: picus
      mute_time_intervals: [sunday-maintenance]
receivers:
  - name: picus
    webhook_configs: [{url: "http://picus:8080/api/v1/incidents/alertmanager"}]
time_intervals:
  - name: sunday-maintenance
    time_intervals: [{weekdays: [sunday], times: [{start_time: "02:00", end_time: "04:00"}]}]
`

const conclusionsModeConfig = `
global:
  smtp_smarthost: smtp.example.com:587
  smtp_from: alertmanager@example.com
route:
  receiver: ops-email
  group_by: [alertname]
  routes:
    - receiver: picus
      continue: true
      group_wait: 15s
      group_interval: 5m
      mute_time_intervals: [sunday-maintenance]
    - matchers: [severity="critical"]
      receiver: ops-oncall-im
    - receiver: ops-email
receivers:
  - name: picus
    webhook_configs: [{url: "http://picus:8080/api/v1/incidents/alertmanager"}]
  - name: ops-email
    email_configs: [{to: ops@example.com}]
  - name: ops-oncall-im
    webhook_configs: [{url: "https://im.example.com/hook"}]
time_intervals:
  - name: sunday-maintenance
    time_intervals: [{weekdays: [sunday], times: [{start_time: "02:00", end_time: "04:00"}]}]
`

// #246: a maintenance window and a group's legitimate wait are waits, not routing failures; only a
// definite failure raises the incident directly. Both notification modes route the same way to Picus.
func TestRouteWaitFollowsAlertmanager(t *testing.T) {
	for mode, cfg := range map[string]string{"full": fullModeConfig, "conclusions_only": conclusionsModeConfig} {
		setup := func(t *testing.T) *env {
			e := newEnv(t)
			e.am.config, e.peer.config = cfg, cfg
			return e
		}

		t.Run(mode+"/maintenance window", func(t *testing.T) {
			e := setup(t)
			inc := e.open("hostsec:7:ssh_root_login")
			e.round()
			fp := e.heldFingerprint()
			e.peer.mu.Lock()
			e.peer.alerts[fp] = e.am.held()[0]
			e.peer.muted[fp] = []string{"sunday-maintenance"} // one member says muted: muted
			e.peer.mu.Unlock()
			e.age(time.Hour)
			e.round()
			e.round()
			e.wantCounts(0, 0)
			r := e.route(inc.ID)
			if r.State != incidents.RouteMuted || len(r.SuppressedBy) != 1 || r.SuppressedBy[0] != "sunday-maintenance" {
				t.Fatalf("route = %+v", r)
			}

			e.peer.mu.Lock()
			e.peer.muted = map[string][]string{}
			e.peer.mu.Unlock()
			e.round()
			if r := e.route(inc.ID); r.State != incidents.RoutePending {
				t.Fatalf("after the window: route = %+v", r)
			}
			e.round() // the group flushes within its wait: still nothing raised
			e.wantCounts(0, 0)
			e.deliver(e.am, "firing")
			e.deliver(e.peer, "firing")
			e.wantCounts(1, 1)
		})

		t.Run(mode+"/group interval wait", func(t *testing.T) {
			e := setup(t)
			inc := e.open("hostsec:7:ssh_root_login")
			e.round()
			e.age(4 * time.Minute) // a group already notified: waits up to group_interval
			e.round()
			e.wantCounts(0, 0)
			e.age(8 * time.Minute) // past one wait, still in a Picus group: not yet a failure
			e.round()
			e.wantCounts(0, 0)
			if r := e.route(inc.ID); r.State != incidents.RoutePending || r.PushError != "" {
				t.Fatalf("route = %+v", r)
			}
			e.deliver(e.am, "firing")
			e.wantCounts(1, 1)
		})

		t.Run(mode+"/delivery failure", func(t *testing.T) {
			e := setup(t)
			e.am.failPosts, e.peer.failPosts = true, true
			inc := e.open("hostsec:7:ssh_root_login")
			e.round()
			e.age(4 * time.Minute)
			e.round()
			e.wantCounts(0, 0)
			e.age(10 * time.Minute)
			e.round()
			e.wantCounts(1, 1)
			if r := e.route(inc.ID); r.State != incidents.RouteDirect || r.Reason != incidents.DirectPushFailed {
				t.Fatalf("route = %+v", r)
			}
		})
	}
}

// A configuration that never sends the alert to Picus is a definite failure as soon as it is accepted.
func TestNoPicusRouteRaisesAtOnce(t *testing.T) {
	e := newEnv(t)
	e.am.config = `
route:
  receiver: ops-im
receivers:
  - name: ops-im
    webhook_configs: [{url: "https://im.example.com/hook"}]
`
	e.peer.config = e.am.config
	inc := e.open("hostsec:7:ssh_root_login")
	e.round()
	e.wantCounts(1, 1)
	if r := e.route(inc.ID); r.State != incidents.RouteDirect || r.Reason != incidents.DirectNoPicusRoute {
		t.Fatalf("route = %+v", r)
	}
}

// #254: an alert missing only from the members that answered is not known to be missing.
func TestPartialAnswersAreNotAbsence(t *testing.T) {
	setup := func(t *testing.T) (*env, int64) {
		e := newEnv(t)
		inc := e.open("hostsec:7:ssh_root_login")
		e.round()
		e.peer.mu.Lock()
		e.peer.alerts = map[string]alertmanager.Alert{} // B has not got it (or lost it)
		e.peer.mu.Unlock()
		return e, inc.ID
	}
	// No configuration readable here: wait = route_timeout (2m), bound = 4m. Only the route check runs:
	// a full round would post the alert to B again.
	check := func(t *testing.T, e *env) {
		t.Helper()
		if err := e.pusher.routeCheck(context.Background(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("A down, B empty: waits", func(t *testing.T) {
		e, id := setup(t)
		e.am.mu.Lock()
		e.am.failGroups = true
		e.am.mu.Unlock()
		e.age(3 * time.Minute)
		check(t, e)
		e.wantCounts(0, 0)
		if r := e.route(id); r.State != incidents.RoutePending {
			t.Fatalf("route = %+v", r)
		}

		// A answers again and reports the alert muted: held.
		fp := e.heldFingerprint()
		e.am.mu.Lock()
		e.am.failGroups = false
		e.am.muted[fp] = []string{"sunday-maintenance"}
		e.am.mu.Unlock()
		check(t, e)
		e.wantCounts(0, 0)
		if r := e.route(id); r.State != incidents.RouteMuted {
			t.Fatalf("route = %+v", r)
		}
	})

	t.Run("every member answers, none holds it: missing", func(t *testing.T) {
		e, id := setup(t)
		e.am.mu.Lock()
		e.am.alerts = map[string]alertmanager.Alert{}
		e.am.mu.Unlock()
		e.age(3 * time.Minute)
		check(t, e)
		e.wantCounts(1, 1)
		if r := e.route(id); r.State != incidents.RouteDirect || r.Reason != incidents.DirectNotRoutedBack {
			t.Fatalf("route = %+v", r)
		}
	})

	t.Run("every member down: bounded", func(t *testing.T) {
		e, id := setup(t)
		e.am.mu.Lock()
		e.am.failGroups = true
		e.am.mu.Unlock()
		e.peer.mu.Lock()
		e.peer.failGroups = true
		e.peer.mu.Unlock()
		e.age(3 * time.Minute)
		check(t, e)
		e.wantCounts(0, 0)
		e.age(5 * time.Minute)
		check(t, e)
		e.wantCounts(1, 1)
		if r := e.route(id); r.State != incidents.RouteDirect || r.Reason != incidents.DirectStatusUnknown {
			t.Fatalf("route = %+v", r)
		}
	})
}

func TestIndexAlertGroupsFiltersPicusReceiversAndMergesByFingerprint(t *testing.T) {
	routing := &alertmanager.Routing{PicusReceivers: map[string]struct{}{"picus-main": {}}}
	groups := []alertmanager.Group{
		{
			Receiver: "non-picus",
			Alerts: []alertmanager.GroupAlert{
				{Fingerprint: "fp-1", State: "suppressed", SilencedBy: []string{"s-ignored"}},
			},
		},
		{
			Receiver: "picus-main",
			Alerts: []alertmanager.GroupAlert{
				{Fingerprint: "fp-1", State: "active", MutedBy: []string{"night"}},
				{Fingerprint: "fp-2", State: "suppressed", SilencedBy: []string{"s-1"}},
			},
		},
	}
	byFP := indexAlertGroups(groups, routing)
	if !byFP["fp-1"].present || !byFP["fp-1"].active || len(byFP["fp-1"].silencedBy) != 0 || len(byFP["fp-1"].mutedBy) != 1 {
		t.Fatalf("fp-1 = %+v", byFP["fp-1"])
	}
	if !byFP["fp-2"].suppressed || len(byFP["fp-2"].silencedBy) != 1 {
		t.Fatalf("fp-2 = %+v", byFP["fp-2"])
	}
}
