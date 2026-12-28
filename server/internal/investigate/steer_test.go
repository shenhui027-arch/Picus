package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/redact"
)

// A live clue reaches the next turn without the operator's identity. The
// signed record stays on site and no new clues are accepted after completion.
func TestClueReachesARunningInvestigation(t *testing.T) {
	started, proceed := make(chan struct{}), make(chan struct{})
	var second llm.Request
	model := llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		switch call {
		case 0:
			close(started)
			<-proceed
			return call0()
		default:
			second = req
			return submit(conclusionInconclusive, "")
		}
	})
	setup(t, model)
	incidentID := fire(t, "critical")
	<-started
	r := latest(t, incidentID).Report
	status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", r.ID), map[string]string{"content": "先看 ledger 的连接池"})
	close(proceed)
	if status != http.StatusAccepted {
		t.Fatalf("steer: %d %s", status, body)
	}
	if status, _ := api(t, "viewer", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", r.ID), map[string]string{"content": "x"}); status != http.StatusForbidden {
		t.Fatalf("a viewer steered: %d", status)
	}
	done := settled(t, incidentID)
	if len(done.SteerNotes) != 1 || done.SteerNotes[0].Who != "operator 显示名" {
		t.Fatalf("missing on-site authorship: %+v", done.SteerNotes)
	}
	last := second.Messages[len(second.Messages)-1]
	if last.Role != llm.RoleUser || !strings.Contains(last.Text, "先看 ledger 的连接池") || strings.Contains(last.Text, "operator") {
		t.Fatalf("the clue did not reach the model: %+v", last)
	}
	if status, _ := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", r.ID), map[string]string{"content": "晚了"}); status != http.StatusConflict {
		t.Fatalf("steered a finished investigation: %d", status)
	}
}

func call0() llmtest.Step { return call("query_promql", nil) }

