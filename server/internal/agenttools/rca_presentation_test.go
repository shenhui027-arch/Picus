package agenttools

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/rca"
	"picus/internal/redact"
)

func TestRCAPresentationFollowsBudgetAndOrdering(t *testing.T) {
	start := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	fault := window{start: start, end: start.Add(10 * time.Minute)}
	ts := toolset{now: func() time.Time { return fault.end }}
	in := rca.Input{Alert: "api", AlertAt: start, AlertHistory: 0, Fault: rca.Window{Start: start, End: fault.end}}
	warning := "baseline"
	sample := strings.Repeat("timeout ", 2000)
	candidate := rca.Candidate{Object: "api", Kind: rca.KindService,
		Supports: []rca.Evidence{
			{Signal: "log", Text: sample, TemplateIDs: []string{"T-1"}, Messages: []rca.Message{{Code: "log_new", Params: rca.Params{"template": sample}}}},
			{Signal: "change", Text: "layer", Messages: []rca.Message{{Code: "layer_change"}}},
			{Signal: "trace", Text: "error", Strength: 1, TraceIDs: []string{"one", "two", "three"}, Messages: []rca.Message{{Code: "trace_error", Params: rca.Params{"message": "error", "share": 10, "normal": 0}}}},
		},
		Against: []rca.Evidence{
			{Signal: "time", Text: warning, Messages: []rca.Message{{Code: "baseline_short", Params: rca.Params{"minutes": 0, "required": 30}}}},
			{Signal: "strength", Text: "sample", Messages: []rca.Message{{Code: "strength_unknown"}}},
			{Signal: "time", Text: "late", Messages: []rca.Message{{Code: "sync_unknown"}}},
		},
	}
	secondary := strings.Repeat("secondary ", 10)
	for range 100 {
		candidate.Against = append(candidate.Against, rca.Evidence{Signal: "log", Text: secondary, Messages: []rca.Message{{Code: "log_outside", Params: rca.Params{"template": secondary}}}})
	}
	out := ts.rcaCandidates(rca.Result{Verdict: rca.VerdictInsufficientBaseline, BlindSpots: []string{warning}, Candidates: []rca.Candidate{candidate}}, in, fault, map[string]string{"T-1": "sample-ref"})
	if err := out.fit(); err != nil {
		t.Fatal(err)
	}
	res, err := out.result("summary")
	if err != nil {
		t.Fatal(err)
	}
	var ui rcaPresentation
	if err := json.Unmarshal(res.Presentation, &ui); err != nil {
		t.Fatal(err)
	}
	if ui.Kind != "rca_evidence" || ui.Version != 1 || len(ui.Candidates) != 1 {
		t.Fatalf("unexpected presentation: %+v", ui)
	}
	var legacy rcaCandidatesOutput
	if err := json.Unmarshal([]byte(res.Content), &legacy); err != nil {
		t.Fatal(err)
	}
	if len(res.Content) > rcaCandidatesLimit || strings.Contains(res.Content, "layer_change") || strings.Contains(res.Content, "params") {
		t.Fatal("presentation leaked into the model result")
	}
	c, p := legacy.Candidates[0], ui.Candidates[0]
	if c.ID != p.ID || len(c.Supports) != 2 || len(p.Supports) != 2 || len(p.Against) != len(c.Against) || len(p.Against) >= len(candidate.Against) {
		t.Fatal("trimmed rows are misaligned")
	}
	if !slices.Equal(c.Supports[0].TraceIDs, []string{"one", "two"}) || len(p.Supports[0]) != 2 || p.Supports[0][0].Code != "layer_change" || p.Supports[0][1].Code != "trace_error" ||
		!slices.Equal(c.Supports[1].SampleRefs, []string{"sample-ref"}) || p.Supports[1][0].Code != "log_new" || strings.Contains(string(res.Presentation), sample) {
		t.Fatal("layer, trace links, or sample size changed")
	}
	if c.Against[0] != warning || p.Against[0][0].Params["minutes"] != float64(0) || c.Against[1] != "late" || p.Against[1][0].Code != "sync_unknown" {
		t.Fatal("protected warning or counter-evidence lost its position")
	}
}

