package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/llm/llmtest"
	"picus/internal/pages"
	"picus/internal/telemetry"
)

func TestDisplayLifecycle(t *testing.T) {
	step := func(n int, body string) agent.Step {
		return agent.Step{ID: int64(n), Seq: n, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(body)}
	}
	first := step(1, `{"panel_id":"latency","components":[{"id":"root","component":"Chart","title":"old"}]}`)
	revised := step(2, `{"panel_id":"latency","components":[{"id":"root","component":"Chart","title":"fixed"}]}`)
	failed := first
	failed.Status = agent.StepError
	failed.ID = 3
	a := step(4, `{"components":[{"id":"root","component":"Chart","title":"A"}]}`)
	b := step(5, `{"components":[{"id":"root","component":"Row","children":["x"]},{"id":"x","component":"Chart","title":"A"}]}`)
	c := step(6, `{"components":[{"id":"root","component":"Chart","title":"B"}]}`)
	panels := finalUIPanels([]agent.Step{first, a, revised, failed, b, c})
	if len(panels) != 3 || panels[0].step.ID != 2 || panels[1].step.ID != 4 || panels[2].step.ID != 6 {
		t.Fatal("revision, comparison or duplicate handling diverged")
	}
	forged := step(7, `{"presentation":{"version":1},"components":[]}`)
	if strings.Contains(string(publicStep(forged).Arguments), "presentation") {
		t.Fatal("accepted model evidence")
	}
}
func TestReportFiguresFollowVisibleTree(t *testing.T) {
	a := map[string]any{"id": "a", "component": "Chart", "kind": "progress", "value": 0}
	b := map[string]any{"id": "b", "component": "Sparkline", "values": []int{0, 1}}
	root := map[string]any{"id": "root", "component": "Column", "children": []string{"b", "a"}}
	p := uiPanel{args: uiRecord{Components: []map[string]any{a, root, b}}}
	if got := p.reportFigures(); len(got) != 2 || got[0]["id"] != "b" || got[1]["id"] != "a" {
		t.Fatalf("wrong order: %v", got)
	}
	p.args.Data = map[string]any{"rows": []any{map[string]any{"title": "CPU"}, map[string]any{"title": "RAM"}}}
	b["label"] = map[string]any{"@path": "title"}
	root["children"] = map[string]any{"componentId": "b", "path": "/rows"}
	p.args.Components = []map[string]any{root, b}
	if got := p.reportFigures(); len(got) != 2 || got[0]["label"] != "CPU" || got[1]["label"] != "RAM" {
		t.Fatalf("template labels: %v", got)
	}
	p.args.Components = []map[string]any{a, root, b}
	root["children"] = []string{"a"}
	if got := p.reportFigures(); len(got) != 0 {
		t.Fatal("published a malformed tree with hidden figures")
	}
}

func TestLateStopDoesNotCancelNewReply(t *testing.T) {
	var r replies
	old, cancelOld := context.WithCancelCause(context.Background())
	a := r.track(42, 1, cancelOld)
	r.bind(a, 1)
	r.untrack(a)
	cancelOld(nil)
	current, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	b := r.track(42, 1, cancel)
	defer r.untrack(b)
	r.bind(b, 2)
	r.stopMessage(42, 1)
	if old.Err() == nil || current.Err() != nil {
		t.Fatal("stale stop affected current reply")
	}
	r.stopMessage(42, 2)
	if current.Err() == nil {
		t.Fatal("matching stop did not cancel")
	}
}

// The same masked evidence must reach the stream, reload and converted report,
// including the chart-only reply case. The test server counts every source read.
func TestDisplayReplayAndConversion(t *testing.T) {
	setup(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var reads atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		end, _ := strconv.ParseInt(r.FormValue("end"), 10, 64)
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"service":"demo"},"values":[[%d,"0"],[%d,"19.25"]]}]}}`, end-15, end)
	}))
	defer source.Close()
	engine := agent.New(testPool, log)
	m := New(testPool, testModels, engine, agent.Toolbox{}, log)
	m.UseMetrics(telemetry.New(config.Config{Components: []config.Component{{Name: "Prometheus", URL: source.URL, Label: source.URL}}}, log))
	service := pages.New(testPool, log, 180, 20)
	m.UsePages(service)
	prev := testServer
	testServer = httptest.NewServer(httpapi.New(auth.NewService(testPool), config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}}, "test", fstest.MapFS{}, log, testPool.Ping, m, service))
	t.Cleanup(func() { testServer.Close(); testServer = prev })
	conv := newConversation(t, "olivia")
	const args = `{"components":[{"id":"root","component":"Chart","title":"Traffic","kind":"line","query":"up","range":"1h","legend":"{{service}}"}]}`
	testModels.set(llmtest.NewScripted(llmtest.Tools(llmtest.Call("", showUITool, args)), llmtest.Text("流量已核对。")))
	events := chat(t, "olivia", conv.ID, "检查流量", nil)
	reply := donePayload(t, events)
	streamOK := false
	for _, event := range events {
		if event.Name == "step_end" && strings.Contains(string(event.Data), "19.25") {
			streamOK = true
		}
	}
	if !streamOK || reads.Load() != 1 || reply.RunID == nil {
		t.Fatalf("missing stream evidence, reads=%d steps=%+v", reads.Load(), reply.Steps)
	}
	_, msgs := detail(t, "olivia", conv.ID)
	var found bool
	for _, s := range *msgs[len(msgs)-1].Steps {
		if isDisplayStep(s) && strings.Contains(string(s.Arguments), "19.25") {
			found = true
		}
	}
	if !found {
		t.Fatal("replay missing frozen points")
	}
	var saved bool
	if err := testPool.QueryRow(t.Context(), `SELECT presentation IS NOT NULL AND NOT (arguments::jsonb ? 'presentation') FROM agent_steps WHERE run_id=$1 AND name='show_ui'`, *reply.RunID).Scan(&saved); err != nil || !saved {
		t.Fatalf("evidence isolation: %v", err)
	}
	for _, status := range []string{statusComplete, statusFailed} {
		visual := Message{ID: reply.ID, Role: "assistant", Status: status, RunID: reply.RunID}
		if status == statusFailed {
			visual.Content = "unfinished draft"
		}
		turns, err := m.renderHistory(t.Context(), []Message{visual}, 0, true)
		if err != nil || len(turns) != 1 || len(turns[0].messages) != 1 {
			t.Fatalf("missing visual history: %v", err)
		}
		note := turns[0].messages[0].Text
		if !strings.Contains(note, showUITool) || strings.Contains(note, "19.25") || strings.Contains(note, "unfinished") {
			t.Fatal("visual history must contain only the display summary")
		}
	}
	path := fmt.Sprintf("/api/v1/assistant/conversations/%d/report", conv.ID)
	status, raw := api(t, "olivia", "POST", path, map[string]any{"template_key": pages.GeneralAnalysisKey, "message_id": reply.ID})
	if status != http.StatusCreated {
		t.Fatalf("convert %d: %s", status, raw)
	}
	receipt := decode[pages.Receipt](t, raw)
	status, raw = api(t, "olivia", "GET", fmt.Sprintf("/api/v1/pages/%d/versions/%d", receipt.PageID, receipt.Version), nil)
	if status != 200 || !strings.Contains(string(raw), "19.25") || !strings.Contains(string(raw), "window_start") || reads.Load() != 1 {
		t.Fatalf("lost snapshot or repeated query %d %s", status, raw)
	}
}