// An investigation queued again after the model failed keeps what the attempt left: its run, filed as
// an earlier attempt, and the clues people added to it (those its run took and one that came too
// late for it), with those added while it waited; the next attempt starts with all of them.
func TestCluesAndRunOutliveARetry(t *testing.T) {
	started, proceed := make(chan struct{}), make(chan struct{})
	failing, fail := make(chan struct{}), make(chan struct{})
	var live string
	model := llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		switch call {
		case 0:
			close(started)
			<-proceed
			return call0()
		case 1:
			live = allText(req)
			close(failing)
			<-fail
		}
		return throttled()
	})
	setup(t, model)
	testModule.SetModelRetries(1, time.Hour)
	incidentID := fire(t, "critical")
	<-started
	r := latest(t, incidentID).Report
	steer := func(content string) int {
		status, _ := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", r.ID), map[string]string{"content": content})
		return status
	}
	if status := steer("先看 ledger 的连接池 password=live-marker"); status != http.StatusAccepted {
		t.Fatalf("steer while running: %d", status)
	}
	// A second person in the same turn: the run takes both at once, as one step.
	if status, body := api(t, "admin", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", r.ID), map[string]string{"content": "也看看 ledger 的慢查询"}); status != http.StatusAccepted {
		t.Fatalf("second steer while running: %d %s", status, body)
	}
	close(proceed)
	// The run took the first clue before asking the model again; this one comes while the model is
	// asked for the last time, so the run never takes it.
	<-failing
	if status := steer("迟到的线索：看一下 DNS"); status != http.StatusAccepted {
		t.Fatalf("steer while the model is asked: %d", status)
	}
	close(fail)
	var queued Report
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if got := latest(t, incidentID).Report; got != nil && got.Status == StatusQueued && got.ReasonCode == reasonRetryScheduled {
			queued = *got
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not queued again: %+v", latest(t, incidentID).Report)
		}
	}
	if queued.RunID != nil || len(queued.EarlierRuns) != 1 || len(queued.SteerNotes) != 3 {
		t.Fatalf("the attempt was not kept: run %v, earlier %v, notes %+v", queued.RunID, queued.EarlierRuns, queued.SteerNotes)
	}
	// Taken by the run in one step: each clue as it came, under its own author, at the time it came.
	one, two := queued.SteerNotes[0], queued.SteerNotes[1]
	if strings.Contains(live, "live-marker") || strings.Contains(live, one.Who+"：") || strings.Contains(live, two.Who+"：") ||
		!strings.Contains(live, "ledger 的连接池 password="+redact.Placeholder) {
		t.Fatal("the live run did not receive the masked clue")
	}
	if one.Text != "先看 ledger 的连接池 password="+redact.Placeholder || one.Who == "" || one.At.IsZero() ||
		two.Text != "也看看 ledger 的慢查询" || two.Who == "" || two.Who == one.Who || two.At.Before(one.At) {
		t.Fatalf("clues taken by the run: %+v %+v", one, two)
	}
	// The opening skill route is also recorded as a steer step, under the system name.
	var userSteerSteps int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_steps WHERE run_id = $1 AND kind = $2 AND name <> $3`,
		queued.EarlierRuns[0], agent.StepSteer, agent.SteerSystemName).Scan(&userSteerSteps); err != nil || userSteerSteps != 1 {
		t.Fatalf("the run took the two clues in %d user steps: %v", userSteerSteps, err)
	}
	// Too late for the run: kept as it came, the author apart, a "：" in the words left alone.
	if late := queued.SteerNotes[2]; late.Text != "迟到的线索：看一下 DNS" || late.Who != one.Who || late.At.Before(two.At) {
		t.Fatalf("clue too late for the run: %+v", late)
	}
	// Waiting to be tried again: a clue is kept for the next attempt.
	if status := steer("payment 也看看 token=waiting-marker"); status != http.StatusAccepted {
		t.Fatalf("steer while queued again: %d", status)
	}

	var first llm.Request
	testModels.set(llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		if call == 0 {
			first = req
		}
		return submit(conclusionInconclusive, "")
	}))
	ctx := context.Background()
	var stored string
	if err := testPool.QueryRow(ctx, `SELECT steer_notes::text FROM investigation_reports WHERE id = $1`, r.ID).Scan(&stored); err != nil ||
		strings.Contains(stored, "live-marker") || strings.Contains(stored, "waiting-marker") || strings.Count(stored, redact.Placeholder) != 2 {
		t.Fatalf("running and queued clues were not masked before storage: %v", err)
	}
	// A report created by an older release can already contain an unmasked note.
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET retry_at = now(),
		steer_notes = steer_notes || '[{"who":"operator","text":"旧现场 password=legacy-marker"}]'::jsonb WHERE id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := testModule.start(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	done := settled(t, incidentID)
	opening := first.Messages[0].Text
	if strings.Contains(opening, "-marker") || strings.Contains(opening, one.Who+"：") || strings.Contains(opening, two.Who+"：") ||
		!strings.Contains(opening, "旧现场 password="+redact.Placeholder) ||
		!strings.Contains(opening, "payment 也看看 token="+redact.Placeholder) {
		t.Fatal("the next attempt did not receive masked legacy and queued clues")
	}
	for _, want := range []string{"ledger 的连接池", "ledger 的慢查询", "看一下 DNS", "payment 也看看", "用户为这份调查补充过下面的线索",
		queued.SteerNotes[0].At.In(testModule.loc).Format(time.RFC3339) + " 先看"} {
		if !strings.Contains(opening, want) {
			t.Fatalf("the next attempt did not start with %q: %s", want, opening)
		}
	}
	if done.RunID == nil || len(done.EarlierRuns) != 1 || done.EarlierRuns[0] == *done.RunID || done.ModelRetries != 1 {
		t.Fatalf("attempts: run %v, earlier %v, retries %d", done.RunID, done.EarlierRuns, done.ModelRetries)
	}
	// The report counts the tool calls and tokens of both attempts; the earlier one called a tool.
	var lastCalls, earlierCalls int
	var tokens int64
	if err := testPool.QueryRow(ctx, `SELECT (SELECT tool_calls FROM investigation_reports WHERE id = $1),
		(SELECT tool_calls FROM agent_runs WHERE id = $2),
		(SELECT COALESCE(sum(input_tokens + output_tokens), 0) FROM agent_runs WHERE id = ANY($3))`,
		r.ID, done.EarlierRuns[0], []int64{done.EarlierRuns[0], *done.RunID}).Scan(&lastCalls, &earlierCalls, &tokens); err != nil {
		t.Fatal(err)
	}
	if earlierCalls < 1 || done.ToolCalls != lastCalls+earlierCalls || done.InputTokens+done.OutputTokens != tokens {
		t.Fatalf("tool calls %d (last attempt %d, earlier %d), tokens %d+%d (runs %d)", done.ToolCalls, lastCalls, earlierCalls, done.InputTokens, done.OutputTokens, tokens)
	}

	// After the retention period the earlier attempt goes whole.
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET finished_at = now() - interval '91 days' WHERE id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	if err := testModule.purge(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_steps WHERE run_id = $1`, done.EarlierRuns[0]).Scan(&left); err != nil || left != 0 {
		t.Fatalf("steps of the earlier attempt left: %d %v", left, err)
	}
}

