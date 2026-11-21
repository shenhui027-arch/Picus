package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/jobs"
	"picus/internal/notify"
	"picus/internal/store"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // tests that need the database skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_workflows"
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
	testPool, err = store.Open(ctx, parsed.String())
	if err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

// fakeNotifier records what it was asked to send; a delivery stays "queued" until the test says otherwise.
type fakeNotifier struct {
	mu     sync.Mutex
	sent   []string // titles
	outs   []notify.Outgoing
	status map[int64]string
	next   int64
}

func (f *fakeNotifier) Channels(context.Context) ([]notify.ChannelRef, error) {
	return []notify.ChannelRef{{ID: 1, Name: "ops", Kind: "webhook", Enabled: true}}, nil
}

func (f *fakeNotifier) LockChannelStates(ctx context.Context, _ pgx.Tx, ids []int64) (map[int64]bool, error) {
	channels, err := f.Channels(ctx)
	if err != nil {
		return nil, err
	}
	states := make(map[int64]bool)
	for _, channel := range channels {
		if slices.Contains(ids, channel.ID) {
			states[channel.ID] = channel.Enabled
		}
	}
	return states, nil
}

func (f *fakeNotifier) SendTo(_ context.Context, _ pgx.Tx, out notify.Outgoing) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.sent = append(f.sent, out.Title)
	f.outs = append(f.outs, out)
	if f.status == nil {
		f.status = map[int64]string{}
	}
	f.status[f.next] = "queued"
	return []int64{f.next}, nil
}

func (f *fakeNotifier) Deliveries(_ context.Context, ids []int64) ([]notify.DeliveryState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []notify.DeliveryState
	for _, id := range ids {
		out = append(out, notify.DeliveryState{ID: id, Channel: "ops", Status: f.status[id]})
	}
	return out, nil
}

func (f *fakeNotifier) Abandon(_ context.Context, _ pgx.Tx, ids []int64, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		if f.status[id] == "queued" {
			f.status[id] = "failed"
		}
	}
	return nil
}

func (f *fakeNotifier) setAll(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id := range f.status {
		f.status[id] = status
	}
}

func (f *fakeNotifier) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// fakeActions files requests with id 55 and answers with whatever status the test set.
type fakeActions struct {
	mu        sync.Mutex
	status    string
	proposals []actions.Proposal
	origins   []actions.Origin
}

func (f *fakeActions) Catalog() []actioncatalog.Action { return nil }

func (f *fakeActions) ProposeFromWorkflow(_ context.Context, p actions.Proposal, o actions.Origin) (actions.Request, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proposals = append(f.proposals, p)
	f.origins = append(f.origins, o)
	f.status = actions.StatusPending
	return actions.Request{ID: 55, Status: actions.StatusPending}, false, nil
}

func (f *fakeActions) Request(_ context.Context, id int64) (actions.Request, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return actions.Request{ID: id, Status: f.status, DecidedBy: "boss", Output: "what the command printed"}, nil
}

func (f *fakeActions) set(status string) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
}

// withdrawal is one call of Deps.Withdraw.
type withdrawal struct {
	actor, kind, reason string
	id                  int64
}

type env struct {
	t        *testing.T
	m        *Module
	notifier *fakeNotifier
	acts     *fakeActions
	log      *slog.Logger

	mu        sync.Mutex
	withdrawn []withdrawal
}

func (e *env) recordWithdraw(_ context.Context, _ pgx.Tx, actor, kind string, id int64, reason string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.withdrawn = append(e.withdrawn, withdrawal{actor: actor, kind: kind, id: id, reason: reason})
	return nil
}

// recordWithdrawOne records a single-request withdrawal like recordWithdraw; the request counts as withdrawn.
func (e *env) recordWithdrawOne(ctx context.Context, tx pgx.Tx, actor, kind string, id, _ int64, reason string) (bool, error) {
	return true, e.recordWithdraw(ctx, tx, actor, kind, id, reason)
}

