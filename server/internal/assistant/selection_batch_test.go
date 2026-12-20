package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/llm/llmtest"
)

func selectionPanels(args, presentation string) []uiPanel {
	return finalUIPanels([]agent.Step{{ID: 9, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(args), Presentation: json.RawMessage(presentation)}})
}

func TestUISelectionComponent(t *testing.T) {
	for _, tc := range []struct{ component, field, want string }{
		{`"Chart","kind":"bar","items":[{"label":"omit","value":2},{"label":"b","value":9007199254740993}]`, "items", "9007199254740993"},
		{`"Chart","kind":"stacked_bar","items":[{"label":"omit","value":2},{"label":"b","value":0.012345}]`, "items", "0.012345"},
		{`"Chart","kind":"pie","items":[{"label":"omit","value":2},{"label":"b","value":3}]`, "items", `"value":3`},
		{`"Chart","kind":"donut","items":[{"label":"omit","value":2},{"label":"b","value":3}]`, "items", `"value":3`},
		{`"Chart","kind":"heatmap","points":[{"x":"omit","y":1,"value":3},{"x":1740000000000,"y":2,"value":4}]`, "points", "1740000000000"},
		{`"Chart","kind":"scatter","points":[{"x":1,"y":1,"label":"omit"},{"x":1740000000000,"y":2}]`, "points", "1740000000000"},
		{`"Chart","kind":"sankey","links":[{"from":"omit","to":"b","value":1},{"from":"b","to":"c","value":2}]`, "links", `"to":"c"`},
		{`"Chart","kind":"gauge","value":3.14159`, "", "3.14159"},
		{`"Chart","kind":"progress","value":0.86`, "", "0.86"},
		{`"Sparkline","values":[1,2,3]`, "values", `"values":[2]`},
		{`"BarList","items":[{"label":"omit","value":1},{"label":"shown","value":3}],"limit":1`, "items", "shown"},
		{`"KeyValue","items":[{"label":"omit","value":1},{"label":"shown","value":null}]`, "items", `"value":null`},
		{`"Diagram","nodes":[{"id":"omit","label":"omit"},{"id":"b","label":"shown"}],"edges":[{"from":"omit","to":"b"}]`, "nodes", "shown"},
		{`"Diagram","nodes":[{"id":"a","label":"omit"},{"id":"b","label":"B"},{"id":"c","label":"C"}],"edges":[{"from":"a","to":"b"},{"from":"b","to":"c"}]`, "edges", `"to":"c"`},
		{`"Timeline","items":[{"time":"01","title":"omit"},{"time":"02","title":"shown"}]`, "events", "shown"},
		{`"Steps","items":[{"title":"omit"},{"title":"shown"}]`, "items", "shown"},
		{`"Stat","label":"shown","value":{"@path":"/observed"}`, "", "4.75"},
		{`"Badge","text":"shown"`, "", "shown"},
		{`"Topology","focus":"payments"`, "", "payments"},
		{`"Timeline","incident":24`, "", `"incident":24`},
		{`"IncidentCard","incident":24`, "", `"incident":24`},
		{`"Text","text":"shown"`, "", "shown"},
		{`"Callout","text":"shown"`, "", "shown"},
		{`"CodeBlock","code":"shown"`, "", "shown"},
		{`"Summary","title":"shown"`, "", "shown"},
	} {
		args := `{"components":[{"id":"root","component":` + tc.component + `}],"data":{"observed":4.75,"hidden":"omit"}}`
		s := uiSelection{Kind: "component", MessageID: 3, StepID: 9, ComponentID: "root", Field: tc.field}
		if s.Field != "" {
			s.Rows = rowIndices{1}
		}
		data, err := s.resolve(selectionPanels(args, ""))
		if !s.valid() || err != nil || !strings.Contains(string(data), tc.want) || strings.Contains(string(data), "omit") || strings.Contains(string(data), "@path") {
			t.Errorf("%s -> %s: %v", tc.component, data, err)
		}
	}
}

