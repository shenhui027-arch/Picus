package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/telemetry"
)

func TestBoundDerivationReplaysFilteredEvidence(t *testing.T) {
	const result = `{"source":"operational-prom","query":"queue_depth","mode":"range","window":{"start":"2026-12-21T01:00:00Z","end":"2026-12-21T02:00:00Z"},"series_total":3,"series_shown":3,"series":[
	{"labels":{"cluster":"prod","namespace":"ns","pod":"cart"},"unit":"requests","avg":15,"points":10},
	{"labels":{"cluster":"prod","namespace":"ns","pod":"db"},"unit":"requests","avg":5,"points":10},
	{"labels":{"cluster":"other","namespace":"ns","pod":"cart"},"unit":"requests","avg":100,"points":10}]}`
	src := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E4", Name: "query_promql", FullResult: result}
	const raw = `{"components":[
	{"id":"root","component":"Column","children":["table","plot","scalar","values"]},
	{"id":"table","component":"Table","source":"E4","filter":{"cluster":"prod"},"aggregate":"share"},
	{"id":"plot","component":"Chart","kind":"pie","source":"E4","metric":"avg","filter":{"cluster":"prod"}},
	{"id":"scalar","component":"Stat","label":"Mean","source":"E4","filter":{"cluster":"prod"},"aggregate":"avg"},
	{"id":"values","component":"KeyValue","source":"E4","filter":{"cluster":"prod"},"aggregate":"sum"}]}`
	res, err := (&showing{}).tool().RunWithSteps(t.Context(), auth.User{}, json.RawMessage(raw), []agent.Step{src})
	if err != nil {
		t.Fatal(err)
	}
	step := agent.Step{ID: 27, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(raw), Presentation: res.Presentation}
	out := displayStep(step)
	if strings.Contains(string(out.Arguments), "other") || strings.Contains(string(out.Arguments), "source_datasets") || strings.Contains(string(out.Arguments), "operational-prom") {
		t.Fatalf("leaked hidden input: %s", out.Arguments)
	}
	panels := finalUIPanels([]agent.Step{step})
	if len(panels) != 1 {
		t.Fatalf("lost frozen figure: %s", res.Presentation)
	}
	p := panels[0]
	var saved uiPresentation
	if json.Unmarshal(res.Presentation, &saved) != nil || len(saved.Frozen) != 1 || len(saved.Materialized) != 0 {
		t.Fatal("the views must share one frozen source")
	}
	b, pie, scalar := p.evidence.Bindings["table"], p.evidence.Bindings["plot"], p.evidence.Bindings["scalar"]
	start := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC).Unix()
	if len(b.DatasourceID) != 64 || b.Start != start || b.End != start+3600 || b.Ref != "E4" || b.Inputs != 2 || b.Filter["cluster"] != "prod" ||
		b.Origin != "derived" || b.Unit != "%" || b.Denominator == nil || *b.Denominator != 20 || pie.Denominator == nil || *pie.Denominator != 20 ||
		scalar.Denominator == nil || *scalar.Denominator != 2 || !slices.Equal(b.RowKeys, pie.RowKeys) ||
		b.RowKeys[0] != `{"cluster":"prod","namespace":"ns","pod":"cart"}` {
		t.Fatalf("incorrect provenance: %+v %+v %+v", b, pie, scalar)
	}
	rows := p.args.Components[1]["rows"].([]any)
	if rows[0].([]any)[1] != 75.0 || rows[1].([]any)[1] != 25.0 || p.args.Components[3]["value"] != 10.0 || !strings.Contains(string(out.Arguments), "20 requests") {
		t.Fatalf("wrong result %s", out.Arguments)
	}
	for _, tamper := range []string{strings.Replace(raw, "prod", "other", 1), strings.Replace(raw, "share", "max", 1), strings.Replace(raw, "E4", "E5", 1)} {
		step.Arguments = json.RawMessage(tamper)
		if len(finalUIPanels([]agent.Step{step})) != 0 || strings.Contains(string(displayStep(step).Arguments), "source_datasets") {
			t.Fatal("replayed a mismatched transform")
		}
	}
	step.Arguments = json.RawMessage(raw)
	step.Presentation = json.RawMessage(strings.Replace(string(res.Presentation), `"denominator":20`, `"denominator":21`, 1))
	if len(finalUIPanels([]agent.Step{step})) != 0 {
		t.Fatal("replayed a forged denominator")
	}
	saved.Frozen = nil
	step.Presentation, _ = json.Marshal(saved)
	if len(finalUIPanels([]agent.Step{step})) != 0 {
		t.Fatal("replayed missing source inputs")
	}
}

