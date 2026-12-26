package alertrules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/alertmanager"
	"picus/internal/anomaly"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/catalogedit"
)

var proposalAdmin = auth.User{Username: "reviewer", Role: "admin"}

func proposalService(t *testing.T) *Service {
	t.Helper()
	keepPackageState(t)
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL not set")
	}
	if _, err := testPool.Exec(t.Context(), `TRUNCATE config_proposals`); err != nil {
		t.Fatal(err)
	}
	svc := newTestAlertService(t, "")
	svc.UseCatalog(&fakeCatalogEditor{})
	return svc
}

func testProposal(t *testing.T, svc *Service, name, expr string) ConfigProposal {
	t.Helper()
	p, err := svc.ProposeConfig(t.Context(), ProposeConfigRequest{
		Title: name, Domain: ProposalDomainAlertRule, ProposedBy: "submitter",
		Payload: json.RawMessage(fmt.Sprintf(`{"name":%q,"expr":%q}`, name, expr)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func proposalReviewRequest(ctx context.Context, id int64) *http.Request {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/config-proposals/"+fmt.Sprint(id)+"/approve", nil)
	r.SetPathValue("id", fmt.Sprint(id))
	return r
}

func testApproval(t *testing.T, ctx context.Context, svc *Service, id int64) ConfigProposal {
	t.Helper()
	rec := httptest.NewRecorder()
	svc.approveProposalHandler(rec, proposalReviewRequest(ctx, id), proposalAdmin)
	var p ConfigProposal
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &p) != nil {
		t.Fatalf("approve %d: %d %s", id, rec.Code, rec.Body.String())
	}
	return p
}

type versionedProposalEditor struct {
	fakeCatalogEditor
	afterWrite func()
}

func (f *versionedProposalEditor) ApplyEntry(ctx context.Context, dir, key string, value json.RawMessage, base int, executionID, actor, note string, dependency *catalogedit.EntryDependency) (int, error) {
	if base != len(f.applied) {
		return 0, &catalog.PublishError{Code: "catalog.conflict", Params: map[string]any{"latest": len(f.applied), "changed_fields": []string{"expr"}}}
	}
	var approved bool
	err := testPool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM audit_log WHERE action=$1 AND detail->>'execution_id'=$2 AND actor=$3)`,
		AuditConfigProposalApprove, executionID, actor).Scan(&approved)
	if err != nil || !approved {
		return 0, fmt.Errorf("approval audit missing before write: %v", err)
	}
	version, err := f.fakeCatalogEditor.ApplyEntry(ctx, dir, key, value, base, executionID, actor, note, dependency)
	if f.afterWrite != nil {
		f.afterWrite()
	}
	if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil {
		return 0, errors.New("execution lost its deadline or inherited client cancellation")
	}
	return version, err
}

func TestProposalDisconnectAndReverseApproval(t *testing.T) {
	svc := proposalService(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cat := &versionedProposalEditor{afterWrite: cancel}
	svc.UseCatalog(cat)
	first := testProposal(t, svc, "ConcurrentRule", "up == 0")
	second := testProposal(t, svc, "ConcurrentRule", "up == 1")
	got := testApproval(t, ctx, svc, second.ID)
	if ctx.Err() == nil || got.Status != ProposalStatusApplied || got.Receipt == "" || got.ExecutionID == "" {
		t.Fatalf("disconnected request: ctx=%v proposal=%+v", ctx.Err(), got)
	}
	stale := testApproval(t, t.Context(), svc, first.ID)
	if stale.Status != ProposalStatusFailed || stale.Conflict == nil || stale.Conflict.BaseVersion != 0 ||
		stale.Conflict.LatestVersion != 1 || len(stale.Conflict.ChangedFields) != 1 || len(cat.applied) != 1 {
		t.Fatalf("stale approval: proposal=%+v writes=%d", stale, len(cat.applied))
	}
	rec := httptest.NewRecorder()
	svc.approveProposalHandler(rec, proposalReviewRequest(t.Context(), second.ID), proposalAdmin)
	if rec.Code != http.StatusConflict || len(cat.applied) != 1 {
		t.Fatalf("repeated approval: status=%d writes=%d", rec.Code, len(cat.applied))
	}
	var audits int
	err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE detail->>'execution_id'=$1
		AND action IN ($2,$3)`, got.ExecutionID, AuditConfigProposalApprove, AuditConfigProposalExecute).Scan(&audits)
	if err != nil || audits != 2 {
		t.Fatalf("approval and final outcome: audits=%d err=%v", audits, err)
	}
}

func TestInterruptedProposalRecoveryNeverReplaysStartedWrites(t *testing.T) {
	svc := proposalService(t)
	ctx := t.Context()
	for _, name := range []string{"BeforeSend", "WithReceipt", "LostReply"} {
		p := testProposal(t, svc, name, "up == 0")
		rec := httptest.NewRecorder()
		intent, ok := svc.reviewProposal(rec, proposalReviewRequest(ctx, p.ID), proposalAdmin, ProposalStatusApproved)
		if !ok || intent.ExecutionID == "" {
			t.Fatalf("persist intent: %s", rec.Body.String())
		}
		if name == "BeforeSend" {
			continue
		}
		if _, err := testPool.Exec(ctx, `UPDATE config_proposals SET execution_started_at=now()-interval '5 min' WHERE id=$1`, p.ID); err != nil {
			t.Fatal(err)
		}
		if name == "WithReceipt" {
			if _, err := testPool.Exec(ctx, `INSERT INTO catalog_versions
				(category, entry_key, version, op, source, layer, actor, proposal_execution_id)
				VALUES ($1,$2,1,'create','ui','ui',$3,$4::uuid)`, Dir, name, proposalAdmin.Username, intent.ExecutionID); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_, _ = testPool.Exec(context.Background(), "DELETE FROM catalog_versions WHERE proposal_execution_id=$1::uuid", intent.ExecutionID)
			})
		}
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO config_proposals
		(domain,entry_key,title,payload,status,source,proposed_by)
		VALUES ('alert_rule','Legacy','legacy','{}','approved','mcp','legacy')`); err != nil {
		t.Fatal(err)
	}
	restarted := newTestAlertService(t, "")
	cat := &fakeCatalogEditor{}
	restarted.UseCatalog(cat)
	for range 2 {
		if err := restarted.recoverProposals(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	if len(cat.applied) != 1 || cat.applied[0].key != "BeforeSend" {
		t.Fatalf("recovery rewrote started proposal: %+v", cat.applied)
	}
	for name, want := range map[string]string{"BeforeSend": "applied", "WithReceipt": "applied", "LostReply": "uncertain", "Legacy": "uncertain"} {
		var status, receipt, problem string
		err := testPool.QueryRow(ctx, `SELECT status,receipt,apply_error FROM config_proposals WHERE entry_key=$1`, name).Scan(&status, &receipt, &problem)
		if err != nil || status != want || (status == "applied") != (receipt != "") || (status == "uncertain") != (problem != "") {
			t.Fatalf("%s status=%q receipt=%q problem=%q err=%v", name, status, receipt, problem, err)
		}
	}
}

func TestProposalEvidenceIsBoundToNormalizedPayload(t *testing.T) {
	svc := proposalService(t)
	ctx := t.Context()
	req := ProposeConfigRequest{
		Title: "proof", Domain: ProposalDomainAlertRule, ProposedBy: "submitter", Window: "6h",
		Payload:    json.RawMessage(`{"name":"EvidenceRule","expr":"up == 0","group":"client"}`),
		Validation: json.RawMessage(`{"valid":true,"message":"client only"}`),
		Backtest:   json.RawMessage(`{"valid":true,"window":"7d","summary":"client only"}`),
	}
	first, err := svc.ProposeConfig(ctx, req)
	if err != nil || len(first.PayloadSHA256) != 64 || strings.Contains(string(first.Payload), "group") ||
		strings.Contains(string(first.Validation)+string(first.Backtest), "client only") ||
		!strings.Contains(string(first.SubmitterEvidence), "client only") {
		t.Fatalf("trusted/untrusted evidence mixed: %+v err=%v", first, err)
	}
	req.Backtest = first.Backtest
	req.Payload = json.RawMessage(`{"name":"EvidenceRule","expr":"up > 2"}`)
	next, err := svc.ProposeConfig(ctx, req)
	var bt BacktestResult
	if err != nil || json.Unmarshal(next.Backtest, &bt) != nil || !bt.Valid || bt.Window != "6h" ||
		bt.GeneratedPromQL != "up > 2" || first.PayloadSHA256 == next.PayloadSHA256 {
		t.Fatalf("old backtest reused: %+v err=%v", next, err)
	}
	if _, err := testPool.Exec(ctx, "UPDATE config_proposals SET backtest=$2 WHERE id=$1", next.ID, first.Backtest); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE config_proposals SET payload=jsonb_set(payload,'{expr}','"up > 9"') WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	var legacy int64
	if err := testPool.QueryRow(ctx, `INSERT INTO config_proposals
		(domain,entry_key,title,payload,source,proposed_by)
		VALUES ('alert_rule','LegacyPending','legacy','{}','mcp','legacy') RETURNING id`).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{first.ID, next.ID, legacy} {
		p, err := svc.readProposal(ctx, id)
		if err != nil || p.PayloadSHA256 != "" || string(p.Validation) != "{}" || string(p.Backtest) != "{}" {
			t.Fatalf("stale evidence still visible: %+v err=%v", p, err)
		}
		rec := httptest.NewRecorder()
		svc.approveProposalHandler(rec, proposalReviewRequest(ctx, id), proposalAdmin)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "proposal_unverified") {
			t.Fatalf("stale evidence approved: %d %s", rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	svc.rejectProposalHandler(rec, proposalReviewRequest(ctx, legacy), proposalAdmin)
	if rec.Code != http.StatusOK || len(svc.catalog.(*fakeCatalogEditor).applied) != 0 {
		t.Fatalf("legacy rejection: %d %s", rec.Code, rec.Body.String())
	}
}

func TestProposalReviewRace(t *testing.T) {
	svc := proposalService(t)
	ctx := t.Context()
	p := testProposal(t, svc, "ReviewRace", "up == 0")
	var wg sync.WaitGroup
	start := make(chan struct{})
	codes := make(chan int, 2)
	for _, handler := range []func(http.ResponseWriter, *http.Request, auth.User){svc.approveProposalHandler, svc.rejectProposalHandler} {
		wg.Go(func() {
			<-start
			rec := httptest.NewRecorder()
			handler(rec, proposalReviewRequest(ctx, p.ID), proposalAdmin)
			codes <- rec.Code
		})
	}
	close(start)
	wg.Wait()
	got := map[int]int{}
	got[<-codes]++
	got[<-codes]++
	final, err := svc.readProposal(ctx, p.ID)
	writes := len(svc.catalog.(*fakeCatalogEditor).applied)
	if err != nil || got[http.StatusOK] != 1 || got[http.StatusConflict] != 1 ||
		!((final.Status == "applied" && writes == 1) || (final.Status == "rejected" && writes == 0)) {
		t.Fatalf("review race: codes=%v status=%s writes=%d err=%v", got, final.Status, writes, err)
	}
}

type lostSilenceReply struct {
	calls   int
	saved   alertmanager.Silence
	visible bool
}

func (f *lostSilenceReply) CreateSilenceOnce(_ context.Context, ns alertmanager.NewSilence) (string, error) {
	f.calls++
	f.saved = alertmanager.Silence{ID: "am-receipt", CreatedBy: ns.CreatedBy, Comment: ns.Comment, EndsAt: ns.EndsAt, Matchers: ns.Matchers}
	return "", context.DeadlineExceeded
}

func (f *lostSilenceReply) Silences(context.Context) ([]alertmanager.Silence, error) {
	item := f.saved
	if !f.visible {
		item.Matchers = []alertmanager.Matcher{{Name: "service", Value: "unrelated", IsEqual: true}}
	}
	return []alertmanager.Silence{item}, nil
}

func TestProposalCatalogRoutingBindsApprovedEntry(t *testing.T) {
	for _, payload := range []string{
		`{"kind":"inhibit","name":"pause","enabled":false}`,
		`{"catalog_dir":"inhibit-rules","entry":{"name":"pause","enabled":false}}`,
	} {
		p := ConfigProposal{Domain: ProposalDomainAlertPolicy, EntryKey: "pause", Payload: json.RawMessage(payload)}
		dir, key, value, err := catalogTargetForProposal(p)
		var fields map[string]any
		if err != nil || dir != "inhibit-rules" || key != "pause" || json.Unmarshal(value, &fields) != nil ||
			len(fields) != 2 || fields["name"] != key || fields["enabled"] != false {
			t.Fatalf("policy target %s/%s: %s err=%v", dir, key, value, err)
		}
	}
	for _, payload := range []string{
		`{"catalog_dir":"typo","entry":{"name":"pause"}}`,
		`{"kind":"inhibit","catalog_dir":"time-intervals","entry":{"name":"pause"}}`,
		`{"kind":"interval","entry":{"name":"other"}}`,
	} {
		if _, v := validateProposalPayload(ProposalDomainAlertPolicy, "pause", json.RawMessage(payload)); v.Valid {
			t.Errorf("accepted ambiguous policy target: %s", payload)
		}
	}
	if _, v := validateProposalPayload(ProposalDomainRedaction, "expected", json.RawMessage(`{"name":"other","pattern":"internal"}`)); v.Valid {
		t.Error("redaction target differed from the submitted entry key")
	}
}

func TestProposalSilenceUsesReplayPredicatesAndWindow(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	payload := json.RawMessage(`{"matchers":[{"name":"service","value":"api"},{"label":"env","op":"!=","value":"prod"},{"name":"zone","isEqual":false,"value":"west"}],
		"duration":"1h","ends_at":"2026-12-01T12:00:00Z","comment":" maintenance "}`)
	got, err := buildAlertmanagerSilence(payload, "reviewer", now)
	if err != nil || len(got.Matchers) != 3 || !got.Matchers[0].IsEqual || got.Matchers[1].Name != "env" ||
		got.Matchers[1].IsEqual || got.Matchers[2].IsEqual || got.Comment != "maintenance" || !got.StartsAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("silence predicates or scheduled window changed: %+v err=%v", got, err)
	}
	if _, err := buildAlertmanagerSilence(payload, "reviewer", now.Add(3*time.Hour)); err == nil {
		t.Fatal("approval must not revive an expired silence")
	}
	for _, condition := range []string{
		`{"name":"env","op":"!=","is_equal":true,"value":"prod"}`,
		`{"name":"env","is_regex":true,"value":".*"}`,
		`{"name":"env","isRegex":true,"value":".*"}`,
		`{"name":"env","isEqual":false,"is_equal":true,"value":"prod"}`,
		`{"name":"service","value":"duplicate"}`,
	} {
		raw := fmt.Sprintf(`{"matchers":[{"name":"service","value":"api"},%s],"duration":"1h","comment":"test"}`, condition)
		if _, err := buildAlertmanagerSilence(json.RawMessage(raw), "reviewer", now); err == nil {
			t.Errorf("accepted invalid predicate: %s", condition)
		}
	}
}

func TestProposalAmbiguousSilenceReconcilesWithoutAnotherPOST(t *testing.T) {
	svc := proposalService(t)
	ctx := t.Context()
	am := &lostSilenceReply{}
	svc.UseSilences(am)
	p, err := svc.ProposeConfig(ctx, ProposeConfigRequest{
		Title: "temporary", Domain: ProposalDomainSilence, ProposedBy: "submitter",
		Payload: json.RawMessage(`{"matchers":[{"name":"service","value":"api"}],"duration":"1h","comment":"test"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	applied := testApproval(t, ctx, svc, p.ID)
	if applied.Status != ProposalStatusUncertain || !strings.Contains(am.saved.Comment, applied.ExecutionID) || am.calls != 1 {
		t.Fatalf("lost reply matched unrelated silence: %+v posts=%d", applied, am.calls)
	}
	am.visible = true
	if err := svc.recoverProposals(ctx, true); err != nil {
		t.Fatal(err)
	}
	got, err := svc.readProposal(ctx, p.ID)
	if err != nil || got.Status != ProposalStatusApplied || got.Receipt != "am-receipt" || am.calls != 1 {
		t.Fatalf("reconciled silence: %+v posts=%d err=%v", got, am.calls, err)
	}
}

func TestProposalRestoredIntentDoesNotPost(t *testing.T) {
	svc := proposalService(t)
	ctx := t.Context()
	am := &lostSilenceReply{}
	svc.UseSilences(am)
	p, err := svc.ProposeConfig(ctx, ProposeConfigRequest{
		Title: "restore", Domain: ProposalDomainSilence, ProposedBy: "submitter",
		Payload: json.RawMessage(`{"matchers":[{"name":"service","value":"api"}],"duration":"1h","comment":"restore"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	// This is the exact snapshot between approval and claim. The original
	// database could have sent the silence after this backup was taken.
	rec := httptest.NewRecorder()
	intent, ok := svc.reviewProposal(rec, proposalReviewRequest(ctx, p.ID), proposalAdmin, ProposalStatusApproved)
	if !ok || intent.ExecutionID == "" || intent.ExecutionStartedAt != nil {
		t.Fatalf("snapshot: %+v %s", intent, rec.Body.String())
	}
	err = pgx.BeginFunc(ctx, testPool, func(tx pgx.Tx) error {
		n, err := QuarantineRestored(ctx, tx)
		if err == nil && n != 1 {
			return fmt.Errorf("quarantined %d proposals", n)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, startup := range []bool{true, false, true} {
		if err := svc.recoverProposals(ctx, startup); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.readProposal(ctx, p.ID)
	if err != nil || got.Status != ProposalStatusUncertain || got.ExecutionStartedAt != nil ||
		got.ExecutionID != intent.ExecutionID || got.ApplyError == "" || am.calls != 0 {
		t.Fatalf("restored approval=%+v posts=%d err=%v", got, am.calls, err)
	}
}

func TestProposalClearsLowerLayerFields(t *testing.T) {
	keepPackageState(t)
	svc := newTestAlertService(t, "")
	key, checked := validateProposalPayload(ProposalDomainAlertRule, "", json.RawMessage(
		`{"name":"ClearOverrides","expr":"up == 0","for":"0s","labels":{},"summary":"","description":""}`))
	if !checked.Valid {
		t.Fatal(checked.Issues)
	}
	bt := svc.Backtest(t.Context(), BacktestRequest{Kind: "custom", Window: "6h", Rule: checked.normalized})
	root := t.TempDir()
	writeJSONAsSiteYAML(t, root, Dir, key, checked.normalized)
	lower := "name: ClearOverrides\nexpr: up > 0\nfor: 5m\nseverity: warning\nlabels: {team: old}\nsummary: old\ndescription: old\n"
	if err := os.WriteFile(filepath.Join(root, Dir, "lower.yaml"), []byte(lower), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := buildRules(root)
	if err != nil || len(loaded.group.Rules) != 1 {
		t.Fatalf("load candidate: %+v err=%v", loaded, err)
	}
	rule := loaded.group.Rules[0]
	if !bt.Valid || bt.GeneratedPromQL != rule.Expr || rule.For != 0 || len(rule.Labels) != 1 ||
		rule.Labels["severity"] != "warning" || len(rule.Annotations) != 0 {
		t.Fatalf("backtested candidate differs from effective rule: bt=%+v rule=%+v", bt, rule)
	}
}

func TestProposalDependsOnlyOnItsAnomalyProfile(t *testing.T) {
	svc := proposalService(t)
	ctx := t.Context()
	root := t.TempDir()
	activateTestAnomalies(t, root)
	req := ProposeConfigRequest{
		Title: "profile", Domain: ProposalDomainAnomalyRule, ProposedBy: "submitter",
		Payload: json.RawMessage(`{"name":"approval_profile","title":"Approval profile","category":"latency","form":"service",
			"signal":{"expr":"histogram_quantile(0.99, sum by (service, le) (rate(http_request_duration_seconds_bucket[5m])))","by":["service"],"unit":"seconds"},"mode":"shadow"}`),
	}
	one, err := svc.ProposeConfig(ctx, req)
	if err != nil || one.dependency == nil || one.dependency.Key != "latency" {
		t.Fatalf("verification dependency=%+v err=%v", one.dependency, err)
	}
	two, err := svc.ProposeConfig(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	// A same-name site rule can contribute otherwise omitted detect fields.
	// The staged catalog must match the verified rule before publication.
	editor := catalogedit.New(testPool, root, svc.log)
	dep, err := proposalProfile(one.Payload)
	if err != nil {
		t.Fatal(err)
	}
	var lower map[string]any
	if err := json.Unmarshal(one.Payload, &lower); err != nil {
		t.Fatal(err)
	}
	lower["detect"] = map[string]any{"ratio": 4.5}
	file, err := json.Marshal(lower)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, anomaly.RulesDir), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, anomaly.RulesDir, "lower.yaml"), file, 0o600); err != nil {
		t.Fatal(err)
	}
	base := *one.BaseVersion + 1 // the single lower file discovered by planScan
	_, err = editor.Apply(ctx, anomaly.RulesDir, []catalogedit.Edit{{Key: one.EntryKey, Value: one.Payload,
		BaseVersion: &base, Dependency: dep, ProposalExecutionID: "55d49023-41a6-4dac-85ed-ed32eedcaa25"}}, "reviewer", "")
	var refused *catalog.PublishError
	if !errors.As(err, &refused) || refused.Code != "catalog.candidate_changed" {
		t.Fatalf("inherited detect override: %v", err)
	}
	update := func(category string) {
		t.Helper()
		writeJSONAsSiteYAML(t, root, anomaly.ProfilesDir, category,
			json.RawMessage(fmt.Sprintf(`{"category":%q,"detect":{"ratio":3.25}}`, category)))
		activateTestAnomalies(t, root)
	}
	update("backlog")
	if got := testApproval(t, ctx, svc, one.ID); got.Status != ProposalStatusApplied {
		t.Fatalf("unrelated profile blocked approval: %+v", got)
	}
	update("latency")
	got := testApproval(t, ctx, svc, two.ID)
	if got.Status != ProposalStatusFailed || got.ApplyError == "" || len(svc.catalog.(*fakeCatalogEditor).applied) != 1 {
		t.Fatalf("changed profile did not block stale approval: %+v", got)
	}
}

type proposalSiteEditor struct{ *catalogedit.Service }

func (e proposalSiteEditor) ApplyEntry(ctx context.Context, dir, key string, value json.RawMessage, base int, executionID, actor, note string, dep *catalogedit.EntryDependency) (int, error) {
	items, err := e.Apply(ctx, dir, []catalogedit.Edit{{Key: key, Value: value, BaseVersion: &base,
		ProposalExecutionID: executionID, Dependency: dep}}, actor, note)
	if err != nil {
		return 0, err
	}
	return items[0].Version, nil
}

func TestProposalMissingPrometheusRollsBackAsFailed(t *testing.T) {
	svc := proposalService(t)
	setTestRuleCatalog(t, nil)
	root := t.TempDir()
	svc.UseCatalog(proposalSiteEditor{catalogedit.New(testPool, root, svc.log)})
	p := testProposal(t, svc, "NoPrometheusApproval", "up == 0")
	got := testApproval(t, t.Context(), svc, p.ID)
	files, err := catalog.SiteFiles(root, Dir)
	if err != nil || len(files) != 0 || got.Status != ProposalStatusFailed || got.ApplyError == "" || got.Receipt != "" {
		t.Fatalf("publisher refused: %+v files=%v err=%v", got, files, err)
	}
	version, err := catalogedit.EntryVersion(t.Context(), testPool, Dir, p.EntryKey)
	if err != nil || version.Version != *p.BaseVersion {
		t.Fatalf("unexpected version on rollback: %+v err=%v", version, err)
	}
}
