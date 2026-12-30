package investigate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/redact"
)

// alert posts one firing (or, with ended, a recovered) alert and returns the incident it is in.
func alert(t *testing.T, rule string, startsAt time.Time, ended bool, labels ...string) int64 {
	t.Helper()
	var endsAt time.Time
	if ended {
		endsAt = startsAt.Add(time.Minute)
	}
	return alertUntil(t, rule, startsAt, endsAt, labels...)
}

// alertUntil is alert recovered at endsAt; a zero endsAt posts it firing.
func alertUntil(t *testing.T, rule string, startsAt, endsAt time.Time, labels ...string) int64 {
	t.Helper()
	l := map[string]string{"alertname": rule}
	for i := 0; i+1 < len(labels); i += 2 {
		l[labels[i]] = labels[i+1]
	}
	fingerprint := rule
	for i := 0; i+1 < len(labels); i += 2 {
		fingerprint += "/" + labels[i+1]
	}
	a := map[string]any{"status": "firing", "labels": l, "annotations": map[string]string{"summary": rule + " " + fingerprint},
		"startsAt": startsAt.Format(time.RFC3339Nano), "fingerprint": fingerprint}
	if !endsAt.IsZero() {
		a["status"], a["endsAt"] = "resolved", endsAt.Format(time.RFC3339Nano)
	}
	raw, _ := json.Marshal(map[string]any{"alerts": []any{a}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/incidents/alertmanager", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+webhookToken)
	rec := httptest.NewRecorder()
	testHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook: %d %s", rec.Code, rec.Body)
	}
	var id int64
	if err := testPool.QueryRow(context.Background(), `SELECT i.id FROM incidents i JOIN incident_alerts a ON a.incident_id = i.id
		WHERE a.fingerprint = $1 ORDER BY i.id DESC LIMIT 1`, fingerprint).Scan(&id); err != nil {
		t.Fatalf("incident of %s: %v", fingerprint, err)
	}
	return id
}

// unique gives each test its own object names: incidents of earlier tests are still open.
func unique(prefix string) string { return fmt.Sprintf("%s-%d", prefix, alertSeq.Add(1)) }

type groupView struct {
	Report *Report    `json:"report"`
	Group  *coverage  `json:"group"`
	Hist   []struct{} `json:"history"`
}

func viewOf(t *testing.T, incidentID int64) groupView {
	t.Helper()
	status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/incident/%d", incidentID), nil)
	if status != http.StatusOK {
		t.Fatalf("incident view: %d %s", status, body)
	}
	return decode[groupView](t, body)
}

// groupReportsOf lists the automatic reports of the incidents, newest first.
func groupReportsOf(t *testing.T, ids ...int64) []groupReport {
	t.Helper()
	reports, err := groupReports(context.Background(), testPool, 0, ids)
	if err != nil {
		t.Fatal(err)
	}
	return reports
}

func usedThisHour(t *testing.T) int {
	t.Helper()
	s, err := loadSettings(context.Background(), testPool)
	if err != nil {
		t.Fatal(err)
	}
	return s.UsedThisHour
}

// gapsOnly submits an inconclusive report about the object it looked at.
func gapsOnly(looked string) llmtest.Step {
	return call(submitName, map[string]any{
		"conclusion": conclusionInconclusive, "root_cause": "", "object": looked,
		"window_start": "2026-11-13T09:55:00+08:00", "window_end": "2026-11-13T10:05:00+08:00",
		"evidence": []any{}, "gaps": []string{"查了 " + looked + "，证据不足"}, "actions": []any{},
	})
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func waitForGroupNotes(t *testing.T, reportID int64) {
	t.Helper()
	waitUntil(t, "the group note jobs to finish", func() bool {
		var pending bool
		err := testPool.QueryRow(t.Context(), `SELECT EXISTS (
			SELECT 1 FROM jobs WHERE kind = $1 AND args->>'report_id' = $2)`,
			(groupNoteArgs{}).Kind(), fmt.Sprint(reportID)).Scan(&pending)
		if err != nil {
			t.Fatal(err)
		}
		return !pending
	})
}

// A fault that raises several incidents is investigated once, on the primary, with every incident
// that arrived during the wait; the others are covered by it and use none of the budget.
func TestGroupIsInvestigatedOnceAfterTheWait(t *testing.T) {
	var mu sync.Mutex
	var first string
	model := llmtest.NewFunc(func(_ int, req llm.Request) llmtest.Step {
		mu.Lock()
		if first == "" {
			first = req.Messages[0].Text
		}
		mu.Unlock()
		return gapsOnly("主机")
	})
	setup(t, model)
	testModule.SetGrouping(time.Second, time.Second)
	host := unique("node")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "HostDown", now, false, "host", host, "severity", "critical")
	b := alert(t, "DiskErrors", now.Add(10*time.Second), false, "host", host, "severity", "warning")
	c := alert(t, "HighLoad", now.Add(20*time.Second), false, "host", host, "severity", "warning")

	reports := groupReportsOf(t, a, b, c)
	if len(reports) != 1 || reports[0].IncidentID != a || reports[0].Status != StatusQueued {
		t.Fatalf("reports: %+v", reports)
	}
	if v := viewOf(t, a); v.Report == nil || v.Report.ReasonCode != reasonConverging {
		t.Fatalf("waiting report: %+v", v.Report)
	}
	report := settled(t, a)
	if report.Status != StatusInconclusive {
		t.Fatalf("report: %+v", report)
	}
	mu.Lock()
	message := first
	mu.Unlock()
	for _, id := range []int64{a, b, c} {
		if !strings.Contains(message, fmt.Sprintf("#%d ", id)) {
			t.Errorf("the investigation was not told about #%d:\n%s", id, message)
		}
	}
	if !strings.Contains(message, "故障组") || !strings.Contains(message, "同一对象") {
		t.Errorf("group context missing:\n%s", message)
	}
	if got := usedThisHour(t); got != 1 {
		t.Fatalf("budget used %d, want 1", got)
	}
	for _, id := range []int64{b, c} {
		v := viewOf(t, id)
		if v.Report != nil || v.Group == nil || v.Group.CoveredBy == nil || v.Group.CoveredBy.ReportID != report.ID || v.Group.CoveredBy.IncidentID != a {
			t.Fatalf("member %d: %+v %+v", id, v.Report, v.Group)
		}
	}
}

func TestIncidentStatusesPreferOwnThenCovered(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("node") }))
	testModule.SetGrouping(time.Hour, time.Hour)
	host := unique("node")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "HostDown", now, false, "host", host, "severity", "critical")
	b := alert(t, "DiskErrors", now.Add(time.Second), false, "host", host, "severity", "warning")
	c := alert(t, "HighLoad", now.Add(2*time.Second), false, "host", host, "severity", "warning")
	// The automatic report saw only a and b. A later manual report belongs to a alone.
	if _, err := testPool.Exec(t.Context(), `UPDATE investigation_reports SET status = 'confirmed',
		reason_params = jsonb_build_object('seen', jsonb_build_array($1::bigint, $2::bigint))
		WHERE incident_id = $1`, a, b); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(t.Context(), `INSERT INTO investigation_reports (incident_id, trigger, status)
		VALUES ($1, 'manual', 'skipped')`, a); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(t.Context(), `UPDATE fault_groups SET primary_incident_id = $2 WHERE id = $1`, groupIDOfIncident(t, a), b); err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/investigations/status?incident_ids="
	status, body := api(t, "viewer", "GET", path+fmt.Sprintf("%d,%d,%d,%d", c, a, b, b), nil)
	if status != http.StatusOK {
		t.Fatalf("statuses: %d %s", status, body)
	}
	got := decode[struct {
		Statuses map[int64]string `json:"statuses"`
	}](t, body).Statuses
	if len(got) != 2 || got[a] != StatusSkipped || got[b] != StatusConfirmed {
		t.Fatalf("want own skipped on %d, covered on %d and absent on %d, got %v", a, b, c, got)
	}
	if _, err := testPool.Exec(t.Context(), `UPDATE investigation_reports SET status = 'inconclusive', reason_code = 'no_model'
		WHERE incident_id = $1 AND trigger = 'auto'`, a); err != nil {
		t.Fatal(err)
	}
	_, body = api(t, "viewer", "GET", path+fmt.Sprintf("%d,%d,%d", a, b, c), nil)
	batch := decode[incidentStatusBatch](t, body)
	if len(batch.Reasons) != 1 || batch.Reasons[b] != "no_model" || batch.Statuses[b] != StatusInconclusive {
		t.Fatalf("reason must follow the displayed report and only covered members: %+v", batch)
	}
	if status, _ := api(t, "", "GET", path+"1", nil); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status: %d", status)
	}
	status, body = api(t, "viewer", "GET", path, nil)
	if status != http.StatusOK || decode[map[string]map[int64]string](t, body)["statuses"] == nil {
		t.Fatalf("empty batch: %d %s", status, body)
	}
	if status, _ := api(t, "viewer", "GET", path+strings.Repeat("1,", 100)+"2", nil); status != http.StatusBadRequest {
		t.Fatalf("overlong batch: %d", status)
	}
}

