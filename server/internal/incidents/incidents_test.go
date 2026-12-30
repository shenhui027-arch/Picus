package incidents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/testdb"
)

const testToken = "test-webhook-token"

var testDatabase = testdb.New("incidents")

func TestMain(m *testing.M) { os.Exit(testDatabase.Run(m)) }

func openTestPool(t *testing.T) *pgxpool.Pool { return testDatabase.Pool(t) }

type testEnv struct {
	t       *testing.T
	pool    *pgxpool.Pool
	service *Service
	handler http.Handler
	changes *recorder
}

type recorder struct {
	mu      sync.Mutex
	changes []Change
}

func (r *recorder) hook(_ context.Context, _ pgx.Tx, change Change) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.changes = append(r.changes, change)
	return nil
}

func isCycleKind(kind ChangeKind) bool {
	return kind == ChangeCycleOpened || kind == ChangeCycleSettled || kind == ChangeCycleTriggered || kind == ChangeCycleRecoveryRetracted
}

// kinds lists the incident lifecycle changes; alert cycle changes are read with of.
func (r *recorder) kinds() []ChangeKind {
	r.mu.Lock()
	defer r.mu.Unlock()
	var kinds []ChangeKind
	for _, c := range r.changes {
		if !isCycleKind(c.Kind) {
			kinds = append(kinds, c.Kind)
		}
	}
	return kinds
}

// last is the latest incident lifecycle change.
func (r *recorder) last() Change {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.changes) - 1; i >= 0; i-- {
		if !isCycleKind(r.changes[i].Kind) {
			return r.changes[i]
		}
	}
	panic("no incident change recorded")
}

// of lists the changes of one kind, oldest first.
func (r *recorder) of(kind ChangeKind) []Change {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Change
	for _, c := range r.changes {
		if c.Kind == kind {
			out = append(out, c)
		}
	}
	return out
}

func newEnv(t *testing.T, token string) *testEnv {
	t.Helper()
	pool := openTestPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `TRUNCATE incidents, incident_alerts, incident_timeline, audit_log, sessions, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authService := auth.NewService(pool)
	service := New(pool, authService, config.Config{Security: config.Security{AlertWebhookToken: token}}, log)
	rec := &recorder{}
	service.OnChange(rec.hook)
	handler := httpapi.New(authService, config.Config{}, "test", fstest.MapFS{}, log, pool.Ping, service)
	return &testEnv{t: t, pool: pool, service: service, handler: handler, changes: rec}
}

func (e *testEnv) do(method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

// login creates a user with the role and returns its session cookie header.
func (e *testEnv) login(username, role string) map[string]string {
	e.t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("pw-"+username), bcrypt.MinCost)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO users (username, display_name, password_hash, role) VALUES ($1, $2, $3, $4)`,
		username, "显示-"+username, string(hash), role); err != nil {
		e.t.Fatal(err)
	}
	rec := e.do("POST", "/api/v1/auth/login", fmt.Sprintf(`{"username":%q,"password":%q}`, username, "pw-"+username),
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusOK {
		e.t.Fatalf("login %s: %d %s", username, rec.Code, rec.Body)
	}
	return map[string]string{"Cookie": rec.Header().Get("Set-Cookie"), "Content-Type": "application/json"}
}

var t0 = time.Date(2026, 11, 12, 10, 0, 0, 123456789, time.UTC)

func firing(name, fingerprint string, startsAt time.Time, labels ...string) webhookAlert {
	l := map[string]string{"alertname": name}
	for i := 0; i+1 < len(labels); i += 2 {
		l[labels[i]] = labels[i+1]
	}
	return webhookAlert{Status: "firing", Labels: l, Annotations: map[string]string{"summary": name + " 摘要"},
		StartsAt: startsAt, Fingerprint: fingerprint}
}

func resolved(a webhookAlert) webhookAlert {
	a.Status = "resolved"
	a.EndsAt = a.StartsAt.Add(time.Minute)
	return a
}

// send posts a webhook grouped by alertname, like Alertmanager with group_by: [alertname].
func (e *testEnv) send(alerts ...webhookAlert) *httptest.ResponseRecorder {
	e.t.Helper()
	body, err := json.Marshal(webhookPayload{GroupLabels: map[string]string{"alertname": alerts[0].Labels["alertname"]}, Alerts: alerts})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.do("POST", "/api/v1/incidents/alertmanager", string(body), map[string]string{"Authorization": "Bearer " + testToken})
}