func TestUISelectionVisibleComponentsOnly(t *testing.T) {
	s := uiSelection{Kind: "component", MessageID: 1, StepID: 9, ComponentID: "root"}
	for _, args := range []string{
		`{"components":[{"id":"root","component":"TextField","label":"hidden","variant":"obscured","value":"hidden"}]}`,
		`{"components":[{"id":"root","component":"Button","child":"label","action":{"event":{"name":"submit","userMessage":"hidden"}}},{"id":"label","component":"Text","text":"click"}]}`,
		`{"components":[{"id":"root","component":"Stat","label":"metric","value":{"@path":"/secret"}}],"data":{"secret":{"hidden":"value"}}}`,
		`{"components":[{"id":"root","component":"Stat","label":"metric","value":[{"hidden":"value"}]}]}`,
		`{"components":[{"id":"root","component":"Chart","kind":"line","query":"up"}]}`,
	} {
		if _, err := s.resolve(selectionPanels(args, "")); !errors.Is(err, errSelectionInvalid) {
			t.Fatalf("accepted %s", args)
		}
	}
	bars := selectionPanels(`{"components":[{"id":"root","component":"BarList","limit":1,"items":[{"label":"hidden","value":1},{"label":"shown","value":2}]}]}`, "")
	if data, err := s.resolve(bars); err != nil || strings.Contains(string(data), "hidden") || !strings.Contains(string(data), "shown") {
		t.Fatalf("unexpected bar selection %s: %v", data, err)
	}
	s.Rows = rowIndices{0}
	for _, field := range []string{"items", "points", "series"} {
		s.Field = field
		if _, err := s.resolve(bars); !errors.Is(err, errSelectionInvalid) {
			t.Fatalf("accepted hidden or invalid field %s", field)
		}
	}
	s.Rows, s.Field, s.ComponentID = nil, "", "label"
	template := `{"components":[{"id":"root","component":"List","children":{"componentId":"label","path":"/rows"}},{"id":"label","component":"Text","text":{"@path":"name"}}],"data":{"rows":[{"name":"one"},{"name":"two"}]}}`
	if _, err := s.resolve(selectionPanels(template, "")); !errors.Is(err, errSelectionInvalid) {
		t.Fatal("accepted ambiguous template")
	}
	if data, err := s.resolve(selectionPanels(strings.Replace(template, `,{"name":"two"}`, "", 1), "")); err != nil || !strings.Contains(string(data), "one") {
		t.Fatalf("single visible binding: %s %v", data, err)
	}
}

func TestUISelectionSeries(t *testing.T) {
	const snap = `{"version":1,"snapshots":{"root":{"start":100,"end":1000,"query":"up","source":"Prometheus","items":[{"labels":{"service":"first"},"points":[[100000,10],[1000000,1.235]]},{"labels":{"service":"second"},"points":[[100000,5],[1000000,4]]}]}}}`
	from, to := int64(100000), int64(100000)
	for _, kind := range []string{"line", "area", "heatmap", "bar", "stacked_bar", "pie", "donut", "BarList", "Sparkline"} {
		component := `"Chart","kind":"` + kind + `"`
		if kind == "BarList" || kind == "Sparkline" {
			component = `"` + kind + `"`
		}
		args := `{"components":[{"id":"root","component":` + component + `,"query":"up","range":"15m"}]}`
		presentation := snap
		if kind == "Sparkline" {
			presentation = strings.Replace(snap, `,{"labels":{"service":"second"},"points":[[100000,5],[1000000,4]]}`, "", 1)
		}
		panels := selectionPanels(args, presentation)
		s := uiSelection{MessageID: 2, StepID: 9, ComponentID: "root", Kind: "component", Field: "series", Rows: rowIndices{0}}
		if data, err := s.resolve(panels); err != nil || !strings.Contains(string(data), "first") || strings.Contains(string(data), "second") {
			t.Fatalf("series %s %s: %v", kind, data, err)
		}
		s.Kind, s.Field, s.Rows, s.FromMS, s.ToMS = "chart", "", nil, &from, &to
		data, err := s.resolve(panels)
		if kind == "line" || kind == "area" || kind == "heatmap" || kind == "Sparkline" {
			if err != nil || !strings.Contains(string(data), "[100000,10]") || strings.Contains(string(data), "1.235") {
				t.Fatalf("time range %s %s: %v", kind, data, err)
			}
		} else if !errors.Is(err, errSelectionInvalid) {
			t.Fatalf("accepted time range for %s", kind)
		}
	}
}