func largeGroup(t *testing.T) (groupID, primary, last int64) {
	t.Helper()
	ctx := t.Context()
	start := time.Now().Add(-time.Hour)
	if err := testPool.QueryRow(ctx, `INSERT INTO fault_groups (started_at) VALUES ($1) RETURNING id`, start).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `WITH added AS (
		INSERT INTO incidents (group_key, title, severity, status, started_at, last_seen_at, resolved_at)
		SELECT $2::text || ':' || n, 'Large group member', 'P2',
		       CASE WHEN n = 1001 THEN 'firing' ELSE 'resolved' END,
		       $3::timestamptz + n * interval '1 second', $3::timestamptz + n * interval '1 second',
		       CASE WHEN n < 1001 THEN $3::timestamptz + (n + 1) * interval '1 second' END
		FROM generate_series(1, 1001) n ORDER BY n RETURNING id
	), members AS (
		INSERT INTO fault_group_members (group_id, incident_id, source)
		SELECT $1::bigint, id, 'auto' FROM added RETURNING incident_id
	) SELECT min(incident_id), max(incident_id) FROM members`,
		groupID, unique("large-group"), start).Scan(&primary, &last); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE fault_groups SET primary_incident_id = $2 WHERE id = $1`, groupID, primary); err != nil {
		t.Fatal(err)
	}
	group, err := testIncidents.GroupByID(ctx, groupID)
	if err != nil {
		t.Fatal(err)
	}
	if group == nil || group.MemberCount != 1001 || group.Status != incidents.StatusFiring ||
		len(group.Members) != 1000 || group.Members[0].Status != incidents.StatusResolved || member(group, last) != nil {
		t.Fatal("expected the only firing member to be beyond the group's detail limit")
	}
	return groupID, primary, last
}

func TestLargeGroupKeepsInvestigatingAndSeesItsNewestMember(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	releaseModel := func() { once.Do(func() { close(release) }) }
	defer releaseModel()
	setup(t, llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		if n == 0 {
			close(started)
			<-release
			return call("query_promql", map[string]any{})
		}
		if n == 1 && !strings.Contains(lastMessage(req), "新并入：#") {
			t.Errorf("missing live group member: %s", lastMessage(req))
		}
		return gapsOnly("node")
	}))
	testModule.SetGrouping(0, 0)

	ctx := t.Context()
	groupID, primary, last := largeGroup(t)
	var reportID int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, group_id, trigger, status)
		VALUES ($1, $2, 'auto', 'queued') RETURNING id`, primary, groupID).Scan(&reportID); err != nil {
		t.Fatal(err)
	}
	if err := testModule.start(ctx, reportID); err != nil {
		t.Fatal(err)
	}
	if report, err := getReport(ctx, testPool, reportID); err != nil || report.Status == StatusSkipped {
		t.Fatalf("investigation was skipped or unreadable: %+v, %v", report, err)
	}
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the investigation did not start")
	}
	job := &jobs.Job[groupNoteArgs]{Args: groupNoteArgs{ReportID: reportID, IncidentID: last}}
	if err := (groupNoteWorker{testModule}).Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	releaseModel()
	if report := settled(t, primary); report.Status != StatusInconclusive {
		t.Fatalf("unexpected investigation outcome: %+v", report)
	}
	waitUntil(t, "the investigation to release its slot", func() bool {
		testModule.mu.Lock()
		defer testModule.mu.Unlock()
		return !testModule.active[reportID]
	})
}