func (e *testEnv) mustSend(alerts ...webhookAlert) {
	e.t.Helper()
	if rec := e.send(alerts...); rec.Code != http.StatusOK {
		e.t.Fatalf("webhook: %d %s", rec.Code, rec.Body)
	}
}

func (e *testEnv) all() []Incident {
	e.t.Helper()
	items, _, err := listIncidents(context.Background(), e.pool, listFilter{limit: 100})
	if err != nil {
		e.t.Fatal(err)
	}
	return items
}

func (e *testEnv) only() Incident {
	e.t.Helper()
	items := e.all()
	if len(items) != 1 {
		e.t.Fatalf("want 1 incident, got %d: %+v", len(items), items)
	}
	return items[0]
}

func (e *testEnv) timeline(id int64) []TimelineEntry {
	e.t.Helper()
	entries, err := listTimeline(context.Background(), e.pool, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return entries
}

func equalKinds(got []ChangeKind, want ...ChangeKind) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestWebhookChecksToken(t *testing.T) {
	e := newEnv(t, "")
	if rec := e.send(firing("A", "fp1", t0)); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d", rec.Code)
	}

	e = newEnv(t, testToken)
	body := `{"alerts":[]}`
	for name, header := range map[string]map[string]string{
		"missing": nil,
		"wrong":   {"Authorization": "Bearer nope"},
		"scheme":  {"Authorization": testToken},
	} {
		if rec := e.do("POST", "/api/v1/incidents/alertmanager", body, header); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s token: %d", name, rec.Code)
		}
	}
	if rec := e.do("POST", "/api/v1/incidents/alertmanager", body, map[string]string{"Authorization": "Bearer " + testToken}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("right token: %d %s", rec.Code, rec.Body)
	}
	if len(e.all()) != 0 {
		t.Fatal("rejected calls created incidents")
	}
}

func TestWebhookMergesAlertsOfAGroup(t *testing.T) {
	e := newEnv(t, testToken)
	first := firing("TargetDown", "fp1", t0, "severity", "warning", "job", "node")
	e.mustSend(first)
	inc := e.only()
	if inc.Status != StatusFiring || inc.AlertCount != 1 || inc.FiringCount != 1 || inc.Severity != "P3" ||
		inc.Title != "TargetDown 摘要" || inc.Service != "node" || inc.GroupKey != `{"alertname":"TargetDown"}` || !inc.StartedAt.Equal(t0.Truncate(time.Microsecond)) {
		t.Fatalf("created: %+v", inc)
	}
	if inc.Labels == nil {
		t.Fatal("labels is nil")
	}
	if tl := e.timeline(inc.ID); len(tl) != 1 || tl[0].Kind != "alert" || tl[0].Code != TimelineAlertCreated || tl[0].Text != "TargetDown 摘要" || tl[0].Line() != "TargetDown 触发：TargetDown 摘要，事件创建" {
		t.Fatalf("timeline: %+v", tl)
	}

	// A repeated notification of the same firing only refreshes last_seen_at.
	e.mustSend(first)
	again := e.only()
	if again.AlertCount != 1 || !again.LastSeenAt.After(inc.LastSeenAt) || len(e.timeline(inc.ID)) != 1 {
		t.Fatalf("repeat: %+v", again)
	}

	// Another alert of the group merges in and raises the severity; severity never drops.
	e.mustSend(first, firing("TargetDown", "fp2", t0, "severity", "critical"))
	e.mustSend(firing("TargetDown", "fp3", t0, "severity", "info"))
	merged := e.only()
	if merged.AlertCount != 3 || merged.FiringCount != 3 || merged.Severity != "P1" || len(e.timeline(inc.ID)) != 3 {
		t.Fatalf("merged: %+v", merged)
	}
	if got := e.changes.kinds(); !equalKinds(got, ChangeCreated) {
		t.Fatalf("changes: %v", got)
	}
}

func TestWebhookSplitsBodyByIncidentKey(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("Disk", "fp1", t0, "incident_key", "db-1"), firing("Disk", "fp2", t0, "incident_key", "db-2"))
	items := e.all()
	if len(items) != 2 || items[0].GroupKey == items[1].GroupKey {
		t.Fatalf("incidents: %+v", items)
	}
}

