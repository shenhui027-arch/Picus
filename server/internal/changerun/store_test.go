package changerun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/actioncatalog"
	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changes"
	"picus/internal/changeskill"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
	"picus/internal/jobs"
	"picus/internal/llm"
	"picus/internal/skills"
	"picus/internal/testdb"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	db := testdb.New("changerun")
	defer db.Close()
	testPool = db.Open()
	m.Run()
}

const (
	canaryID      = 11
	followerID    = 12
	beforeVersion = "1.2.3"
	afterVersion  = "1.2.4"
	testRoot      = "/etc/nginx"
	testFile      = "nginx.conf"
	testUnit      = "nginx.service"
)

var (
	artifactDigest = strings.Repeat("a", 64)
	beforeDigest   = strings.Repeat("b", 64)
	afterDigest    = strings.Repeat("c", 64)
	backupID       = "bk-" + strings.Repeat("d", 32)
)

type changeTestEdge struct {
	hosts                        []devices.Device
	now                          func() time.Time
	mu                           sync.Mutex
	versions                     map[int64]string
	digests                      map[int64]string
	points                       map[int64]*edgeproto.BackupReceipt
	sent                         []edgeproto.ChangeRunParams
	targets                      []int64
	opCalls                      int
	ledger, failAction, failWith string
	ledgerReason                 string
	failVerify                   bool
	stubStatusExit               map[int64]int
	clockOffset                  time.Duration
}

func (e *changeTestEdge) Devices(context.Context) ([]devices.Device, error) { return e.hosts, nil }

func (e *changeTestEdge) Call(_ context.Context, id int64, method string, params any) (json.RawMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	configState := func() *edgeproto.ChangeState {
		return &edgeproto.ChangeState{Config: map[string]string{testRoot + "/" + testFile: e.digests[id]}}
	}
	switch method {
	case edgeproto.MethodChangePrecheck:
		req := params.(edgeproto.ChangePrecheckParams)
		result := edgeproto.ChangePrecheckResult{At: e.now()}
		for _, a := range req.Actions {
			f := edgeproto.ChangeActionFinding{Key: a.Key, OK: true}
			switch a.Action {
			case "package.switch_version":
				f.InstalledVersion = e.versions[id]
				f.AlreadyAt = f.InstalledVersion == a.Params["to_version"]
				if f.InstalledVersion != a.Params["from_version"] && !f.AlreadyAt {
					f.OK, f.Reason = false, "precondition:source_version"
				}
				if !f.AlreadyAt {
					f.Artifact = &edgeproto.PackageReceipt{Name: a.Params["package"], SHA256: artifactDigest, Version: a.Params["to_version"], Transaction: []string{a.Params["package"]}}
				}
			case "config.backup", "config.apply", "config.restore":
				f.Config = configState().Config
				if a.Action == "config.restore" && (e.points[id] == nil || e.points[id].ID != a.Params["backup_id"]) {
					f.OK, f.Reason = false, "backup_missing"
				}
			default:
				f.UnitActive = "active"
			}
			result.Actions = append(result.Actions, f)
		}
		for _, p := range req.Probes {
			f := edgeproto.ChangeProbeResult{Key: p.Key, OK: true}
			switch p.Kind {
			case changeskill.ProbePackage, changeskill.ProbeBinary:
				if p.Pattern != "" || p.Kind == changeskill.ProbePackage {
					f.Version = e.versions[id]
				}
			case changeskill.ProbeUnitActive:
				f.OK = !e.failVerify
			}
			result.Probes = append(result.Probes, f)
		}
		return json.Marshal(result)
	case edgeproto.MethodSkillToolRun:
		if e.stubStatusExit[id] < 0 { // the host has no connection for the skill op: no answer
			return nil, &devices.EdgeError{Message: "skill_tool_unavailable"}
		}
		return json.Marshal(edgeproto.SkillToolResult{ExitCode: e.stubStatusExit[id]})
	case edgeproto.MethodChangeRun:
		req := params.(edgeproto.ChangeRunParams)
		e.sent, e.targets = append(e.sent, req), append(e.targets, id)
		if !e.now().Add(e.clockOffset).Before(req.NotAfter.Add(edgeproto.ChangeClockSkew)) {
			return nil, &devices.EdgeError{Message: "approval_expired"}
		}
		if req.Action == e.failAction && e.failWith == "disconnect" {
			return nil, devices.ErrDisconnected
		}
		receipt := edgeproto.ChangeReceipt{OpID: req.OpID, Status: edgeproto.ChangeSucceeded}
		switch req.Action {
		case "package.switch_version":
			receipt.Before = &edgeproto.ChangeState{InstalledVersion: e.versions[id]}
			if req.Action != e.failAction {
				e.versions[id] = req.Params["to_version"]
			}
			receipt.After = &edgeproto.ChangeState{InstalledVersion: e.versions[id]}
		case "config.backup":
			point := &edgeproto.BackupReceipt{ID: backupID, Root: testRoot, CreatedAt: e.now(),
				ExpiresAt: e.now().AddDate(0, 0, req.BackupRetentionDays),
				Files:     []edgeproto.BackupFile{{Path: testRoot + "/" + testFile, SHA256: e.digests[id]}}}
			e.points[id], receipt.Backup = point, point
		case "config.apply":
			receipt.Before = configState()
			e.digests[id] = afterDigest
			receipt.After = configState()
			receipt.Backup = e.points[id]
		case "config.restore":
			if req.Params["backup_id"] != backupID || req.Params["expect"] != e.digests[id] ||
				req.Expect.Config[testRoot+"/"+testFile] != e.digests[id] {
				return nil, &devices.EdgeError{Message: "precondition:config_baseline"}
			}
			receipt.Before = configState()
			e.digests[id] = beforeDigest
			receipt.After = configState()
		case "service.reload", "service.restart":
			receipt.Before = &edgeproto.ChangeState{UnitActive: "active"}
			receipt.After = &edgeproto.ChangeState{UnitActive: "active"}
		}
		if req.Action == e.failAction && e.failWith == edgeproto.ChangeFailed {
			receipt.Status, receipt.Result.ExitCode = edgeproto.ChangeFailed, 1
		}
		return json.Marshal(receipt)
	case edgeproto.MethodChangeOp:
		e.opCalls++
		return json.Marshal(edgeproto.ChangeReceipt{OpID: params.(edgeproto.ChangeOpParams).OpID, Status: e.ledger,
			Reason: e.ledgerReason, After: &edgeproto.ChangeState{InstalledVersion: e.versions[id]}})
	default:
		return nil, fmt.Errorf("unexpected method %s", method)
	}
}

type changeRunEnv struct {
	t                          *testing.T
	m                          *Module
	approvals                  *actions.Module
	edge                       *changeTestEdge
	handler                    http.Handler
	requester, approver, admin auth.User
	cookies                    map[int64]*http.Cookie
	now                        time.Time
	revision                   int64
	request                    StartRequest
}

