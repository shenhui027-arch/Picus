package hostsec

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
	"picus/internal/config"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/hostrules"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/testdb"
	"picus/internal/topology"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	db := testdb.New("hostsec")
	defer db.Close()
	testPool = db.Open()
	m.Run()
}

// edge stands in for one Edge: answer is what security.scan returns; err, when set, is the call's failure.
type edge struct {
	device devices.Device
	answer []edgeproto.SecurityCheck
	err    error
	asked  []edgeproto.SecurityScanParams
	at     time.Time // the Edge's clock in its answer; zero is now
}

func (e *edge) Devices(context.Context) ([]devices.Device, error) {
	return []devices.Device{e.device}, nil
}

func (e *edge) Call(_ context.Context, _ int64, method string, params any) (json.RawMessage, error) {
	if method != edgeproto.MethodSecurityScan {
		return nil, fmt.Errorf("%w: %s", devices.ErrEdgeOutdated, method)
	}
	e.asked = append(e.asked, params.(edgeproto.SecurityScanParams))
	if e.err != nil {
		return nil, e.err
	}
	at := e.at
	if at.IsZero() {
		at = time.Now().UTC()
	}
	return json.Marshal(edgeproto.SecurityScanResult{At: at, Root: "/proc/1/root", Checks: e.answer})
}

type noTopology struct{}

func (noTopology) ResolveNodes(context.Context, []topology.NodeRef) (map[topology.NodeRef]int64, error) {
	return map[topology.NodeRef]int64{}, nil
}

type env struct {
	m    *Module
	edge *edge
	incs *incidents.Service
	api  http.Handler
}

var operator = auth.User{Username: "ops", Role: "operator"}

