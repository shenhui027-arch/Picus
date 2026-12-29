package investigate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/agenttools"
)

// outcome is what a finished run makes of a report.
type outcome struct {
	status       string
	reasonCode   string
	reasonParams map[string]any
	reason       string
	rootCause    string
	noFault      string // the no_fault sentence of a report concluding no_fault
	candidate    string
	agreement    string // rca_agreement: AgreementTop … or ""
	topObject    string // rca_top_object: the object of the first candidate compared with, or ""
	refutation   string
	ruledOut     []RuledOut
	object       string
	windowStart  *time.Time
	windowEnd    *time.Time
	evidence     []Evidence
	gaps         []string
	systemGaps   []Gap
	traceResume  []TraceResume
	actions      []Action
	truncated    []string // lists cut to what a report keeps; saveFinished adds the text fields it cuts

	headline         string
	refutationChecks []RefutationCheck
}

const noSummary = "（这次调用没有摘要，展开看结果）"

// Where a finding of a report stored without a submission that passed check comes from.
const (
	originDraft    = "draft"
	originPlatform = "platform"
)

func settle(res agent.Result, steps []agent.Step) outcome {
	out, _, _, _ := Setup{}.settleRun(res, steps)
	return out
}

// settleRun returns the arguments and steps used for the report, so related judgments use the same
// submission. A recovered draft with omitted judgments can only suggest group changes.
func (b Setup) settleRun(res agent.Result, steps []agent.Step) (outcome, agent.Result, []agent.Step, bool) {
	res, steps, suggestOnly := b.recoverSubmission(res, steps)
	out := b.settleFinal(res, steps)
	if suggestOnly {
		out.systemGaps = append(out.systemGaps, Gap{Code: "related_incomplete"})
	}
	if out.reasonCode == agent.StopFinalRejected {
		suggestOnly = true
	}
	return out, res, steps, suggestOnly
}

func (b Setup) recoverSubmission(res agent.Result, steps []agent.Step) (agent.Result, []agent.Step, bool) {
	run := b.Concurrent
	if res.Status == agent.StatusFailed || res.Status == agent.StatusCancelled {
		return res, steps, false
	}
	if res.Final != nil {
		return res, steps, run.isSuggestOnly()
	}
	if res.StopReason == agent.StopFinalRejected {
		if fallback := run.fallbackSubmission(); len(fallback) > 0 {
			for i, step := range slices.Backward(steps) {
				if step.Kind == agent.StepTool && step.Name == submitName {
					if step.Status == agent.StepError && sameSubmission(fallback, step.Arguments) {
						res.Final = fallback
						return res, steps[:i], true
					}
					break
				}
			}
		}
	} else if res.StopReason != agent.StopBudget {
		return res, steps, false
	}
	_, readable, _, _, at := lastDraft(steps)
	if !readable || steps[at].Status != agent.StepError {
		return res, steps, false
	}
	args, issues := agent.CheckArguments(withRelatedSchema(submitSchema), steps[at].Arguments)
	if len(issues) != 0 || !waivableRootCause(args) {
		return res, steps, false
	}
	before := steps[:at]
	// Estimates can end a run but cannot turn an otherwise rejected draft
	// into a conclusion. Earlier runs may have reduced the engine's limit too.
	if res.ExhaustedInputBudget > 0 {
		limits := b.Limits
		limits.MaxInputTokens = max(limits.MaxInputTokens, res.ExhaustedInputBudget)
		if res.Usage.InputTokens < limits.MaxInputTokens && !waiverDue(args, before, limits) {
			return res, steps, false
		}
	}
	problems := b.draftProblems(args, before)
	if len(problems) == 0 || slices.ContainsFunc(problems, func(p draftProblem) bool { return !waivableProblems[p.Code] }) || checkPageFields(args, before) != nil {
		return res, steps, false
	}
	var suggestOnly bool
	if run != nil {
		related, omissionsOnly := checkRelated(args, before, run)
		if len(related) != 0 && !omissionsOnly {
			return res, steps, false
		}
		suggestOnly = omissionsOnly
	}
	res.Final = args
	return res, before, suggestOnly
}

