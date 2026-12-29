package investeval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/investigate"
	"picus/internal/llm"
	"picus/internal/rcaeval"
	"picus/internal/sitenotes"
)

const DefaultRepeat = 3

// Options say how the questions are asked.
type Options struct {
	Model         llm.Client
	ModelName     string
	ContextWindow int    // of the model, in tokens; 0 when not known
	Effort        string // the thinking effort (llm.Reasoning*); "" is the model's default
	// Verdicts are the rules by which a query that found nothing is reduced to a conclusion
	// (application.yaml agent.verdicts); the zero value is the product's default.
	Verdicts agenttools.Verdicts
	// Limits bound each run; the zero value is the product's for investigations.
	Limits agent.Limits
	// SiteNotes are the site notes every question is asked with (sitenotes.Section of them); "" for none.
	SiteNotes string
	// Skills are the skills the investigation may load; nil runs without any.
	Skills agent.Source
	// Concurrency is how many questions run at once; at least 1.
	Concurrency int
	Repeat      int // trials per question; zero uses DefaultRepeat
	// ToolConcurrency is how many read-only calls of one turn run at once (application.yaml
	// agent.tool_concurrency); 0 is agent.DefaultToolConcurrency.
	ToolConcurrency int
	LibraryLegacy   bool
	// Judge, when set, also has a model rate the wording of each report (judge.go). Off by default.
	Judge     llm.Client
	JudgeName string
	Log       *slog.Logger

	// onSteps, when set, receives every finished run with its steps (whole results included).
	onSteps func(agent.Result, []agent.Step)
}

// Result is how one question went.
type Result struct {
	Name          string    `json:"name"`
	Source        string    `json:"source"`
	Kind          string    `json:"kind"`
	Truth         Truth     `json:"truth"`
	Model         string    `json:"model"`
	Attempt       int       `json:"attempt,omitempty"`
	PlannedTrials int       `json:"planned_trials,omitempty"`
	PromptHash    string    `json:"prompt_hash,omitempty"`
	Started       time.Time `json:"started"`
	// Sim says how a simulated question is generated again (Rescore); nil for a recording.
	Sim *SimSpec `json:"sim,omitempty"`
	// History is set when the question was asked with the history of WithHistory (eval run --history).
	History        bool     `json:"history,omitempty"`
	LibraryVariant string   `json:"library_variant,omitempty"`
	Candidates     []string `json:"last_candidates,omitempty"`
	TrapObjects    []string `json:"trap_objects,omitempty"`
	Incomplete     []string `json:"incomplete,omitempty"`
	// Error is set when the question could not be asked at all (the scenario could not be built);
	// a run that failed on the model is a report with status failed instead.
	Error string `json:"error,omitempty"`
	// SkipReason is set for a question awaiting recording. No tools or models are called.
	SkipReason string `json:"skip_reason,omitempty"`
	// Cancelled is set when the evaluation was stopped before the question was done; it is left
	// out of the rates and the distributions.
	Cancelled bool                `json:"cancelled,omitempty"`
	Report    *investigate.Report `json:"report,omitempty"`
	Score     Score               `json:"score"`
	Usage     Metrics             `json:"metrics"`
	Calls     []CallTrace         `json:"calls"`
	Judge     *Judgement          `json:"judge,omitempty"`
}

// Metrics is what a run cost and how it went.
type Metrics struct {
	Turns           int     `json:"turns"`
	ToolCalls       int     `json:"tool_calls"`
	Prefetched      int     `json:"prefetched"`
	FailedCalls     int     `json:"failed_calls"`    // tool calls that failed (unrecorded ones included)
	RejectedDrafts  int     `json:"rejected_drafts"` // submit_report calls the check sent back
	ConcludedCalls  int     `json:"concluded_calls"` // successful calls the model got only a conclusion of
	ConcludedShare  float64 `json:"concluded_share"` // of the successful calls
	ModelRetries    int     `json:"model_retries"`   // model calls sent again after a passing failure
	Unrecorded      int     `json:"unrecorded"`      // replay: calls the recording did not hold
	Approximate     int     `json:"approximate"`     // replay: calls answered from the nearest recording
	InputTokens     int     `json:"input_tokens"`    // cached input included
	OutputTokens    int     `json:"output_tokens"`
	CacheReadTokens int     `json:"cache_read_tokens"`
	CacheHitRate    float64 `json:"cache_hit_rate"` // cache read / input; 0 when the service does not say
	CacheReported   bool    `json:"cache_reported"` // the service said how much input came from its cache
	DurationMS      int64   `json:"duration_ms"`
	StopReason      string  `json:"stop_reason,omitempty"`
	RunStatus       string  `json:"run_status"`

	// CacheMissTokens is the input the service read afresh: InputTokens less CacheReadTokens.
	CacheMissTokens int `json:"cache_miss_tokens"`
	// Parts adds up what the model turns sent (StepUsage.ContextParts), in bytes, over every turn.
	Parts agent.ContextParts `json:"context_parts"`
	// PerTurn is every model turn in the order taken, the specialists' included: what the service
	// counted (the step's own usage, nil where it said nothing) and what the request was made of.
	PerTurn []*agent.StepUsage `json:"per_turn,omitempty"`
}