// An incident that joins while the group's investigation runs is passed to it as data.
func TestJoiningDuringTheInvestigationIsPassedOn(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	defer free()
	var mu sync.Mutex
	var second string
	model := llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		if n == 0 {
			close(started)
			<-release
			return call("query_promql", map[string]any{})
		}
		mu.Lock()
		if second == "" {
			second = lastMessage(req)
		}
		mu.Unlock()
		return gapsOnly("主机")
	})
	setup(t, model)
	host := unique("node")
	service := unique("payment-service")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "HostDown", now, false, "host", host, "service", service, "severity", "critical")
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the investigation did not start")
	}
	b := alert(t, "DiskErrors", now.Add(10*time.Second), false, "host", host, "service", service, "severity", "warning", "note", "disk token=joined-marker")
	c := alert(t, "HighLoad", now.Add(20*time.Second), false, "host", host, "service", service, "severity", "warning")
	reports := groupReportsOf(t, a, b, c)
	if len(reports) != 1 {
		t.Fatalf("reports: %+v", reports)
	}
	waitForGroupNotes(t, reports[0].ID)
	free()
	report := settled(t, a)
	mu.Lock()
	text := second
	mu.Unlock()
	if strings.Count(text, "系统注入") != 1 || strings.Count(text, "新并入：#") != 2 ||
		strings.Contains(text, "joined-marker") || !strings.Contains(text, "disk token="+redact.Placeholder) ||
		!strings.Contains(text, "服务 "+service) || !strings.Contains(text, "关联：") || !strings.Contains(text, "当前时间") ||
		!strings.Contains(text, "已纳入本次调查范围") {
		t.Fatalf("second request: %s", text)
	}
	seen, _ := seenOf(report)
	if !seen[b] || !seen[c] || !strings.Contains(text, fmt.Sprintf("新并入：#%d ", b)) ||
		!strings.Contains(text, fmt.Sprintf("新并入：#%d ", c)) {
		t.Fatalf("arrivals missing from the message or report: %s, seen %v", text, seen)
	}
}

func TestLateGroupMembersOnlyAffectCoverage(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	defer free()
	setup(t, llmtest.NewFunc(func(n int, _ llm.Request) llmtest.Step {
		if n == 0 {
			close(started)
			<-release
		}
		return gapsOnly("node")
	}))
	host := unique("node")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "HostDown", now, false, "host", host, "severity", "critical")
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the investigation did not start")
	}
	b := alert(t, "DiskErrors", now.Add(time.Second), false, "host", host, "severity", "warning")
	reports := groupReportsOf(t, a, b)
	if len(reports) != 1 {
		t.Fatalf("reports before finishing: %+v", reports)
	}
	waitForGroupNotes(t, reports[0].ID)
	// The model submits in its current turn, so the queued note never reaches it.
	free()
	first := settled(t, a)
	c := alert(t, "HighLoad", now.Add(2*time.Second), false, "host", host, "severity", "warning")
	if reports := groupReportsOf(t, a, b, c); len(reports) != 1 || reports[0].ID != first.ID {
		t.Fatalf("reports after both arrivals: %+v", reports)
	}
	if view := viewOf(t, a); view.Group == nil || view.Group.JoinedAfter != 2 {
		t.Fatalf("coverage after both arrivals: %+v", view.Group)
	}
	for _, id := range []int64{b, c} {
		view := viewOf(t, id)
		if view.Group == nil || view.Group.JoinedLate == nil || view.Group.JoinedLate.ReportID != first.ID {
			t.Fatalf("coverage of joined incident %d: %+v", id, view.Group)
		}
	}
}