func TestRCAPresentationWithoutCandidates(t *testing.T) {
	start := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	fault := window{start: start, end: start.Add(10 * time.Minute)}
	ts := toolset{now: func() time.Time { return fault.end }}
	in := rca.Input{Alert: "api", AlertAt: start, AlertHistory: time.Hour, Fault: rca.Window{Start: start, End: fault.end},
		Objects: []rca.ObjectSignals{{Name: "api", Kind: rca.KindService}, {Name: "other", Kind: rca.KindService, Onsets: []rca.MetricOnset{
			{Metric: "error_rate", Kind: rca.MetricErrorRate, Onset: rca.Onset{Status: rca.StatusAnomalous, Direction: "up", Shape: rca.ShapeStep, Start: start, End: start.Add(time.Minute)}},
		}}}}
	answer := rca.Rank(in)
	if len(answer.Candidates) != 0 || len(answer.Excluded) != 1 {
		t.Fatalf("expected an isolated abnormal service, got %+v", answer)
	}
	for range 100 {
		answer.Excluded = append(answer.Excluded, answer.Excluded[0])
	}
	out := ts.rcaCandidates(answer, in, fault, nil)
	if err := out.fit(); err != nil {
		t.Fatal(err)
	}
	res, err := out.result("summary")
	if err != nil {
		t.Fatal(err)
	}
	var p rcaPresentation
	if err := json.Unmarshal(res.Presentation, &p); err != nil {
		t.Fatal(err)
	}
	if p.Candidates == nil || len(p.Candidates) != 0 || len(p.Excluded) == 0 || len(p.Excluded) >= len(answer.Excluded) || len(p.Excluded) != len(out.Excluded) {
		t.Fatalf("got %d exclusions for %d retained rows", len(p.Excluded), len(out.Excluded))
	}
	for _, e := range p.Excluded {
		if e.Object != "other" || e.Rule != "unrelated" || len(e.Messages) != 1 || e.Messages[0].Code != "excluded_unrelated" {
			t.Fatalf("unrelated exclusion lost: %+v", e)
		}
	}
}

func TestRCAPresentationRedaction(t *testing.T) {
	const sample = "<password>synthetic-test-value</password>"
	for _, tc := range []struct {
		name, value   string
		clipped, omit bool
	}{
		{"xml", sample, false, false},
		{"xml across cut", strings.Repeat("界", rcaBriefRunes-14) + sample + strings.Repeat("x", rcaCandidatesLimit), true, false},
		{"nul", "before\x00after", false, true},
		{"literal escape", `before\u0000after`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := toolset{now: func() time.Time { return time.Time{} }}
			candidate := rca.Candidate{Object: "api", Supports: []rca.Evidence{{Signal: "log", Text: tc.value, Messages: []rca.Message{{Code: "log_new", Params: rca.Params{"template": tc.value}}}}}}
			out := ts.rcaCandidates(rca.Result{Verdict: rca.VerdictCandidates, Candidates: []rca.Candidate{candidate}}, rca.Input{}, window{}, nil)
			if err := out.fit(); err != nil {
				t.Fatal(err)
			}
			res, err := out.result("summary")
			if err != nil || res.Content == "" || (len(res.Presentation) == 0) != tc.omit {
				t.Fatalf("unexpected result err=%v, presentation bytes=%d", err, len(res.Presentation))
			}
			if tc.omit {
				return
			}
			for _, raw := range []string{res.Content, string(res.Presentation)} {
				masked, _ := redact.String(raw)
				if !json.Valid([]byte(masked)) || strings.Contains(masked, "synt") || strings.Contains(masked, "[RED…") {
					t.Fatal("invalid JSON or unsafe clipping around an XML credential")
				}
				if !tc.clipped && tc.value == sample && !strings.Contains(masked, redact.Placeholder) {
					t.Fatal("missing mask")
				}
			}
		})
	}
}