// A run the server stopped under is filed as an earlier attempt at startup, as one the model failed
// is: a clue accepted while it ran, which it never took, is kept for the next attempt, which starts
// with it and the earlier ones.
func TestInterruptedAttemptIsCarried(t *testing.T) {
	setup(t, nil)
	testModule.SetModelRetries(1, time.Hour)
	ctx := context.Background()
	incidentID := fire(t, "P3") // skipped by severity
	var runID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO agent_runs (kind, status, tool_calls, input_tokens, output_tokens, started_at)
		VALUES ('investigation', 'running', 3, 1000, 200, now() - interval '1 hour') RETURNING id`).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	stepAt := time.Now().Add(-50 * time.Minute).Truncate(time.Second)
	// The interrupted run's last step was ten minutes in.
	if _, err := testPool.Exec(ctx, `INSERT INTO agent_steps (run_id, seq, kind, name, text, status, started_at)
		VALUES ($1, 1, 'model', '', '', 'ok', $2)`, runID, stepAt); err != nil {
		t.Fatal(err)
	}
	// One short of the clues a report keeps came before.
	old := make([]SteerNote, maxSteerNotes-1)
	for i := range old {
		old[i] = SteerNote{At: stepAt.Add(-time.Hour), Who: "admin", Text: fmt.Sprintf("旧线索 %02d", i)}
	}
	notes, _ := json.Marshal(old)
	var id int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, started_at, run_id, steer_notes)
		VALUES ($1, 'auto', 'investigating', now() - interval '1 hour', $2, $3) RETURNING id`, incidentID, runID, string(notes)).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// A clue added while it ran, accepted, and then the process went away before the run took it.
	if status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", id), map[string]string{"content": "先看 ledger 的连接池"}); status != http.StatusAccepted {
		t.Fatalf("steer: %d %s", status, body)
	}
	var first llm.Request
	testModels.set(llmtest.NewFunc(func(call int, req llm.Request) llmtest.Step {
		if call == 0 {
			first = req
		}
		return submit(conclusionInconclusive, "")
	}))
	if err := testModule.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	r := settled(t, incidentID)
	if r.ID != id || r.Status != StatusInconclusive || len(r.EarlierRuns) != 1 || r.EarlierRuns[0] != runID || r.RunID == nil || *r.RunID == runID {
		t.Fatalf("the interrupted run was not filed as an earlier attempt: %+v", r)
	}
	if len(r.SteerNotes) != maxSteerNotes || r.SteerNotes[0].Text != "旧线索 00" {
		t.Fatalf("not the %d clues: %+v", maxSteerNotes, r.SteerNotes)
	}
	if added := r.SteerNotes[maxSteerNotes-1]; added.Text != "先看 ledger 的连接池" || added.At.IsZero() {
		t.Fatalf("clue added while it ran: %+v", added)
	}
	opening := first.Messages[0].Text
	if !strings.Contains(opening, "先看 ledger 的连接池") || !strings.Contains(opening, "旧线索 00") || strings.Count(opening, "先看 ledger 的连接池") != 1 {
		t.Fatalf("the next attempt did not start with the clues kept: %s", opening)
	}
	// The earlier attempt's calls and tokens count in the report.
	if r.ToolCalls < 3 || r.InputTokens < 1000 || r.OutputTokens < 200 {
		t.Fatalf("earlier attempt not counted: %d calls, %d+%d tokens", r.ToolCalls, r.InputTokens, r.OutputTokens)
	}
	// The interrupted run never ended: it lasted until its last step, ten minutes in.
	if r.DurationMS < (10*time.Minute - 2*time.Second).Milliseconds() {
		t.Fatalf("interrupted attempt lasted %d ms", r.DurationMS)
	}
}

// A report waiting to be tried again keeps clues up to a number and a total length; past them a clue
// is refused with its own code, not taken silently.
func TestCluesWhileQueuedAreBounded(t *testing.T) {
	setup(t, nil)
	ctx := context.Background()
	incidentID := fire(t, "P3")
	var id int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, reason_code, retry_at)
		VALUES ($1, 'auto', 'queued', $2, now() + interval '1 hour') RETURNING id`, incidentID, reasonRetryScheduled).Scan(&id); err != nil {
		t.Fatal(err)
	}
	steer := func(content string) (int, []byte) {
		return api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/steer", id), map[string]string{"content": content})
	}
	for i := range maxSteerNotes {
		if status, body := steer(fmt.Sprintf("线索 %d", i)); status != http.StatusAccepted {
			t.Fatalf("clue %d: %d %s", i, status, body)
		}
	}
	if status, body := steer("再来一条"); status != http.StatusConflict || !strings.Contains(string(body), "investigate.steer_full") {
		t.Fatalf("clue past the number: %d %s", status, body)
	}
	// Few clues, but long: the total length bounds them too.
	long, _ := json.Marshal([]SteerNote{{At: time.Now(), Who: "admin", Text: strings.Repeat("长", maxSteerNoteRunes-1)}})
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET steer_notes = $2 WHERE id = $1`, id, string(long)); err != nil {
		t.Fatal(err)
	}
	if status, body := steer("两字"); status != http.StatusConflict || !strings.Contains(string(body), "investigate.steer_full") {
		t.Fatalf("clue past the length: %d %s", status, body)
	}
	if status, _ := steer("一"); status != http.StatusAccepted {
		t.Fatalf("clue within the length: %d", status)
	}
	// Not waiting any more: nothing to add to, whatever it holds.
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET status = 'failed' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if status, body := steer("晚了"); status != http.StatusConflict || !strings.Contains(string(body), "investigate.not_running") {
		t.Fatalf("clue for a finished report: %d %s", status, body)
	}
}