func newChangeRunEnv(t *testing.T, includeConfig bool, editPlan ...func(*changeskill.Plan)) *changeRunEnv {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	e := &changeRunEnv{t: t, now: time.Now().Truncate(time.Microsecond), cookies: make(map[int64]*http.Cookie)}
	e.exec(`TRUNCATE change_runs, change_run_eligibility, change_skill_revisions,
    action_requests, jobs, audit_log, sessions, users RESTART IDENTITY CASCADE`)
	edge := &changeTestEdge{now: func() time.Time { return e.now }, versions: make(map[int64]string),
		digests: make(map[int64]string), points: make(map[int64]*edgeproto.BackupReceipt)}
	for i, id := range []int64{canaryID, followerID} {
		scope := &actioncatalog.Scope{Actions: true, Units: []string{testUnit}, Packages: []string{"nginx"},
			PackageDir: "/var/lib/picus/packages", BackupDir: "/var/lib/picus/backups", BackupMaxMB: 20,
			ConfigFiles: []actioncatalog.ConfigGrant{{Path: testRoot + "/" + testFile, Format: actioncatalog.FormatNginx, Fields: []string{"worker_processes"}}}}
		edge.hosts = append(edge.hosts, devices.Device{ID: id, Status: "online", Name: []string{"canary", "follower"}[i],
			EdgeLink: &devices.Link{Features: []string{edgeproto.FeatureChange}}, Facts: edgeproto.HostFacts{Scope: scope}})
		edge.versions[id], edge.digests[id] = beforeVersion, beforeDigest
	}
	e.edge = edge
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	queue := jobs.New(testPool, log)
	e.approvals = actions.New(testPool, queue, edge, nil, log)
	e.m = New(testPool, queue, edge, e.approvals, log, Options{AuditRetentionDays: 10})
	e.m.now = func() time.Time { return e.now }
	e.handler = httpapi.New(auth.NewService(testPool), config.Config{}, "test", fstest.MapFS{}, log, testPool.Ping, e.approvals, e.m)
	e.requester = e.createUser("requester", "operator")
	e.approver = e.createUser("approver", "operator")
	e.admin = e.createUser("reviewer", "admin")
	plan := changeskill.Plan{Name: "test-upgrade", Component: "nginx", Kind: "upgrade",
		Roles: []changeskill.PlanRole{{Name: "canary", MinNodes: 1, Order: 1}, {Name: "follower", MinNodes: 1, Order: 2}},
		Params: []changeskill.PlanParam{
			{Name: "unit", Kind: changeskill.ParamUnit, Values: []string{testUnit}, Default: testUnit},
			{Name: "package", Kind: changeskill.ParamPackage, Values: []string{"nginx"}, Default: "nginx"},
			{Name: "config_root", Kind: changeskill.ParamPathKey, Values: []string{"config_root"}, Default: "config_root"},
		},
		VersionPairs: []changeskill.VersionPair{{From: beforeVersion, To: afterVersion}}}
	for _, role := range plan.Roles {
		add := func(phase, action string, params map[string]string, probes ...string) string {
			id := "s" + fmt.Sprint(len(plan.Steps)+1)
			plan.Steps = append(plan.Steps, changeskill.PlanStep{ID: id, Phase: phase, Role: role.Name, Title: phase, Action: action,
				Params: params, Probes: probes, Executable: true})
			return id
		}
		add(changeskill.PhaseVersionCheck, "", nil, "nginx.package")
		pkg := add(changeskill.PhaseChange, "package.switch_version", map[string]string{
			"package": "{{package}}", "from_version": beforeVersion, "to_version": afterVersion})
		plan.Rollback = append(plan.Rollback, changeskill.RollbackStep{ForStep: pkg, Action: "package.switch_version"})
		if includeConfig {
			add(changeskill.PhaseChange, "config.backup", map[string]string{"root": "{{config_root}}"})
			fields := `{"worker_processes":"2"}`
			apply := add(changeskill.PhaseChange, "config.apply", map[string]string{
				"root": "{{config_root}}", "format": actioncatalog.FormatNginx, "file": testFile, "fields": fields})
			if plan.ConfigEdits == nil {
				plan.ConfigEdits = make(map[string]changeskill.ConfigEdit)
			}
			plan.ConfigEdits[apply] = changeskill.ConfigEdit{Format: actioncatalog.FormatNginx, File: testFile, Fields: fields}
			plan.Rollback = append(plan.Rollback, changeskill.RollbackStep{ForStep: apply, Action: "config.restore"})
			reload := add(changeskill.PhaseChange, "service.reload", map[string]string{"unit": "{{unit}}"})
			plan.Rollback = append(plan.Rollback, changeskill.RollbackStep{ForStep: reload, Action: "config.restore"})
		}
		add(changeskill.PhaseVerify, "", nil, "nginx.unit_active")
	}
	for _, edit := range editPlan {
		edit(&plan)
	}
	e.request = StartRequest{Digest: "skill-digest", FromVersion: beforeVersion, ToVersion: afterVersion,
		Environment: "test", Bindings: map[string][]int64{"canary": {canaryID}, "follower": {followerID}}}
	e.check(testPool.QueryRow(t.Context(), `INSERT INTO change_skill_revisions (skill_name,revision,component,
  source_outcome,source_closed_at,status,executable,evidence,plan,content_digest,author_id,reviewer_id,published_at)
  VALUES ($1,1,$2,'success',now(),'published',TRUE,'[]',$3,$4,$5,$6,now()) RETURNING id`,
		plan.Name, plan.Component, plan, e.request.Digest, e.requester.ID, e.admin.ID).Scan(&e.revision))
	return e
}