func (e *env) withdrawals() []withdrawal {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]withdrawal(nil), e.withdrawn...)
}

var (
	adminUser    = auth.User{Username: "alice", Role: "admin"}
	operatorUser = auth.User{Username: "bob", Role: "operator"}
)

// newEnv wires a Module to fake dependencies. The job queue is never started: tests call the
// module's own start and tick, so nothing runs behind their back.
func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, nil)
}

// newEnvWith is newEnv with the chance to replace parts of the dependencies before the module is
// built. Withdraw records its calls in e.withdrawn.
func newEnvWith(t *testing.T, mutate func(e *env, d *Deps)) *env {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(),
		`TRUNCATE workflows, jobs, audit_log, action_requests, sessions, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := &env{t: t, notifier: &fakeNotifier{}, acts: &fakeActions{}, log: log}
	tool := agent.Tool{Name: "get_stat", MinRole: "viewer", Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
		return agent.ToolResult{Content: `{"n":5}`, Summary: "n is 5"}, nil
	}}
	deps := Deps{Tools: []agent.Tool{tool}, Actions: e.acts, Notifier: e.notifier, Withdraw: e.recordWithdraw, WithdrawOne: e.recordWithdrawOne}
	if mutate != nil {
		mutate(e, &deps)
	}
	e.m = New(testPool, jobs.New(testPool, log), deps, log)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		e.m.Stop(ctx)
	})
	return e
}

func (e *env) create(def Definition) Workflow {
	e.t.Helper()
	w, err := e.save(context.Background(), adminUser, 0, "wf", "", def, nil)
	if err != nil {
		e.t.Fatalf("save: %v", err)
	}
	return w
}

func (e *env) runManually(w Workflow) Run {
	e.t.Helper()
	r, err := e.m.runManually(context.Background(), adminUser, w.ID, nil, 0)
	if err != nil {
		e.t.Fatalf("run: %v", err)
	}
	return r
}

// start claims the run and waits until it is no longer being driven, returning its status.
func (e *env) start(runID int64, want string) {
	e.t.Helper()
	if err := e.m.start(context.Background(), runID); err != nil {
		e.t.Fatalf("start: %v", err)
	}
	e.waitRun(runID, want)
}

func (e *env) run(id int64) Run {
	e.t.Helper()
	r, err := getRun(context.Background(), testPool, 0, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) waitRun(id int64, want string) Run {
	e.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		r := e.run(id)
		if r.Status == want {
			return r
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("run %d is %q (%q), want %q", id, r.Status, r.ReasonCode, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (e *env) steps(runID int64) map[string]RunStep {
	e.t.Helper()
	list, err := runSteps(context.Background(), testPool, runID)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]RunStep{}
	for _, s := range list {
		out[s.StepID] = s
	}
	return out
}

func (e *env) tick() {
	e.t.Helper()
	if err := e.m.tick(context.Background()); err != nil {
		e.t.Fatalf("tick: %v", err)
	}
}

func expectStep(t *testing.T, steps map[string]RunStep, id, status, reason string) {
	t.Helper()
	if s := steps[id]; s.Status != status || s.ReasonCode != reason {
		t.Errorf("step %s: %s/%q, want %s/%q", id, s.Status, s.ReasonCode, status, reason)
	}
}

func TestQueryConditionBranchNotify(t *testing.T) {
	e := newEnv(t)
	w := e.create(Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{
			{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})},
			{ID: "c", Type: StepCondition, Config: cfg(ConditionConfig{Left: "{{ steps.q.output.data.n }}", Op: OpGt, Right: "3"})},
			{ID: "n", Type: StepNotify, Config: cfg(NotifyConfig{ChannelID: 1, Title: "n={{ steps.q.output.data.n }}", Text: "x"})},
			{ID: "w", Type: StepWait, Config: cfg(WaitConfig{Seconds: 60})},
		},
		Edges: []Edge{
			{From: TriggerNode, To: "q"}, {From: "q", To: "c"},
			{From: "c", To: "n", Branch: "true"}, {From: "c", To: "w", Branch: "false"},
		},
	})
	run := e.runManually(w)
	if run.Status != RunQueued {
		t.Fatalf("new run is %s", run.Status)
	}

	// The notification is queued; the run parks until its delivery ends.
	e.start(run.ID, RunWaiting)
	steps := e.steps(run.ID)
	expectStep(t, steps, "q", StepSucceeded, "")
	expectStep(t, steps, "c", StepSucceeded, "")
	expectStep(t, steps, "n", StepRunning, "")
	expectStep(t, steps, "w", StepSkipped, "branch")
	if e.notifier.calls() != 1 {
		t.Fatalf("notifier called %d times", e.notifier.calls())
	}

	e.tick() // the delivery has not ended: nothing changes
	if got := e.steps(run.ID)["n"].Status; got != StepRunning {
		t.Fatalf("notify step is %s before the delivery ended", got)
	}
	e.notifier.setAll("sent")
	e.tick()
	e.start(run.ID, RunSucceeded)

	steps = e.steps(run.ID)
	expectStep(t, steps, "n", StepSucceeded, "")
	expectStep(t, steps, "w", StepSkipped, "branch")
	var in struct {
		Tool string `json:"tool"`
	}
	var out struct {
		Data struct {
			N int `json:"n"`
		} `json:"data"`
	}
	if json.Unmarshal(steps["q"].Input, &in) != nil || in.Tool != "get_stat" ||
		json.Unmarshal(steps["q"].Output, &out) != nil || out.Data.N != 5 {
		t.Errorf("query input/output not recorded: %s / %s", steps["q"].Input, steps["q"].Output)
	}
	var cond struct {
		Result bool `json:"result"`
	}
	if json.Unmarshal(steps["c"].Output, &cond) != nil || !cond.Result || string(steps["c"].Input) == "" {
		t.Errorf("condition not recorded: %s / %s", steps["c"].Input, steps["c"].Output)
	}
	var notified struct {
		Title string `json:"title"`
	}
	if json.Unmarshal(steps["n"].Input, &notified) != nil || notified.Title != "n=5" {
		t.Errorf("notify input should hold the resolved title: %s", steps["n"].Input)
	}
	if e.notifier.calls() != 1 {
		t.Errorf("notifier called %d times in total", e.notifier.calls())
	}
}

func proposeDefinition() Definition {
	return Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{{ID: "p", Type: StepPropose, Config: cfg(ProposeConfig{
			Action: "service.restart", DeviceID: json.RawMessage(`7`), Params: map[string]string{"unit": "nginx.service"}, Reason: "r"})}},
		Edges: []Edge{{From: TriggerNode, To: "p"}},
	}
}

func TestProposeApproved(t *testing.T) {
	e := newEnv(t)
	run := e.runManually(e.create(proposeDefinition()))
	e.start(run.ID, RunWaiting)
	expectStep(t, e.steps(run.ID), "p", StepWaitingApproval, "")
	if len(e.acts.proposals) != 1 || e.acts.proposals[0].DeviceID != 7 || e.acts.origins[0].ID != run.ID || e.acts.origins[0].OnBehalfOf != adminUser.Username {
		t.Fatalf("proposal not filed as expected: %+v %+v", e.acts.proposals, e.acts.origins)
	}

	e.tick() // still pending
	e.waitRun(run.ID, RunWaiting)
	expectStep(t, e.steps(run.ID), "p", StepWaitingApproval, "")

	e.acts.set(actions.StatusSucceeded)
	e.tick()
	e.start(run.ID, RunSucceeded)
	steps := e.steps(run.ID)
	expectStep(t, steps, "p", StepSucceeded, "")
	// Viewers can read run steps, so what the action printed must not be copied into them.
	var out map[string]any
	if err := json.Unmarshal(steps["p"].Output, &out); err != nil || out["decided_by"] != "boss" || out["output"] != nil {
		t.Errorf("propose output: %s (%v)", steps["p"].Output, err)
	}
}

func TestProposeRejected(t *testing.T) {
	e := newEnv(t)
	run := e.runManually(e.create(proposeDefinition()))
	e.start(run.ID, RunWaiting)

	e.acts.set(actions.StatusRejected)
	e.tick()
	e.start(run.ID, RunFailed)
	expectStep(t, e.steps(run.ID), "p", StepFailed, "rejected")
	if r := e.run(run.ID); r.ReasonCode != "step_failed" || r.ReasonParams["step"] != "p" {
		t.Errorf("run reason %q %v", r.ReasonCode, r.ReasonParams)
	}
}

func TestMarkInterrupted(t *testing.T) {
	e := newEnv(t)
	w := e.create(Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{
			{ID: "n", Type: StepNotify, Config: cfg(NotifyConfig{ChannelID: 1, Title: "t", Text: "x"})},
			{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})},
		},
		Edges: []Edge{{From: TriggerNode, To: "n"}, {From: "n", To: "q"}},
	})
	run := e.runManually(w)
	ctx := context.Background()
	// As a previous process left it: running, started before this one booted, notify in flight.
	if _, err := testPool.Exec(ctx, `UPDATE workflow_runs SET status = 'running', started_at = now() - interval '1 hour' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE workflow_run_steps SET status = 'running', started_at = now() WHERE run_id = $1 AND step_id = 'n'`, run.ID); err != nil {
		t.Fatal(err)
	}

	if err := e.m.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	if r := e.run(run.ID); r.Status != RunInterrupted || r.FinishedAt == nil {
		t.Fatalf("run is %s", r.Status)
	}
	steps := e.steps(run.ID)
	expectStep(t, steps, "n", StepUnknown, "interrupted")
	expectStep(t, steps, "q", StepSkipped, "run_ended")
	e.tick()
	if e.notifier.calls() != 0 {
		t.Fatalf("an interrupted notification was sent again")
	}
}

// A run left running by a driver that could not record its end (the database was down) is ended
// by the next tick, not only at the next restart, so it stops holding a driver slot.
func TestTickEndsRunWithoutDriver(t *testing.T) {
	e := newEnv(t)
	w := e.create(Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps:   []Step{{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})}},
		Edges:   []Edge{{From: TriggerNode, To: "q"}},
	})
	run := e.runManually(w)
	if _, err := testPool.Exec(context.Background(), `UPDATE workflow_runs SET status = 'running', started_at = now() WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	e.tick()
	if r := e.run(run.ID); r.Status != RunInterrupted {
		t.Fatalf("run without a driver is %s", r.Status)
	}
}