func TestUISelectionMixedTableWindowAndQuote(t *testing.T) {
	const table = `{"components":[{"id":"root","component":"Table","columns":["service"],"rows":[["unselected"],["checkout"],["ledger"]]}]}`
	const plot = `{"components":[{"id":"root","component":"Chart","kind":"area","query":"up","range":"15m"}]}`
	const snapshot = `{"version":1,"snapshots":{"root":{"start":100,"end":1000,"query":"up","source":"Prometheus","items":[{"labels":{"service":"checkout"},"points":[[100000,10],[500000,3.125],[900000,4],[1000000,9]]}]}}}`
	from, to := int64(500000), int64(900000)
	quote := "peak"
	request := sendRequest{Selections: []uiSelection{
		{MessageID: 213, StepID: 9, ComponentID: "root", Kind: "table", Rows: rowIndices{1, 2}},
		{MessageID: 211, StepID: 9, ComponentID: "root", Kind: "chart", FromMS: &from, ToMS: &to},
		{MessageID: 211, Kind: "message", Quote: &quote},
	}}
	history := []Message{{ID: 211, Role: "assistant", Status: statusComplete, Content: "peak outside-quote"}}
	stored, err := request.attachment(history, func(id int64) ([]uiPanel, error) {
		if id == 213 {
			return selectionPanels(table, ""), nil
		}
		return selectionPanels(plot, snapshot), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	prefix := Message{references: stored.References}.contextPrefix(nil)
	for _, expected := range []string{"checkout", "ledger", "[500000,3.125]", "[900000,4]", "peak"} {
		if !strings.Contains(prefix, expected) {
			t.Fatalf("missing selected value %s", expected)
		}
	}
	for _, excluded := range []string{"unselected", "[100000,10]", "[1000000,9]", "outside-quote"} {
		if strings.Contains(prefix, excluded) {
			t.Fatalf("unexpected value outside selection %s", excluded)
		}
	}
}

func TestUISelectionBatch(t *testing.T) {
	const args = `{"components":[{"id":"root","component":"KeyValue","items":[{"label":"one","value":1},{"label":"two","value":2}]}]}`
	calls := 0
	load := func(id int64) ([]uiPanel, error) {
		calls++
		if id != 2 {
			t.Fatal("queried unrelated message")
		}
		return selectionPanels(args, ""), nil
	}
	quote := "exact </ui_selection>\nreference"
	prior := []Message{{ID: 1, Role: "user", Status: statusComplete, Content: "omitted " + quote}, {ID: 2, Role: "assistant", Status: statusComplete, Content: "reply"}, {ID: 3, Role: "assistant", Status: statusFailed, Content: "draft"}}
	one := uiSelection{MessageID: 2, StepID: 9, ComponentID: "root", Kind: "component", Field: "items", Rows: rowIndices{1, 0}}
	two := one
	two.Rows = rowIndices{0, 1}
	third := one
	third.Rows = rowIndices{1}
	message := uiSelection{MessageID: 1, Kind: "message", Quote: &quote}
	req := sendRequest{Selections: []uiSelection{one, message, two, third, {MessageID: 2, Kind: "message"}}}
	stored, err := req.attachment(prior, load)
	if err != nil || calls != 1 || len(stored.References) != 4 || stored.References[0].Ref.Rows[0] != 1 {
		t.Fatalf("batch result %+v calls=%d err=%v", stored, calls, err)
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	var restored storedContext
	if err = json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	prefix := Message{references: restored.References}.contextPrefix(nil)
	if strings.Count(prefix, "</ui_selection>") != 1 || strings.Count(prefix, "exact") != 1 || strings.Contains(prefix, "omitted") || !strings.Contains(prefix, `"text":"reply"`) {
		t.Fatalf("invalid framed quotes %s", prefix)
	}
	badQuote := "Exact"
	for _, bad := range []uiSelection{{Kind: "message", MessageID: 3}, {Kind: "message", MessageID: 4}, {Kind: "message", MessageID: 1, Quote: &badQuote}, {Kind: "message", MessageID: 1, StepID: 9}, {Kind: "component", MessageID: 2, ComponentID: "root", StepID: 9, Rows: rowIndices{1}}, {Kind: "component", MessageID: 2, ComponentID: "root", StepID: 9, Field: "items", Rows: rowIndices{2}}} {
		if a, err := (sendRequest{Selections: []uiSelection{message, bad}}).attachment(prior, load); a != nil || !errors.Is(err, errSelectionInvalid) {
			t.Fatalf("accepted invalid mixed batch %+v", bad)
		}
	}
	if _, err := (sendRequest{Selection: &one, Selections: []uiSelection{message}}).attachment(prior, load); !errors.Is(err, errSelectionInvalid) {
		t.Fatal("accepted conflicting protocols")
	}
	if _, err := (sendRequest{Selections: make([]uiSelection, 33)}).attachment(prior, load); !errors.Is(err, errSelectionTooLarge) {
		t.Fatal("accepted too many references")
	}
	large := sendRequest{}
	for i := int64(4); i < 8; i++ {
		prior = append(prior, Message{ID: i, Role: "assistant", Status: statusComplete, Content: strings.Repeat("x", 12500)})
		large.Selections = append(large.Selections, uiSelection{MessageID: i, Kind: "message"})
	}
	if data, err := large.attachment(prior, load); data != nil || !errors.Is(err, errSelectionTooLarge) {
		t.Fatal("accepted oversized batch")
	}
}

func TestUISelectionBatchOwnershipAndRetry(t *testing.T) {
	setup(t)
	conv := newConversation(t, "alice")
	other := newConversation(t, "alice")
	const table = `{"components":[{"id":"root","component":"Table","columns":["service"],"rows":[["omit-entry"],["chosen-entry"]]}]}`
	const plot = `{"components":[{"id":"root","component":"Chart","kind":"bar","items":[{"label":"omit-bar","value":0},{"label":"chosen-bar","value":0.00056789}]}]}`
	model := llmtest.NewScripted(llmtest.Tools(llmtest.Call("", showUITool, table)), llmtest.Text("table answer"), llmtest.Tools(llmtest.Call("", showUITool, plot)), llmtest.Text("plot answer"), llmtest.Fail(errors.New("retry")), llmtest.Text("done"))
	testModels.set(model)
	display := func(prompt string) uiSelection {
		source := donePayload(t, chat(t, "alice", conv.ID, prompt, nil))
		for _, step := range *source.Steps {
			if isDisplayStep(step) {
				return uiSelection{MessageID: source.ID, StepID: step.ID, ComponentID: "root", Kind: "table", Rows: rowIndices{1}}
			}
		}
		t.Fatal("missing source display")
		return uiSelection{}
	}
	a, b := display("show table"), display("show plot")
	b.Kind, b.Field = "component", "items"
	_, history := detail(t, "alice", conv.ID)
	quote := "show table"
	user := uiSelection{MessageID: history[0].ID, Kind: "message", Quote: &quote}
	reply := uiSelection{MessageID: b.MessageID, Kind: "message"}
	mismatch := b
	mismatch.StepID = a.StepID
	for _, tc := range []struct {
		who    string
		id     int64
		refs   []uiSelection
		status int
	}{
		{"bob", conv.ID, []uiSelection{a, b}, http.StatusNotFound},
		{"alice", other.ID, []uiSelection{reply, user}, http.StatusBadRequest},
		{"alice", other.ID, []uiSelection{a, b}, http.StatusBadRequest},
		{"alice", conv.ID, []uiSelection{user, a, mismatch}, http.StatusBadRequest},
	} {
		status, _ := api(t, tc.who, "POST", fmt.Sprintf("/api/v1/assistant/conversations/%d/messages", tc.id), map[string]any{"content": "compare", "selections": tc.refs})
		if status != tc.status {
			t.Fatalf("got %d want %d", status, tc.status)
		}
	}
	if _, after := detail(t, "alice", conv.ID); len(after) != 4 {
		t.Fatal("mixed invalid request wrote messages")
	}
	events := chat(t, "alice", conv.ID, "compare", map[string]any{"selections": []uiSelection{user, a, b, reply, a}})
	start := decode[struct {
		User Message `json:"user_message"`
	}](t, events[0].Data)
	if len(start.User.Selections) != 4 || start.User.Selections[2].StepID != b.StepID || start.User.Selection != nil || donePayload(t, events).Status != statusFailed {
		t.Fatalf("bad multi-selection start %+v", start.User)
	}
	if donePayload(t, streamPost(t, "alice", conv.ID, "retry", map[string]any{})).Status != statusComplete {
		t.Fatal("retry failed")
	}
	_, history = detail(t, "alice", conv.ID)
	if len(history) != 6 || len(history[4].Selections) != 4 || history[4].Selections[0].Quote == nil || *history[4].Selections[0].Quote != quote || history[4].Content != "compare" {
		t.Fatal("selection history changed")
	}
	requests := model.Requests()
	if len(requests) != 6 {
		t.Fatalf("unexpected number of model calls: %d", len(requests))
	}
	for _, request := range requests[4:] {
		text := request.Messages[len(request.Messages)-1].Text
		for _, want := range []string{"show table", "chosen-entry", "chosen-bar", "plot answer"} {
			if !strings.Contains(text, want) || strings.Contains(text, "omit-entry") || strings.Contains(text, "omit-bar") {
				t.Fatalf("selection data mismatch for %s", want)
			}
		}
	}
}

func TestPartialDisplayDoesNotExposeFailedSeriesViaParentOrMessage(t *testing.T) {
	const raw = `{"components":[
        {"id":"root","component":"Summary","title":"Overview","children":["bad","ok"]},
        {"id":"bad","component":"Chart","kind":"line","query":"unavailable"},
        {"id":"ok","component":"Stat","label":"visible","value":0}
    ]}`
	// Even a contradictory record with both a failure and an otherwise
	// usable snapshot must never offer the failed figure as evidence.
	const evidence = `{"version":1,"failures":{"bad":"query_failed"},"snapshots":{"bad":{"start":100,"end":3700,"query":"unavailable","source":"Prometheus","items":[{"labels":{},"points":[[100000,42]]}]}}}`
	panels := selectionPanels(raw, evidence)
	q := uiSelection{MessageID: 7, StepID: 9, Kind: "component", ComponentID: "bad"}
	if _, err := q.resolve(panels); !errors.Is(err, errSelectionInvalid) {
		t.Fatal("selected a failed snapshot")
	}
	q.ComponentID = "root"
	data, err := q.resolve(panels)
	if err != nil || string(data) != `{"component":"Summary","title":"Overview"}` {
		t.Fatalf("parent included child data: %s, %v", data, err)
	}
	steps := []agent.Step{panels[0].step}
	msg := Message{ID: 7, Role: "assistant", Status: statusComplete, Content: "Available text", Steps: &steps}
	ref := uiSelection{MessageID: 7, Kind: "message"}
	data, err = ref.message([]Message{msg})
	if err != nil || string(data) != `{"role":"assistant","text":"Available text"}` {
		t.Fatalf("message included child data: %s, %v", data, err)
	}
}
