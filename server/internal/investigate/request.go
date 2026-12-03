package investigate

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/investigate/toolsets"
	"picus/internal/llm"
	"picus/internal/skills"
)

// Setup is what an investigation run is built from, apart from the model and the hooks of the
// process running it. A live investigation and an evaluation build their runs from it alike, so an
// evaluation runs the prompt, prefetch and submit_report check the product runs.
type Setup struct {
	Incident    incidents.Incident
	Timeline    []incidents.TimelineEntry // newest first, as the incidents API lists it
	Alerts      []incidents.Alert         // as the incidents API lists them; their notes go into the user message
	Context     string                    // what follows the incident in the user message: its fault group, the report followed up (group.go)
	Corrections []Correction
	// DelegateBrief is told to every specialist the run delegates to: the fault group in brief (related.go).
	DelegateBrief  string
	Concurrent     *concurrentRun
	Tools          []agent.Tool
	Notes          string // what the tool sources add to the instructions (agent.Toolbox.Collect)
	SkillRoute     *SkillRoute
	ProposeActions bool // whether the static instructions for proposing actions are included
	// SiteNotes is the section of the site notes (sitenotes.Section); "" when there are none.
	SiteNotes string
	Language  string // of the report: zh-CN, zh-TW or en
	Started   time.Time
	// RuleWait is how long the incident's alert rule waits for its condition to hold (its `for`)
	// before it fires; 0 when unknown. The opening window starts that much earlier.
	RuleWait       time.Duration
	ChangeLookback time.Duration
	TCPPrefetch    []agent.Prefetch // live topology targets or the calls recorded for replay
	Location       *time.Location   // the site's time zone, in which times are written for the model
	Limits         agent.Limits
	// Followup, for a light follow-up, is the report it starts from. The run prefetches only
	// the concurrent alerts.
	Followup *followupBase
}