// A more severe member joining after the group's investigation finished means the fault escalated:
// the group is investigated again, told what the earlier investigation concluded.
func TestEscalationAfterTheReportIsInvestigatedAgain(t *testing.T) {
	var mu sync.Mutex
	var messages []string
	setup(t, llmtest.NewFunc(func(_ int, req llm.Request) llmtest.Step {
		mu.Lock()
		messages = append(messages, req.Messages[0].Text)
		mu.Unlock()
		return gapsOnly("node")
	}))
	host := unique("node")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "DiskErrors", now, false, "host", host, "severity", "error")
	first := settled(t, a)
	if first.Status == StatusSkipped {
		t.Fatalf("first: %+v", first)
	}
	// As severe as what was covered: outside the report's coverage only.
	b := alert(t, "HighLoad", now.Add(time.Second), false, "host", host, "severity", "error")
	if reports := groupReportsOf(t, a, b); len(reports) != 1 {
		t.Fatalf("reports after an equal arrival: %+v", reports)
	}
	c := alert(t, "HostDown", now.Add(2*time.Second), false, "host", host, "severity", "critical")
	waitUntil(t, "a second report", func() bool { return len(groupReportsOf(t, a, b, c)) == 2 })
	reports := groupReportsOf(t, a, b, c)
	again := settled(t, reports[0].IncidentID)
	if again.ID == first.ID || again.ReasonParams[paramAdmitted] != admittedEscalated ||
		again.ReasonParams[paramEscalatedFrom] != float64(first.ID) || again.ReasonParams[paramEscalatedBy] != float64(c) {
		t.Fatalf("again: %+v", again)
	}
	mu.Lock()
	defer mu.Unlock()
	if last := messages[len(messages)-1]; !strings.Contains(last, fmt.Sprintf("本组的上一次调查（#%d）", first.ID)) {
		t.Fatalf("second investigation was not told the earlier one:\n%s", last)
	}
}

// A reopened incident is investigated again, and only this episode is told: the earlier fault's
// timeline stays out of it.
func TestReopenedIncidentIsInvestigatedAgain(t *testing.T) {
	var mu sync.Mutex
	var messages []string
	setup(t, llmtest.NewFunc(func(_ int, req llm.Request) llmtest.Step {
		mu.Lock()
		messages = append(messages, req.Messages[0].Text)
		mu.Unlock()
		return gapsOnly("api")
	}))
	service := unique("checkout")
	start := time.Now().Add(-5 * time.Minute)
	a := alert(t, "ErrorRate", start, false, "service", service, "severity", "critical")
	first := settled(t, a)
	alert(t, "ErrorRate", start, true, "service", service, "severity", "critical")
	if got := alert(t, "ErrorRate", start.Add(2*time.Minute), false, "service", service, "severity", "critical"); got != a {
		t.Fatalf("alert within the fusion window opened incident %d, want reopening of %d", got, a)
	}
	waitUntil(t, "a second report", func() bool { return len(groupReportsOf(t, a)) == 2 })
	if again := settled(t, a); again.ID == first.ID || again.Trigger != "auto" {
		t.Fatalf("again: %+v", again)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(messages) != 2 || !strings.Contains(messages[0], "事件创建") || strings.Contains(messages[1], "事件创建") ||
		strings.Contains(messages[1], "全部告警已恢复") || !strings.Contains(messages[1], "事件重开") {
		t.Fatalf("second investigation was told the earlier episode:\n%s", messages[len(messages)-1])
	}
}

// When a member of a group reopens while the primary is still in its earlier, ended round, the
// investigation runs on that member: the primary's earlier round does not anchor it.
func TestReopenedMemberIsInvestigatedWhenThePrimaryHasNotReopened(t *testing.T) {
	var mu sync.Mutex
	var messages []string
	setup(t, llmtest.NewFunc(func(_ int, req llm.Request) llmtest.Step {
		mu.Lock()
		messages = append(messages, req.Messages[0].Text)
		mu.Unlock()
		return gapsOnly("node")
	}))
	host := unique("node")
	start := time.Now().Add(-5 * time.Minute)
	primary := alert(t, "HostDown", start, false, "host", host, "severity", "critical")
	member := alert(t, "HighLoad", start.Add(time.Second), false, "host", host, "severity", "error")
	settled(t, primary)
	alert(t, "HostDown", start, true, "host", host, "severity", "critical")
	alert(t, "HighLoad", start.Add(time.Second), true, "host", host, "severity", "error")
	// After the primary recovered (at receipt) and within the fusion window of the member's own end.
	if got := alert(t, "HighLoad", time.Now(), false, "host", host, "severity", "error"); got != member {
		t.Fatalf("alert within the fusion window opened incident %d, want reopening of %d", got, member)
	}
	waitUntil(t, "a second report settled", func() bool {
		reports := groupReportsOf(t, primary, member)
		return len(reports) == 2 && !slices.ContainsFunc(reports, groupReport.active)
	})
	mu.Lock()
	defer mu.Unlock()
	if last := messages[len(messages)-1]; !strings.Contains(last, "事件重开") || strings.Contains(last, "事件创建") {
		t.Fatalf("second investigation was anchored to the earlier round:\n%s", last)
	}
}

// Many low-severity alerts on different objects at once are investigated as one fault even though
// none of them is severe enough on its own.
func TestWideGroupIsInvestigatedWhateverItsSeverity(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("queue") }))
	cluster := unique("queue")
	now := time.Now().Add(-time.Minute)
	first := alert(t, "Backlog", now, false, "instance", "q-1."+cluster+":9092", "replicaset", cluster, "namespace", "data", "severity", "warning")
	if r := settled(t, first); r.Status != StatusSkipped || r.ReasonCode != "severity_off" {
		t.Fatalf("one object: %+v", r)
	}
	alert(t, "Backlog", now.Add(time.Second), false, "instance", "q-2."+cluster+":9092", "replicaset", cluster, "namespace", "data", "severity", "warning")
	if got := len(groupReportsOf(t, first)); got != 1 {
		t.Fatalf("two objects: %d reports", got)
	}
	alert(t, "Latency", now.Add(2*time.Second), false, "instance", "q-3."+cluster+":9092", "replicaset", cluster, "namespace", "data", "severity", "warning")
	if r := settled(t, first); r.Trigger != "auto" || r.Status == StatusSkipped || r.ReasonParams[paramAdmitted] != admittedObjects || r.ReasonParams[paramObjects] != float64(3) {
		t.Fatalf("three objects: %+v", r)
	}
}