func setup(t *testing.T) env {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `TRUNCATE catalog_versions, catalog_files, host_security_runs, host_security_run_devices, host_security_devices,
		host_security_checks, host_security_baseline, host_security_findings, incidents, devices, jobs CASCADE`); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := testPool.QueryRow(ctx, `INSERT INTO devices (name) VALUES ('web-01') RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Defaults()
	incs := incidents.New(testPool, auth.NewService(testPool), cfg, log)
	e := &edge{device: devices.Device{ID: id, Name: "web-01", Status: "online"}}
	m := New(testPool, jobs.New(testPool, log), e, incs, noTopology{}, Options{Config: cfg.HostSecurity}, log)
	return env{m: m, edge: e, incs: incs, api: httpapi.ReadOnly(m)}
}

// scan runs one scan of the device the way a run does it (create, plan, scan the device) and
// returns the run's id. rules empty is every enabled rule.
func (e env) scan(t *testing.T, checks ...edgeproto.SecurityCheck) int64 {
	t.Helper()
	return e.scanRules(t, nil, checks...)
}

func (e env) scanRules(t *testing.T, rules []string, checks ...edgeproto.SecurityCheck) int64 {
	t.Helper()
	ctx := context.Background()
	e.edge.answer = checks
	var runID int64
	if err := pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		id, ok, err := e.m.createRun(ctx, tx, nil, "", "manual", "test", []int64{e.edge.device.ID}, rules)
		if !ok && err == nil {
			err = fmt.Errorf("run not created")
		}
		runID = id
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.m.plan(ctx, runID); err != nil {
		t.Fatal(err)
	}
	if err := e.m.scanDevice(ctx, deviceArgs{RunID: runID, DeviceID: e.edge.device.ID, DeviceName: e.edge.device.Name}); err != nil {
		t.Fatal(err)
	}
	return runID
}

func (e env) get(t *testing.T, path string, into any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(httpapi.WithUser(context.Background(), operator))
	rec := httptest.NewRecorder()
	e.api.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
		t.Fatal(err)
	}
}

func (e env) findings(t *testing.T, status string) []finding {
	t.Helper()
	var list struct {
		Items []finding `json:"items"`
	}
	e.get(t, "/api/v1/host-security/findings?status="+status, &list)
	return list.Items
}

// act calls a write handler as the operator; id fills the {id} of the route.
func (e env) act(t *testing.T, handler func(http.ResponseWriter, *http.Request, auth.User), id int64, body string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if id != 0 {
		req.SetPathValue("id", strconv.FormatInt(id, 10))
	}
	rec := httptest.NewRecorder()
	handler(rec, req, operator)
	return rec.Code
}

func (e env) accept(t *testing.T, id int64) int {
	return e.act(t, func(w http.ResponseWriter, r *http.Request, u auth.User) {
		e.m.closeFinding(w, r, u, "accepted", "host_security.accept")
	}, id, `{"note":"运维的发布机"}`)
}

func (e env) ignore(t *testing.T, id int64) int {
	return e.act(t, func(w http.ResponseWriter, r *http.Request, u auth.User) {
		e.m.closeFinding(w, r, u, "ignored", "host_security.ignore")
	}, id, `{}`)
}

func (e env) incident(t *testing.T, id *int64) incidents.Incident {
	t.Helper()
	if id == nil {
		t.Fatal("finding has no incident")
	}
	inc, err := e.incs.Incident(context.Background(), *id)
	if err != nil {
		t.Fatal(err)
	}
	return inc
}

func key(user, fp string) edgeproto.SecurityItem {
	return edgeproto.SecurityItem{Key: user + " SHA256:" + fp, Summary: user + ": ssh-ed25519 SHA256:" + fp, Evidence: []string{"/home/" + user + "/.ssh/authorized_keys:1"}}
}

func keys(state string, items ...edgeproto.SecurityItem) edgeproto.SecurityCheck {
	if items == nil {
		items = []edgeproto.SecurityItem{}
	}
	return edgeproto.SecurityCheck{ID: hostrules.SSHAuthorizedKeys, State: state, Source: "authorized_keys", Items: items}
}

// The first complete inventory is the baseline: nothing is reported for what was already there.
// A key added later is a high finding with an incident (worded without the raw evidence, which
// stays on the page); accepting it settles both, and it is
// not reported again.
func TestKeysBaselineThenChange(t *testing.T) {
	e := setup(t)
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("deploy", "bbb")))
	if got := e.findings(t, "all"); len(got) != 0 {
		t.Fatalf("first scan reported %+v", got)
	}

	added := key("root", "ccc")
	added.Evidence = []string{"/root/.ssh/authorized_keys:3", "options: from"}
	runID := e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("deploy", "bbb"), added))
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("deploy", "bbb"), added))
	open := e.findings(t, "open")
	if len(open) != 1 || open[0].ItemKey != added.Key || open[0].Change != hostrules.ChangeNew || open[0].Level != hostrules.High || open[0].Category != hostrules.Security {
		t.Fatalf("open = %+v", open)
	}
	inc := e.incident(t, open[0].IncidentID)
	if inc.Severity != "P3" || inc.Status != incidents.StatusFiring || inc.Labels["source"] != "host_security" ||
		inc.Labels["host_security_rule"] != hostrules.SSHAuthorizedKeys || !strings.Contains(inc.Description, added.Key) || strings.Contains(inc.Description, "options: from") ||
		!strings.Contains(inc.Description, "修复建议") {
		t.Fatalf("incident = %+v", inc)
	}
	// The run that saw it first counts it.
	var r runDetails
	e.get(t, fmt.Sprintf("/api/v1/host-security/runs/%d", runID), &r)
	if r.Status != "done" || r.NewCount != 1 || len(r.Devices) != 1 || r.Devices[0].NewCount != 1 {
		t.Fatalf("run = %+v", r)
	}

	if code := e.accept(t, open[0].ID); code != http.StatusOK {
		t.Fatalf("accept: %d", code)
	}
	if code := e.accept(t, open[0].ID); code != http.StatusConflict {
		t.Fatalf("second accept: %d, want 409", code)
	}
	if inc := e.incident(t, open[0].IncidentID); inc.Status != incidents.StatusResolved {
		t.Fatalf("incident after accept: %s", inc.Status)
	}
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("deploy", "bbb"), added))
	if got := e.findings(t, "open"); len(got) != 0 {
		t.Fatalf("accepted key reported again: %+v", got)
	}
	var detail findingDetails
	e.get(t, fmt.Sprintf("/api/v1/host-security/findings/%d", open[0].ID), &detail)
	if detail.Status != "accepted" || detail.ClosedBy != "ops" || detail.Baseline == nil || detail.Baseline.Source != "accepted" {
		t.Fatalf("detail = %+v", detail)
	}

	// Reopening takes it out of the baseline: the next scan reports it again.
	if code := e.act(t, e.m.reopenFinding, open[0].ID, `{}`); code != http.StatusOK {
		t.Fatalf("reopen: %d", code)
	}
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("deploy", "bbb"), added))
	if got := e.findings(t, "open"); len(got) != 1 {
		t.Fatalf("after reopen: %+v", got)
	}
}

// Accepting pins a finding to its fingerprint; ignoring does not.
func TestAcceptPinsIgnoreDoesNot(t *testing.T) {
	e := setup(t)
	e.scan(t, keys(edgeproto.SecurityOK))
	withOptions := func(fp string) edgeproto.SecurityItem {
		k := key("root", "aaa")
		k.Fingerprint = fp
		return k
	}
	e.scan(t, keys(edgeproto.SecurityOK, withOptions("opts-1")))
	first := e.findings(t, "open")[0]
	e.accept(t, first.ID)
	e.scan(t, keys(edgeproto.SecurityOK, withOptions("opts-2")))
	open := e.findings(t, "open")
	if len(open) != 1 || open[0].Change != hostrules.ChangeChanged {
		t.Fatalf("a changed accepted item is not reported: %+v", open)
	}
	if code := e.ignore(t, open[0].ID); code != http.StatusOK {
		t.Fatalf("ignore: %d", code)
	}
	e.scan(t, keys(edgeproto.SecurityOK, withOptions("opts-3")))
	if got := e.findings(t, "open"); len(got) != 0 {
		t.Fatalf("an ignored item came back: %+v", got)
	}
}

// A scan that could not read everything neither builds the baseline nor clears what it did not see.
func TestPartialScansKeepState(t *testing.T) {
	e := setup(t)
	e.scan(t, keys(edgeproto.SecurityDegraded, key("root", "aaa")))
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("deploy", "bbb")))
	if got := e.findings(t, "all"); len(got) != 0 {
		t.Fatalf("keys of an incomplete first look were reported: %+v", got)
	}
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("deploy", "bbb"), key("root", "new")))
	if got := e.findings(t, "open"); len(got) != 1 {
		t.Fatalf("open = %+v", got)
	}
	e.scan(t, keys(edgeproto.SecurityDegraded, key("root", "aaa")))
	e.scan(t, edgeproto.SecurityCheck{ID: hostrules.SSHAuthorizedKeys, State: edgeproto.SecurityFailed, Detail: "permission_denied: /etc/passwd"})
	e.scan(t, edgeproto.SecurityCheck{ID: hostrules.SSHAuthorizedKeys, State: edgeproto.SecurityOK}) // no item list
	got := e.findings(t, "open")
	if len(got) != 1 {
		t.Fatalf("a partial look cleared a finding: %+v", got)
	}
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("deploy", "bbb")))
	if open := e.findings(t, "open"); len(open) != 0 {
		t.Fatalf("still open: %+v", open)
	}
	if fixed := e.findings(t, "fixed"); len(fixed) != 1 {
		t.Fatalf("fixed = %+v", fixed)
	}
	if inc := e.incident(t, got[0].IncidentID); inc.Status != incidents.StatusResolved {
		t.Fatalf("incident: %s", inc.Status)
	}
}

func login(addr string, attrs map[string]string) edgeproto.SecurityItem {
	return edgeproto.SecurityItem{Key: addr, Summary: addr, Attrs: attrs, Evidence: []string{"sshd: Failed password for root from " + addr}}
}

func brute(items ...edgeproto.SecurityItem) edgeproto.SecurityCheck {
	return edgeproto.SecurityCheck{ID: hostrules.SSHBruteForce, State: edgeproto.SecurityOK, Source: "/var/log/secure", Items: items}
}

// Login rules are judged by their counts: a few failures are no finding, more raise the level, a
// login after a run of failures is critical. Two findings in one incident keep their own evidence.
func TestLoginRulesAreGraded(t *testing.T) {
	e := setup(t)
	e.scan(t, brute(login("198.51.100.1", map[string]string{"failed": "12"})))
	if got := e.findings(t, "all"); len(got) != 0 {
		t.Fatalf("12 failures reported: %+v", got)
	}
	e.scan(t, brute(login("198.51.100.1", map[string]string{"failed": "40"}), login("198.51.100.2", map[string]string{"failed": "30"})))
	if open := e.findings(t, "open"); len(open) != 2 || open[0].IncidentID != nil || open[1].IncidentID != nil {
		t.Fatalf("medium findings: %+v", open)
	}
	e.scan(t, brute(login("198.51.100.1", map[string]string{"failed": "150"}), login("198.51.100.2", map[string]string{"failed": "120"})))
	open := e.findings(t, "open")
	if len(open) != 2 || open[0].Level != hostrules.High || open[1].Level != hostrules.High || open[0].IncidentID == nil || open[1].IncidentID == nil ||
		*open[0].IncidentID != *open[1].IncidentID {
		t.Fatalf("open = %+v", open)
	}
	inc := e.incident(t, open[0].IncidentID)
	if !strings.Contains(inc.Description, "198.51.100.1") || !strings.Contains(inc.Description, "198.51.100.2") {
		t.Fatalf("description lost a finding's evidence:\n%s", inc.Description)
	}
	e.scan(t, brute(login("198.51.100.1", map[string]string{"failed": "25"}), login("198.51.100.2", map[string]string{"failed": "120"})))
	if open := e.findings(t, "open"); open[0].Level != hostrules.High {
		t.Fatalf("level fell: %+v", open[0])
	}

	after := edgeproto.SecurityCheck{ID: hostrules.SSHLoginAfterFailures, State: edgeproto.SecurityOK, Source: "/var/log/secure",
		Items: []edgeproto.SecurityItem{login("203.0.113.7", map[string]string{"failed": "60", "failed_before": "55", "accepted": "1"})}}
	e.scan(t, brute(login("198.51.100.1", map[string]string{"failed": "150"})), after)
	var critical *finding
	for _, f := range e.findings(t, "open") {
		if f.RuleID == hostrules.SSHLoginAfterFailures {
			critical = &f
		}
	}
	if critical == nil || critical.Level != hostrules.Critical {
		t.Fatalf("login after failures: %+v", critical)
	}
	if inc := e.incident(t, critical.IncidentID); inc.Severity != "P2" {
		t.Fatalf("severity %s", inc.Severity)
	}
}

// A rule turned off is not asked for and not stored; an Edge that does not know a rule says so,
// and the run records it as skipped.
func TestRulesOnOffAndSkipped(t *testing.T) {
	e := setup(t)
	off := false
	useSiteChecks(t, hostrules.Check{ID: hostrules.SSHBruteForce, Enabled: &off})
	runID := e.scan(t,
		brute(login("198.51.100.1", map[string]string{"failed": "500"})),
		edgeproto.SecurityCheck{ID: hostrules.SSHRootLogin, State: edgeproto.SecurityUnsupported, Items: []edgeproto.SecurityItem{}},
		edgeproto.SecurityCheck{ID: hostrules.SSHPasswordAuth, State: edgeproto.SecurityNotApplicable, Detail: "no_sshd", Items: []edgeproto.SecurityItem{}})
	asked := e.edge.asked[len(e.edge.asked)-1]
	if slices.Contains(asked.Checks, hostrules.SSHBruteForce) || slices.Contains(asked.Checks, hostrules.InodesLow) || !slices.Contains(asked.Checks, hostrules.SSHRootLogin) {
		t.Fatalf("asked for %v", asked.Checks)
	}
	var planned []string
	if err := testPool.QueryRow(t.Context(), "SELECT rule_ids FROM host_security_runs WHERE id = $1", runID).Scan(&planned); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(planned, hostrules.SSHBruteForce) {
		t.Fatalf("disabled check in the plan: %v", planned)
	}
	// An answer in flight may still contain a rule that has just been turned off.
	raw := edgeproto.SecurityScanResult{Checks: []edgeproto.SecurityCheck{
		brute(login("198.51.100.1", map[string]string{"failed": "500"})),
	}}
	if err := pgx.BeginFunc(t.Context(), testPool, func(tx pgx.Tx) error {
		return e.m.ingest(t.Context(), tx, runID, e.edge.device, raw, map[string]string{})
	}); err != nil {
		t.Fatal(err)
	}
	var recorded int
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM host_security_checks WHERE rule_id = $1",
		hostrules.SSHBruteForce).Scan(&recorded); err != nil || recorded != 0 {
		t.Fatalf("disabled check coverage count = %d, error = %v", recorded, err)
	}
	if got := e.findings(t, "all"); len(got) != 0 {
		t.Fatalf("a disabled rule was stored: %+v", got)
	}
	var r runDetails
	e.get(t, fmt.Sprintf("/api/v1/host-security/runs/%d", runID), &r)
	skipped := map[string]string{}
	for _, s := range r.Devices[0].Skipped {
		skipped[s.RuleID] = s.Reason
	}
	if skipped[hostrules.SSHRootLogin] != "unsupported" || !strings.HasPrefix(skipped[hostrules.SSHPasswordAuth], "not_applicable") {
		t.Fatalf("skipped = %v", skipped)
	}
	var rules struct {
		Items []struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		} `json:"items"`
	}
	e.get(t, "/api/v1/host-security/rules", &rules)
	for _, r := range rules.Items {
		if r.ID == hostrules.SSHBruteForce && r.Enabled {
			t.Fatal("rule list says the disabled rule is on")
		}
	}
}

// An unavailable security.scan method, an offline device or a failed call is reported without
// touching what is known.
func TestUnreachableEdgeKeepsFindings(t *testing.T) {
	e := setup(t)
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa")))
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("root", "bbb")))
	for _, tc := range []struct {
		err    error
		status string
	}{
		{fmt.Errorf("%w: feature security", devices.ErrEdgeOutdated), "edge_outdated"},
		{devices.ErrNotConnected, "offline"},
		{fmt.Errorf("tunnel closed"), "failed"},
	} {
		e.edge.err = tc.err
		runID := e.scan(t)
		var cov struct {
			Status string `json:"status"`
		}
		e.get(t, fmt.Sprintf("/api/v1/host-security/devices/%d", e.edge.device.ID), &cov)
		if cov.Status != tc.status {
			t.Fatalf("%v: coverage %+v", tc.err, cov)
		}
		var r runDetails
		e.get(t, fmt.Sprintf("/api/v1/host-security/runs/%d", runID), &r)
		if r.Status != "done" || r.FailedDevices != 1 || r.Devices[0].Status != tc.status {
			t.Fatalf("%v: run %+v", tc.err, r)
		}
		if got := e.findings(t, "open"); len(got) != 1 {
			t.Fatalf("%v: open findings %+v", tc.err, got)
		}
	}
}

// A finding back after its incident recovered opens a new incident; while that one runs, later
// findings of the rule join it.
func TestRecurrenceOpensANewIncident(t *testing.T) {
	e := setup(t)
	sshd := func(on bool) edgeproto.SecurityCheck {
		c := edgeproto.SecurityCheck{ID: hostrules.SSHEmptyPasswords, State: edgeproto.SecurityOK, Items: []edgeproto.SecurityItem{}}
		if on {
			c.Items = append(c.Items, edgeproto.SecurityItem{Key: "permit_empty_passwords", Summary: "PermitEmptyPasswords yes"})
		}
		return c
	}
	e.scan(t, sshd(true))
	first := e.findings(t, "open")[0]
	e.scan(t, sshd(false))
	if inc := e.incident(t, first.IncidentID); inc.Status != incidents.StatusResolved {
		t.Fatalf("first incident: %s", inc.Status)
	}
	e.scan(t, sshd(true))
	again := e.findings(t, "open")[0]
	if again.IncidentID == nil || *again.IncidentID == *first.IncidentID {
		t.Fatalf("recurrence joined the recovered incident: %+v", again)
	}
	if inc := e.incident(t, again.IncidentID); inc.Status != incidents.StatusFiring {
		t.Fatalf("second incident: %s", inc.Status)
	}
}

// A process the kernel killed for memory is something that happened: its incident ends once it has
// not happened again for a while, though the finding stays open while the logs still show it. When
// it happens again, that is a new incident.
func TestOccurrenceIncidentEndsWhenQuiet(t *testing.T) {
	e := setup(t)
	oom := func(ago time.Duration) edgeproto.SecurityCheck {
		return edgeproto.SecurityCheck{ID: hostrules.OOMKill, State: edgeproto.SecurityOK, Source: "journalctl", Items: []edgeproto.SecurityItem{{
			Key: "tail", Summary: "tail: 1", Evidence: []string{"kernel: Out of memory: Killed process 11420 (tail)"},
			Attrs: map[string]string{"count": "1", "latest": time.Now().UTC().Add(-ago).Format(time.RFC3339)},
		}}}
	}
	e.scanRules(t, []string{hostrules.OOMKill}, oom(2*time.Minute))
	first := e.findings(t, "open")[0]
	if inc := e.incident(t, first.IncidentID); inc.Status != incidents.StatusFiring {
		t.Fatalf("fresh kill: incident %s", inc.Status)
	}
	e.scanRules(t, []string{hostrules.OOMKill}, oom(occurrenceQuiet+5*time.Minute))
	open := e.findings(t, "open")
	if len(open) != 1 {
		t.Fatalf("the finding should stay open while the logs show it: %+v", open)
	}
	if inc := e.incident(t, first.IncidentID); inc.Status != incidents.StatusResolved {
		t.Fatalf("quiet kill: incident %s", inc.Status)
	}
	e.scanRules(t, []string{hostrules.OOMKill}, oom(occurrenceQuiet+10*time.Minute))
	if inc := e.incident(t, first.IncidentID); inc.Status != incidents.StatusResolved {
		t.Fatalf("still quiet: incident %s", inc.Status)
	}
	// Time passes: the incident ended an hour ago, and the kernel kills it again a minute ago.
	if _, err := testPool.Exec(context.Background(), `UPDATE incidents SET resolved_at = now() - interval '1 hour' WHERE id = $1`, *first.IncidentID); err != nil {
		t.Fatal(err)
	}
	e.scanRules(t, []string{hostrules.OOMKill}, oom(time.Minute))
	again := e.findings(t, "open")[0]
	if again.IncidentID == nil || *again.IncidentID == *first.IncidentID {
		t.Fatalf("a new kill joined the ended incident: %+v", again)
	}
	if inc := e.incident(t, again.IncidentID); inc.Status != incidents.StatusFiring {
		t.Fatalf("new kill: incident %s", inc.Status)
	}
}

// The scheduled task runs when it is due, once, and moves its next run on.
func TestTickRunsDueTasks(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `UPDATE host_security_tasks SET next_run_at = now() - interval '1 minute', enabled = true`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := e.m.tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var runs, queued int
	var next time.Time
	if err := testPool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'queued') FROM host_security_runs WHERE trigger = 'schedule'`).Scan(&runs, &queued); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `SELECT next_run_at FROM host_security_tasks ORDER BY id LIMIT 1`).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if runs != 1 || queued != 1 || time.Until(next) < 25*time.Minute {
		t.Fatalf("runs %d queued %d next %s", runs, queued, next)
	}
}