// NewRequest is the run of an investigation: the instructions, the incident as the user message,
// the opening prefetch, the tools and submit_report. The caller sets the model and its own hooks.
func NewRequest(b Setup) agent.Request {
	loc := b.Location
	if loc == nil {
		loc = time.Local
	}
	var prefetch []agent.Prefetch
	began := anchor(b.Incident, b.Timeline)
	instructions := promptInvestigation
	fusion := promptFusion
	if b.Followup == nil {
		prefetch = append(prefetch, b.TCPPrefetch...)
		prefetch = append(prefetch, opening(b.Incident, began, b.RuleWait, b.Tools, b.Started, loc)...)
	} else {
		instructions = "为故障组的新增成员补记。" + promptLightFollowup
		fusion = ""
		b.Tools = followupTools(b.Tools)
		b.Notes, b.DelegateBrief, b.ProposeActions = "", "", false
		b.Limits.MaxInputTokens = min(cmp.Or(b.Limits.MaxInputTokens, 30000), 30000)
		b.Limits.ReserveFinalTurn = true
		b.Limits.MaxDuration = min(cmp.Or(b.Limits.MaxDuration, 90*time.Second), 90*time.Second)
		b.Limits.MaxFinalRejections = min(cmp.Or(b.Limits.MaxFinalRejections, 2), 2)
	}
	prefetch = append(prefetch, openingChanges(b.Incident, began, b.Started, b.ChangeLookback, b.Tools, loc)...)
	// The concurrent alerts, when the run has the tool: the model starts from the whole fault (related.go).
	if slices.ContainsFunc(b.Tools, func(t agent.Tool) bool { return t.Name == concurrentTool }) {
		prefetch = append(prefetch, agent.Prefetch{Name: concurrentTool, Arguments: json.RawMessage(`{}`)})
	}
	final := submitTool()
	final.Check = func(args json.RawMessage, steps []agent.Step) error {
		return checkWithWaiver(args, steps, b.Limits)
	}
	var proposing string
	if b.ProposeActions {
		proposing = promptProposals
	}
	language := agent.AnswerLanguage(b.Language)
	message := joinNonEmpty(incidentMessage(incidentDetail{Incident: b.Incident, Timeline: b.Timeline, Alerts: b.Alerts}, loc), b.Context,
		correctionMessage(b.Corrections), language)
	req := agent.Request{
		Kind:           agent.KindInvestigation,
		Role:           agent.RoleInvestigation,
		User:           investigator,
		Instructions:   joinNonEmpty(instructions, b.SiteNotes, proposing, b.Notes, fusion, promptCorrections),
		Prefetch:       prefetch,
		Tools:          b.Tools,
		Final:          withRelated(final, b.Concurrent),
		DelegateBrief:  b.DelegateBrief,
		AnswerLanguage: language,
		Limits:         b.Limits,
	}
	if b.Followup != nil {
		// All the few permitted tools fit in the initial prompt, without a load_tools turn.
		req.Role, req.Resident = "", nil
		req.NoDelegation = true
	} else {
		var recommended []string
		req.Resident, recommended = toolsets.Active().Opening(b.Incident, b.Tools)
		if len(recommended) != 0 {
			message = joinNonEmpty(message, "本次告警可能用到的工具："+strings.Join(recommended, "、")+"。若工具表里没有，用 load_tools 一次加载所需工具。")
		}
	}
	if route := b.SkillRoute; b.Followup == nil && route != nil {
		if slices.ContainsFunc(b.Tools, func(tool agent.Tool) bool { return tool.Name == skills.LoadToolName }) {
			req.RoutedSkills = slices.Clone(route.Skills)
			for _, skill := range req.RoutedSkills {
				args, _ := json.Marshal(map[string]string{"name": skill})
				req.Prefetch = append(req.Prefetch, agent.Prefetch{Name: skills.LoadToolName, Arguments: args})
			}
			if len(req.RoutedSkills) != 0 {
				message = joinNonEmpty(message, "本次路由技能："+strings.Join(req.RoutedSkills, "、")+"。正文见开局预取结果。")
			}
		}
		req.SkillRouteNote = fmt.Sprintf("组件族 %s · 技能 %s · 匹配依据 %s",
			cmp.Or(route.Family, "无"), cmp.Or(strings.Join(req.RoutedSkills, "、"), "无"), cmp.Or(route.Reason, "未匹配或有歧义"))
	}
	for i := range req.Prefetch {
		p := &req.Prefetch[i]
		switch p.Name {
		case candidatesTool:
			p.KeepFields = []string{"verdict", "blind_spots", "candidates"}
		case overviewTool:
			p.KeepFields = []string{"blind_spots"}
		case concurrentTool:
			p.KeepFields = []string{"in_group", "in_group_omitted", "outside", "outside_categories"}
		case TransportCheckName:
			p.KeepFields = []string{"gap"}
		}
	}
	req.History = []llm.Message{{Role: llm.RoleUser, Text: message}}
	req.PromptHash = agent.DefinitionHash(req, joinNonEmpty(instructions, proposing, fusion, promptCorrections))
	return req
}

// Follow-ups can check conflicting metrics, logs, traces or runtime observations, within a
// shared allowance even when the model requests them in parallel.
func followupTools(tools []agent.Tool) []agent.Tool {
	var reads atomic.Uint32
	var out []agent.Tool
	for _, t := range tools {
		switch t.Name {
		case concurrentTool, agenttools.RecentChangesName:
			out = append(out, t)
		case "query_promql", "query_logql", "log_overview", "log_samples", "get_trace", "query_traces", "get_tcp_info", "get_restarts", "get_disk_usage":
			if t.Run != nil {
				run := t.Run
				t.Run = func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
					if reads.Add(1) > 3 {
						return agent.ToolResult{}, &agent.UserError{Message: "补查已取证 3 次，请记录结论和缺口"}
					}
					return run(ctx, user, args)
				}
			}
			out = append(out, t)
		}
	}
	return out
}

// Settle is the report a finished run makes, as the product would store it (before the text fields
// are cut to their width): the status, the conclusion and the evidence. Nothing is stored.
func Settle(res agent.Result, steps []agent.Step) Report {
	return reportFromOutcome(res, settle(res, steps))
}