// settleFinal turns the accepted or recovered submission, or the remaining evidence, into a report.
func (b Setup) settleFinal(res agent.Result, steps []agent.Step) (out outcome) {
	defer func() {
		for _, step := range steps {
			if step.Name == TransportCheckName {
				if gap := transportHistoryGap(step); gap != "" && !slices.Contains(out.gaps, gap) {
					out.gaps = append(out.gaps, gap)
				}
			}
		}
		out.systemGaps = append(out.systemGaps, traceGaps(steps)...)
		out.traceResume = traceResumes(steps)
	}()
	switch {
	case res.Status == agent.StatusFailed:
		reason := res.Error
		if reason == "" {
			reason = "调查没有完成"
		}
		out = outcome{status: StatusFailed, reasonCode: "run_failed", reason: reason}
		// The code the run gave its failure (no_answer, llm.rate_limited, ...) and its params, so the
		// console words it in the reader's language; the text stays for anything else.
		if res.ErrorReason.Code != "" {
			out.reasonCode, out.reasonParams = res.ErrorReason.Code, res.ErrorReason.Params
		}
		b.fromDraft(&out, steps)
		return out
	case res.Status == agent.StatusCancelled:
		out = outcome{status: StatusFailed, reasonCode: "cancelled", reason: "服务停止，调查中断，可以重新分析"}
		b.fromDraft(&out, steps)
		return out
	case res.Final != nil:
		return b.submitted(res, steps)
	}
	return b.unsubmitted(res, steps)
}

func (b Setup) submitted(res agent.Result, steps []agent.Step) outcome {
	for i, step := range slices.Backward(steps) {
		if step.Kind == agent.StepTool && step.Name == submitName && step.Status == agent.StepOK {
			steps = steps[:i]
			break
		}
	}
	raw, _ := decodeSubmission(res.Final)
	_, objects, _ := candidatesOf(steps)
	in, cut := tidy(raw, objects)
	byRef, _ := citable(steps)
	cmp := compareWithCandidates(in, steps)
	out := outcome{
		candidate:        in.Candidate,
		agreement:        cmp.agreement,
		topObject:        cmp.topObject,
		refutation:       in.Refutation,
		headline:         shortHeadline(strings.TrimSpace(in.Headline)),
		refutationChecks: in.RefutationChecks,
		ruledOut:         append([]RuledOut{}, in.RuledOut...),
		object:           in.Object,
		gaps:             append([]string{}, in.Gaps...),
		actions:          append([]Action{}, in.Actions...),
		truncated:        cut,
	}
	redactActionCommands(out.actions)
	out.windowStart, out.windowEnd = windowTime(in.WindowStart), windowTime(in.WindowEnd)
	for _, e := range in.Evidence {
		out.evidence = append(out.evidence, evidenceOf(byRef, e.Ref, e.Finding))
	}
	var problems []draftProblem
	if in.Conclusion == conclusionRootCause || in.Conclusion == conclusionNoFault {
		problems = b.draftProblems(res.Final, steps)
		// Older recordings can contain an accepted final that the current
		// evidence check would have rejected. Preserve the findings as a draft.
		for _, p := range problems {
			switch p.Code {
			case "object_unseen", "evidence_ref_unknown", "no_tool_calls", "evidence_id_unseen",
				"root_cause_unobserved", "no_fault_unobserved", "baseline_unobserved",
				"scope_unobserved", "root_cause_not_found_only", "root_cause_references_only":
				for i := range out.evidence {
					out.evidence[i].Origin = originDraft
				}
				return outcome{status: StatusInconclusive, reasonCode: agent.StopFinalRejected, reason: p.text(),
					evidence: out.evidence, gaps: out.gaps, windowStart: out.windowStart, windowEnd: out.windowEnd,
					systemGaps: []Gap{{Code: "draft_rejected", Params: map[string]any{"detail": p.text(), "problems": problems}}}}
			}
		}
	}
	if in.Conclusion == conclusionRootCause {
		out.status, out.rootCause = StatusAwaitingReview, in.RootCause
		problems = slices.DeleteFunc(problems, func(p draftProblem) bool { return !waivableProblems[p.Code] })
		if len(problems) > 0 {
			out.systemGaps = append(out.systemGaps, Gap{Code: "check_waived", Params: map[string]any{"problems": problems}})
		}
	} else if in.Conclusion == conclusionNoFault {
		out.status, out.noFault = StatusAwaitingReview, in.NoFault
		out.rootCause, out.object, out.candidate, out.agreement = "", "", "", ""
	} else {
		out.status, out.reasonCode, out.reason = StatusInconclusive, "model_inconclusive", "模型判断证据不足以确定根因"
	}
	return out
}