func (e *changeRunEnv) check(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}
func (e *changeRunEnv) exec(query string, args ...any) {
	e.t.Helper()
	_, err := testPool.Exec(e.t.Context(), query, args...)
	e.check(err)
}
func (e *changeRunEnv) createUser(name, role string) auth.User {
	e.t.Helper()
	u := auth.User{Username: name, DisplayName: name, Role: role}
	password := "test-password-" + name
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	e.check(err)
	e.check(testPool.QueryRow(e.t.Context(), `INSERT INTO users (username,display_name,password_hash,role)
  VALUES ($1,$1,$2,$3) RETURNING id`, name, string(hash), role).Scan(&u.ID))
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q}`, name, password)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || len(w.Result().Cookies()) == 0 {
		e.t.Fatalf("login %s: %d %s", name, w.Code, w.Body)
	}
	e.cookies[u.ID] = w.Result().Cookies()[0]
	return u
}
func (e *changeRunEnv) get(id int64) Run {
	e.t.Helper()
	run, err := e.m.Get(e.t.Context(), e.requester, id)
	e.check(err)
	return run
}
func (e *changeRunEnv) start() Run {
	e.t.Helper()
	run, err := e.m.Start(e.t.Context(), e.requester, e.revision, e.request)
	e.check(err)
	e.check(e.m.precheck(e.t.Context(), run.ID, 0))
	return e.get(run.ID)
}
func (e *changeRunEnv) resume(id int64) {
	e.t.Helper()
	_, err := e.m.Resume(e.t.Context(), e.requester, id)
	e.check(err)
}
func (e *changeRunEnv) decide(user auth.User, id int64, decision string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/approvals/%d/%s", id, decision), strings.NewReader(`{"note":"reviewed"}`))
	r.AddCookie(e.cookies[user.ID])
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	e.handler.ServeHTTP(w, r)
	return w
}
func (e *changeRunEnv) approve(id int64) {
	e.t.Helper()
	w := e.decide(e.approver, id, "approve")
	if w.Code != http.StatusOK {
		e.t.Fatalf("approve %d: %d %s", id, w.Code, w.Body)
	}
}
func (e *changeRunEnv) advance(id int64)  { e.t.Helper(); e.check(e.m.advanceJob(e.t.Context(), id)) }
func (e *changeRunEnv) dispatch(id int64) { e.t.Helper(); e.check(e.m.dispatch(e.t.Context(), id)) }
func (e *changeRunEnv) writeStep(id, device int64, action, status string) StepRecord {
	e.t.Helper()
	run := e.get(id)
	for _, s := range slices.Backward(run.Steps) {
		if s.DeviceID == device && s.Action == action && s.Status == status {
			return s
		}
	}
	e.t.Fatalf("step not found: device %d action %s status %s (%+v)", device, action, status, run.Steps)
	return StepRecord{}
}
func (e *changeRunEnv) first() (Run, StepRecord) {
	e.t.Helper()
	run := e.start()
	if run.Status != RunReady {
		e.t.Fatalf("precheck: %+v", run.Precheck)
	}
	e.resume(run.ID)
	e.advance(run.ID)
	e.advance(run.ID)
	return e.get(run.ID), e.writeStep(run.ID, canaryID, "package.switch_version", StepAwaitingApproval)
}
func (e *changeRunEnv) requestCount(id, device int64) int {
	e.t.Helper()
	var count int
	e.check(testPool.QueryRow(e.t.Context(), `SELECT count(*) FROM action_requests
  WHERE source='change_run' AND origin_id=$1 AND ($2::bigint=0 OR device_id=$2)`, id, device).Scan(&count))
	return count
}
func (e *changeRunEnv) drive(id int64) Run {
	e.t.Helper()
	for range 50 {
		run := e.get(id)
		if run.Status != RunRunning && run.Status != RunRollingBack {
			return run
		}
		beforeTick := e.now
		for _, s := range run.Steps {
			switch s.Status {
			case StepAwaitingApproval:
				e.approve(*s.RequestID)
				e.dispatch(s.ID)
			case StepApproved:
				e.dispatch(s.ID)
			case StepDispatched:
				if s.Phase == PhaseObserve {
					e.now = s.DispatchedAt.Add(time.Duration(run.Plan.ObserveSeconds)*time.Second + time.Second)
				}
			}
		}
		e.advance(id)
		e.now = beforeTick
	}
	e.t.Fatal("run did not settle")
	return Run{}
}
func (e *changeRunEnv) resetVersions() {
	e.edge.versions[canaryID], e.edge.versions[followerID] = beforeVersion, beforeVersion
	e.edge.digests[canaryID], e.edge.digests[followerID] = beforeDigest, beforeDigest
}

func TestSelfApprovalRefused(t *testing.T) {
	e := newChangeRunEnv(t, false)
	_, s := e.first()
	e.approvals.AllowSelfApproval(true)
	w := e.decide(e.requester, *s.RequestID, "approve")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "actions.self_approval") {
		t.Fatalf("self approval: %d %s", w.Code, w.Body)
	}
	e.approve(*s.RequestID)
	e.writeStep(s.RunID, canaryID, s.Action, StepApproved)
}

func TestNoDispatchWithoutApproval(t *testing.T) {
	for _, which := range []string{"other request", "other params"} {
		t.Run(which, func(t *testing.T) {
			e := newChangeRunEnv(t, false)
			run, s := e.first()
			e.dispatch(s.ID)
			if len(e.edge.sent) != 0 {
				t.Fatal("unapproved step sent")
			}
			if which == "other params" {
				e.approve(*s.RequestID)
				e.exec(`UPDATE action_requests SET params=jsonb_set(params,'{to_version}','"1.2.5"') WHERE id=$1`, *s.RequestID)
			} else {
				_, other := e.first()
				e.approve(*other.RequestID)
				e.exec(`UPDATE change_run_steps SET status='approved',request_id=$2 WHERE id=$1`, s.ID, *other.RequestID)
			}
			e.dispatch(s.ID)
			if len(e.edge.sent) != 0 || e.get(run.ID).Reason != ReasonBindingMismatch {
				t.Fatalf("approval binding not enforced: %+v", e.get(run.ID))
			}
		})
	}
}

func TestPrecheckRefusesScope(t *testing.T) {
	for _, tc := range []struct {
		name, reason, detail string
		change               func(*devices.Device)
	}{
		{"disabled", ReasonActionsDisabled, "", func(d *devices.Device) { d.Facts.Scope.Actions = false }},
		{"package", ReasonNotAllowed, actioncatalog.ReasonPackageNotAllowed, func(d *devices.Device) { d.Facts.Scope.Packages = nil }},
		{"field", ReasonNotAllowed, actioncatalog.ReasonFieldNotAllowed, func(d *devices.Device) { d.Facts.Scope.ConfigFiles[0].Fields = []string{"worker_connections"} }},
		{"service", ReasonNotAllowed, actioncatalog.ReasonUnitNotAllowed, func(d *devices.Device) { d.Facts.Scope.Units = nil }},
		{"old edge", ReasonEdgeOutdated, "", func(d *devices.Device) { d.EdgeLink.Features = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newChangeRunEnv(t, true)
			tc.change(&e.edge.hosts[1])
			run := e.start()
			if run.Status != RunPrecheckFailed || run.Reason != tc.reason || run.Precheck[1].Reasons[0].Detail != tc.detail ||
				e.requestCount(run.ID, 0) != 0 || len(e.edge.sent) != 0 {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestPrecheckFailureWritesNowhere(t *testing.T) {
	e := newChangeRunEnv(t, false)
	e.edge.versions[followerID] = "1.9.0"
	run := e.start()
	if run.Status != RunPrecheckFailed || run.Reason != ReasonSourceVersion || len(run.Precheck) != 2 ||
		!run.Precheck[0].OK || run.Precheck[1].OK || e.requestCount(run.ID, 0) != 0 || len(e.edge.sent) != 0 {
		t.Fatalf("run = %+v", run)
	}
}

func TestPackageAlreadyAtTargetNeedsNoArtifact(t *testing.T) {
	e := newChangeRunEnv(t, false)
	e.edge.versions[canaryID], e.edge.versions[followerID] = afterVersion, afterVersion
	run := e.start()
	e.resume(run.ID)
	run = e.drive(run.ID)
	step := e.writeStep(run.ID, canaryID, "package.switch_version", StepSucceeded)
	if run.Status != RunSucceeded || !step.AlreadyAt || step.RequestID != nil || len(e.edge.sent) != 0 || run.Eligibility.Successes != 0 {
		t.Fatalf("already-target proved a write: run %+v, step %+v", run, step)
	}
}

func TestApprovalExpired(t *testing.T) {
	e := newChangeRunEnv(t, false)
	run, s := e.first()
	e.approve(*s.RequestID)
	e.exec(`UPDATE action_requests SET execute_by=now()-interval '1 minute' WHERE id=$1`, *s.RequestID)
	e.dispatch(s.ID)
	e.writeStep(run.ID, canaryID, s.Action, StepExpired)
	if got := e.get(run.ID); got.Status != RunPaused || got.Reason != ReasonApprovalExpired || len(e.edge.sent) != 0 {
		t.Fatalf("expired run = %+v", got)
	}
	e.resume(run.ID)
	e.check(e.m.precheck(t.Context(), run.ID, canaryID))
	e.advance(run.ID)
	next := e.writeStep(run.ID, canaryID, s.Action, StepAwaitingApproval)
	if next.Attempt != 2 || next.ID == s.ID || *next.RequestID == *s.RequestID || next.OpID == "" {
		t.Fatalf("retry = %+v", next)
	}
	e.approve(*next.RequestID)
	e.edge.clockOffset = 30 * time.Minute
	e.dispatch(next.ID)
	if got := e.get(run.ID); got.Status != RunPaused || got.Reason != ReasonEdgeRefused || len(e.edge.sent) != 1 {
		t.Fatalf("Edge deadline refusal did not stop the run: %+v", got)
	}
}

func TestChangeDelegationRevokedDuringPrecheckAndBeforeDispatch(t *testing.T) {
	e := newChangeRunEnv(t, false)
	ctx := t.Context()
	service := auth.NewService(testPool)
	service.OnDelegationRevoked(actions.WithdrawRequestsOf(EndRevokedApproval))
	revoke := func(user auth.User) {
		t.Helper()
		for _, role := range []string{"viewer", user.Role} {
			_, err := service.UpdateUser(ctx, e.admin, user.ID, auth.UserChange{Role: &role})
			e.check(err)
		}
	}
	run := e.start()
	e.resume(run.ID)
	e.advance(run.ID) // the version check passed, but no request has been filed
	revoke(e.requester)
	e.advance(run.ID)
	e.advance(run.ID)
	if got := e.get(run.ID); got.Status != RunPaused || got.Reason != ReasonApprovalCancelled || e.requestCount(run.ID, 0) != 0 {
		t.Fatalf("old delegation filed a request or did not pause: %+v", got)
	}
	if _, err := e.m.Resume(ctx, e.requester, run.ID); !errors.Is(err, ErrNotRequester) {
		t.Fatalf("stale session reauthorized a run: %v", err)
	}
	// An explicit admin takeover starts a fresh attempt, with a new precheck
	// and approval. Neither the initiator nor the current delegate may approve.
	_, err := e.m.Resume(ctx, e.admin, run.ID)
	e.check(err)
	e.check(e.m.precheck(ctx, run.ID, canaryID))
	e.advance(run.ID)
	step := e.writeStep(run.ID, canaryID, "package.switch_version", StepAwaitingApproval)
	request, err := e.approvals.Request(ctx, *step.RequestID)
	e.check(err)
	if request.RequestedBy != e.admin.Username || e.get(run.ID).RequestedID != e.requester.ID || step.Attempt != 2 {
		t.Fatalf("wrong takeover attribution: %+v", request)
	}
	for _, user := range []auth.User{e.requester, e.admin} {
		if w := e.decide(user, request.ID, "approve"); w.Code != http.StatusForbidden {
			t.Fatalf("self-approval by %s: %d %s", user.Username, w.Code, w.Body)
		}
	}
	e.approve(request.ID)
	revoke(e.approver)
	e.dispatch(step.ID)
	cancelled, err := e.approvals.Request(ctx, request.ID)
	e.check(err)
	e.m.onEnded(ctx, cancelled) // a repeated completion must have no effect
	e.writeStep(run.ID, canaryID, step.Action, StepCancelled)
	if got := e.get(run.ID); got.Status != RunPaused || got.Reason != ReasonApprovalCancelled || len(e.edge.sent) != 0 ||
		cancelled.Status != actions.StatusCancelled || cancelled.DecidedBy != e.approver.Username || cancelled.FinishedAt == nil {
		t.Fatalf("approved but unclaimed request was not settled: %+v %+v", got, cancelled)
	}
	var count int
	e.check(testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='change_run.step' AND target=$1
		AND detail->>'status'='cancelled' AND (detail->>'step_id')::bigint=$2`, changeRunTarget(run.ID), step.ID).Scan(&count))
	if count != 1 {
		t.Fatalf("cancelled step recorded %d times", count)
	}
}