func TestAlertsRecoveringResolveAndReopen(t *testing.T) {
	e := newEnv(t, testToken)
	a, b := firing("CPU", "fp1", t0), firing("CPU", "fp2", t0)
	e.mustSend(a, b)

	e.mustSend(resolved(a), b)
	if inc := e.only(); inc.Status != StatusFiring || inc.FiringCount != 1 {
		t.Fatalf("partly recovered: %+v", inc)
	}

	e.mustSend(resolved(a), resolved(b))
	inc := e.only()
	if inc.Status != StatusResolved || inc.ResolvedAt == nil || inc.FiringCount != 0 {
		t.Fatalf("recovered: %+v", inc)
	}
	if got := e.changes.kinds(); !equalKinds(got, ChangeCreated, ChangeResolved) || e.changes.last().Incident.Status != StatusResolved {
		t.Fatalf("changes: %v", got)
	}
	if tl := e.timeline(inc.ID); tl[0].Kind != "system" || tl[0].Code != TimelineAutoResolved || tl[0].Line() != "全部告警已恢复，事件自动恢复" || tl[1].Line() != "CPU 恢复" {
		t.Fatalf("timeline: %+v", tl)
	}

	// A late resolved notification changes nothing.
	e.mustSend(resolved(b))
	if got := e.changes.kinds(); len(got) != 2 {
		t.Fatalf("late resolve emitted: %v", got)
	}

	// The same alert firing again (a new startsAt) reopens the incident.
	e.mustSend(firing("CPU", "fp1", t0.Add(5*time.Minute)))
	inc = e.only()
	if inc.Status != StatusFiring || inc.ResolvedAt != nil || inc.AlertCount != 3 || inc.FiringCount != 1 {
		t.Fatalf("reopened: %+v", inc)
	}
	last := e.changes.last()
	if got := e.changes.kinds(); !equalKinds(got, ChangeCreated, ChangeResolved, ChangeReopened) || last.Incident.Status != StatusFiring {
		t.Fatalf("changes: %v %+v", got, last)
	}
	if tl := e.timeline(inc.ID); tl[0].Code != TimelineReopened || tl[0].Line() != "告警再次触发，事件重开" {
		t.Fatalf("timeline: %+v", tl)
	}
}

func TestManualResolveIsNotUndoneByRepeats(t *testing.T) {
	e := newEnv(t, testToken)
	operator := e.login("ops", "operator")
	a := firing("Mem", "fp1", t0)
	e.mustSend(a)
	id := e.only().ID
	path := fmt.Sprintf("/api/v1/incidents/%d/resolve", id)
	rec := e.do("POST", path, `{}`, operator)
	var conflict struct {
		Code   string `json:"code"`
		Params struct {
			Count int `json:"count"`
		} `json:"params"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &conflict); err != nil || rec.Code != http.StatusConflict ||
		conflict.Code != "incidents.alerts_still_firing" || conflict.Params.Count != 1 {
		t.Fatalf("unconfirmed resolve: %d %s", rec.Code, rec.Body)
	}
	if inc := e.only(); inc.Status != StatusFiring {
		t.Fatalf("unconfirmed resolve changed status: %+v", inc)
	}
	if rec := e.do("POST", path, `{"confirm_firing":true,"note":"观察中"}`, operator); rec.Code != http.StatusOK {
		t.Fatalf("resolve: %d %s", rec.Code, rec.Body)
	}
	if entry := e.timeline(id)[0]; entry.Code != TimelineMarkedResolvedWhileFiring ||
		entry.Line() != "人工标记恢复，仍有 1 条告警在触发：观察中" {
		t.Fatalf("manual resolve timeline: %+v", entry)
	}
	e.mustSend(a)
	if inc := e.only(); inc.Status != StatusResolved {
		t.Fatalf("repeat reopened: %+v", inc)
	}
	e.passStabilityWindow()
	if settled := e.changes.of(ChangeCycleSettled); len(settled) != 1 || !settled[0].Cycle.ManualResolveWhileFiring {
		t.Fatalf("settled cycles: %+v", settled)
	}
	e.mustSend(firing("Mem", "fp1", t0.Add(time.Hour)))
	if inc := e.only(); inc.Status != StatusFiring {
		t.Fatalf("new firing did not reopen: %+v", inc)
	}
}

func TestClosedIncidentIgnoresRepeats(t *testing.T) {
	e := newEnv(t, testToken)
	operator := e.login("ops", "operator")
	a := firing("Net", "fp1", t0)
	e.mustSend(a)
	id := e.only().ID
	if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/close", id), `{}`, operator); rec.Code != http.StatusOK {
		t.Fatalf("close: %d %s", rec.Code, rec.Body)
	}
	e.mustSend(a)
	if inc := e.only(); inc.Status != StatusClosed {
		t.Fatalf("repeat after close: %+v", inc)
	}
	e.mustSend(firing("Net", "fp1", t0.Add(time.Hour)))
	items := e.all()
	if len(items) != 2 || items[0].Status != StatusFiring || items[0].ID == id {
		t.Fatalf("new firing after close: %+v", items)
	}
}

func TestManualResolveClearsWarningWhenAlertRecoversBeforeSettle(t *testing.T) {
	e := newEnv(t, testToken)
	operator := e.login("ops", "operator")
	alert := firing("Mem", "fp1", t0)
	e.mustSend(alert)
	id := e.only().ID
	path := fmt.Sprintf("/api/v1/incidents/%d/resolve", id)
	if rec := e.do("POST", path, `{"confirm_firing":true}`, operator); rec.Code != http.StatusOK {
		t.Fatalf("resolve: %d %s", rec.Code, rec.Body)
	}
	e.mustSend(resolved(alert))
	e.passStabilityWindow()
	settled := e.changes.of(ChangeCycleSettled)
	if len(settled) != 1 || settled[0].Cycle.ManualResolveWhileFiring {
		t.Fatalf("settled cycles: %+v", settled)
	}
	card, err := CardIncident(t.Context(), e.pool, id, settled[0].Cycle.ID)
	if err != nil || card.Activity.ManualResolveWhileFiring {
		t.Fatalf("settled card = %+v, err = %v", card.Activity, err)
	}
}

func TestHookErrorRollsBack(t *testing.T) {
	e := newEnv(t, testToken)
	e.service.OnChange(func(context.Context, pgx.Tx, Change) error { return errors.New("queue down") })
	if rec := e.send(firing("A", "fp1", t0)); rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
	var rows int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT (SELECT count(*) FROM incidents) + (SELECT count(*) FROM incident_alerts) + (SELECT count(*) FROM incident_timeline)`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("%d rows survived the rollback", rows)
	}
}