// unsubmitted is the report of a run that ended without a submission that passed check: the time
// ran out, the model answered in text, its answer was cut off, or its reports were sent back too
// often. It shows no root cause and no object; what the run still leaves is added by fromDraft.
func (b Setup) unsubmitted(res agent.Result, steps []agent.Step) outcome {
	reasons := map[string]string{
		agent.StopNoFinalAnswer: "模型没有按要求提交结构化结论，只给出了文字回答，所以没有给出根因",
		agent.StopMaxDuration:   "达到调查的总时长上限，模型没有提交通过校验的结论",
		agent.StopMaxTokens:     "模型的输出触到长度上限被截断，没能提交完整报告",
		agent.StopFinalRejected: "模型提交的报告多次没有通过校验，调查已停止",
		agent.StopBudget:        "调查用完了 token 预算，模型没有提交通过校验的结论",
		agent.StopMaxTurns:      "达到调查轮数上限，模型没有提交通过校验的结论",
	}
	code := res.StopReason
	if code == "" {
		code = agent.StopNoFinalAnswer
	}
	reason, ok := reasons[code]
	if !ok {
		reason = "模型没有提交结构化结论"
	}
	out := outcome{status: StatusInconclusive, reasonCode: code, reason: reason + "。下面是调查中取得的依据，可以重新分析。"}
	b.fromDraft(&out, steps)
	return out
}

// fromDraft adds to the report of a run that ended without a submission that passed check what the
// run still leaves: the findings of the model's last readable draft whose citations hold up, marked
// as from the draft, then every other successful tool call, as the platform lists it; the draft's
// gaps, and why it was sent back as one more gap. Lists cut to what a report keeps are named in
// out.truncated.
func fromDraft(out *outcome, steps []agent.Step) {
	Setup{}.fromDraft(out, steps)
}

func (b Setup) fromDraft(out *outcome, steps []agent.Step) {
	draft, hasDraft, rejection, rejectedAt, _ := lastDraft(steps)
	byRef, _ := citable(steps)
	cited := map[string]bool{}
	if hasDraft {
		_, objects, _ := candidatesOf(steps)
		in, cut := tidy(draft, objects)
		for _, name := range cut {
			if name == "evidence" || name == "gaps" { // the only lists of a draft such a report keeps
				out.truncated = append(out.truncated, name)
			}
		}
		for _, e := range in.Evidence {
			step, ok := byRef[e.Ref]
			if !ok {
				continue
			}
			if _, ok := foreignID(e.Finding, step, steps, byRef); !ok {
				continue
			}
			item := evidenceOf(byRef, e.Ref, e.Finding)
			item.Origin = originDraft
			out.evidence = append(out.evidence, item)
			cited[e.Ref] = true
		}
		out.gaps = append(out.gaps, in.Gaps...)
	}
	listed, cut := collected(steps, cited)
	for _, e := range listed {
		e.Origin = originPlatform
		out.evidence = append(out.evidence, e)
	}
	if cut && !slices.Contains(out.truncated, "evidence") {
		out.truncated = append(out.truncated, "evidence")
	}
	if rejection != "" {
		if utf8.RuneCountInString(rejection) > 200 {
			rejection = string([]rune(rejection)[:200])
		}
		params := map[string]any{"detail": rejection}
		if problems := b.rejectionProblems(steps, rejectedAt); len(problems) > 0 {
			params["problems"] = problems
		}
		out.systemGaps = append(out.systemGaps, Gap{Code: "draft_rejected", Params: params})
	}
}

