package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/gitfetch"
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

// The scripted end-to-end case of version tracing, offline: a release line where a function went
// in at 1.0.2 and was fixed at 1.0.5, with the fix backported to the newer line. Starting at 1.0.4,
// tracing back finds the commit that brought it in, two intervals at a time with a cursor, and
// stops at the start of the line; tracing forward finds the fix, the smallest upgrade on the line
// and the backport by its PR number. The cursor is the initiator's alone and cannot be forged.
func TestTraceVersionsEndToEnd(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	env.module.traceIntervals = 2
	cache, err := gitfetch.OpenCache(filepath.Join(t.TempDir(), historyCacheDir), gitfetch.DefaultPerSource, gitfetch.DefaultTotal)
	if err != nil {
		t.Fatal(err)
	}
	env.module.history, env.module.historyCache = gitfetch.New(cache, gitfetch.DefaultLimits), cache
	s := gitfetchtest.New(t, gitfetchtest.Options{})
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
	call := func(user string, q url.Values) (trace, *http.Response) {
		t.Helper()
		rec := env.do(user, http.MethodGet, "/api/v1/knowledge/repos/1/trace?"+q.Encode(), nil, "")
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
// lets the next cursors go on without asking, stop refuses. The same cursor from the console itself
// is the person's own request.
func TestTraceNeedsTheAnswer(t *testing.T) {
	env := newTestEnv(t)
	env.startRepoSync()
	env.module.traceIntervals = 1
	cache, err := gitfetch.OpenCache(filepath.Join(t.TempDir(), historyCacheDir), gitfetch.DefaultPerSource, gitfetch.DefaultTotal)
	if err != nil {
		t.Fatal(err)
	}
	env.module.history, env.module.historyCache = gitfetch.New(cache, gitfetch.DefaultLimits), cache
	answers := fakeAnswers{}
	env.module.UseQuestions(answers)
	s := gitfetchtest.New(t, gitfetchtest.Options{})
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
		req := httptest.NewRequest(http.MethodGet, "/api/v1/knowledge/repos/1/trace?"+q.Encode(), nil)
		req = req.WithContext(agent.WithRunID(req.Context(), 42))
		req.AddCookie(env.sessions["viewer"])
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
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
	var console trace
	decode(t, env.do("viewer", http.MethodGet, "/api/v1/knowledge/repos/1/trace?"+url.Values{"cursor": {again.Cursor}}.Encode(), nil, ""), &console)
	if console.Stop != "batch" {
		t.Fatalf("from the console: %+v", console)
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