func TestConcurrentWebhooksOpenOneIncident(t *testing.T) {
	e := newEnv(t, testToken)
	const n = 20
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, _ := json.Marshal(webhookPayload{
				GroupLabels: map[string]string{"alertname": "Burst"},
				Alerts:      []webhookAlert{firing("Burst", fmt.Sprintf("fp%d", i), t0)},
			})
			req := httptest.NewRequest("POST", "/api/v1/incidents/alertmanager", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+testToken)
			rec := httptest.NewRecorder()
			e.handler.ServeHTTP(rec, req)
			codes[i] = rec.Code
		}()
	}
	wg.Wait()
	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("request %d: %d", i, code)
		}
	}
	if inc := e.only(); inc.AlertCount != n || inc.FiringCount != n {
		t.Fatalf("incident: %+v", inc)
	}
	if got := e.changes.kinds(); !equalKinds(got, ChangeCreated) {
		t.Fatalf("changes: %v", got)
	}
}

func TestActions(t *testing.T) {
	e := newEnv(t, testToken)
	viewer := e.login("view", "viewer")
	operator := e.login("ops", "operator")
	e.mustSend(firing("Svc", "fp1", t0))
	id := e.only().ID
	act := func(action, body string, header map[string]string) *httptest.ResponseRecorder {
		return e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/%s", id, action), body, header)
	}

	if rec := act("acknowledge", `{}`, viewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", rec.Code)
	}
	if rec := act("acknowledge", fmt.Sprintf(`{"note":%q}`, strings.Repeat("长", 501)), operator); rec.Code != http.StatusBadRequest {
		t.Fatalf("long note: %d", rec.Code)
	}
	if rec := e.do("POST", "/api/v1/incidents/999/close", `{}`, operator); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown id: %d", rec.Code)
	}

	rec := act("acknowledge", `{"note":"我来看"}`, operator)
	var detail struct {
		Incident Incident        `json:"incident"`
		Timeline []TimelineEntry `json:"timeline"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("acknowledge: %d %s", rec.Code, rec.Body)
	}
	if detail.Incident.Status != StatusAcknowledged || detail.Incident.Assignee != "ops" || detail.Incident.AssigneeName != "显示-ops" {
		t.Fatalf("acknowledged: %+v", detail.Incident)
	}
	if tl := detail.Timeline[0]; tl.Kind != "human" || tl.Actor != "显示-ops" || tl.Code != TimelineAcknowledged || tl.Text != "我来看" || tl.Line() != "认领了事件：我来看" {
		t.Fatalf("timeline: %+v", tl)
	}

	steps := []struct {
		action string
		code   int
		status string
	}{
		{"acknowledge", 409, StatusAcknowledged},
		{"resolve", 200, StatusResolved},
		{"resolve", 409, StatusResolved},
		{"acknowledge", 409, StatusResolved},
		{"close", 200, StatusClosed},
		{"close", 409, StatusClosed},
		{"acknowledge", 409, StatusClosed},
		{"resolve", 409, StatusClosed},
	}
	for _, step := range steps {
		body := `{}`
		if step.action == "resolve" && step.code == http.StatusOK {
			body = `{"confirm_firing":true}`
		}
		rec := act(step.action, body, operator)
		if rec.Code != step.code {
			t.Fatalf("%s: %d %s", step.action, rec.Code, rec.Body)
		}
		if step.code == http.StatusConflict && !strings.Contains(rec.Body.String(), "事件") {
			t.Fatalf("%s: conflict text %s", step.action, rec.Body)
		}
		inc, err := getIncident(context.Background(), e.pool, id)
		if err != nil || inc.Status != step.status {
			t.Fatalf("after %s: %+v %v", step.action, inc, err)
		}
	}
	if got := e.changes.kinds(); !equalKinds(got, ChangeCreated, ChangeResolved) {
		t.Fatalf("changes: %v", got)
	}

	var audits, humans int
	ctx := context.Background()
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE actor = 'ops' AND action LIKE 'incident.%' AND target = $1`,
		fmt.Sprintf("incident:%d", id)).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM incident_timeline WHERE kind = 'human'`).Scan(&humans); err != nil {
		t.Fatal(err)
	}
	if audits != 3 || humans != 3 {
		t.Fatalf("audit rows %d, human timeline rows %d, want 3 each", audits, humans)
	}
}

type detailBody struct {
	Incident Incident        `json:"incident"`
	Timeline []TimelineEntry `json:"timeline"`
}

func TestAcknowledgeTakeover(t *testing.T) {
	e := newEnv(t, testToken)
	alice, bob := e.login("alice", "operator"), e.login("bob", "operator")
	a := firing("Svc", "fp1", t0)
	e.mustSend(a)
	id := e.only().ID
	ack := func(body string, header map[string]string) (int, detailBody, string) {
		rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/acknowledge", id), body, header)
		var d detailBody
		_ = json.Unmarshal(rec.Body.Bytes(), &d)
		return rec.Code, d, rec.Body.String()
	}

	if code, d, body := ack(`{}`, alice); code != 200 || d.Incident.Status != StatusAcknowledged || d.Incident.Assignee != "alice" {
		t.Fatalf("first acknowledge: %d %s", code, body)
	}
	if code, _, body := ack(`{}`, alice); code != http.StatusConflict || !strings.Contains(body, "你已经是这个事件的负责人") {
		t.Fatalf("acknowledge own: %d %s", code, body)
	}
	if code, _, body := ack(`{"takeover":false}`, bob); code != http.StatusConflict || !strings.Contains(body, "事件已由 显示-alice 认领，要接手请确认") {
		t.Fatalf("acknowledge someone else's: %d %s", code, body)
	}
	for _, input := range []string{`{"takeover":true}`, `{"expected_assignee":"alice"}`, `{"takeover":true,"expected_assignee":"显示-alice"}`} {
		if code, _, body := ack(input, bob); code != http.StatusConflict || !strings.Contains(body, "incidents.assigned_to_other") {
			t.Fatalf("unconfirmed takeover %s: %d %s", input, code, body)
		}
	}
	if code, _ := ConflictCode(e.service.Act(t.Context(), id, "acknowledge", auth.User{Username: "bob", Role: "operator"})); code != "assigned_to_other" {
		t.Fatalf("IM takeover: %s", code)
	}
	const takeover = `{"takeover":true,"expected_assignee":"alice","note":"我来"}`
	if code, _, body := ack(takeover, e.login("view", "viewer")); code != http.StatusForbidden {
		t.Fatalf("viewer takeover: %d %s", code, body)
	}
	code, d, body := ack(takeover, bob)
	if code != 200 || d.Incident.Assignee != "bob" || d.Incident.AssigneeName != "显示-bob" || d.Incident.Status != StatusAcknowledged {
		t.Fatalf("takeover: %d %s", code, body)
	}
	if tl := d.Timeline[0]; tl.Actor != "显示-bob" || tl.Code != TimelineTakenOver || tl.Line() != "从 显示-alice 接手了事件：我来" {
		t.Fatalf("takeover timeline: %+v", tl)
	}
	if code, _, body := ack(takeover, bob); code != http.StatusConflict || !strings.Contains(body, "incidents.already_assignee") || len(e.timeline(id)) != len(d.Timeline) {
		t.Fatalf("repeat takeover: %d %s", code, body)
	}
	var takeovers int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_log WHERE actor = 'bob' AND action = 'incident.takeover' AND target = $1`,
		fmt.Sprintf("incident:%d", id)).Scan(&takeovers); err != nil || takeovers != 1 {
		t.Fatalf("takeover audit rows %d %v", takeovers, err)
	}

	// Reopened, the incident keeps bob as its assignee and fires again; bob acknowledges it anew.
	if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/resolve", id), `{"confirm_firing":true}`, bob); rec.Code != 200 {
		t.Fatalf("resolve: %d %s", rec.Code, rec.Body)
	}
	e.mustSend(firing("Svc", "fp1", t0.Add(time.Hour)))
	if inc := e.only(); inc.Status != StatusFiring || inc.Assignee != "bob" {
		t.Fatalf("reopened: %+v", inc)
	}
	if code, _, body := ack(takeover, bob); code != http.StatusConflict || e.only().Status != StatusFiring {
		t.Fatalf("old takeover acknowledged a new firing: %d %s", code, body)
	}
	if code, d, body := ack(`{}`, bob); code != 200 || d.Incident.Status != StatusAcknowledged || d.Timeline[0].Line() != "认领了事件" {
		t.Fatalf("acknowledge reopened: %d %s", code, body)
	}
}