// An answer taken before the one already stored (two overlapping scans, the older one late) does
// not replace it: the newer look's findings stand.
func TestLateOlderAnswerIsIgnored(t *testing.T) {
	e := setup(t)
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa")))
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("root", "bbb")))
	e.edge.at = time.Now().UTC().Add(-10 * time.Minute)
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa")))
	if got := e.findings(t, "open"); len(got) != 1 {
		t.Fatalf("a late older answer cleared a finding: %+v", got)
	}
}

// A rule asked for but missing from the answer is a failed look, not a clean one.
func TestMissingAnswerIsAFailure(t *testing.T) {
	e := setup(t)
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa")))
	e.scan(t, keys(edgeproto.SecurityOK, key("root", "aaa"), key("root", "bbb")))
	runID := e.scan(t, brute()) // authorized keys left out
	if got := e.findings(t, "open"); len(got) != 1 {
		t.Fatalf("open = %+v", got)
	}
	var r runDetails
	e.get(t, fmt.Sprintf("/api/v1/host-security/runs/%d", runID), &r)
	reasons := map[string]string{}
	for _, s := range r.Devices[0].Skipped {
		reasons[s.RuleID] = s.Reason
	}
	if !strings.Contains(reasons[hostrules.SSHAuthorizedKeys], "no_answer") {
		t.Fatalf("skipped = %v", reasons)
	}
}