// A low-severity group let in because it reaches an entry service says so on its report once the
// report has finished, with the path to the entry service.
func TestImpactAdmissionIsKeptOnTheReport(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("gateway") }))
	entry := unique("gateway")
	testIncidents.UseTopology(replayTopology{links: map[[2]string]incidents.Link{}, entries: map[string]bool{entry: true},
		kinds: map[string]string{}, components: map[[2]string]string{}})
	t.Cleanup(func() { testIncidents.UseTopology(nil) })
	id := alert(t, "ServiceHighLatency", time.Now().Add(-time.Minute), false, "service", entry, "severity", "warning")
	r := settled(t, id)
	if r.Trigger != "auto" || r.Status == StatusSkipped || r.FinishedAt == nil || r.ReasonParams[paramAdmitted] != admittedImpact {
		t.Fatalf("report: %+v", r)
	}
	impact, _ := r.ReasonParams[paramImpact].(map[string]any)
	if impact == nil || impact["member"] != float64(id) {
		t.Fatalf("impact lost when the report finished: %+v", r.ReasonParams)
	}
}

// The severity filter reads the group's most severe member: a P3 group is skipped, and investigated
// once a P1 joins it.
func TestGroupSeverityDecides(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("node") }))
	host := unique("node")
	now := time.Now().Add(-time.Minute)
	low := alert(t, "HighLoad", now, false, "host", host, "severity", "warning")
	if r := settled(t, low); r.Status != StatusSkipped || r.ReasonCode != "severity_off" {
		t.Fatalf("low: %+v", r)
	}
	high := alert(t, "HostDown", now.Add(time.Second), false, "host", host, "severity", "critical")
	report := settled(t, high) // the P1 is the primary now
	if report.Trigger != "auto" || report.Status == StatusSkipped {
		t.Fatalf("high: %+v", report)
	}
	if v := viewOf(t, low); v.Group == nil || v.Group.CoveredBy == nil || v.Group.CoveredBy.ReportID != report.ID {
		t.Fatalf("low after: %+v", v.Group)
	}
	if got := len(groupReportsOf(t, low, high)); got != 2 {
		t.Fatalf("reports: %d", got)
	}
}

// A member coming back while the rest of its group still fires is part of the same fault episode.
func TestReopenInAGoingGroupDoesNotStartAnInvestigation(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("other") }))
	host := unique("node")
	now := time.Now().Add(-10 * time.Minute)
	a := alert(t, "HostDown", now, false, "host", host, "severity", "critical")
	b := alert(t, "DiskErrors", now.Add(time.Second), false, "host", host, "severity", "critical")
	settled(t, a)
	alert(t, "DiskErrors", now.Add(time.Second), true, "host", host, "severity", "critical")
	alert(t, "DiskErrors", now.Add(time.Minute), false, "host", host, "severity", "critical")
	waitUntil(t, "the group to settle", func() bool {
		r := groupReportsOf(t, a, b)
		return len(r) > 0 && !r[0].active()
	})
	reports := groupReportsOf(t, a, b)
	if len(reports) != 1 || usedThisHour(t) != 1 {
		t.Fatalf("reports %+v, budget %d", reports, usedThisHour(t))
	}
}

