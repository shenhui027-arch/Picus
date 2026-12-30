package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/gitfetch/gitfetchtest"
)

func TestTracePlan(t *testing.T) {
	tags := []string{"1.0.0", "1.0.1", "1.0.2", "1.1.0", "1.1.1", "2.0.0", "0.9.3", "1.1.2-rc.1"}
	steps := func(plan []traceStep) []string {
		out := []string{}
		for _, s := range plan {
			out = append(out, s.From+">"+s.To)
		}
		return out
	}
	if got, want := steps(tracePlan("back", "1.0.2", tags, nil)), []string{"1.0.1>1.0.2", "1.0.0>1.0.1", "0.9.3>1.0.0"}; !slices.Equal(got, want) {
		t.Fatalf("back: %v, want %v", got, want)
	}
	if got, want := steps(tracePlan("forward", "1.0.1", tags, []string{"main", "release-1.0"})),
		[]string{"1.0.1>1.0.2", "1.0.2>release-1.0", "1.0.2>1.1.0", "1.1.0>1.1.1", "1.1.1>2.0.0"}; !slices.Equal(got, want) {
		t.Fatalf("forward: %v, want %v", got, want)
	}
}

func TestTraceMessageReferencesAreBounded(t *testing.T) {
	var message strings.Builder
	for i := range 100000 {
		fmt.Fprintf(&message, "#%d ", i)
	}
	refs, omitted := traceMessageRefs(message.String())
	if len(refs) != traceRefsMax || !omitted || refs[0] != "#0" || refs[19] != "#19" {
		t.Fatalf("refs = %v, omitted = %v", refs, omitted)
	}
	refs, omitted = traceMessageRefs("#1 #1 #2 #2")
	if !slices.Equal(refs, []string{"#1", "#2"}) || omitted {
		t.Fatalf("deduplication: %v, %v", refs, omitted)
	}
	refs, omitted = traceMessageRefs(strings.Repeat("x", traceMessageScan) + " #999")
	if len(refs) != 0 || !omitted {
		t.Fatalf("scan boundary: %v, %v", refs, omitted)
	}
}

func TestTraceSymbolCoverageAndRetaggedCursor(t *testing.T) {
	env := newTestEnv(t)
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	env.startRepoSync()
	env.module.traceIntervals = 1
	base := s.Commit("first", map[string]*string{"pool/pool.go": str("package pool\nfunc reuseConn() {}\n")})
	s.Tag("1.0.0", "")
	tip := ""
	for i := range 7 {
		message := fmt.Sprintf("reuseConn change #%d", i)
		if i == 6 {
			message = "reuseConn " + strings.Repeat("题", traceTitleRunes+1) + " (#6)"
		}
		tip = s.Commit(message, map[string]*string{"pool/pool.go": str(fmt.Sprintf("package pool\nfunc reuseConn() { _ = %d }\n", i))})
	}
	s.Tag("1.0.1", "")
	body, _ := json.Marshal(map[string]any{"name": "pool", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.1"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	env.waitSynced()
	var out TraceResult
	rec := env.inRun("viewer", "/api/v1/knowledge/repos/1/trace?direction=back&symbol=reuseConn&keyword=reuseConn")
	if rec.Code != http.StatusOK {
		t.Fatalf("trace: %d %s", rec.Code, rec.Body.String())
	}
	decode(t, rec, &out)
	if len(out.Intervals) != 1 || out.Stop != "batch" || out.Cursor == "" {
		t.Fatalf("batch: %+v", out)
	}
	interval := out.Intervals[0]
	if interval.SymbolCandidates != 7 || interval.SymbolChecked != 5 {
		t.Fatalf("symbol coverage: %+v", interval)
	}
	longTitle := false
	for _, hit := range interval.Hits {
		if utf8.RuneCountInString(hit.Title) > traceTitleRunes {
			t.Fatalf("title too long: %q", hit.Title)
		}
		longTitle = longTitle || utf8.RuneCountInString(hit.Title) == traceTitleRunes
	}
	if !longTitle {
		t.Fatal("long title was not returned")
	}
	env.module.UseQuestions(fakeAnswers{out.Cursor: "more"})
	s.Retag("1.0.1", base)
	rec = env.inRun("viewer", "/api/v1/knowledge/repos/1/trace?"+url.Values{"cursor": {out.Cursor}}.Encode())
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "knowledge.trace_plan_changed") {
		t.Fatalf("retagged cursor: %d %s", rec.Code, rec.Body.String())
	}
	s.Retag("1.0.1", tip)
	s.Retag("1.0.0", tip)
	rec = env.inRun("viewer", "/api/v1/knowledge/repos/1/trace?"+url.Values{"cursor": {out.Cursor}}.Encode())
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "knowledge.trace_plan_changed") {
		t.Fatalf("retagged interval start: %d %s", rec.Code, rec.Body.String())
	}
}