// CallTrace is one tool call of a run, for the detail.
type CallTrace struct {
	Ref       string `json:"ref"`
	Tool      string `json:"tool"`
	Args      string `json:"args"`
	Status    string `json:"status"`
	Concluded bool   `json:"concluded,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Error     string `json:"error,omitempty"`
	Prefetch  bool   `json:"prefetch,omitempty"`
}

// Run asks every question repeatedly, with at most o.Concurrency trials in flight. Results are
// ordered by question then attempt. done, when not nil, is called as each trial finishes.
func Run(ctx context.Context, scenarios []Scenario, o Options, done func(Result)) []Result {
	repeat := o.Repeat
	if repeat <= 0 {
		repeat = DefaultRepeat
	}
	results := make([]Result, len(scenarios)*repeat)
	work := make(chan int)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for w := 0; w < max(o.Concurrency, 1); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				r := RunOne(ctx, scenarios[i/repeat], o)
				r.Attempt = i%repeat + 1
				r.PlannedTrials = repeat
				results[i] = r
				if done != nil {
					mu.Lock()
					done(r)
					mu.Unlock()
				}
			}
		}()
	}
	sent := 0
dispatch:
	for i := range results {
		if ctx.Err() != nil {
			break
		}
		select {
		case work <- i:
			sent++
		case <-ctx.Done():
			break dispatch
		}
	}
	close(work)
	wg.Wait()
	for i := sent; i < len(results); i++ { // never started
		s := scenarios[i/repeat]
		results[i] = Result{Name: s.Name, Source: s.Source, Kind: s.Kind, Truth: s.Truth, Model: o.ModelName,
			Attempt: i%repeat + 1, PlannedTrials: repeat, Incomplete: s.Incomplete,
			SkipReason: s.PendingRecording, Cancelled: s.PendingRecording == ""}
	}
	return results
}

// MergeResults replaces all prior attempts of a rerun question together. An interrupted question
// keeps its previous attempts, if any.
func MergeResults(previous, results []Result) []Result {
	fresh := map[string][]Result{}
	interrupted := map[string]bool{}
	for _, r := range results {
		fresh[r.Name] = append(fresh[r.Name], r)
		if r.Cancelled {
			interrupted[r.Name] = true
		}
	}
	var merged []Result
	replaced := map[string]bool{}
	for _, r := range previous {
		if replaced[r.Name] {
			continue
		}
		trials := fresh[r.Name]
		if len(trials) == 0 || interrupted[r.Name] {
			merged = append(merged, r)
		} else {
			merged = append(merged, trials...)
			replaced[r.Name] = true
		}
		delete(fresh, r.Name)
	}
	for _, r := range results {
		if len(fresh[r.Name]) > 0 {
			merged = append(merged, r)
		}
	}
	return merged
}

// RunOne asks one question: it runs the investigation the product would, on the scenario's tools,
// and scores the report.
func RunOne(ctx context.Context, s Scenario, o Options) (r Result) {
	if !s.useLibrary {
		s.Library = nil
	}
	r = Result{Name: s.Name, Source: s.Source, Kind: s.Kind, Truth: s.Truth, Model: o.ModelName,
		PlannedTrials: 1, Started: time.Now(), Sim: s.Sim, Incomplete: s.Incomplete, SkipReason: s.PendingRecording}
	r.History = len(s.History) > 0
	if r.SkipReason != "" {
		return r
	}
	log := o.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	// The run lives at the scenario's time, and its clock stands still there: the data ends at Now,
	// and a tool's default "last N minutes" must read the same data however long the model takes.
	// How long the run took is measured on the wall clock instead.
	loc := s.Location()
	now := func() time.Time { return s.Now.In(loc) }
	// Whether the model has been asked yet: the calls before it are the prefetch.
	var asked atomic.Bool
	model := askedModel{Client: o.Model, asked: &asked}

	var env environment
	switch s.Source {
	case SourceSim:
		var sim *rcaeval.Scenario
		if s.Sim == nil {
			r.Error = "仿真场景缺少 sim"
			return r
		}
		built, sc, err := Simulate(s.Sim.Class, s.Sim.Seed, s.Sim.End)
		if err != nil {
			r.Error = err.Error()
			return r
		}
		sim = sc
		if s.Incident.ID == 0 { // a scenario directory that only names the simulation
			s.Incident, s.Timeline, s.Now, s.Timezone = built.Incident, built.Timeline, built.Now, built.Timezone
			loc = s.Location()
		}
		if s.Truth.Expect == "" {
			s.Truth, r.Truth = built.Truth, built.Truth
		}
		env = simEnvironment(s, sim, now, o.Verdicts)
	case SourceRecorded, SourceDrill:
		env = replayEnvironment(s, now, o.Verdicts, &asked)
	default:
		r.Error = fmt.Sprintf("未知的场景来源 %q", s.Source)
		return r
	}
	defer env.close()
	if s.Library != nil {
		r.LibraryVariant = s.Library.Variant
		for _, c := range s.Library.Cases {
			if slices.Contains(s.Library.Traps, c.IncidentID) {
				r.TrapObjects = append(r.TrapObjects, c.RootObject)
			}
		}
		for i := range env.tools {
			if env.tools[i].Name == agenttools.SimilarIncidentsName {
				env.tools[i].Run = libraryTool(s, o.LibraryLegacy)
				break
			}
		}
	}

	var skillTools []agent.Tool
	var skillNotes string
	var skillRoute *investigate.SkillRoute
	if o.Skills != nil {
		var route investigate.SkillRoute
		var problems []error
		skillTools, skillNotes, route, problems = investigate.CollectTools(ctx, agent.Toolbox{o.Skills}, s.Incident)
		if len(problems) > 0 {
			r.Error = problems[0].Error()
			return r
		}
		skillRoute = &route
	}

	engine := agent.NewMemory(log)
	engine.SetClock(now)
	if o.ToolConcurrency > 0 {
		engine.SetToolConcurrency(o.ToolConcurrency)
	}
	limits := o.Limits
	if limits == (agent.Limits{}) {
		limits = agent.DefaultLimits(agent.KindInvestigation)
	}
	language := s.Language
	if !agent.KnownLanguage(language) {
		language = agent.DefaultLanguage
	}
	if o.SiteNotes == "" && s.SiteNotes != "" {
		o.SiteNotes = s.SiteNotes
	}
	var tcpPrefetch []agent.Prefetch
	if index := slices.IndexFunc(env.tools, func(tool agent.Tool) bool { return tool.Name == investigate.TransportCheckName }); index >= 0 {
		tool := env.tools[index]
		env.tools = slices.Delete(env.tools, index, index+1)
		for _, call := range s.Calls {
			if call.Prefetch && call.Tool == tool.Name {
				tcpPrefetch = append(tcpPrefetch, agent.Prefetch{Name: call.Tool, Arguments: call.Args, Tool: &tool})
			}
		}
	}
	setup := investigate.Setup{Incident: s.Incident, Timeline: s.Timeline, Alerts: s.Alerts, TCPPrefetch: tcpPrefetch,
		Tools: withSkills(env.tools, skillTools), Notes: skillNotes, SkillRoute: skillRoute, Language: language,
		Started: now(), Location: loc, Limits: limits, SiteNotes: sitenotes.Section(o.SiteNotes), Concurrent: env.concurrent}
	req := investigate.NewRequest(setup)
	req.Model, req.ModelName, req.ContextWindow, req.Reasoning = model, o.ModelName, o.ContextWindow, o.Effort
	r.PromptHash = req.PromptHash
	began := time.Now()
	res, err := engine.Run(agenttools.WithRCAAlert(agenttools.WithIncident(ctx, s.Incident.ID), s.Incident), req)
	res.Duration = time.Since(began) // the engine's clock stood still
	r.Cancelled = ctx.Err() != nil
	if err != nil {
		r.Error = "调查没能开始：" + err.Error()
		return r
	}
	steps, _ := engine.Steps(ctx, res.RunID)
	// The detail of every call, as the database keeps it for a step read on its own.
	for i := range steps {
		if steps[i].Kind == agent.StepTool {
			if full, err := engine.Step(ctx, steps[i].ID); err == nil {
				steps[i].FullResult = full.FullResult
			}
		}
	}
	engine.Forget(res.RunID)
	report, res, steps := setup.Settle(res, steps)
	if o.onSteps != nil {
		o.onSteps(res, steps)
	}

	report.ModelName, report.PromptHash = r.Model, r.PromptHash
	r.Report = &report
	r.Usage = metrics(res, steps, len(req.Prefetch))
	if env.unrecorded != nil {
		r.Usage.Unrecorded = len(env.unrecorded())
	}
	if env.approximate != nil {
		r.Usage.Approximate = len(env.approximate())
	}
	r.Calls = traces(steps, len(req.Prefetch))
	r.Candidates = investigate.LatestCandidateObjects(steps)
	r.Score = score(s, report, steps, env.concurrent, res.Final)
	if o.Judge != nil {
		r.Judge = judge(ctx, o.Judge, s, report, &r.Score)
	}
	return r
}

// askedModel notes that the model was asked.
type askedModel struct {
	llm.Client
	asked *atomic.Bool
}

func (m askedModel) Chat(ctx context.Context, req llm.Request, onText func(string)) (llm.Response, error) {
	m.asked.Store(true)
	return m.Client.Chat(ctx, req, onText)
}

func (m askedModel) FixedPrefix() bool { return llm.FixedPrefix(m.Client) }

func (m askedModel) CachesPrefix() bool {
	p, ok := m.Client.(llm.PrefixCacher)
	return ok && p.CachesPrefix()
}

func metrics(res agent.Result, steps []agent.Step, prefetch int) Metrics {
	m := Metrics{Turns: res.Steps, ToolCalls: res.ToolCalls, Prefetched: prefetch, DurationMS: res.Duration.Milliseconds(),
		InputTokens: res.Usage.InputTokens, OutputTokens: res.Usage.OutputTokens, StopReason: res.StopReason, RunStatus: res.Status}
	ok := 0
	for _, s := range steps {
		switch s.Kind {
		case agent.StepModel:
			m.ModelRetries += s.Retries
			m.PerTurn = append(m.PerTurn, s.Usage)
			if s.Usage != nil && s.Usage.CacheReadTokens != nil {
				m.CacheReadTokens += *s.Usage.CacheReadTokens
				m.CacheReported = true
			}
			if s.Usage != nil && s.Usage.ContextParts != nil {
				p := s.Usage.ContextParts
				m.Parts.System += p.System
				m.Parts.Tools += p.Tools
				m.Parts.Prefetch += p.Prefetch
				m.Parts.ToolResults += p.ToolResults
				m.Parts.Thinking += p.Thinking
				m.Parts.History += p.History
			}
		case agent.StepTool:
			if s.Name == investigate.SubmitName {
				if s.Status == agent.StepError {
					m.RejectedDrafts++
				}
				continue
			}
			switch s.Status {
			case agent.StepOK:
				ok++
				if s.Concluded {
					m.ConcludedCalls++
				}
			case agent.StepError, agent.StepDenied:
				m.FailedCalls++
			}
		}
	}
	if ok > 0 {
		m.ConcludedShare = float64(m.ConcludedCalls) / float64(ok)
	}
	if m.InputTokens > 0 {
		m.CacheHitRate = float64(m.CacheReadTokens) / float64(m.InputTokens)
	}
	m.CacheMissTokens = m.InputTokens - m.CacheReadTokens
	return m
}

func traces(steps []agent.Step, prefetch int) []CallTrace {
	var out []CallTrace
	seen := 0
	for _, s := range steps {
		if s.Kind != agent.StepTool {
			continue
		}
		seen++
		t := CallTrace{Ref: s.Ref, Tool: s.Name, Args: canonical(s.Arguments), Status: s.Status, Concluded: s.Concluded,
			Summary: s.Summary, Prefetch: seen <= prefetch && s.ParentStepID == nil}
		if s.Status != agent.StepOK {
			t.Error = firstLine(s.Error, 300)
		}
		if s.Name == investigate.SubmitName {
			t.Args = "" // the report is in the result
		}
		out = append(out, t)
	}
	return out
}

func firstLine(s string, limit int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

// withSkills adds the configured skills' tools to those of the environment. If the environment recorded
// a call to load_skill, its recording takes precedence. The configured skills answer unrecorded calls.
func withSkills(tools, skillTools []agent.Tool) []agent.Tool {
	out := slices.Clone(tools)
	for _, st := range skillTools {
		i := slices.IndexFunc(out, func(t agent.Tool) bool { return t.Name == st.Name })
		if i < 0 {
			out = append(out, st)
			continue
		}
		recorded, configured := out[i].Run, st.Run
		st.Run = func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
			res, err := recorded(ctx, user, args)
			var ue *agent.UserError
			if errors.As(err, &ue) && strings.HasPrefix(ue.Message, MsgUnrecorded) {
				return configured(ctx, user, args)
			}
			return res, err
		}
		out[i] = st
	}
	return out
}