func TestConcurrentAcknowledge(t *testing.T) {
	e := newEnv(t, testToken)
	sessions := map[string]map[string]string{}
	for _, name := range []string{"alice", "bob", "carol"} {
		sessions[name] = e.login(name, "operator")
	}
	e.mustSend(firing("Svc", "fp1", t0))
	id := e.only().ID
	path := fmt.Sprintf("/api/v1/incidents/%d/acknowledge", id)
	takeover := func(from string) string { return fmt.Sprintf(`{"takeover":true,"expected_assignee":%q}`, from) }
	race := func(input, a, b string) (winner, loser string) {
		t.Helper()
		var responses [2]*httptest.ResponseRecorder
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, name := range []string{a, b} {
			wg.Go(func() {
				<-start
				responses[i] = e.do("POST", path, input, sessions[name])
			})
		}
		close(start)
		wg.Wait()
		ok, stale := responses[0], responses[1]
		if ok.Code != http.StatusOK {
			ok, stale, a, b = stale, ok, b, a
		}
		var conflict struct {
			Code   string            `json:"code"`
			Params map[string]string `json:"params"`
		}
		if ok.Code != http.StatusOK || stale.Code != http.StatusConflict || json.Unmarshal(stale.Body.Bytes(), &conflict) != nil ||
			conflict.Code != "incidents.assigned_to_other" || conflict.Params["assignee"] != a || conflict.Params["assignee_name"] != "显示-"+a || e.only().Assignee != a {
			t.Fatalf("competing %s: %d %s, %d %s", input, ok.Code, ok.Body, stale.Code, stale.Body)
		}
		return a, b
	}
	first, other := race(`{}`, "alice", "bob")
	second, last := race(takeover(first), other, "carol")
	if rec := e.do("POST", path, takeover(second), sessions[last]); rec.Code != http.StatusOK || e.only().Assignee != last {
		t.Fatalf("confirmed new owner: %d %s", rec.Code, rec.Body)
	}
	var trail string
	if err := e.pool.QueryRow(t.Context(), `SELECT string_agg(actor || ':' || action || ':' ||
		COALESCE(detail->>'previous_assignee', ''), ',' ORDER BY id)
		FROM audit_log WHERE target = $1 AND action LIKE 'incident.%'`, fmt.Sprintf("incident:%d", id)).Scan(&trail); err != nil {
		t.Fatal(err)
	}
	want := first + ":incident.acknowledge:," + second + ":incident.takeover:" + first + "," + last + ":incident.takeover:" + second
	if trail != want {
		t.Fatalf("audit %q, want %q", trail, want)
	}
	var humans []TimelineEntry
	for _, entry := range e.timeline(id) {
		if entry.Kind == "human" {
			humans = append(humans, entry)
		}
	}
	if len(humans) != 3 || humans[0].Actor != "显示-"+last || humans[0].Params["previous"] != "显示-"+second ||
		humans[1].Actor != "显示-"+second || humans[1].Params["previous"] != "显示-"+first || humans[2].Actor != "显示-"+first {
		t.Fatalf("handoff timeline: %+v", humans)
	}
}