// The clues an attempt starts with carry their time in the server's zone; past the bounds only the
// newest are given, and the message says how many were left out.
func TestEarlierCluesKeepTheNewest(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	at := time.Date(2026, 3, 1, 2, 0, 0, 0, time.UTC)
	if got := earlierClues(nil, loc); got != "" {
		t.Fatalf("no clues: %q", got)
	}
	one := earlierClues([]SteerNote{{At: at, Who: "张三", Text: "先看 ledger"}}, loc)
	if !strings.Contains(one, "- 2026-03-01T10:00:00+08:00 先看 ledger") || strings.Contains(one, "张三") || strings.Contains(one, "省略") {
		t.Fatalf("one clue: %q", one)
	}
	var many []SteerNote
	for i := range maxSteerNotes + 3 {
		many = append(many, SteerNote{At: at, Who: "a", Text: fmt.Sprintf("线索%02d", i)})
	}
	got := earlierClues(many, loc)
	if strings.Contains(got, "线索02") || !strings.Contains(got, "线索03") || !strings.Contains(got, fmt.Sprintf("线索%02d", maxSteerNotes+2)) ||
		!strings.Contains(got, "更早的 3 条线索") {
		t.Fatalf("past the number: %q", got)
	}
	long := []SteerNote{{Who: "a", Text: "最早"}, {Who: "a", Text: strings.Repeat("长", maxSteerNoteRunes-2)}, {Who: "a", Text: "最新"}}
	if got := earlierClues(long, loc); strings.Contains(got, "最早") || !strings.Contains(got, "最新") || !strings.Contains(got, "更早的 1 条线索") {
		t.Fatalf("past the length: %.200q", got)
	}
}

type fakeActionReader struct{ items []actions.Request }

func (f fakeActionReader) ForOrigin(_ context.Context, kind string, id int64, limit int) ([]actions.Request, error) {
	var out []actions.Request
	for _, r := range f.items {
		if r.OriginKind == kind && r.OriginID != nil && *r.OriginID == id && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

// A report shows what became of the actions its investigation proposed, read when it is shown.
func TestReportShowsWhatBecameOfItsActions(t *testing.T) {
	setup(t, llmtest.NewScripted(submit(conclusionInconclusive, "")))
	incidentID := fire(t, "critical")
	r := settled(t, incidentID)
	reportID := r.ID
	testModule.SetActionReader(fakeActionReader{items: []actions.Request{
		{ID: 12, Action: "service.restart", DeviceName: "web-1", OriginKind: actions.OriginInvestigation, OriginID: &reportID,
			Status: actions.StatusFailed, ErrorCode: "device_offline", Output: "connection refused password=abc123"},
	}})
	t.Cleanup(func() { testModule.SetActionReader(nil) })
	_, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d", reportID), nil)
	got := decode[Report](t, body)
	if len(got.ActionResults) != 1 || got.ActionResults[0].ID != 12 || got.ActionResults[0].Status != actions.StatusFailed || got.ActionResults[0].ErrorCode != "device_offline" {
		t.Fatalf("action results %+v", got.ActionResults)
	}
	if got.ActionResults[0].Output != "" {
		t.Fatalf("a viewer read the output: %+v", got.ActionResults)
	}
	_, body = api(t, "operator", "GET", fmt.Sprintf("/api/v1/investigations/%d", reportID), nil)
	if got := decode[Report](t, body); len(got.ActionResults) != 1 || got.ActionResults[0].Output != "connection refused password=[REDACTED]" {
		t.Fatalf("an operator did not read the output: %+v", got.ActionResults)
	}
	if view := latest(t, incidentID).Report; view == nil || len(view.ActionResults) != 1 {
		t.Fatalf("the incident's view lacks them: %+v", view)
	}
}