// A person's investigation already waiting on the primary does not make a new member fail to arrive:
// the group investigation is simply not queued.
func TestManualInvestigationOnThePrimaryDoesNotBlockAlerts(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("node") }))
	putSettings(t, map[string]any{"enabled": false})
	host := unique("node")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "HostDown", now, false, "host", host, "severity", "critical")
	ctx := context.Background()
	var manual int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status) VALUES ($1, 'manual', 'queued') RETURNING id`, a).Scan(&manual); err != nil {
		t.Fatal(err)
	}
	defer testPool.Exec(ctx, `UPDATE investigation_reports SET status = 'failed' WHERE id = $1`, manual) //nolint:errcheck
	putSettings(t, map[string]any{"enabled": true})
	b := alert(t, "DiskErrors", now.Add(time.Second), false, "host", host, "severity", "warning")
	if b == 0 {
		t.Fatal("the new member was not stored")
	}
	for _, r := range groupReportsOf(t, a, b) {
		if r.active() {
			t.Fatalf("a group investigation was queued beside the manual one: %+v", r)
		}
	}
}

func TestSeenMembersAndLooked(t *testing.T) {
	g := &incidents.Group{ID: 1, PrimaryID: 1, MemberCount: 2, Members: []incidents.GroupMember{{Incident: incidents.Incident{ID: 1}}, {Incident: incidents.Incident{ID: 2}}}}
	steps := []agent.Step{
		{Kind: agent.StepSteer, Name: agent.SteerSystemName, Text: "新并入：#7 磁盘告警（10:53 起）"},
		{Kind: agent.StepSteer, Name: "补充", Text: "#9 人写的"},
		{Kind: agent.StepModel},
		{Kind: agent.StepSteer, Name: agent.SteerSystemName, Text: "新并入：#11 未送达（10:55 起）"},
	}
	seen, _ := seenMembers(incidentDetail{Incident: incidents.Incident{ID: 1}, Group: g}, steps, nil, nil, nil)
	if fmt.Sprint(seen) != "[1 2 7]" {
		t.Fatalf("seen: %v", seen)
	}
	started := time.Now()
	r := Report{Status: StatusAwaitingReview, StartedAt: &started, ReasonParams: map[string]any{paramSeen: []any{1.0, 7.0}}}
	if !looked(r, incidents.GroupMember{Incident: incidents.Incident{ID: 7}}) || looked(r, incidents.GroupMember{Incident: incidents.Incident{ID: 2}}) {
		t.Fatal("looked by the recorded members")
	}
	old := Report{Status: StatusAwaitingReview, StartedAt: &started}
	if looked(old, incidents.GroupMember{JoinedAt: started.Add(time.Second)}) || !looked(old, incidents.GroupMember{JoinedAt: started.Add(-time.Second)}) {
		t.Fatal("looked by time for a report without the record")
	}
}

// Of two investigations of one group both waiting (two groups merged), the later gives way.
func TestTheLaterOfTwoWaitingInvestigationsGivesWay(t *testing.T) {
	setup(t, nil)
	ctx := context.Background()
	var first, second int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, retry_at) VALUES (800001, 'auto', 'queued', now() + interval '1 hour') RETURNING id`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, retry_at) VALUES (800002, 'auto', 'queued', now() + interval '1 hour') RETURNING id`).Scan(&second); err != nil {
		t.Fatal(err)
	}
	defer testPool.Exec(ctx, `UPDATE investigation_reports SET status = 'failed' WHERE id IN ($1, $2)`, first, second) //nolint:errcheck
	d := incidentDetail{Group: &incidents.Group{MemberCount: 2, Members: []incidents.GroupMember{{Incident: incidents.Incident{ID: 800001}}, {Incident: incidents.Incident{ID: 800002}}}}}
	log := testModule.log
	if superseded(ctx, testPool, Report{ID: first}, d, log) || !superseded(ctx, testPool, Report{ID: second}, d, log) {
		t.Fatal("the later one should give way, the earlier not")
	}
	// The earlier one finished after the later was queued: it covered this round, the later still gives way.
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET status = 'inconclusive', finished_at = now() WHERE id = $1`, first); err != nil {
		t.Fatal(err)
	}
	if !superseded(ctx, testPool, Report{ID: second, CreatedAt: time.Now().Add(-time.Minute)}, d, log) {
		t.Fatal("a finished investigation of this round should still cover it")
	}
}

// Accepting a proposal to add an incident to the group is refused once someone moved the incident
// since it was judged.
func TestStaleAttachProposalIsRefused(t *testing.T) {
	setup(t, nil)
	ctx := context.Background()
	host, other := unique("node"), unique("billing")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "HostDown", now, false, "host", host, "severity", "warning")
	x := alert(t, "ErrorRate", now, false, "service", other, "severity", "warning")
	y := alert(t, "Latency", now, false, "service", unique("search"), "severity", "warning")
	groupOf := func(id int64) (g int64) {
		if err := testPool.QueryRow(ctx, `SELECT group_id FROM fault_group_members WHERE incident_id = $1`, id).Scan(&g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	var report int64
	if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status) VALUES ($1, 'auto', 'inconclusive') RETURNING id`, a).Scan(&report); err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO investigation_related (report_id, incident_id, group_id, in_group, relation, reason, effect, source_group)
		VALUES ($1, $2, $3, false, 'cause', '先出错', 'suggest_attach', $4)`, report, x, groupOf(a), groupOf(x)); err != nil {
		t.Fatal(err)
	}
	if status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/incidents/%d/group/move", x), map[string]int64{"group_id": groupOf(y)}); status != http.StatusOK {
		t.Fatalf("move: %d %s", status, body)
	}
	status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/investigations/%d/related/%d/accept", report, x), map[string]string{})
	if status != http.StatusConflict || !strings.Contains(string(body), "group_changed") || groupOf(x) != groupOf(y) {
		t.Fatalf("stale accept: %d %s", status, body)
	}
}