// Settle also replays the related judgments and returns the result and steps used for scoring.
func (run *concurrentRun) Settle(res agent.Result, steps []agent.Step) (Report, agent.Result, []agent.Step) {
	out, res, steps, _ := settleRun(res, steps, run)
	return reportFromOutcome(res, out), res, steps
}

func reportFromOutcome(res agent.Result, out outcome) Report {
	r := Report{
		Status: out.status, ReasonCode: out.reasonCode, ReasonParams: out.reasonParams, Reason: out.reason,
		RootCause: out.rootCause, NoFault: out.noFault, Candidate: out.candidate, Agreement: out.agreement, TopObject: out.topObject, Refutation: out.refutation, RuledOut: orEmpty(out.ruledOut),
		Headline: out.headline, RefutationChecks: orEmpty(out.refutationChecks),
		Object: out.object, WindowStart: out.windowStart, WindowEnd: out.windowEnd, Evidence: orEmpty(out.evidence),
		Gaps: orEmpty(out.gaps), SystemGaps: orEmpty(out.systemGaps), TraceResume: orEmpty(out.traceResume), Actions: orEmpty(out.actions),
		ToolCalls: res.ToolCalls, DurationMS: res.Duration.Milliseconds(), TruncatedFields: orEmpty(out.truncated),
	}
	if res.RunID != 0 {
		id := res.RunID
		r.RunID = &id
	}
	return r
}

// ComparedCandidates is the first candidate object and the verdict of the candidates a report of the
// run is compared with (see compareWithCandidates): the latest successful get_rca_candidates that
// found any; when none did, top is "" and verdict is that of the last successful call.
func ComparedCandidates(steps []agent.Step) (top, verdict string) {
	last := true
	for i := len(steps) - 1; i >= 0; i-- {
		if !isCandidatesCall(steps[i]) {
			continue
		}
		ids, objects, v := readCandidates(steps[i].Result)
		if last {
			verdict, last = v, false
		}
		if len(ids) > 0 {
			return objects[ids[0]], v
		}
	}
	return "", verdict
}

// LatestCandidateObjects reads the latest successful candidate result in rank order.
func LatestCandidateObjects(steps []agent.Step) []string {
	for i := len(steps) - 1; i >= 0; i-- {
		if !isCandidatesCall(steps[i]) {
			continue
		}
		ids, objects, _ := readCandidates(cmp.Or(steps[i].FullResult, steps[i].Result))
		var out []string
		for _, id := range ids {
			if object := objects[id]; object != "" {
				out = append(out, object)
			}
		}
		return out
	}
	return nil
}

// SubmitName is the name of the tool an investigation ends with.
const SubmitName = submitName

// AlertRules lists the alert rules of the Prometheus the incidents come from (telemetry.Module).
type AlertRules interface {
	AlertRules(ctx context.Context) ([]v1.RuleGroup, error)
}

// SetAlertRules lets investigations read how long an incident's rule waits before it fires. Call it
// before the queue starts; without it the opening window uses the default lead alone.
func (m *Module) SetAlertRules(rules AlertRules) { m.rules = rules }

// alertRule reads the rule for the opening window and reports whether its name uniquely identifies it.
func (m *Module) alertRule(ctx context.Context, rule string) (v1.AlertingRule, bool) {
	if rule == "" || m.rules == nil {
		return v1.AlertingRule{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	groups, err := m.rules.AlertRules(ctx)
	if err != nil {
		m.log.Debug("read alert rules for investigation", "rule", rule, "error", err)
		return v1.AlertingRule{}, false
	}
	var first v1.AlertingRule
	for _, group := range groups {
		for _, raw := range group.Rules {
			if r, ok := raw.(v1.AlertingRule); ok && r.Name == rule {
				if first.Name != "" {
					return first, false
				}
				first = r
			}
		}
	}
	return first, first.Name != ""
}