func TestBoundPieRechecksCommonEndpoint(t *testing.T) {
	args := checkedUI(t, `{"components":[{"id":"root","component":"Chart","kind":"pie","query":"up"}]}`)
	read := func(context.Context, string, int64, int64, int) ([]telemetry.RangeSeries, error) {
		return []telemetry.RangeSeries{
			{Labels: map[string]string{"job": "a"}, Points: [][2]any{{int64(4000000), 0.0}}},
			{Labels: map[string]string{"job": "b"}, Points: [][2]any{{int64(4000000), 3.0}}},
		}, nil
	}
	s := &showing{metrics: uiSnapshotTurn{read: read, end: 4000, windows: make(map[uiWindow]uiSnapshot), units: make(map[string]string)}}
	result, _, err := s.snapshotUI(t.Context(), auth.User{}, args)
	var p uiPresentation
	if err != nil || json.Unmarshal(result, &p) != nil {
		t.Fatalf("failed to capture pie: %s %v", result, err)
	}
	snap := p.Snapshots["root"]
	if snap.Denominator == nil || *snap.Denominator != 3 {
		t.Fatal("denominator lost", string(result))
	}
	*snap.Denominator = 4
	if validateSnapshotSeries("Chart", "pie", "", snap) == nil {
		t.Fatal("accepted wrong denominator")
	}
}

func TestBoundDerivationRejectsUnverifiableClaims(t *testing.T) {
	const window = `"window":{"start":"2026-12-21T01:00:00Z","end":"2026-12-21T02:00:00Z"}`
	const logs = `{` + window + `,"total":10,"levels":[{"level":"error","count":3},{"level":"info","count":7}]}`
	const chart = `{"components":[{"id":"root","component":"Chart","kind":"donut","source":"E1","metric":"levels"}]}`
	const prom = `{"mode":"range","query":"rate(x[5m])",` + window + `,"series":[{"labels":{"pod":"a"},"avg":0,"unit":"ms"},{"labels":{"pod":"b"},"avg":5,"unit":"ms"}]}`
	table := `{"components":[{"id":"root","component":"Table","source":"E1"}]}`
	check := func(raw, tool, result string, valid bool) {
		t.Helper()
		step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: tool, Ref: "E1", FullResult: result}
		_, errs := bindDisplay(json.RawMessage(raw), []agent.Step{step})
		if (len(errs) == 0) != valid {
			t.Fatalf("expected valid=%v, got %v for %s / %s", valid, errs, raw, result)
		}
	}
	check(chart, "log_stats", logs, true)
	for _, bad := range []string{
		strings.Replace(logs, `"total":10`, `"total":11`, 1),
		strings.Replace(logs, "info", "error", 1),
		strings.Replace(logs, "01:00", "03:00", 1),
		strings.Replace(logs, window, `"truncated":true`, 1),
		strings.Replace(logs, window, `"missing":true`, 1),
		`{` + window + `,"levels":[{"level":"info","count":0}]}`,
	} {
		check(chart, "log_stats", bad, false)
	}
	for _, extra := range []string{`"denominator":1`, `"unit":"%"`, `"range":"1h"`, `"aggregate":"script"`, `"filter":{"cluster":"x"}`, `"filter":{"pod":null}`, `"filter":{}`, `"aggregate":null`} {
		check(strings.Replace(table, `"source"`, extra+`,"source"`, 1), "query_promql", prom, false)
	}
	for _, bad := range []string{
		strings.Replace(prom, `"ms"`, `"seconds"`, 1),
		strings.Replace(prom, `"avg":0`, `"avg":null`, 1),
		strings.Replace(prom, `"avg":0`, `"avg":0,"null_points":1`, 1),
		strings.Replace(prom, `"mode"`, `"warnings":["partial"],"mode"`, 1),
		strings.Replace(prom, `"mode"`, `"series_total":3,"mode"`, 1),
	} {
		check(table, "query_promql", bad, false)
	}
	check(table, "query_promql", prom, true)
	check(table, "query_promql", `{"mode":"instant","query":"up","at":"2026-12-21T01:00:00Z","items":[{"labels":{},"value":0,"time":"2026-12-21T00:59:00Z"}]}`, false)
}