func groupIDOfIncident(t *testing.T, id int64) (g int64) {
	t.Helper()
	if err := testPool.QueryRow(context.Background(), `SELECT group_id FROM fault_group_members WHERE incident_id = $1`, id).Scan(&g); err != nil {
		t.Fatal(err)
	}
	return g
}

// An incident taken out of a group and moved back keeps the group's own reports: the fault still
// going on is not admitted as a new round.
func TestMovingAnIncidentBackKeepsTheGroupsRound(t *testing.T) {
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step { return gapsOnly("node") }))
	host := unique("node")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "HostDown", now, false, "host", host, "severity", "critical")
	settled(t, a)
	alert(t, "DiskErrors", now.Add(time.Second), false, "host", host)
	group := groupIDOfIncident(t, a)
	if status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/incidents/%d/group/remove", a), map[string]string{}); status != http.StatusOK {
		t.Fatalf("remove: %d %s", status, body)
	}
	alone := groupIDOfIncident(t, a)
	waitUntil(t, "the investigation of the incident on its own", func() bool {
		for _, r := range groupReportsOf(t, a) {
			if r.GroupID == alone && !r.active() {
				return true
			}
		}
		return false
	})
	if status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/incidents/%d/group/move", a), map[string]int64{"group_id": group}); status != http.StatusOK {
		t.Fatalf("move back: %d %s", status, body)
	}
	var rounds int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM investigation_reports WHERE group_id = $1 AND trigger = 'auto'`, group).Scan(&rounds); err != nil {
		t.Fatal(err)
	}
	if rounds != 1 {
		t.Fatalf("automatic investigations of the group: %d, want 1", rounds)
	}
}

// A group's investigation that finishes after another incident became the primary, and saw it, is
// the primary's: the incident it ran on is kept.
func TestReportEndsOnTheGroupsPrimary(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	t.Cleanup(free)
	model := llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		if n == 0 {
			close(started)
			<-release
			return call("query_promql", map[string]any{})
		}
		return gapsOnly("主机")
	})
	setup(t, model)
	host := unique("node")
	now := time.Now().Add(-time.Minute)
	a := alert(t, "DiskErrors", now, false, "host", host, "severity", "error")
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the investigation did not start")
	}
	b := alert(t, "HostDown", now.Add(10*time.Second), false, "host", host, "severity", "critical")
	waitForGroupNotes(t, latest(t, a).Report.ID)
	free()
	r := settled(t, b)
	if investigated, _ := r.ReasonParams["investigated"].(float64); int64(investigated) != a {
		t.Fatalf("report: %+v", r)
	}
}

// The investigated incident coming back while its run goes is passed on as a new episode, and the
// report records that episode as seen; a run that never took the note leaves it uncovered (#663).
func TestOwnRecurrenceDuringTheInvestigationIsPassedOn(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	defer free()
	var mu sync.Mutex
	var second string
	setup(t, llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		if n == 0 {
			close(started)
			<-release
			return call("query_promql", map[string]any{})
		}
		mu.Lock()
		if second == "" {
			second = lastMessage(req)
		}
		mu.Unlock()
		return gapsOnly("api")
	}))
	service := unique("checkout")
	start := time.Now().Add(-5 * time.Minute)
	a := alert(t, "ErrorRate", start, false, "service", service, "severity", "critical")
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("the investigation did not start")
	}
	alert(t, "ErrorRate", start, true, "service", service, "severity", "critical")
	if got := alert(t, "ErrorRate", start.Add(2*time.Minute), false, "service", service, "severity", "critical"); got != a {
		t.Fatalf("the recurrence opened incident %d, want reopening of %d", got, a)
	}
	reports := groupReportsOf(t, a)
	if len(reports) != 1 {
		t.Fatalf("reports: %+v", reports)
	}
	waitForGroupNotes(t, reports[0].ID)
	free()
	report := settled(t, a)
	mu.Lock()
	text := second
	mu.Unlock()
	if !strings.Contains(text, fmt.Sprintf("重新触发：#%d ", a)) {
		t.Fatalf("the recurrence was not passed on: %s", text)
	}
	g, err := testModule.incidents.GroupOf(t.Context(), a)
	if err != nil || g == nil || member(g, a) == nil {
		t.Fatalf("group of %d: %+v, %v", a, g, err)
	}
	if saw, recurred := lookedEpisode(report, *member(g, a)); !saw || recurred {
		t.Fatalf("the report should cover the episode it was told about: saw %v, recurred %v, params %v", saw, recurred, report.ReasonParams)
	}
}

func TestSeenEpisodesTellRecurrencesApart(t *testing.T) {
	first := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	again := first.Add(10 * time.Minute)
	g := &incidents.Group{ID: 1, PrimaryID: 1, MemberCount: 2, Members: []incidents.GroupMember{
		{Incident: incidents.Incident{ID: 1, StartedAt: first}},
		{Incident: incidents.Incident{ID: 2, StartedAt: first}},
	}}
	taken := "重新触发：#2 磁盘告警（10:10 起）"
	steps := []agent.Step{
		{Kind: agent.StepSteer, Name: agent.SteerSystemName, Text: taken},
		{Kind: agent.StepModel},
	}
	noted := []notedEpisode{
		{line: taken, incidentID: 2, episode: again},
		{line: "重新触发：#1 未送达（10:20 起）", incidentID: 1, episode: again.Add(10 * time.Minute)},
	}
	_, episodes := seenMembers(incidentDetail{Incident: incidents.Incident{ID: 1}, Group: g}, steps, nil, nil, noted)
	if !episodes[1].Equal(first) || !episodes[2].Equal(again) {
		t.Fatalf("episodes: %v", episodes)
	}
	// Stored and read back as JSON.
	raw, err := json.Marshal(map[string]any{paramSeen: []int64{1, 2}, paramSeenEpisodes: episodesParam(episodes)})
	if err != nil {
		t.Fatal(err)
	}
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatal(err)
	}
	r := Report{Status: StatusAwaitingReview, ReasonParams: params}
	later := again.Add(20 * time.Minute)
	cases := []struct {
		name          string
		gm            incidents.GroupMember
		saw, recurred bool
	}{
		{"same episode", incidents.GroupMember{Incident: incidents.Incident{ID: 2, StartedAt: first}, EpisodeStartedAt: &again}, true, false},
		{"came back after the run", incidents.GroupMember{Incident: incidents.Incident{ID: 1, StartedAt: first}, EpisodeStartedAt: &later}, false, true},
		{"never seen", incidents.GroupMember{Incident: incidents.Incident{ID: 3, StartedAt: first}}, false, false},
	}
	for _, c := range cases {
		if saw, recurred := lookedEpisode(r, c.gm); saw != c.saw || recurred != c.recurred {
			t.Errorf("%s: saw %v recurred %v", c.name, saw, recurred)
		}
	}
	// A report from before episodes were recorded keeps judging by member alone.
	old := Report{Status: StatusAwaitingReview, ReasonParams: map[string]any{paramSeen: []any{1.0}}}
	if saw, recurred := lookedEpisode(old, cases[1].gm); !saw || recurred {
		t.Fatal("a report without episodes should count the member as seen")
	}
}

// The fault escalates past a finished investigation with a more severe member, or one as severe as
// the worst it covered on another instance of a covered component while the fault goes on; not with
// a caller or callee alerting in turn, the cause the report named, or a covered member coming back.
func TestEscalatedNeedsMoreSevereOrAPeerAtTheTop(t *testing.T) {
	finished := time.Date(2026, 12, 6, 13, 10, 0, 0, time.UTC)
	member := func(id int64, severity, service, object string, joined time.Duration) incidents.GroupMember {
		return incidents.GroupMember{Incident: incidents.Incident{ID: id, Severity: severity, Service: service,
			ObjectKind: "instance", Object: object, Status: incidents.StatusFiring}, JoinedAt: finished.Add(joined)}
	}
	covered := []incidents.GroupMember{
		member(1, "P1", "zookeeper", "zookeeper@node-1", -time.Minute),
		member(2, "P2", "kafka", "kafka@node-2", -time.Minute),
	}
	reports := []groupReport{{ID: 9, Status: StatusAwaitingReview, FinishedAt: &finished, Object: "cart@node-1:7070"}}
	for _, tc := range []struct {
		name string
		inc  incidents.GroupMember
		want bool
	}{
		{"more severe", member(3, "P0", "frontend", "frontend", time.Minute), true},
		{"as severe, a peer", member(3, "P1", "zookeeper", "zookeeper@node-3", time.Minute), true},
		{"as severe, another service", member(3, "P1", "checkout", "checkout", time.Minute), false},
		{"as severe, the named cause", member(3, "P1", "cart", "cart", time.Minute), false},
		{"as severe, covered object", member(3, "P1", "zookeeper", "zookeeper@node-1", time.Minute), false},
		{"less severe, a peer", member(3, "P2", "zookeeper", "zookeeper@node-3", time.Minute), false},
		{"covered member coming back", member(1, "P1", "zookeeper", "zookeeper@node-1", -time.Minute), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			members := slices.Clone(covered)
			if tc.inc.ID != 1 {
				members = append(members, tc.inc)
			}
			from, got := escalated(&incidents.Group{Members: members}, reports, tc.inc.Incident)
			if got != tc.want || got && from != 9 {
				t.Fatalf("escalated = %d, %v; want %v", from, got, tc.want)
			}
		})
	}
	// Once every covered member ended, a peer is a late symptom, not a spread.
	ended := slices.Clone(covered)
	for i := range ended {
		ended[i].Status = incidents.StatusResolved
	}
	late := member(3, "P1", "zookeeper", "zookeeper@node-3", time.Minute)
	if _, got := escalated(&incidents.Group{Members: append(ended, late)}, reports, late.Incident); got {
		t.Fatal("a late symptom after the fault ended escalated it")
	}
}