func TestTakeoverRechecksOwnerAfterLock(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("Svc", "fp1", t0))
	id := e.only().ID
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := e.service.Act(ctx, id, "acknowledge", auth.User{Username: "alice", Role: "operator"}); err != nil {
		t.Fatal(err)
	}
	before := len(e.timeline(id))
	writer, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(t.Context())
	if err := setAssignee(ctx, writer, id, StatusFiring, "", ""); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- e.service.act(ctx, id, "acknowledge", auth.User{Username: "bob", Role: "operator"},
			actionInput{Takeover: true, ExpectedAssignee: "alice"})
	}()
	// Release only after the takeover has reached the row held by the writer.
	for {
		var waiting bool
		if err := writer.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_locks
			WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("takeover did not wait for the lock: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if code, _ := ConflictCode(<-done); code != "assignee_cleared" || e.only().Assignee != "" || len(e.timeline(id)) != before {
		t.Fatalf("stale takeover after release: %q, incident %+v", code, e.only())
	}
}

func TestLateFiringIsIgnored(t *testing.T) {
	e := newEnv(t, testToken)
	ctx := context.Background()
	a := firing("Late", "fp1", t0)
	later := t0.Add(5 * time.Minute)
	e.mustSend(a)
	e.mustSend(resolved(a))
	before := e.only()
	if before.Status != StatusResolved {
		t.Fatalf("setup: %+v", before)
	}
	timeline := len(e.timeline(before.ID))
	changes := len(e.changes.kinds())
	alertRow := func() (status string, startsAt time.Time) {
		t.Helper()
		if err := e.pool.QueryRow(ctx, `SELECT status, starts_at FROM incident_alerts WHERE fingerprint = 'fp1'`).Scan(&status, &startsAt); err != nil {
			t.Fatal(err)
		}
		return status, startsAt
	}
	unchanged := func(step string) {
		t.Helper()
		inc := e.only()
		if inc.Status != before.Status || inc.AlertCount != before.AlertCount || !inc.LastSeenAt.Equal(before.LastSeenAt) {
			t.Fatalf("%s changed the incident: %+v", step, inc)
		}
		if n := len(e.timeline(inc.ID)); n != timeline {
			t.Fatalf("%s added timeline entries: %d", step, n)
		}
		if n := len(e.changes.kinds()); n != changes {
			t.Fatalf("%s emitted changes: %v", step, e.changes.kinds())
		}
	}

	// The firing that already recovered, delivered late (same startsAt).
	e.mustSend(a)
	unchanged("late firing")
	if status, _ := alertRow(); status != "resolved" {
		t.Fatalf("late firing revived the alert: %s", status)
	}

	// An earlier firing, while the incident is open (resolved) and while it is firing.
	e.mustSend(firing("Late", "fp1", t0.Add(-time.Hour)))
	unchanged("earlier firing")
	e.mustSend(firing("Late", "fp1", later))
	before = e.only()
	timeline, changes = len(e.timeline(before.ID)), len(e.changes.kinds())
	if before.Status != StatusFiring {
		t.Fatalf("later firing did not reopen: %+v", before)
	}
	e.mustSend(firing("Late", "fp1", t0))
	unchanged("earlier firing while firing")
	if status, startsAt := alertRow(); status != "firing" || !startsAt.Equal(later.Truncate(time.Microsecond)) {
		t.Fatalf("earlier firing rewrote the alert: %s %v", status, startsAt)
	}

	// Closed: neither the same nor an earlier startsAt opens a new incident.
	operator := e.login("ops", "operator")
	if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/close", before.ID), `{}`, operator); rec.Code != 200 {
		t.Fatalf("close: %d %s", rec.Code, rec.Body)
	}
	e.mustSend(firing("Late", "fp1", later))
	e.mustSend(firing("Late", "fp1", t0))
	if inc := e.only(); inc.Status != StatusClosed {
		t.Fatalf("closed incident: %+v", inc)
	}
}