func TestRevokedPendingChangeAndGroupDoNotKeepRunWaiting(t *testing.T) {
	e := newChangeRunEnv(t, false)
	ctx := t.Context()
	run, step := e.first()
	groupRun := e.start()
	var group actions.Request
	e.check(pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		var err error
		group, err = e.approvals.FileChangeGroup(ctx, tx, actions.ChangeGroupProposal{
			Requester: e.requester, ExpiresAt: groupRun.ExpiresAt, View: actions.ChangeView{RunID: groupRun.ID, Digest: groupRun.Digest},
		})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE change_runs SET group_request_id=$2 WHERE id=$1`, groupRun.ID, group.ID)
		return err
	}))
	service := auth.NewService(testPool)
	service.OnDelegationRevoked(actions.WithdrawRequestsOf(EndRevokedApproval))
	disabled := true
	_, err := service.UpdateUser(ctx, e.admin, e.requester.ID, auth.UserChange{Disabled: &disabled})
	e.check(err)
	if got := e.get(groupRun.ID); got.GroupRequestID != nil || got.Status != RunReady || got.Mode != ModeStepwise {
		t.Fatalf("group still bound or original run lost: %+v", got)
	}
	e.writeStep(run.ID, canaryID, step.Action, StepCancelled)
	if got := e.get(run.ID); got.Status != RunPaused || got.Reason != ReasonApprovalCancelled {
		t.Fatalf("orphaned waiting step: %+v", got)
	}
}

func TestDispatchJobRepeatSendsOnce(t *testing.T) {
	e := newChangeRunEnv(t, false)
	run, s := e.first()
	e.approve(*s.RequestID)
	e.dispatch(s.ID)
	e.dispatch(s.ID)
	if len(e.edge.sent) != 1 {
		t.Fatalf("calls = %d", len(e.edge.sent))
	}
	settled := e.writeStep(run.ID, canaryID, s.Action, StepSucceeded)
	e.exec(`UPDATE change_run_steps SET status='dispatched',receipt=NULL WHERE id=$1`, settled.ID)
	e.exec(`UPDATE action_requests SET status='running' WHERE id=$1`, *settled.RequestID)
	e.edge.ledger = edgeproto.ChangeSucceeded
	e.dispatch(s.ID)
	if e.edge.opCalls != 1 || len(e.edge.sent) != 1 {
		t.Fatalf("recovery looked up %d, sent %d", e.edge.opCalls, len(e.edge.sent))
	}
	e.writeStep(run.ID, canaryID, s.Action, StepSucceeded)
}

func TestCanaryFailureOrUnknownStopsFollower(t *testing.T) {
	for _, tc := range []struct{ failure, status string }{{edgeproto.ChangeFailed, RunFailed}, {"disconnect", RunUnknown}} {
		t.Run(tc.status, func(t *testing.T) {
			e := newChangeRunEnv(t, false)
			run, s := e.first()
			e.edge.failAction, e.edge.failWith = s.Action, tc.failure
			e.approve(*s.RequestID)
			e.dispatch(s.ID)
			e.advance(run.ID)
			if e.get(run.ID).Status != tc.status || e.requestCount(run.ID, followerID) != 0 || !slices.Equal(e.edge.targets, []int64{canaryID}) {
				t.Fatalf("run = %+v targets = %v", e.get(run.ID), e.edge.targets)
			}
			if tc.status == RunUnknown {
				other := e.start()
				e.resume(other.ID)
				e.advance(other.ID)
				e.advance(other.ID)
				if e.requestCount(other.ID, 0) != 0 || len(e.edge.sent) != 1 {
					t.Fatal("unknown op did not block second run")
				}
			}
		})
	}
}

func TestFollowerWaitsForObserveWindow(t *testing.T) {
	e := newChangeRunEnv(t, false)
	run, s := e.first()
	e.approve(*s.RequestID)
	e.dispatch(s.ID)
	e.advance(run.ID)
	e.advance(run.ID)
	e.now = e.now.Add(time.Duration(run.Plan.ObserveSeconds-1) * time.Second)
	e.advance(run.ID)
	if e.requestCount(run.ID, followerID) != 0 || len(e.edge.sent) != 1 {
		t.Fatal("follower crossed observation gate")
	}
	e.now = e.now.Add(2 * time.Second)
	e.advance(run.ID)
	e.advance(run.ID)
	e.advance(run.ID)
	e.writeStep(run.ID, followerID, s.Action, StepAwaitingApproval)
}

func TestExtractPublishAndRunConfigOnlySkill(t *testing.T) {
	for _, tc := range []struct {
		name, from, to, want string
	}{
		{name: "no versions"},
		{name: "same version", from: beforeVersion, to: beforeVersion, want: beforeVersion},
		{name: "one version", to: beforeVersion, want: beforeVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newChangeRunEnv(t, false)
			ctx := t.Context()
			records := changes.New(testPool, changes.Options{})
			record, err := records.Create(ctx, e.requester.ID, e.requester.Username, changes.NewRecord{
				Title: "NGINX configuration change", Component: "nginx", FromVersion: tc.from, ToVersion: tc.to,
			})
			e.check(err)
			e.exec(`INSERT INTO terminal_windows (request_id, device_id, device_name, username, user_id, starts_at, expires_at, change_id)
				VALUES (1, $1, 'canary', $2, $3, $4, $5, $6)`, canaryID, e.requester.Username, e.requester.ID, e.now, e.now.Add(time.Hour), record.ID)
			zero := 0
			e.check(records.Append(ctx, record.ID, 1, 101, canaryID, []changes.Event{{
				Seq: 1, StartedAt: e.now, Kind: changes.KindCommand, ExitCode: &zero,
				Command: "sed -i 's/worker_processes 1/worker_processes 2/' /etc/nginx/nginx.conf",
			}}))
			_, err = records.CloseRecord(ctx, record.ID, e.requester.ID, e.requester.Username, false, changes.Close{Outcome: changes.OutcomeSuccess})
			e.check(err)

			log := slog.New(slog.NewTextHandler(io.Discard, nil))
			library := skills.New(testPool, log, skills.Options{Dirs: []skills.Dir{{Path: t.TempDir(), Source: skills.SourceUser}}})
			sk := changeskill.New(testPool, records, llm.New(testPool, nil, nil, log), library, changeskill.Options{})
			draft, err := sk.Extract(ctx, e.requester, record.ID, changeskill.ExtractRequest{})
			e.check(err)
			if draft.Plan.Kind != "config_change" || draft.Executable || draft.Plan.SwitchesVersion() {
				t.Fatalf("unreviewed config-only draft: %+v", draft)
			}
			candidate := draft.Plan
			candidate.ConfigEdits = make(map[string]changeskill.ConfigEdit)
			for _, s := range candidate.Steps {
				if s.Action == "config.apply" {
					candidate.ConfigEdits[s.ID] = changeskill.ConfigEdit{File: testFile, Format: actioncatalog.FormatNginx, Fields: `{"worker_processes":"2"}`}
				}
			}
			reviewed, err := sk.Update(ctx, e.admin, draft.ID, candidate, nil)
			e.check(err)
			published, err := sk.Publish(ctx, e.admin, reviewed.ID, changeskill.PublishRequest{Digest: reviewed.ContentDigest})
			e.check(err)
			if published.Status != changeskill.StatusPublished || !published.Executable {
				t.Fatalf("reviewed config-only revision: %s %+v", published.Status, published.Findings)
			}
			options, err := e.m.Options(ctx, e.requester, published.ID)
			e.check(err)
			if options.RequiresVersionPair || (len(options.VersionPairs) == 0) != (tc.want == "") {
				t.Fatalf("unexpected config-only run options: %+v", options)
			}
			e.revision = published.ID
			e.request = StartRequest{Digest: published.ContentDigest, Bindings: map[string][]int64{"canary": {canaryID}, "follower": {}}}
			if tc.want != "" {
				e.edge.versions[canaryID] = afterVersion
				mismatch := e.start()
				if mismatch.Status != RunPrecheckFailed || !slices.ContainsFunc(mismatch.Precheck[0].Reasons, func(r HostReason) bool { return r.Reason == ReasonSourceVersion }) {
					t.Fatalf("declared installed version did not block the run: %+v", mismatch.Precheck)
				}
				e.edge.versions[canaryID] = beforeVersion
				e.request.FromVersion, e.request.ToVersion = tc.from, tc.to
			} else {
				e.edge.versions[canaryID] = ""
			}
			run := e.start()
			if run.Status != RunReady || run.FromVersion != tc.want || run.ToVersion != tc.want {
				t.Fatalf("config-only precheck: status=%s versions=(%q, %q) precheck=%+v", run.Status, run.FromVersion, run.ToVersion, run.Precheck)
			}
			if tc.want == "" && slices.ContainsFunc(run.Plan.Steps, func(s PlannedStep) bool { return s.Phase == changeskill.PhaseVersionCheck }) {
				t.Fatal("version check was scheduled without a declared version")
			}
			e.resume(run.ID)
			finished := e.drive(run.ID)
			if finished.Status != RunSucceeded || e.edge.digests[canaryID] != afterDigest || !slices.Equal(e.edge.targets, []int64{canaryID, canaryID}) {
				t.Fatalf("config-only run: status=%s reason=%s writes=%+v", finished.Status, finished.Reason, e.edge.sent)
			}
		})
	}
}

func TestConfigRunRecordsUncheckedVersion(t *testing.T) {
	e := newChangeRunEnv(t, false, func(plan *changeskill.Plan) {
		plan.Component, plan.Kind = "kafka", "config_change"
		plan.Rollback = nil
		plan.Params = slices.DeleteFunc(plan.Params, func(param changeskill.PlanParam) bool { return param.Name == "package" })
		for i := range plan.Steps {
			step := &plan.Steps[i]
			switch step.Phase {
			case changeskill.PhaseVersionCheck:
				step.Probes = []string{"kafka.package"}
			case changeskill.PhaseChange:
				step.Action, step.Params = "service.restart", map[string]string{"unit": "{{unit}}"}
			case changeskill.PhaseVerify:
				step.Probes = []string{"kafka.unit_active"}
			}
		}
	})
	run := e.start()
	if run.Status != RunReady {
		t.Fatalf("config run is not ready: %+v", run.Precheck)
	}
	for _, host := range []int64{canaryID, followerID} {
		if !slices.ContainsFunc(run.Steps, func(s StepRecord) bool {
			return s.DeviceID == host && s.Phase == changeskill.PhaseVersionCheck && s.Status == StepSkipped && s.Reason == ReasonVersionUnchecked
		}) {
			t.Fatalf("host %d has no persisted version skip: %+v", host, run.Steps)
		}
	}
	e.resume(run.ID)
	if finished := e.drive(run.ID); finished.Status != RunSucceeded || !slices.Equal(e.edge.targets, []int64{canaryID, followerID}) {
		t.Fatalf("config run with unavailable version probes: status=%s writes=%v", finished.Status, e.edge.targets)
	}
}

func TestPublishedServiceRestartApprovesAndDispatchesPerHost(t *testing.T) {
	const action = "service.restart"
	e := newChangeRunEnv(t, false, func(plan *changeskill.Plan) {
		// Use the PR 2 shape: a catalog restart, a version probe and a manual rollback.
		plan.Kind = "config_change"
		plan.Rollback = nil
		for i := range plan.Steps {
			step := &plan.Steps[i]
			switch step.Phase {
			case changeskill.PhaseVersionCheck:
				step.Probes = []string{"nginx.binary"}
			case changeskill.PhaseChange:
				step.Action, step.Params = action, map[string]string{"unit": "{{unit}}"}
				plan.Rollback = append(plan.Rollback, changeskill.RollbackStep{ForStep: step.ID, Manual: "核对服务状态"})
			}
		}
	})
	run := e.start()
	if run.Status != RunReady {
		t.Fatalf("restart precheck: %+v", run.Precheck)
	}
	e.resume(run.ID)
	e.advance(run.ID)
	e.advance(run.ID)
	var previousOp string
	var previousRequest int64
	for i, host := range []int64{canaryID, followerID} {
		step := e.writeStep(run.ID, host, action, StepAwaitingApproval)
		if step.RequestID == nil || *step.RequestID == previousRequest || step.Approval != ApprovalPerStep {
			t.Fatalf("per-host approval: %+v", step)
		}
		req, err := e.approvals.Request(t.Context(), *step.RequestID)
		e.check(err)
		if req.Action != action || req.DeviceID != host || req.Source != actions.SourceChangeRun ||
			req.Change == nil || !slices.Equal(req.Change.Classes, []string{actioncatalog.ClassRestart}) {
			t.Fatalf("restart approval request: %+v", req)
		}
		e.dispatch(step.ID)
		if len(e.edge.sent) != i {
			t.Fatal("restart dispatched before approval")
		}
		e.approve(req.ID)
		e.dispatch(step.ID)
		e.dispatch(step.ID)
		if len(e.edge.sent) != i+1 || e.edge.targets[i] != host {
			t.Fatalf("restart dispatch targets: %v", e.edge.targets)
		}
		sent := e.edge.sent[i]
		settled := e.writeStep(run.ID, host, action, StepSucceeded)
		if sent.OpID == "" || sent.OpID == previousOp || sent.OpID != settled.OpID ||
			sent.Action != action || sent.Expect.Unit != testUnit {
			t.Fatalf("restart transport: %+v", sent)
		}
		previousOp, previousRequest = sent.OpID, req.ID
		if host == canaryID {
			e.advance(run.ID)
			e.advance(run.ID)
			if e.requestCount(run.ID, followerID) != 0 {
				t.Fatal("follower approval filed before observation")
			}
			e.now = e.now.Add(time.Duration(run.Plan.ObserveSeconds+1) * time.Second)
			e.advance(run.ID)
			e.advance(run.ID)
			e.advance(run.ID)
		}
	}
	if got := e.drive(run.ID); got.Status != RunSucceeded || got.CanRollback || got.RollbackUnavailableReason != ReasonRollbackManual {
		t.Fatalf("restart run with a manual undo: status=%s, can_rollback=%t, reason=%s", got.Status, got.CanRollback, got.RollbackUnavailableReason)
	}
}

func TestResolveUnknown(t *testing.T) {
	for _, ledger := range []string{edgeproto.ChangeSucceeded, edgeproto.ChangeFailed} {
		t.Run(ledger, func(t *testing.T) {
			e := newChangeRunEnv(t, false)
			run, s := e.first()
			e.edge.failAction, e.edge.failWith = s.Action, "disconnect"
			e.approve(*s.RequestID)
			e.dispatch(s.ID)
			e.edge.ledger = ledger
			_, err := e.m.Resolve(t.Context(), e.requester, run.ID, s.ID, Resolution{Outcome: ledger, Note: "checked"})
			if !errors.Is(err, errSelfResolve) || e.edge.opCalls != 0 {
				t.Fatalf("self resolve: %v, op calls %d", err, e.edge.opCalls)
			}
			_, err = e.m.Resolve(t.Context(), e.approver, run.ID, s.ID, Resolution{Outcome: "not_run", Note: "checked"})
			if !errors.Is(err, ErrResolution) || e.edge.opCalls != 1 {
				t.Fatalf("contradictory result: %v, op calls %d", err, e.edge.opCalls)
			}
			if ledger == edgeproto.ChangeSucceeded {
				e.edge.versions[canaryID] = afterVersion
				e.edge.failVerify = true
				_, err = e.m.Resolve(t.Context(), e.approver, run.ID, s.ID, Resolution{Outcome: ledger, Note: "checked"})
				if !errors.Is(err, ErrResolution) {
					t.Fatalf("successful ledger without verify: %v", err)
				}
				e.edge.failVerify = false
			}
			got, err := e.m.Resolve(t.Context(), e.approver, run.ID, s.ID, Resolution{Outcome: ledger, Note: "checked"})
			e.check(err)
			want := RunRunning
			if ledger == edgeproto.ChangeFailed {
				want = RunFailed
			}
			if got.Status != want || e.writeStep(run.ID, canaryID, s.Action, ledger).ResolvedBy != e.approver.Username {
				t.Fatalf("resolved: %+v", got)
			}
			if ledger == edgeproto.ChangeFailed && !got.CanRollback {
				t.Fatal("rollback unavailable after resolution")
			}
		})
	}
}

func TestResolveRecordedRefusalWithoutManualOutcome(t *testing.T) {
	e := newChangeRunEnv(t, false)
	run, step := e.first()
	e.edge.failAction, e.edge.failWith = step.Action, "disconnect"
	e.approve(*step.RequestID)
	e.dispatch(step.ID)
	if got := e.get(run.ID); got.Status != RunUnknown {
		t.Fatalf("run status after losing receipt: %s", got.Status)
	}
	path := fmt.Sprintf("/api/v1/change-runs/%d/steps/%d/resolve", run.ID, step.ID)
	resolve := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"outcome":""}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(e.cookies[e.approver.ID])
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, req)
		return rec
	}
	e.edge.ledger = edgeproto.ChangeUnknown
	if rec := resolve(); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "change_run.resolution") {
		t.Fatalf("automatic resolution without a refusal: %d %s", rec.Code, rec.Body.String())
	}
	e.edge.ledger, e.edge.ledgerReason = edgeproto.ChangeRefused, "Edge refused before writing"
	if rec := resolve(); rec.Code != http.StatusOK {
		t.Fatalf("automatic resolution: %d %s", rec.Code, rec.Body.String())
	}
	got := e.get(run.ID)
	refused := e.writeStep(run.ID, canaryID, step.Action, StepRefused)
	if got.Status != RunPaused || refused.Resolution != "not_run" || refused.ResolvedBy != e.approver.Username ||
		refused.Receipt == nil || refused.Receipt.Reason != e.edge.ledgerReason {
		t.Fatalf("run status %s, resolved step %+v", got.Status, refused)
	}
}

func TestGuidedRollbackWithUnavailableVerifyProbe(t *testing.T) {
	e := newChangeRunEnv(t, true, func(plan *changeskill.Plan) {
		for i := range plan.Steps {
			step := &plan.Steps[i]
			switch step.Action {
			case "config.backup":
				plan.Rollback = append(plan.Rollback, changeskill.RollbackStep{ForStep: step.ID, None: "备份无需回滚"})
			case "service.reload":
				step.Action = "service.restart"
				index := slices.IndexFunc(plan.Rollback, func(undo changeskill.RollbackStep) bool { return undo.ForStep == step.ID })
				plan.Rollback[index] = changeskill.RollbackStep{ForStep: step.ID, None: "重启无需回滚"}
			}
			if step.Phase == changeskill.PhaseVerify {
				step.Probes = append(step.Probes, "nginx.package", "nginx.status")
			}
		}
	})
	e.edge.stubStatusExit = map[int64]int{canaryID: 1}
	run := e.start()
	if run.Status != RunReady {
		t.Fatalf("precheck: %+v", run.Precheck)
	}
	e.resume(run.ID)
	run = e.drive(run.ID)
	if run.Status != RunSucceeded || !run.CanRollback || run.RollbackUnavailableReason != "" {
		t.Fatalf("forward: status=%s, can_rollback=%t, reason=%s", run.Status, run.CanRollback, run.RollbackUnavailableReason)
	}
	_, err := e.m.PlanRollback(t.Context(), e.requester, run.ID, "restore previous state")
	e.check(err)
	for _, host := range []int64{canaryID, followerID} {
		e.check(e.m.precheck(t.Context(), run.ID, host))
	}
	run = e.drive(run.ID)
	if run.Status != RunRolledBack {
		t.Fatalf("rollback: %s (%s)", run.Status, run.Reason)
	}
	for _, host := range []int64{canaryID, followerID} {
		if e.edge.versions[host] != beforeVersion || e.edge.digests[host] != beforeDigest {
			t.Fatalf("rollback did not restore host %d", host)
		}
	}
	for _, step := range run.Steps {
		if step.Direction == DirectionRollback && (step.Action == "config.backup" || step.Action == "service.restart") {
			t.Fatalf("step without undo was scheduled: %+v", step)
		}
		if step.Phase == changeskill.PhaseVerify && step.DeviceID == canaryID {
			var results []ProbeFinding
			e.check(json.Unmarshal(step.Post, &results))
			if !slices.ContainsFunc(results, func(f ProbeFinding) bool {
				return f.Key == "nginx.status" && !f.OK && f.Unavailable && f.Reason == ReasonProbeFailed
			}) {
				t.Fatalf("%s verification did not preserve the unavailable result: %+v", step.Direction, results)
			}
		}
	}
}

func TestRollbackRestoresOnlyTheAppliedPoint(t *testing.T) {
	for _, tc := range []struct {
		name      string
		age, wait time.Duration
		reason    string
	}{
		{name: "next day", age: 36 * time.Hour},
		{name: "approval crosses forward deadline", age: 23 * time.Hour, wait: 75 * time.Minute},
		{name: "expired point", age: 170 * time.Hour, reason: ReasonBackupExpired},
		{name: "cleaned point", age: 36 * time.Hour, reason: ReasonBackupMissing},
		{name: "external", age: 36 * time.Hour, reason: ReasonExternalChange},
		{name: "drift after approval", age: 36 * time.Hour},
		{name: "rollback plan expires", age: 36 * time.Hour},
		{name: "point expires after approval", age: 36 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newChangeRunEnv(t, true)
			run, _ := e.first()
			e.edge.failAction, e.edge.failWith = "service.reload", edgeproto.ChangeFailed
			run = e.drive(run.ID)
			if run.Status != RunFailed || e.requestCount(run.ID, followerID) != 0 {
				t.Fatalf("forward: %+v", run)
			}
			// Age the forward evidence, leaving the approval API's PostgreSQL clock near
			// the simulated approval time. The restore point was made at hour 2.
			approvalAt := e.now
			e.now = approvalAt.Add(-tc.wait)
			createdAt := e.now.Add(-tc.age)
			forwardExpiry := createdAt.Add(e.m.opts.RunTTL)
			point := e.edge.points[canaryID]
			point.CreatedAt = createdAt.Add(2 * time.Hour)
			point.ExpiresAt = e.m.BackupExpiry(point.CreatedAt)
			if tc.name == "point expires after approval" {
				point.ExpiresAt = approvalAt.Add(5 * time.Minute)
			}
			e.exec(`UPDATE change_runs SET created_at=$2, expires_at=$3, mode='group' WHERE id=$1`,
				run.ID, createdAt, forwardExpiry)
			e.exec(`UPDATE change_run_steps SET backup=$2 WHERE run_id=$1 AND backup IS NOT NULL`, run.ID, point)
			if tc.name == "cleaned point" {
				delete(e.edge.points, canaryID)
			}
			if tc.name == "external" {
				e.edge.digests[canaryID] = strings.Repeat("e", 64)
			}
			call := func(method, suffix, body string) Run {
				t.Helper()
				req := httptest.NewRequest(method, fmt.Sprintf("/api/v1/change-runs/%d%s", run.ID, suffix), strings.NewReader(body))
				req.AddCookie(e.cookies[e.requester.ID])
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				e.handler.ServeHTTP(w, req)
				if w.Code != http.StatusOK {
					t.Fatalf("%s %s: %d %s", method, suffix, w.Code, w.Body)
				}
				var result Run
				e.check(json.Unmarshal(w.Body.Bytes(), &result))
				return result
			}
			run = call(http.MethodGet, "", "")
			eligible := tc.reason != ReasonBackupExpired // A cleaned point is discovered by the live host precheck.
			if run.CanRollback != eligible || run.CanStart || !run.ExpiresAt.Equal(forwardExpiry) ||
				(!eligible && run.RollbackUnavailableReason != ReasonBackupExpired) {
				t.Fatalf("forward API capabilities: %+v", run)
			}
			run = call(http.MethodPost, "/rollback", `{"note":"restore previous state"}`)
			if run.Status == RunRollingBack {
				if run.RollbackExpiresAt == nil || !run.RollbackExpiresAt.Equal(e.now.Add(e.m.opts.RunTTL)) ||
					!run.ExpiresAt.Equal(forwardExpiry) || run.CanRollback {
					t.Fatalf("rollback API deadline: %+v", run)
				}
				e.check(e.m.precheck(t.Context(), run.ID, canaryID))
				e.advance(run.ID)
				run = e.get(run.ID)
			}
			if tc.reason != "" {
				if run.Status != RunManual || run.Reason != tc.reason || run.CanRollback {
					t.Fatalf("rollback: %+v", run)
				}
				if slices.ContainsFunc(run.Steps, func(s StepRecord) bool { return s.Direction == DirectionRollback && s.RequestID != nil }) {
					t.Fatal("manual rollback obtained an approval request")
				}
				return
			}
			s := e.writeStep(run.ID, canaryID, "config.restore", StepAwaitingApproval)
			if s.Direction != DirectionRollback || s.Approval != ApprovalPerStep || s.RequestID == nil ||
				s.Params["backup_id"] != backupID || s.Params["expect"] != afterDigest || e.requestCount(run.ID, followerID) != 0 {
				t.Fatalf("restore step: %+v", s)
			}
			var approvalExpiry time.Time
			e.check(testPool.QueryRow(t.Context(), `SELECT expires_at FROM action_requests WHERE id=$1`, *s.RequestID).Scan(&approvalExpiry))
			wantApprovalExpiry := earlierTime(e.now.Add(e.m.opts.StepApprovalTTL), point.ExpiresAt)
			if !approvalExpiry.Equal(wantApprovalExpiry) || !approvalExpiry.After(forwardExpiry) {
				t.Fatalf("approval expires at %v, want %v (forward deadline %v)", approvalExpiry, wantApprovalExpiry, forwardExpiry)
			}
			if tc.name == "rollback plan expires" {
				e.now = *run.RollbackExpiresAt
				e.check(e.m.sweep(t.Context(), e.now))
				if got := call(http.MethodGet, "", ""); got.Status != RunExpired || got.CanRollback || got.CanStart {
					t.Fatalf("rollback deadline did not expire the plan: %+v", got)
				}
				return
			}
			if tc.wait > 0 {
				e.now = approvalAt
				e.check(e.m.sweep(t.Context(), e.now))
				afterSweep := call(http.MethodGet, "", "")
				if !e.now.After(forwardExpiry) || afterSweep.Status != RunRollingBack {
					t.Fatalf("forward deadline stopped rollback: %+v", afterSweep)
				}
				e.approve(*s.RequestID)
				e.dispatch(s.ID)
				last := e.edge.sent[len(e.edge.sent)-1]
				if last.StepID != s.ID || !last.NotAfter.After(forwardExpiry) || last.NotAfter.After(approvalExpiry) {
					t.Fatalf("restore dispatch deadline: %+v", last)
				}
				e.check(e.m.precheck(t.Context(), run.ID, canaryID))
			}
			if tc.name == "point expires after approval" {
				e.approve(*s.RequestID)
				e.now = point.ExpiresAt
				sent := len(e.edge.sent)
				e.dispatch(s.ID)
				if got := call(http.MethodGet, "", ""); got.Status != RunManual || got.Reason != ReasonBackupExpired ||
					len(e.edge.sent) != sent {
					t.Fatalf("expired point accepted for dispatch: %+v", got)
				}
				return
			}
			if tc.name == "drift after approval" {
				e.approve(*s.RequestID)
				e.edge.digests[canaryID] = strings.Repeat("e", 64)
				e.dispatch(s.ID)
				run = e.get(run.ID)
				if run.Status != RunManual || run.Reason != ReasonExternalChange || e.edge.digests[canaryID] != strings.Repeat("e", 64) {
					t.Fatalf("dispatched restore accepted config drift: %+v", run)
				}
				return
			}
			e.edge.failAction = ""
			run = e.drive(run.ID)
			if run.Status != RunRolledBack || e.edge.digests[canaryID] != beforeDigest || e.edge.versions[canaryID] != beforeVersion {
				t.Fatalf("restore outcome: %+v", run)
			}
			for _, p := range run.Steps {
				if p.Direction == DirectionRollback && p.Action != "" && (p.Approval != ApprovalPerStep || p.RequestID == nil) {
					t.Fatalf("rollback bypassed own approval: %+v", p)
				}
			}
			if !slices.ContainsFunc(run.Steps, func(s StepRecord) bool {
				return s.Direction == DirectionRollback && s.Phase == changeskill.PhaseVerify &&
					s.Status == StepSucceeded && len(s.Post) > 0
			}) {
				t.Fatal("rollback did not verify service health")
			}
		})
	}
}

func TestForwardDeadlineStillStopsWrites(t *testing.T) {
	e := newChangeRunEnv(t, true)
	run, step := e.first()
	for _, next := range []string{"config.backup", "config.apply", "service.reload"} {
		e.approve(*step.RequestID)
		e.dispatch(step.ID)
		e.advance(run.ID)
		step = e.writeStep(run.ID, canaryID, next, StepAwaitingApproval)
	}
	e.approve(*step.RequestID)
	e.now = run.ExpiresAt
	sent := len(e.edge.sent)
	e.dispatch(step.ID)
	if got := e.get(run.ID); got.Status != RunExpired || got.CanStart || !got.CanRollback ||
		got.RollbackExpiresAt != nil || len(e.edge.sent) != sent {
		t.Fatalf("forward run at its original deadline: %+v", got)
	}
	if _, err := e.m.Resume(t.Context(), e.requester, run.ID); !errors.Is(err, ErrState) {
		t.Fatalf("expired forward run resumed: %v", err)
	}
}

func TestGroupEligibilityCountAndReset(t *testing.T) {
	e := newChangeRunEnv(t, true)
	complete := func() Run {
		t.Helper()
		e.resetVersions()
		r, _ := e.first()
		r = e.drive(r.ID)
		if r.Status != RunSucceeded {
			t.Fatalf("run not completed: %+v", r)
		}
		return r
	}
	count := func(run Run, want int) {
		t.Helper()
		if got := e.get(run.ID).Eligibility.Successes; got != want {
			t.Fatalf("eligibility count %d, want %d", got, want)
		}
	}
	done := complete()
	count(done, 1)
	done = complete()
	count(done, 2)
	e.resetVersions()
	pending := e.start()
	if _, err := e.m.RequestGroup(t.Context(), e.requester, pending.ID); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("two successes: %v", err)
	}
	done = complete()
	count(done, 3)
	e.check(pgx.BeginFunc(t.Context(), testPool, func(tx pgx.Tx) error {
		_, err := CountSuccess(t.Context(), tx, done)
		return err
	}))
	count(done, 3)
	if _, err := e.m.RequestGroup(t.Context(), e.requester, pending.ID); !errors.Is(err, ErrNothingToGroup) {
		t.Fatalf("all current actions have classes: %v", err)
	}

	// Model a future classless step to check the approval's coverage.
	// The compiled catalog still refuses to dispatch this synthetic action.
	synthetic := PlannedStep{Seq: len(pending.Plan.Steps) + 1, PlanStep: "classless", Role: "follower", DeviceID: followerID,
		Device: "follower", Phase: changeskill.PhaseChange, Action: "test.classless", Approval: ApprovalGroupable}
	pending.Plan.Steps = append(pending.Plan.Steps, synthetic)
	e.exec(`UPDATE change_runs SET plan=$2,plan_digest=$3 WHERE id=$1`, pending.ID, pending.Plan, PlanDigest(pending.Plan))
	e.check(pgx.BeginFunc(t.Context(), testPool, func(tx pgx.Tx) error {
		return insertPlannedStep(t.Context(), tx, pending.ID, DirectionForward, synthetic, StepWaiting)
	}))
	grouped, err := e.m.RequestGroup(t.Context(), e.requester, pending.ID)
	e.check(err)
	e.approve(*grouped.GroupRequestID)
	req, err := e.approvals.Request(t.Context(), *grouped.GroupRequestID)
	e.check(err)
	if len(req.Change.Group) != 1 || req.Change.Group[0].Action != synthetic.Action || e.get(grouped.ID).Mode != ModeGroup {
		t.Fatalf("group coverage = %+v", req.Change)
	}
	e.resetVersions()
	e.resume(grouped.ID)
	e.advance(grouped.ID)
	e.advance(grouped.ID)
	for _, action := range []string{"package.switch_version", "config.backup", "config.apply", "service.reload"} {
		s := e.writeStep(grouped.ID, canaryID, action, StepAwaitingApproval)
		if *s.RequestID == req.ID || s.Approval != ApprovalPerStep {
			t.Fatalf("protected action covered by group: %+v", s)
		}
		e.approve(*s.RequestID)
		e.dispatch(s.ID)
		e.advance(grouped.ID)
	}
	cleanGroupRun := done
	cleanGroupRun.Mode = ModeGroup
	if ok, _ := qualifies(cleanGroupRun); ok {
		t.Fatal("successful group mode run counted")
	}

	for _, status := range []string{"precheck", "reject", "expire"} {
		e.resetVersions()
		if status == "precheck" {
			e.edge.versions[followerID] = "1.9.0"
			e.start()
		} else {
			r, s := e.first()
			if status == "reject" {
				w := e.decide(e.approver, *s.RequestID, "reject")
				if w.Code != http.StatusOK {
					t.Fatalf("reject: %d %s", w.Code, w.Body)
				}
			} else {
				e.approve(*s.RequestID)
				e.exec(`UPDATE action_requests SET execute_by=now()-interval '1 second' WHERE id=$1`, *s.RequestID)
				e.dispatch(s.ID)
			}
			if e.get(r.ID).Status != RunPaused {
				t.Fatal("rejection or expiry did not pause")
			}
		}
		count(done, 3)
	}
	e.request.Environment = "another"
	e.resetVersions()
	count(e.start(), 0)
	e.request.Environment = "test"
	for _, failure := range []string{edgeproto.ChangeFailed, "disconnect"} {
		e.resetVersions()
		if e.get(done.ID).Eligibility.Successes == 0 {
			done = complete()
			count(done, 1)
			e.resetVersions()
		}
		r, s := e.first()
		e.edge.failAction, e.edge.failWith = s.Action, failure
		e.approve(*s.RequestID)
		e.dispatch(s.ID)
		count(r, 0)
		if failure == "disconnect" {
			e.edge.ledger = edgeproto.ChangeFailed
			_, err = e.m.Resolve(t.Context(), e.approver, r.ID, s.ID, Resolution{Outcome: "failed", Note: "checked"})
			e.check(err)
		}
		e.edge.failAction = ""
	}
	done = complete()
	count(done, 1)
	rollback, err := e.m.PlanRollback(t.Context(), e.approver, done.ID, "revert")
	e.check(err)
	count(rollback, 1)
	e.check(e.m.precheck(t.Context(), rollback.ID, canaryID))
	e.check(e.m.precheck(t.Context(), rollback.ID, followerID))
	e.advance(rollback.ID)
	s := e.writeStep(rollback.ID, followerID, "config.restore", StepAwaitingApproval)
	e.approve(*s.RequestID)
	e.dispatch(s.ID)
	count(rollback, 0)
}

func TestRetention(t *testing.T) {
	e := newChangeRunEnv(t, true)
	if e.m.opts.AuditRetentionDays != 365 || e.m.opts.BackupRetentionDays != 7 {
		t.Fatalf("defaults = %+v", e.m.opts)
	}
	old, s := e.first()
	e.approve(*s.RequestID)
	e.dispatch(s.ID)
	e.advance(old.ID)
	backup := e.writeStep(old.ID, canaryID, "config.backup", StepAwaitingApproval)
	e.approve(*backup.RequestID)
	e.dispatch(backup.ID)
	backup = e.writeStep(old.ID, canaryID, "config.backup", StepSucceeded)
	if backup.Backup == nil || !backup.Backup.ExpiresAt.Equal(e.m.BackupExpiry(e.now)) ||
		!slices.ContainsFunc(e.edge.sent, func(p edgeproto.ChangeRunParams) bool {
			return p.Action == "config.backup" && p.BackupRetentionDays == 7
		}) {
		t.Fatalf("missing backup expiry: %+v", backup)
	}
	young := e.start()
	unfinished := e.start()
	e.exec(`UPDATE change_runs SET finished_at=$2,status='failed' WHERE id=$1`, old.ID, e.now.AddDate(0, 0, -366))
	e.exec(`UPDATE change_runs SET finished_at=$2,status='failed' WHERE id=$1`, young.ID, e.now.AddDate(0, 0, -364))
	deleted, err := e.m.Purge(t.Context(), e.now, true)
	e.check(err)
	if deleted == 0 {
		t.Fatal("no old audit rows purged")
	}
	if _, err := e.m.Get(t.Context(), e.requester, old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old run not purged: %v", err)
	}
	if e.requestCount(old.ID, 0) != 0 {
		t.Fatal("old approvals not purged")
	}
	var remaining int
	e.check(testPool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM change_run_steps WHERE run_id=$1) +
  (SELECT count(*) FROM audit_log WHERE target IN ($2,$3,$4))`, old.ID, changeRunTarget(old.ID),
		fmt.Sprintf("action_request:%d", *s.RequestID), fmt.Sprintf("action_request:%d", *backup.RequestID)).Scan(&remaining))
	if remaining != 0 {
		t.Fatal("old steps or audit remained")
	}
	e.get(young.ID)
	e.get(unfinished.ID)

	deleted, err = e.m.Purge(t.Context(), e.now.AddDate(0, 0, 2), false)
	e.check(err)
	if deleted != 0 {
		t.Fatalf("disabled audit retention deleted %d rows", deleted)
	}
	if _, err := e.m.Get(t.Context(), e.requester, young.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("change run retention stopped with audit retention disabled: %v", err)
	}
	e.check(testPool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE target=$1`, changeRunTarget(young.ID)).Scan(&remaining))
	if remaining == 0 {
		t.Fatal("disabled audit retention lost the run's audit rows")
	}
}

func TestAuditChain(t *testing.T) {
	e := newChangeRunEnv(t, false)
	run, s := e.first()
	run = e.drive(run.ID)
	if run.Status != RunSucceeded {
		t.Fatalf("run = %+v", run)
	}
	done := e.writeStep(run.ID, canaryID, s.Action, StepSucceeded)
	if done.RequestID == nil || done.Receipt == nil || done.OpID == "" || done.Receipt.OpID != done.OpID {
		t.Fatalf("step audit links: %+v", done)
	}
	expected := []string{"waiting", "awaiting_approval", "approved", "dispatched", "succeeded"}
	rows, err := testPool.Query(t.Context(), `SELECT detail->>'status' FROM audit_log WHERE target=$1
  AND action='change_run.step' AND (detail->>'step_id')::bigint=$2 ORDER BY id`, changeRunTarget(run.ID), done.ID)
	e.check(err)
	statuses, err := pgx.CollectRows(rows, pgx.RowTo[string])
	e.check(err)
	if !slices.Equal(statuses, expected) {
		t.Fatalf("audit statuses = %v", statuses)
	}
	var links int
	e.check(testPool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE
  (target=$1 AND action='change_run.create' AND (detail->>'revision_id')::bigint=$2) OR
  (target=$3 AND action IN ('action.request','action.approve','action.dispatch','action.result'))`,
		changeRunTarget(run.ID), e.revision, fmt.Sprintf("action_request:%d", *done.RequestID)).Scan(&links))
	if links != 5 {
		t.Fatalf("audit links = %d", links)
	}

	e.resetVersions()
	another := e.start()
	e.resume(another.ID)
	e.advance(another.ID)
	e.exec(`ALTER TABLE audit_log ADD CONSTRAINT refuse_awaiting CHECK
	  (action <> 'change_run.step' OR detail->>'status' <> 'awaiting_approval') NOT VALID`)
	defer e.exec(`ALTER TABLE audit_log DROP CONSTRAINT refuse_awaiting`)
	if err := e.m.advanceJob(t.Context(), another.ID); err == nil {
		t.Fatal("injected audit failure did not roll back the approval")
	}
	if e.requestCount(another.ID, 0) != 0 || e.writeStep(another.ID, canaryID, s.Action, StepWaiting).RequestID != nil {
		t.Fatal("approval survived the audit transaction rollback")
	}
}

// A run stopped before any write has nothing to undo: the detail says so instead of a bare state error.
func TestRollbackOfRunThatWroteNothing(t *testing.T) {
	e := newChangeRunEnv(t, true)
	run := e.start()
	if run.Status != RunReady {
		t.Fatalf("precheck: %+v", run.Precheck)
	}
	_, err := e.m.Cancel(t.Context(), e.requester, run.ID, "not today")
	e.check(err)
	got := e.get(run.ID)
	if got.Status != RunCancelled || got.CanRollback || got.RollbackUnavailableReason != ReasonNothingWritten {
		t.Fatalf("status=%s, can_rollback=%t, reason=%q", got.Status, got.CanRollback, got.RollbackUnavailableReason)
	}
	if _, err := e.m.PlanRollback(t.Context(), e.requester, run.ID, "undo"); !errors.Is(err, ErrNothingWritten) {
		t.Fatalf("plan rollback: %v", err)
	}
}