// lastDraft reads back from the record the last submit_report call of the run whose arguments are a
// JSON object, going past later ones that are not (a draft cut off at the output limit is kept as
// text), and why it was not accepted. When no call can be read, there is no draft, only why the
// last one was not accepted. The two indexes identify the rejection and the readable draft.
func lastDraft(steps []agent.Step) (draft submission, ok bool, rejection string, rejectedAt, draftAt int) {
	seen := false
	rejectedAt = -1
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if s.Kind != agent.StepTool || s.Name != submitName {
			continue
		}
		why, whyAt := "", -1
		if s.Status == agent.StepError {
			why, whyAt = s.Error, i
		}
		if !seen {
			seen, rejection, rejectedAt = true, why, whyAt
		}
		// Arguments that were refused are kept as the model sent them: convert them as the engine would.
		if args, _ := agent.CheckArguments(submitSchema, s.Arguments); args != nil {
			if draft, ok = decodeSubmission(args); ok {
				return draft, true, why, whyAt, i
			}
		}
	}
	return submission{}, false, rejection, rejectedAt, -1
}

// rejectionProblems recovers the validator codes only when replay gives the recorded wording.
// Stored arguments can be redacted, and the engine can reject a draft before running check.
func (b Setup) rejectionProblems(steps []agent.Step, at int) (problems []draftProblem) {
	if at < 0 || at >= len(steps) {
		return nil
	}
	defer func() {
		if recover() != nil {
			problems = nil
		}
	}()
	s := steps[at]
	args, issues := agent.CheckArguments(submitSchema, s.Arguments)
	if len(issues) > 0 {
		return nil
	}
	ps := b.draftProblems(args, steps[:at])
	if submissionProblemsText(args, ps) == s.Error {
		return ps
	}
	if waivableRootCause(args) {
		ps = slices.DeleteFunc(ps, func(p draftProblem) bool { return waivableProblems[p.Code] })
		if submissionProblemsText(args, ps) == s.Error {
			return ps
		}
	}
	return nil
}

// evidenceOf is a cited finding as the report shows it, with the document section it came from when
// it was read from the knowledge base. A reused step keeps the cited ref and links to the original
// observation so the reader can open the result.
func evidenceOf(byRef map[string]agent.Step, ref, finding string) Evidence {
	step := byRef[ref]
	item := Evidence{Ref: ref, StepID: step.ID, Tool: step.Name, Finding: finding}
	source, traced := origin(step, byRef)
	if !traced {
		return item
	}
	if step.Origin != "" {
		item.StepID, item.Tool = source.ID, source.Name
	}
	switch source.Name {
	case "read_knowledge":
		if title, heading, link, ok := agenttools.KnowledgeSource(source.Result); ok {
			item.Source = &EvidenceSource{Title: title, Heading: heading, Link: link}
		}
	case "search_knowledge": // its hits carry their sections: the one the finding names, or the only one
		if title, heading, link, ok := agenttools.KnowledgeHitSource(source.Result, finding); ok {
			item.Source = &EvidenceSource{Title: title, Heading: heading, Link: link}
		}
	case "read_code", "search_code", "code_calls", "find_definition", "find_references":
		if title, heading, link, ok := agenttools.CodeSource(source.Name, source.Result, finding); ok {
			item.Source = &EvidenceSource{Title: title, Heading: heading, Link: link}
		}
	}
	return item
}