// An inventory item whose fingerprint the Edge could not read this time ("?") is unknown, not changed.
func TestUnknownFingerprintIsNoChange(t *testing.T) {
	e := setup(t)
	k := key("root", "aaa")
	k.Fingerprint = "opts-1"
	e.scan(t, keys(edgeproto.SecurityOK, k))
	k.Fingerprint = "?"
	e.scan(t, keys(edgeproto.SecurityOK, k))
	if got := e.findings(t, "all"); len(got) != 0 {
		t.Fatalf("an unknown fingerprint was reported as a change: %+v", got)
	}
}

func useSiteChecks(t *testing.T, check hostrules.Check) {
	t.Helper()
	c, err := hostrules.Build([]catalog.Item[hostrules.Check]{{File: "host-checks/test.yaml", Index: -1, Value: check}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	previous := hostrules.Use(c)
	t.Cleanup(func() { hostrules.Use(previous) })
}

func TestScanCheckParams(t *testing.T) {
	e := setup(t)
	zombie := hostrules.ZombieProcesses
	const want = 20.0
	useSiteChecks(t, hostrules.Check{ID: zombie, Params: map[string]hostrules.Param{"per_parent_min": {Value: want}}})
	runID := e.scanRules(t, []string{zombie, hostrules.SSHEmptyPasswords},
		edgeproto.SecurityCheck{ID: zombie, State: edgeproto.SecurityOK, Items: []edgeproto.SecurityItem{}},
		edgeproto.SecurityCheck{ID: hostrules.SSHEmptyPasswords, State: edgeproto.SecurityOK, Items: []edgeproto.SecurityItem{}})
	if len(e.edge.asked) != 1 {
		t.Fatalf("scan requests: %+v", e.edge.asked)
	}
	asked := e.edge.asked[0]
	params := asked.CheckParams[zombie]
	if len(asked.Checks) != 2 || !slices.Contains(asked.Checks, zombie) || !slices.Contains(asked.Checks, hostrules.SSHEmptyPasswords) ||
		len(asked.CheckParams) != 1 || len(params) != 2 || params["per_parent_min"] != want || params["total_min"] != 50 {
		t.Fatalf("scoped request: %+v, want the zombie thresholds %g and 50", asked, want)
	}

	var run runDetails
	e.get(t, fmt.Sprintf("/api/v1/host-security/runs/%d", runID), &run)
	if len(run.Devices) != 1 || run.Devices[0].Status != "ok" || run.Devices[0].Detail != "" {
		t.Fatalf("run devices: %+v", run.Devices)
	}
	var coverage struct {
		deviceScan
		Rules []ruleStatus `json:"rules"`
	}
	e.get(t, fmt.Sprintf("/api/v1/host-security/devices/%d", e.edge.device.ID), &coverage)
	if coverage.Status != "ok" || coverage.Detail != "" {
		t.Fatalf("device coverage: %+v", coverage.deviceScan)
	}
	i := slices.IndexFunc(coverage.Rules, func(r ruleStatus) bool { return r.ID == zombie })
	if i < 0 || coverage.Rules[i].State != edgeproto.SecurityOK || coverage.Rules[i].Detail != "" {
		t.Fatal("tuned check should be ok with an empty detail")
	}
	i = slices.IndexFunc(coverage.Rules, func(r ruleStatus) bool { return r.ID == hostrules.SSHEmptyPasswords })
	if i < 0 || coverage.Rules[i].State != edgeproto.SecurityOK || coverage.Rules[i].Detail != "" {
		t.Fatal("unmodified check should be ok with an empty detail")
	}
}

func TestRulesShowCatalogSourceAndDefaultsBelowUI(t *testing.T) {
	d, _ := catalog.Lookup("host-checks")
	if d.WriteRole != "admin" {
		t.Fatalf("host-checks write role: %q", d.WriteRole)
	}
	e := setup(t)
	root := t.TempDir()
	dir := filepath.Join(root, "host-checks")
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0o750); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	write("site.yaml", "id: log_dir_large\nenabled: false\nlevel: low\nparams: {file_gib_min: 3}\n")
	previous := hostrules.Use(nil)
	t.Cleanup(func() { hostrules.Use(previous) })
	reload := func() {
		t.Helper()
		if _, err := catalog.Reload(root, "host-checks"); err != nil {
			t.Fatal(err)
		}
	}
	reload()

	read := func() map[string]ruleEntry {
		t.Helper()
		var rules struct {
			Items []ruleEntry `json:"items"`
		}
		e.get(t, "/api/v1/host-security/rules", &rules)
		items := make(map[string]ruleEntry, len(rules.Items))
		for _, r := range rules.Items {
			items[r.ID] = r
		}
		return items
	}
	site := read()[hostrules.LogDirLarge]
	if site.Enabled || site.DefaultEnabled || site.CatalogSource != "file" || site.Version != 0 || site.UIValue != nil ||
		!slices.Equal(site.CatalogLayers, []string{"builtin", "file"}) || site.DefaultLevel != "low" ||
		site.DefaultLevels != nil || !site.LevelEditable {
		t.Fatalf("site entry: %+v", site)
	}

	write("ui/"+catalog.FileName(hostrules.LogDirLarge)+".yaml", "id: log_dir_large\nenabled: true\nlevel: high\nparams: {file_gib_min: 4}\n")
	write("ui/"+catalog.FileName(hostrules.LocalCertExpiring)+".yaml", "id: local_cert_expiring\nlevels: {steps: [{max: 3, level: high}]}\n")
	if _, err := catalogedit.New(testPool, root, e.m.log).Scan(t.Context(), "host-checks"); err != nil {
		t.Fatal(err)
	}
	reload()
	items := read()
	ui := items[hostrules.LogDirLarge]
	raw, err := json.Marshal(ui.UIValue)
	if !ui.Enabled || ui.DefaultEnabled || ui.CatalogSource != "ui" || ui.Version != 2 ||
		!slices.Equal(ui.CatalogLayers, []string{"builtin", "file", "ui"}) ||
		ui.Level != "high" || ui.DefaultLevel != "low" || ui.DefaultLevels != nil || !ui.LevelEditable ||
		err != nil || string(raw) != `{"enabled":true,"id":"log_dir_large","level":"high","params":{"file_gib_min":4}}` {
		t.Fatalf("UI entry: %+v, raw=%s, error=%v", ui, raw, err)
	}
	index := slices.IndexFunc(ui.Params, func(p ruleParamEntry) bool { return p.Name == "file_gib_min" })
	if index < 0 {
		t.Fatal("file_gib_min is missing")
	}
	param := ui.Params[index]
	if param.Value != 4 || param.Default != 3 || param.Range == nil || *param.Range != [2]float64{0.001, 10240} || param.Attr != "" {
		t.Fatalf("file_gib_min: %+v", param)
	}
	ladder := items[hostrules.LocalCertExpiring]
	raw, err = json.Marshal(ladder.UIValue)
	if err != nil || string(raw) != `{"id":"local_cert_expiring","levels":{"steps":[{"level":"high","max":3}]}}` ||
		ladder.LevelEditable || !slices.Equal(ladder.CatalogLayers, []string{"builtin", "ui"}) ||
		ladder.Levels == nil || *ladder.Levels.Steps[0].Max != 3 ||
		ladder.DefaultLevels == nil || *ladder.DefaultLevels.Steps[0].Max != 7 ||
		len(ladder.Params) != 1 || ladder.Params[0].Attr != "days" {
		t.Fatalf("ladder entry: %+v, raw=%s, error=%v", ladder, raw, err)
	}
	if items[hostrules.SSHRootLogin].LevelEditable || items[hostrules.InodesLow].LevelEditable {
		t.Fatal("code-judged and alert-covered checks must not offer manual levels")
	}
	if builtin := items[hostrules.SSHEmptyPasswords]; builtin.CatalogSource != "builtin" || builtin.Version != 0 ||
		builtin.Params == nil || len(builtin.Params) != 0 || builtin.UIValue != nil ||
		!slices.Equal(builtin.CatalogLayers, []string{"builtin"}) {
		t.Fatalf("built-in entry: %+v", builtin)
	}

	e.scanRules(t, []string{hostrules.LogDirLarge},
		edgeproto.SecurityCheck{ID: hostrules.LogDirLarge, State: edgeproto.SecurityOK, Items: []edgeproto.SecurityItem{}})
	if len(e.edge.asked) != 1 || !slices.Equal(e.edge.asked[0].Checks, []string{hostrules.LogDirLarge}) ||
		e.edge.asked[0].CheckParams[hostrules.LogDirLarge]["file_gib_min"] != 4 {
		t.Fatalf("scan with enabled UI override: %+v", e.edge.asked)
	}
}