func TestDedupeAndConcurrency(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// Automatic triggers: the same key does not start a second run; over the limit, a skipped record.
	w := e.create(Definition{
		Trigger: Trigger{Type: TriggerIncident, Events: []string{"created"}},
		Steps:   []Step{{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})}},
		Edges:   []Edge{{From: TriggerNode, To: "q"}},
	})
	auto := func(key string) (Run, bool) {
		t.Helper()
		var run Run
		var created bool
		err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
			cur, err := getWorkflow(ctx, tx, w.ID, false)
			if err != nil {
				return err
			}
			run, created, err = e.m.createRun(ctx, tx, newRun{workflow: cur, def: *cur.Definition,
				trigger: triggerPayload{Type: TriggerIncident, Event: "created"}, dedupeKey: key})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return run, created
	}
	first, created := auto("incident:1:created")
	if !created || first.Status != RunQueued {
		t.Fatalf("first run: created=%v status=%s", created, first.Status)
	}
	if _, created := auto("incident:1:created"); created {
		t.Fatal("same dedupe key started a second run")
	}
	skipped, created := auto("incident:2:created")
	if !created || skipped.Status != RunSkipped || skipped.ReasonCode != "concurrency_limit" {
		t.Fatalf("over the limit: created=%v %s/%s", created, skipped.Status, skipped.ReasonCode)
	}
	if n := len(e.steps(skipped.ID)); n != 0 {
		t.Errorf("skipped run has %d steps", n)
	}
	var runs int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM workflow_runs WHERE workflow_id = $1`, w.ID).Scan(&runs); err != nil || runs != 2 {
		t.Fatalf("runs = %d %v", runs, err)
	}

	// Manual: refused over the limit.
	manual := e.create(Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps:   []Step{{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})}},
		Edges:   []Edge{{From: TriggerNode, To: "q"}},
	})
	e.runManually(manual)
	if _, err := e.m.runManually(ctx, adminUser, manual.ID, nil, 0); !errors.Is(err, errConcurrency) {
		t.Fatalf("second manual run: %v, want errConcurrency", err)
	}
}

func TestOperatorCannotSaveEnabledWorkflow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	def := Definition{
		Trigger: Trigger{Type: TriggerIncident, Events: []string{"created"}},
		Steps:   []Step{{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})}},
		Edges:   []Edge{{From: TriggerNode, To: "q"}},
	}
	w := e.create(def)

	// An operator may save it while it is off, but may not turn it on.
	if _, err := e.save(ctx, operatorUser, w.ID, "wf", "", def, nil); err != nil {
		t.Fatalf("operator saving a disabled workflow: %v", err)
	}
	var refusal *requestError
	if _, err := e.m.setEnabled(ctx, operatorUser, w.ID, true, w.Version); !errors.As(err, &refusal) || refusal.code != "enabled_needs_admin" {
		t.Fatalf("operator enabling: %v", err)
	}
	if _, err := e.m.setEnabled(ctx, adminUser, w.ID, true, w.Version); err != nil {
		t.Fatal(err)
	}

	// Once enabled, only an admin may save it.
	if _, err := e.save(ctx, operatorUser, w.ID, "wf", "", def, nil); !errors.As(err, &refusal) || refusal.code != "enabled_needs_admin" {
		t.Fatalf("operator saving an enabled workflow: %v", err)
	}
	if _, err := e.save(ctx, adminUser, w.ID, "wf", "", def, nil); err != nil {
		t.Fatalf("admin saving an enabled workflow: %v", err)
	}
}

// What a query step's tool returns is masked before it is stored, and before a later step puts it
// into a prompt or a notification; so is the message of a tool that failed.
func TestQueryOutputIsRedacted(t *testing.T) {
	leaky := func(content string, err error) *Module {
		return &Module{log: slog.New(slog.NewTextHandler(io.Discard, nil)), deps: Deps{Tools: []agent.Tool{{Name: "read", MinRole: "viewer",
			Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
				return agent.ToolResult{Content: content, Summary: "dsn https://u:p4ss@h/"}, err
			}}}}}
	}
	out := leaky(`{"password":"hunter2","n":1}`, nil).runQuery(context.Background(), QueryConfig{Tool: "read"})
	raw, _ := json.Marshal(out.output)
	if out.status != StepSucceeded || strings.Contains(string(raw), "hunter2") || strings.Contains(string(raw), "p4ss") || !strings.Contains(string(raw), `"n":1`) {
		t.Fatalf("output %s", raw)
	}
	failed := leaky("", &agent.UserError{Message: "登录失败 password=s3cret"}).runQuery(context.Background(), QueryConfig{Tool: "read"})
	if text := fmt.Sprintf("%+v", failed); strings.Contains(text, "s3cret") || !strings.Contains(text, "登录失败") {
		t.Fatalf("failure %s", text)
	}
}

// save saves as the console does: against the workflow as it is now (the edit's base).
func (e *env) save(ctx context.Context, user auth.User, id int64, name, description string, def Definition, keepEnabled *bool) (Workflow, error) {
	version, updatedAt := 0, (*time.Time)(nil)
	if id != 0 {
		var at time.Time
		if err := e.m.pool.QueryRow(ctx, `SELECT version, updated_at FROM workflows WHERE id = $1`, id).Scan(&version, &at); err != nil {
			e.t.Fatal(err)
		}
		updatedAt = &at
	}
	return e.m.save(ctx, user, id, name, description, def, keepEnabled, version, updatedAt)
}