func TestLateRecoveryDoesNotResolveANewerFiring(t *testing.T) {
	e := newEnv(t, testToken)
	first := firing("Late", "fp1", t0)
	e.mustSend(first)
	e.mustSend(firing("Late", "fp1", t0.Add(time.Hour)))
	// The recovery of the first firing arrives after the alert fired again.
	e.mustSend(resolved(first))
	items := e.all()
	if len(items) != 2 || !items[0].StartedAt.Equal(t0.Add(time.Hour).Truncate(time.Microsecond)) ||
		items[0].Status != StatusFiring || items[0].FiringCount != 1 ||
		!items[1].StartedAt.Equal(t0.Truncate(time.Microsecond)) || items[1].Status != StatusResolved || items[1].FiringCount != 0 {
		t.Fatalf("late recovery must end only the earlier incident: %+v", items)
	}
}

func TestTimelineIsInInsertionOrder(t *testing.T) {
	e := newEnv(t, testToken)
	e.mustSend(firing("Order", "fp1", t0))
	id := e.only().ID
	// A later row with an earlier time: the order follows the row, not the clock.
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO incident_timeline (incident_id, at, kind, text) VALUES ($1, now() - interval '1 hour', 'system', 'second')`, id); err != nil {
		t.Fatal(err)
	}
	if tl := e.timeline(id); len(tl) != 2 || tl[0].Text != "second" || tl[0].ID < tl[1].ID {
		t.Fatalf("timeline: %+v", tl)
	}
}

func TestIngestStatus(t *testing.T) {
	for token, want := range map[string]string{testToken: `{"configured":true}`, "": `{"configured":false}`} {
		e := newEnv(t, token)
		viewer := e.login("view", "viewer")
		if rec := e.do("GET", "/api/v1/incidents/ingest", "", viewer); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
			t.Fatalf("token %q: %d %s", token, rec.Code, rec.Body)
		}
		if rec := e.do("GET", "/api/v1/incidents/ingest", "", nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous: %d", rec.Code)
		}
	}
}

func TestListAndDetail(t *testing.T) {
	e := newEnv(t, testToken)
	viewer := e.login("view", "viewer")
	operator := e.login("ops", "operator")

	if rec := e.do("GET", "/api/v1/incidents", "", viewer); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("empty list: %d %s", rec.Code, rec.Body)
	}

	e.mustSend(firing("A", "fp1", t0, "severity", "critical"))
	e.mustSend(firing("B", "fp2", t0.Add(time.Minute), "severity", "warning"))
	e.mustSend(firing("C", "fp3", t0.Add(2*time.Minute))) // No severity: its label map must still be {}.
	closedID := e.all()[0].ID                             // C, the newest
	if rec := e.do("POST", fmt.Sprintf("/api/v1/incidents/%d/close", closedID), `{}`, operator); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}

	type page struct {
		Items []Incident `json:"items"`
		Total int        `json:"total"`
	}
	get := func(query string) (int, page, string) {
		rec := e.do("GET", "/api/v1/incidents"+query, "", viewer)
		var p page
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		return rec.Code, p, rec.Body.String()
	}
	titles := func(p page) string {
		var s []string
		for _, inc := range p.Items {
			s = append(s, inc.Title)
		}
		return strings.Join(s, ",")
	}

	if code, p, _ := get(""); code != 200 || p.Total != 3 || titles(p) != "C 摘要,B 摘要,A 摘要" {
		t.Fatalf("all: %d %+v", code, p)
	}
	if code, p, _ := get("?status=firing,acknowledged&severity=P1,P2"); code != 200 || p.Total != 1 || titles(p) != "A 摘要" {
		t.Fatalf("filtered: %d %+v", code, p)
	}
	if code, p, _ := get("?page=2&page_size=1"); code != 200 || p.Total != 3 || titles(p) != "B 摘要" {
		t.Fatalf("page 2: %d %+v", code, p)
	}
	if _, p, _ := get(""); len(p.Items) != 3 || p.Items[0].Labels == nil || len(p.Items[0].Labels) != 0 ||
		p.Items[1].Labels["severity"] != "warning" || p.Items[2].Labels["severity"] != "critical" {
		t.Fatalf("empty labels and original severity labels must survive listing: %+v", p.Items)
	}
	for _, query := range []string{"?status=open", "?severity=P5", "?page=0", "?page_size=x"} {
		if code, _, _ := get(query); code != http.StatusBadRequest {
			t.Fatalf("%s: %d", query, code)
		}
	}

	rec := e.do("GET", fmt.Sprintf("/api/v1/incidents/%d", closedID), "", viewer)
	var detail struct {
		Incident Incident        `json:"incident"`
		Timeline []TimelineEntry `json:"timeline"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil || rec.Code != 200 {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body)
	}
	if detail.Incident.Status != StatusClosed || detail.Incident.ClosedAt == nil || len(detail.Timeline) != 2 || detail.Timeline[0].Line() != "关闭了事件" {
		t.Fatalf("detail: %+v", detail)
	}
	for _, path := range []string{"/api/v1/incidents/999", "/api/v1/incidents/abc"} {
		if rec := e.do("GET", path, "", viewer); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "事件不存在") {
			t.Fatalf("%s: %d", path, rec.Code)
		}
	}
	if rec := e.do("GET", "/api/v1/incidents", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
}