// collected is what the platform lists itself of the successful tool calls of a run, besides those
// whose refs are in skip (a draft cites them): at most maxCollected, one per call that says
// something new. A call of the same tool with the same arguments as a later one, or with the same
// summary, is left out, so a model going round in circles leaves one line, its newest. The newest
// calls are taken first, one tool after another in turn, so that a tool called over and over does
// not crowd out the others; the list is then put back in the order the calls happened. cut says
// whether any successful call was left out.
func collected(steps []agent.Step, skip map[string]bool) (evidence []Evidence, cut bool) {
	type key struct{ tool, kind, value string }
	keys := func(s agent.Step) []key {
		out := []key{{s.Name, "arguments", canonicalJSON(s.Arguments)}}
		if summary := strings.TrimSpace(s.Summary); summary != "" {
			out = append(out, key{s.Name, "summary", summary})
		}
		return out
	}
	usable := func(s agent.Step) bool { return s.Kind == agent.StepTool && s.Status == agent.StepOK && s.Ref != "" }
	seen := map[key]bool{}
	for _, s := range steps {
		if usable(s) && skip[s.Ref] { // already listed from the draft: a repeat of it says nothing new
			for _, k := range keys(s) {
				seen[k] = true
			}
		}
	}
	// The calls that say something new, newest first, by tool; tools in the order of their newest call.
	var tools []string
	byTool := map[string][]int{}
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if !usable(s) || skip[s.Ref] {
			continue
		}
		ks := keys(s)
		if slices.ContainsFunc(ks, func(k key) bool { return seen[k] }) {
			cut = true
			continue
		}
		for _, k := range ks {
			seen[k] = true
		}
		if _, ok := byTool[s.Name]; !ok {
			tools = append(tools, s.Name)
		}
		byTool[s.Name] = append(byTool[s.Name], i)
	}
	var picked []int
	for round, more := 0, true; more && len(picked) < maxCollected; round++ {
		more = false
		for _, tool := range tools {
			if calls := byTool[tool]; round < len(calls) && len(picked) < maxCollected {
				picked, more = append(picked, calls[round]), true
			}
		}
	}
	total := 0
	for _, calls := range byTool {
		total += len(calls)
	}
	cut = cut || total > len(picked)
	slices.Sort(picked)
	evidence = []Evidence{}
	for _, i := range picked {
		s := steps[i]
		finding := s.Summary
		if strings.TrimSpace(finding) == "" {
			finding = noSummary
		}
		evidence = append(evidence, Evidence{Ref: s.Ref, StepID: s.ID, Tool: s.Name, Finding: finding})
	}
	return evidence, cut
}

// canonicalJSON is a JSON value written out the same way whatever the order of its keys or its
// spacing; what cannot be read is kept as it came.
func canonicalJSON(raw json.RawMessage) string {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return strings.TrimSpace(string(raw))
	}
	out, err := json.Marshal(value)
	if err != nil {
		return strings.TrimSpace(string(raw))
	}
	return string(out)
}

// clipFields cuts every text field of out to maxText characters and names those it cut, as
// "root_cause", "evidence[2].finding" or "gaps[0]" (indexes from 0, in the order stored).
func clipFields(out *outcome) []string {
	var cut []string
	clip := func(path string, s *string) {
		if utf8.RuneCountInString(*s) > maxText {
			*s = string([]rune(*s)[:maxText])
			cut = append(cut, path)
		}
	}
	clip("root_cause", &out.rootCause)
	clip("no_fault", &out.noFault)
	clip("object", &out.object)
	clip("refutation", &out.refutation)
	out.ruledOut = slices.Clone(out.ruledOut)
	for i := range out.ruledOut {
		clip(fmt.Sprintf("ruled_out[%d].reason", i), &out.ruledOut[i].Reason)
	}
	out.evidence = slices.Clone(out.evidence)
	for i := range out.evidence {
		clip(fmt.Sprintf("evidence[%d].finding", i), &out.evidence[i].Finding)
	}
	out.gaps = slices.Clone(out.gaps)
	for i := range out.gaps {
		clip(fmt.Sprintf("gaps[%d]", i), &out.gaps[i])
	}
	out.actions = slices.Clone(out.actions)
	for i := range out.actions {
		clip(fmt.Sprintf("actions[%d].title", i), &out.actions[i].Title)
		clip(fmt.Sprintf("actions[%d].command", i), &out.actions[i].Command)
	}
	return cut
}

// readsOf are the successful read_result calls on step's ref taken after it.
func readsOf(step agent.Step, steps []agent.Step) []agent.Step {
	var pages []agent.Step
	for _, s := range steps {
		if s.Name != "read_result" || s.Kind != agent.StepTool || s.Status != agent.StepOK || s.Seq <= step.Seq {
			continue
		}
		var args struct {
			Ref string `json:"ref"`
		}
		if json.Unmarshal(s.Arguments, &args) == nil && args.Ref == step.Ref {
			pages = append(pages, s)
		}
	}
	return pages
}