// The scripted end-to-end case of version tracing, offline: a release line where a function went
// in at 1.0.2 and was fixed at 1.0.5, with the fix backported to the newer line. Starting at 1.0.4,
// tracing back finds the commit that brought it in, two intervals at a time with a cursor, and
// stops at the start of the line; tracing forward finds the fix, the smallest upgrade on the line
// and the backport by its PR number. The cursor is the initiator's alone and cannot be forged.
func TestTraceVersionsEndToEnd(t *testing.T) {
	env := newTestEnv(t)
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	env.startRepoSync()
	env.module.traceIntervals = 2
	if env.module.history == nil { // the real start: history comes up with the repository sync
		t.Fatal("version history did not start")
	}
	pool := func(body string) map[string]*string {
		return map[string]*string{"pool/pool.go": str("package pool\n\n" + body + "\n")}
	}
	release := func(tag, message, body string) string {
		hash := s.Commit(message, pool(body))
		s.Tag(tag, "")
		return hash
	}
	release("1.0.0", "first", "func Get() {}")
	release("1.0.1", "docs", "func Get() {} // pooled")
	intro := release("1.0.2", "pool: reuse connections (#40)", "func Get() { reuseConn() }\n\nfunc reuseConn() {}")
	release("1.0.3", "tidy", "func Get() { reuseConn() }\n\nfunc reuseConn() { /* tidy */ }")
	release("1.0.4", "metrics", "func Get() { reuseConn(); count++ }\n\nfunc reuseConn() { /* tidy */ }")
	fix := release("1.0.5", "pool: fix the leak in reuseConn (#77)", "func Get() { reuseConn(); count++ }\n\nfunc reuseConn() { defer release() }")
	release("1.1.0", "new line", "func Get() error { reuseConn(); return nil }\n\nfunc reuseConn() { /* old */ }")
	backport := release("1.1.1", "pool: fix the leak in reuseConn (#77) (backport #80)", "func Get() error { reuseConn(); return nil }\n\nfunc reuseConn() { defer release() }")

	body, _ := json.Marshal(map[string]any{"name": "pool", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.4"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	env.waitSynced()

	type trace struct {
		Intervals []struct {
			From, To string
			Hits     []struct {
				Hash    string   `json:"hash"`
				Matched []string `json:"matched"`
				Refs    []string `json:"refs"`
			} `json:"hits"`
		} `json:"intervals"`
		Looked int    `json:"looked"`
		Stop   string `json:"stop"`
		Cursor string `json:"cursor"`
	}
	answers := fakeAnswers{}
	env.module.UseQuestions(answers)
	call := func(user string, q url.Values) (trace, *http.Response) {
		t.Helper()
		answers[q.Get("cursor")] = "more" // the person answered every question with "more"
		rec := env.inRun(user, "/api/v1/knowledge/repos/1/trace?"+q.Encode())
		var out trace
		if rec.Code == http.StatusOK {
			decode(t, rec, &out)
		}
		return out, rec.Result()
	}
	hitsOf := func(tr trace) map[string][]string {
		hits := map[string][]string{}
		for _, interval := range tr.Intervals {
			for _, hit := range interval.Hits {
				hits[interval.From+">"+interval.To] = append(hits[interval.From+">"+interval.To], hit.Hash)
			}
		}
		return hits
	}

	first, _ := call("viewer", url.Values{"direction": {"back"}, "path": {"pool"}, "symbol": {"reuseConn"}})
	if first.Stop != "batch" || first.Cursor == "" || len(first.Intervals) != 2 || first.Intervals[0].To != "1.0.4" {
		t.Fatalf("first batch: %+v", first)
	}
	if _, resp := call("operator", url.Values{"cursor": {first.Cursor}}); resp.StatusCode == http.StatusOK {
		t.Fatal("another user went on with the trace")
	}
	forged := first.Cursor[:len(first.Cursor)-2] + "AA"
	if _, resp := call("viewer", url.Values{"cursor": {forged}}); resp.StatusCode == http.StatusOK {
		t.Fatal("a forged cursor was accepted")
	}
	second, _ := call("viewer", url.Values{"cursor": {first.Cursor}})
	if second.Stop != "batch" || !slices.Contains(hitsOf(second)["1.0.1>1.0.2"], intro) {
		t.Fatalf("second batch: %+v", second)
	}
	third, _ := call("viewer", url.Values{"cursor": {second.Cursor}})
	if third.Stop != "line_start" || third.Looked != 5 || third.Cursor != "" || third.Intervals[0].To != "1.0.0" {
		t.Fatalf("back to the line start: %+v", third)
	}

	forward, _ := call("viewer", url.Values{"direction": {"forward"}, "keyword": {"leak"}})
	if !slices.Equal(hitsOf(forward)["1.0.4>1.0.5"], []string{fix}) {
		t.Fatalf("forward: %+v", forward)
	}
	rest, _ := call("viewer", url.Values{"cursor": {forward.Cursor}})
	if rest.Stop != "end" || !slices.Equal(hitsOf(rest)["1.1.0>1.1.1"], []string{backport}) || !slices.Contains(rest.Intervals[0].Hits[0].Refs, "#77") {
		t.Fatalf("forward to the newer line: %+v", rest)
	}
}

type fakeAnswers map[string]string // cursor -> option chosen

func (f fakeAnswers) AnsweredOption(_ context.Context, _ auth.User, _ int64, cursor string) (string, error) {
	return f[cursor], nil
}

// Within an agent run, a cursor at a batch's end goes on only on the person's answer to the question
// that carried it: none (an investigation has no one to ask) stops, more gives one batch, until_found
// lets the next cursors go on without asking, stop refuses. Outside a run (a workflow step, a plain
// request) there is never an answer.
func TestTraceNeedsTheAnswer(t *testing.T) {
	env := newTestEnv(t)
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	env.startRepoSync()
	env.module.traceIntervals = 1
	if env.module.history == nil { // the real start: history comes up with the repository sync
		t.Fatal("version history did not start")
	}
	answers := fakeAnswers{}
	env.module.UseQuestions(answers)
	for i := range 6 {
		s.Commit(fmt.Sprintf("pool: change %d", i), map[string]*string{"pool/pool.go": str(fmt.Sprintf("package pool\n\n// %d\n", i))})
		s.Tag(fmt.Sprintf("1.0.%d", i), "")
	}
	body, _ := json.Marshal(map[string]any{"name": "pool", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.5"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	env.waitSynced()
	type trace struct {
		Stop       string        `json:"stop"`
		Cursor     string        `json:"cursor"`
		UntilFound bool          `json:"until_found"`
		Ask        []traceOption `json:"ask"`
	}
	inRun := func(q url.Values) (trace, int, string) {
		t.Helper()
		rec := env.inRun("viewer", "/api/v1/knowledge/repos/1/trace?"+q.Encode())
		var out trace
		if rec.Code == http.StatusOK {
			decode(t, rec, &out)
		}
		return out, rec.Code, rec.Body.String()
	}
	first, _, _ := inRun(url.Values{"direction": {"back"}, "keyword": {"change"}})
	if first.Stop != "batch" || first.Cursor == "" || len(first.Ask) != 3 || first.Ask[1].ID != "until_found" {
		t.Fatalf("first: %+v", first)
	}
	if _, code, body := inRun(url.Values{"cursor": {first.Cursor}}); code == http.StatusOK || !strings.Contains(body, "knowledge.trace_needs_answer") {
		t.Fatalf("no answer: %d %s", code, body)
	}
	answers[first.Cursor] = "more"
	second, _, _ := inRun(url.Values{"cursor": {first.Cursor}})
	if second.Stop != "batch" || second.UntilFound || len(second.Ask) != 3 {
		t.Fatalf("more: %+v", second)
	}
	answers[second.Cursor] = "until_found"
	third, _, _ := inRun(url.Values{"cursor": {second.Cursor}})
	if third.Stop != "batch" || !third.UntilFound || len(third.Ask) != 0 {
		t.Fatalf("until found: %+v", third)
	}
	fourth, _, _ := inRun(url.Values{"cursor": {third.Cursor}}) // no question for this cursor: until_found carries on
	if fourth.Stop != "batch" || !fourth.UntilFound {
		t.Fatalf("until found, on: %+v", fourth)
	}

	again, _, _ := inRun(url.Values{"direction": {"back"}, "keyword": {"change"}})
	answers[again.Cursor] = "stop"
	if _, code, body := inRun(url.Values{"cursor": {again.Cursor}}); code == http.StatusOK || !strings.Contains(body, "knowledge.trace_stopped") {
		t.Fatalf("stop: %d %s", code, body)
	}
	answers[again.Cursor] = "more"
	if rec := env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/trace?"+url.Values{"cursor": {again.Cursor}}.Encode(), nil, ""); rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "knowledge.trace_needs_answer") {
		t.Fatalf("outside a run: %d %s", rec.Code, rec.Body.String())
	}

	// The question about a cursor is worded here; a cursor past its time is refused.
	text, options, _, ok, err := env.module.TraceQuestion(t.Context(), auth.User{Username: "viewer"}, again.Cursor)
	if err != nil || !ok || !strings.Contains(text, "已追溯 1 个版本区间") || len(options) != 3 || options[2] != [2]string{"stop", "停止"} {
		t.Fatalf("question: %q %v %v %v", text, options, ok, err)
	}
	if _, _, _, ok, _ := env.module.TraceQuestion(t.Context(), auth.User{Username: "viewer"}, "not-a-cursor"); ok {
		t.Fatal("a foreign cursor was taken for a trace cursor")
	}
	env.module.now = func() time.Time { return time.Now().Add(traceCursorTTL + time.Minute) }
	if _, code, body := inRun(url.Values{"cursor": {again.Cursor}}); code == http.StatusOK || !strings.Contains(body, "knowledge.trace_cursor_expired") {
		t.Fatalf("expired: %d %s", code, body)
	}
	env.module.now = time.Now
}

// inRun sends a GET as a tool call of an agent run would.
func (e *testEnv) inRun(user, target string) *httptest.ResponseRecorder {
	return e.inRunWith(context.Background(), user, target)
}

func (e *testEnv) inRunWith(ctx context.Context, user, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req = req.WithContext(agent.WithRunID(ctx, 42))
	req.AddCookie(e.sessions[user])
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

// The hard limits end a trace whatever was answered: "until found" runs into the interval limit and
// gets no cursor; bytes and time likewise. A call whose time is running out hands over what it has
// and the rest of its batch goes on without a new answer, but no further.
func TestTraceLimitsAndPause(t *testing.T) {
	env := newTestEnv(t)
	s := gitfetchtest.New(t, gitfetchtest.Options{})
	env.startRepoSync()
	env.module.traceIntervals = 1
	answers := fakeAnswers{}
	env.module.UseQuestions(answers)
	for i := range 8 {
		s.Commit(fmt.Sprintf("pool: change %d", i), map[string]*string{"pool/pool.go": str(fmt.Sprintf("package pool // %d", i))})
		s.Tag(fmt.Sprintf("1.0.%d", i), "")
	}
	body, _ := json.Marshal(map[string]any{"name": "pool", "url": s.URL + "/repo.git", "branch": "master", "version": "1.0.7"})
	if rec := env.do("admin", http.MethodPost, "/api/v1/knowledge/repos", strings.NewReader(string(body)), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	env.waitSynced()
	type trace struct {
		Intervals []struct{ To string } `json:"intervals"`
		Looked    int                   `json:"looked"`
		Bytes     int64                 `json:"bytes"`
		Stop      string                `json:"stop"`
		Cursor    string                `json:"cursor"`
	}
	get := func(ctx context.Context, q url.Values) trace {
		t.Helper()
		rec := env.inRunWith(ctx, "viewer", "/api/v1/knowledge/repos/1/trace?"+q.Encode())
		var out trace
		if rec.Code != http.StatusOK {
			t.Fatalf("%v: %d %s", q, rec.Code, rec.Body.String())
		}
		decode(t, rec, &out)
		return out
	}
	start := url.Values{"direction": {"back"}, "path": {"pool"}}
	defer func(n int, b int64, d time.Duration) { traceMaxIntervals, traceMaxBytes, traceMaxDuration = n, b, d }(traceMaxIntervals, traceMaxBytes, traceMaxDuration)

	// Bytes first, on an empty cache: the first interval and its trees for the path filter are fetched,
	// and that is already over a limit of one byte.
	env.module.traceIntervals = 5
	traceMaxBytes = 1
	out := get(t.Context(), start)
	if out.Stop != "limit_bytes" || len(out.Intervals) != 1 || out.Cursor != "" || out.Bytes == 0 {
		t.Fatalf("bytes: %+v", out)
	}
	// Exhaust the budget even when the first check falls on the clock tick that started the trace.
	traceMaxBytes, traceMaxDuration = 64<<20, 0
	if out = get(t.Context(), start); out.Stop != "limit_time" || len(out.Intervals) != 0 || out.Cursor != "" {
		t.Fatalf("time: %+v", out)
	}
	traceMaxDuration = 10 * time.Minute

	// Until found, into the interval limit.
	env.module.traceIntervals = 1
	traceMaxIntervals = 3
	out = get(t.Context(), start)
	answers[out.Cursor] = "until_found"
	for out.Stop == "batch" {
		out = get(t.Context(), url.Values{"cursor": {out.Cursor}})
	}
	if out.Stop != "limit_intervals" || out.Looked != 3 || out.Cursor != "" {
		t.Fatalf("until found: %+v", out)
	}
	traceMaxIntervals = 40

	// A batch of three under a deadline that leaves no room for a second interval: one interval a
	// call, the cursor going on without an answer until the batch is done, then not without one.
	env.module.traceIntervals = 3
	short := func() context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), traceDeadlineMargin-time.Second)
		t.Cleanup(cancel)
		return ctx
	}
	out = get(short(), start)
	for i := 0; i < 2; i++ {
		if out.Stop != "pause" || len(out.Intervals) != 1 || out.Cursor == "" {
			t.Fatalf("paused call %d: %+v", i, out)
		}
		out = get(short(), url.Values{"cursor": {out.Cursor}})
	}
	if out.Stop != "batch" || out.Looked != 3 {
		t.Fatalf("the end of the batch: %+v", out)
	}
	if rec := env.inRun("viewer", "/api/v1/knowledge/repos/1/trace?"+url.Values{"cursor": {out.Cursor}}.Encode()); !strings.Contains(rec.Body.String(), "knowledge.trace_needs_answer") {
		t.Fatalf("past the batch without an answer: %d %s", rec.Code, rec.Body.String())
	}
}

// An interval with more hits than are listed keeps those matching more of what was asked, then the
// newest, and counts the rest.
func TestRankHits(t *testing.T) {
	now := time.Now()
	var hits []TraceHit
	for i := range 12 {
		hits = append(hits, TraceHit{Hash: fmt.Sprint(i), Time: now.Add(time.Duration(i) * time.Minute), Matched: []string{"path"}})
	}
	hits[0].Matched = []string{"keyword", "path"} // the oldest, but it also names the keyword
	kept, more := rankHits(hits)
	if more != 2 || len(kept) != 10 || kept[0].Hash != "0" || kept[1].Hash != "11" || kept[9].Hash != "3" {
		t.Fatalf("kept %v, %d more", kept, more)
	}
}
