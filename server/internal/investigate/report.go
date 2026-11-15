package investigate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/agenttools"
)

// Report statuses.
const (
	StatusQueued        = "queued"
	StatusInvestigating = "investigating"
	StatusPending       = "pending"
	StatusConfirmed     = "confirmed"
	StatusRejected      = "rejected"
	StatusInconclusive  = "inconclusive"
	StatusFailed        = "failed"
	StatusSkipped       = "skipped"
)

// Report is one investigation of an incident, as the API returns it.
type Report struct {
	ID          int64  `json:"id"`
	IncidentID  int64  `json:"incident_id"`
	Trigger     string `json:"trigger"`
	RequestedBy string `json:"requested_by"`
	Status      string `json:"status"`
	ReasonCode  string `json:"reason_code"`
	// Language is what the report was asked to be written in (zh-CN, zh-TW, en); empty for reports from before it was recorded.
	Language       string        `json:"-"`
	Reason         string        `json:"reason"`
	ModelName      string        `json:"model_name"`
	RunID          *int64        `json:"run_id"`
	RootCause      string        `json:"root_cause"`
	Candidate      string        `json:"candidate"`
	Refutation     string        `json:"refutation"`
	RuledOut       []RuledOut    `json:"ruled_out"`
	Object         string        `json:"object"`
	WindowStart    *time.Time    `json:"window_start"`
	WindowEnd      *time.Time    `json:"window_end"`
	Evidence       []Evidence    `json:"evidence"`
	Gaps           []string      `json:"gaps"`
	TraceResume    []TraceResume `json:"trace_resume"`
	Actions        []Action      `json:"actions"`
	ToolCalls      int           `json:"tool_calls"`
	DurationMS     int64         `json:"duration_ms"`
	CreatedAt      time.Time     `json:"created_at"`
	StartedAt      *time.Time    `json:"started_at"`
	FinishedAt     *time.Time    `json:"finished_at"`
	ReviewedByName string        `json:"reviewed_by_name"`
	ReviewedAt     *time.Time    `json:"reviewed_at"`
	ReviewNote     string        `json:"review_note"`
}

// Evidence is one fact backed by one successful tool call of the run.
type Evidence struct {
	Ref     string `json:"ref"`
	StepID  int64  `json:"step_id"`
	Tool    string `json:"tool"`
	Finding string `json:"finding"`
	// Source is where a piece of evidence read from the knowledge base came from; nil for every other.
	Source *EvidenceSource `json:"source,omitempty"`
}

type EvidenceSource struct {
	Title   string `json:"title"`
	Heading string `json:"heading"`
	Link    string `json:"link"`
}

type TraceResume struct {
	Repo      string `json:"repo"`
	Direction string `json:"direction"`
	Cursor    string `json:"cursor"`
	// ExpiresAt is when the cursor stops being accepted (RFC3339); the console hides it after.
	ExpiresAt string `json:"expires_at,omitempty"`
	Looked    int    `json:"looked"`
	Planned   int    `json:"planned"`
}

// RuledOut records why a candidate was not selected.
type RuledOut struct {
	Candidate string `json:"candidate"`
	Reason    string `json:"reason"`
}

// Action is a suggested next step. Nothing is ever carried out by the investigation itself.
type Action struct {
	Kind    string `json:"kind"` // readonly | approval | ticket
	Title   string `json:"title"`
	Command string `json:"command"`
}

const (
	conclusionRootCause    = "root_cause"
	conclusionInconclusive = "inconclusive"

	maxEvidence = 20
	maxGaps     = 10
	maxActions  = 8
	maxRuledOut = 5

	maxRootCause      = 300
	maxObject         = 200
	maxFinding        = 500
	maxGap            = 300
	maxTitle          = 200
	maxCommand        = 1000
	maxRefutation     = 500
	maxRuledOutReason = 300
)

// submission is the arguments of submit_report.
type submission struct {
	Conclusion  string     `json:"conclusion"`
	RootCause   string     `json:"root_cause"`
	Candidate   string     `json:"candidate"`
	Refutation  string     `json:"refutation"`
	RuledOut    []RuledOut `json:"ruled_out"`
	Object      string     `json:"object"`
	WindowStart string     `json:"window_start"`
	WindowEnd   string     `json:"window_end"`
	Evidence    []struct {
		Ref     string `json:"ref"`
		Finding string `json:"finding"`
	} `json:"evidence"`
	Gaps    []string `json:"gaps"`
	Actions []Action `json:"actions"`
}

const submitName = "submit_report"

const submitDescription = `提交本次事件调查的结构化结论，调查到此结束。
- conclusion：root_cause（证据足以支持一个根因）或 inconclusive（证据不足，没能确定根因）。
- root_cause：一句话写明最可能的根因；conclusion 为 root_cause 时必填。
- candidate：选中的候选编号（如 C1），必须来自本次运行里最后一次成功的 get_rca_candidates 结果；根因不在候选里、或没有候选时留空串。
- refutation：为推翻排第一的候选查了什么、有没有推翻，最多 500 字；本次运行最后一次成功的 get_rca_candidates 的 verdict 为 candidates 或 insufficient_baseline 时，conclusion 为 root_cause 就必须填写；基线历史不足时，必须写明本次其它工具结果里的独立证据。
- ruled_out：没选的候选为什么不是，格式为 [{"candidate":"C2","reason":"…"}]，最多 5 条，reason 最多 300 字；candidate 必须来自本次运行里最后一次成功的 get_rca_candidates 结果。
- object：涉及的对象（服务、主机、设备、数据库等）。
- window_start / window_end：问题的时间窗，RFC3339 格式并带时区，如 2026-11-13T10:05:00+08:00；不确定就留空串。
- evidence：依据，每条 ref 必须是本次运行里一次成功工具调用的引用号（如 E2），finding 只写那次调用里看到的事实，提到的候选编号和日志模板编号必须出现在那次调用的结果里；同一个引用号可以被多条依据引用。conclusion 为 root_cause 时至少一条。引用知识库内容时写明文档和节，并标明仅供参考；根因的依据不能只有知识库内容。
- gaps：没查到、工具失败或没能确认的部分。
- actions：建议的后续操作，只是建议，不代表已经执行。kind 取 readonly（只读查询，可以直接做）、approval（会改动环境，需要审批）或 ticket（变更类，走工单）；title 必填，command 可选。`

var submitSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["conclusion", "evidence", "gaps", "actions"],
  "properties": {
    "conclusion": {"type": "string", "enum": ["root_cause", "inconclusive"]},
    "root_cause": {"type": "string"},
    "candidate": {"type": "string", "description": "选中的候选编号，如 C1；根因不在候选里或没有候选时留空串"},
    "refutation": {"type": "string", "maxLength": 500, "description": "为推翻排第一的候选查了什么、有没有推翻；基线历史不足时，写明本次其它工具结果里的独立证据"},
    "ruled_out": {"type": "array", "maxItems": 5, "items": {
      "type": "object", "additionalProperties": false, "required": ["candidate", "reason"],
      "properties": {"candidate": {"type": "string"}, "reason": {"type": "string", "maxLength": 300}}}},
    "object": {"type": "string"},
    "window_start": {"type": "string", "description": "RFC3339，带时区；不确定就留空串"},
    "window_end": {"type": "string", "description": "RFC3339，带时区；不确定就留空串"},
    "evidence": {"type": "array", "maxItems": 20, "items": {
      "type": "object", "additionalProperties": false, "required": ["ref", "finding"],
      "properties": {"ref": {"type": "string"}, "finding": {"type": "string"}}}},
    "gaps": {"type": "array", "maxItems": 10, "items": {"type": "string"}},
    "actions": {"type": "array", "maxItems": 8, "items": {
      "type": "object", "additionalProperties": false, "required": ["kind", "title"],
      "properties": {
        "kind": {"type": "string", "enum": ["readonly", "approval", "ticket"]},
        "title": {"type": "string"},
        "command": {"type": "string"}}}}
  }
}`)

func submitTool() *agent.FinalTool {
	return &agent.FinalTool{Name: submitName, Description: submitDescription, Schema: submitSchema, Check: check}
}

// citable maps the ref of every successful tool call of the run to its step.
func citable(steps []agent.Step) (map[string]agent.Step, []string) {
	byRef := map[string]agent.Step{}
	var refs []string
	for _, s := range steps {
		if s.Kind == agent.StepTool && s.Status == agent.StepOK && s.Ref != "" {
			byRef[s.Ref] = s
			refs = append(refs, s.Ref)
		}
	}
	return byRef, refs
}

// origin follows result pages back to the tool that produced their evidence.
func origin(step agent.Step, byRef map[string]agent.Step) agent.Step {
	first := step
	seen := map[string]bool{}
	for step.Name == "read_result" {
		var args struct {
			Ref string `json:"ref"`
		}
		if json.Unmarshal(step.Arguments, &args) != nil || seen[args.Ref] {
			return first
		}
		seen[args.Ref] = true
		next, ok := byRef[args.Ref]
		if !ok {
			return first
		}
		step = next
	}
	return step
}

var (
	candidateIDPattern      = regexp.MustCompile(`"id"\s*:\s*"(C[0-9]+)"`)
	candidateVerdictPattern = regexp.MustCompile(`"verdict"\s*:\s*"([^"]*)"`)
	candidateObjectPattern  = regexp.MustCompile(`"id"\s*:\s*"(C[0-9]+)"\s*,\s*"object"\s*:\s*"([^"]*)"`)
	reportIDPattern         = regexp.MustCompile(`C[0-9]+|T-[0-9a-f]{6}`)
)

// mentionedIDs finds candidate and template IDs delimited by non-alphanumeric characters.
func mentionedIDs(s string) []string {
	isAlnum := func(c byte) bool {
		return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
	}
	var ids []string
	for _, match := range reportIDPattern.FindAllStringIndex(s, -1) {
		if match[0] > 0 && isAlnum(s[match[0]-1]) || match[1] < len(s) && isAlnum(s[match[1]]) {
			continue
		}
		ids = append(ids, s[match[0]:match[1]])
	}
	return ids
}

// check is the Check of submit_report. Every problem found is listed, so the model can fix them
// in one go; nothing is cut short silently, because a shortened finding could change its meaning.
func check(args json.RawMessage, steps []agent.Step) error {
	var in submission
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return fmt.Errorf("参数不符合要求（%s）", err.Error())
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("参数后面还有多余的内容")
	}

	var problems []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	tooLong := func(what, s string, limit int) {
		if utf8.RuneCountInString(s) > limit {
			bad("%s超过 %d 字，请精简", what, limit)
		}
	}

	switch in.Conclusion {
	case conclusionRootCause:
		if strings.TrimSpace(in.RootCause) == "" {
			bad("conclusion 为 root_cause 时 root_cause 不能为空")
		}
		if len(in.Evidence) == 0 {
			bad("conclusion 为 root_cause 时至少要有一条依据")
		}
	case conclusionInconclusive:
	default:
		bad("conclusion 只能是 root_cause 或 inconclusive")
	}
	tooLong("root_cause ", in.RootCause, maxRootCause)
	tooLong("object ", in.Object, maxObject)
	tooLong("refutation ", in.Refutation, maxRefutation)

	// Candidate IDs are numbered per result, so C1 of one call and C1 of a later call may be
	// different objects. Only the last successful result counts, as on the report page.
	var candidates []string
	objects := map[string]string{} // candidate ID -> its object, in the last result
	verdict := ""
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if s.Kind != agent.StepTool || s.Status != agent.StepOK || s.Name != "get_rca_candidates" {
			continue
		}
		if match := candidateVerdictPattern.FindStringSubmatch(s.Result); match != nil {
			verdict = match[1]
		}
		for _, match := range candidateIDPattern.FindAllStringSubmatch(s.Result, -1) {
			if !slices.Contains(candidates, match[1]) {
				candidates = append(candidates, match[1])
			}
		}
		for _, match := range candidateObjectPattern.FindAllStringSubmatch(s.Result, -1) {
			objects[match[1]] = match[2]
		}
		break
	}
	available := strings.Join(candidates, "、")
	if available == "" {
		available = "无"
	}
	if in.Candidate != "" && !slices.Contains(candidates, in.Candidate) {
		bad("candidate %q 不是本次运行里最后一次成功的 get_rca_candidates 返回的候选编号，可用的编号：%s", in.Candidate, available)
	}
	// A model that read C1 off an earlier call means that call's object; the ID alone cannot tell.
	// Naming the object the last result gives that ID is what makes the choice unambiguous.
	if object := objects[in.Candidate]; in.Candidate != "" && object != "" && !namesObject(in.Object, object) {
		bad("candidate %s 在最后一次 get_rca_candidates 结果里是 %s，与 object %q 不一致；请按最后一次结果选编号，或把 object 写成所选候选的对象", in.Candidate, object, in.Object)
	}
	if in.Conclusion == conclusionRootCause && strings.TrimSpace(in.Refutation) == "" {
		switch verdict {
		case "candidates":
			bad("本次运行已有候选，conclusion 为 root_cause 时 refutation 不能为空，请说明为推翻排第一的候选查了什么、有没有推翻")
		case "insufficient_baseline":
			// A short baseline cannot establish novelty, so a root cause needs independent evidence.
			bad("基线历史不足，候选只是线索；要认定根因，必须写明本次其它工具结果里的独立证据")
		}
	}
	if len(in.RuledOut) > maxRuledOut {
		bad("ruled_out 最多 %d 条", maxRuledOut)
	}
	for i, r := range in.RuledOut {
		if !slices.Contains(candidates, r.Candidate) {
			bad("第 %d 条 ruled_out 的 candidate %q 不是本次运行里最后一次成功的 get_rca_candidates 返回的候选编号，可用的编号：%s", i+1, r.Candidate, available)
		}
		tooLong(fmt.Sprintf("第 %d 条 ruled_out 的 reason ", i+1), r.Reason, maxRuledOutReason)
	}

	start, okStart := parseWindow(in.WindowStart)
	end, okEnd := parseWindow(in.WindowEnd)
	if !okStart {
		bad("window_start 不是 RFC3339 时间（应带时区，如 2026-11-13T10:05:00+08:00），不确定就留空串")
	}
	if !okEnd {
		bad("window_end 不是 RFC3339 时间（应带时区，如 2026-11-13T10:05:00+08:00），不确定就留空串")
	}
	if start != nil && end != nil && start.After(*end) {
		bad("window_start 晚于 window_end")
	}

	if len(in.Evidence) > maxEvidence {
		bad("依据最多 %d 条", maxEvidence)
	}
	byRef, refs := citable(steps)
	var unknown []string
	onlyKnowledge := len(in.Evidence) > 0
	independent := false
	for i, e := range in.Evidence {
		if strings.TrimSpace(e.Finding) == "" {
			bad("第 %d 条依据的 finding 为空", i+1)
		}
		tooLong(fmt.Sprintf("第 %d 条依据的 finding ", i+1), e.Finding, maxFinding)
		if step, ok := byRef[e.Ref]; !ok {
			unknown = append(unknown, fmt.Sprintf("%q", e.Ref))
			onlyKnowledge = false
		} else {
			source := origin(step, byRef)
			if source.Name != "search_knowledge" && source.Name != "read_knowledge" {
				onlyKnowledge = false
				if source.Name != "get_rca_candidates" {
					independent = true
				}
			}
			ids := mentionedIDs(step.Result)
			for _, id := range mentionedIDs(e.Finding) {
				if !slices.Contains(ids, id) {
					bad("第 %d 条依据的编号 %s 没有出现在引用 %s 的结果里", i+1, id, e.Ref)
				}
			}
		}
	}
	if in.Conclusion == conclusionRootCause && onlyKnowledge {
		bad("根因的依据不能只有知识库内容：知识库只是参考，请至少引用一条本次的指标、日志、调用链等工具结果，或把 conclusion 设为 inconclusive")
	}
	if in.Conclusion == conclusionRootCause && verdict == "insufficient_baseline" && !independent {
		bad("基线历史不足时，根因必须有候选结果之外的依据：请至少引用一条本次其它工具（指标、日志、调用链等）成功取得的结果，或把 conclusion 设为 inconclusive")
	}
	if len(unknown) > 0 {
		if len(refs) == 0 {
			bad("还没有任何成功的工具调用，不能提交根因，请先取证或把 conclusion 设为 inconclusive")
		} else {
			bad("依据引用的 %s 不是本次运行里成功工具调用的引用号，可用的引用号：%s", strings.Join(unknown, "、"), strings.Join(refs, "、"))
		}
	}

	if len(in.Gaps) > maxGaps {
		bad("gaps 最多 %d 条", maxGaps)
	}
	for i, g := range in.Gaps {
		tooLong(fmt.Sprintf("第 %d 条 gap ", i+1), g, maxGap)
	}

	if len(in.Actions) > maxActions {
		bad("建议操作最多 %d 条", maxActions)
	}
	for i, a := range in.Actions {
		if a.Kind != "readonly" && a.Kind != "approval" && a.Kind != "ticket" {
			bad("第 %d 条建议操作的 kind 只能是 readonly、approval 或 ticket", i+1)
		}
		if strings.TrimSpace(a.Title) == "" {
			bad("第 %d 条建议操作的 title 为空", i+1)
		}
		tooLong(fmt.Sprintf("第 %d 条建议操作的 title ", i+1), a.Title, maxTitle)
		tooLong(fmt.Sprintf("第 %d 条建议操作的 command ", i+1), a.Command, maxCommand)
	}

	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "；"))
	}
	return nil
}

// namesObject tells whether the report's object names the candidate's object: the whole of it, or
// one of the parts it lists ("order-api → mysql-orders"), compared exactly and without regard to
// case. A prefix is not a name: prod-node-1 does not name prod-node-17.
func namesObject(object, name string) bool {
	// An edge may be written with or without spaces, and with -> for the arrow.
	normalize := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(s, "->", "→")), ""))
	}
	name = normalize(name)
	if normalize(object) == name {
		return true
	}
	parts := strings.FieldsFunc(strings.ReplaceAll(object, "->", "→"), func(r rune) bool {
		return r == '→' || r == ',' || r == '，' || r == '、' || r == ';' || r == '；' || unicode.IsSpace(r)
	})
	return slices.ContainsFunc(parts, func(part string) bool { return normalize(part) == name })
}

// parseWindow reads one end of the time window: an empty string is "not known".
func parseWindow(s string) (*time.Time, bool) {
	if strings.TrimSpace(s) == "" {
		return nil, true
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, false
	}
	return &t, true
}

// outcome is what a finished run makes of a report.
type outcome struct {
	status      string
	reasonCode  string
	reason      string
	rootCause   string
	candidate   string
	refutation  string
	ruledOut    []RuledOut
	object      string
	windowStart *time.Time
	windowEnd   *time.Time
	evidence    []Evidence
	gaps        []string
	traceResume []TraceResume
	actions     []Action
}

const (
	gapAfterLimit   = "调查在达到上限后提交，可能不完整"
	gapToolsMissing = "有一组工具当时不可用"
	noSummary       = "（这次调用没有摘要，展开看结果）"
)

// settle turns the result of a run into a report. Only a submission that passed check and says
// root_cause becomes a candidate root cause; in every other case the report shows no root cause,
// and its evidence is what the system itself saw succeed in the run, never text of the model.
func settle(res agent.Result, steps []agent.Step) (out outcome) {
	defer func() {
		out.gaps = append(out.gaps, traceGaps(steps)...)
		out.traceResume = traceResumes(steps)
	}()
	switch {
	case res.Status == agent.StatusFailed:
		reason := res.Error
		if reason == "" {
			reason = "调查没有完成"
		}
		return outcome{status: StatusFailed, reasonCode: "run_failed", reason: reason, evidence: collected(steps)}
	case res.Status == agent.StatusCancelled:
		return outcome{status: StatusFailed, reasonCode: "cancelled", reason: "服务停止，调查中断，可以重新分析", evidence: collected(steps)}
	case res.Final != nil:
		return submitted(res, steps)
	}
	reasons := map[string]string{
		agent.StopNoFinalAnswer: "模型没有按要求提交结构化结论，所以没有给出根因",
		agent.StopMaxSteps:      "达到模型轮数上限，模型没有提交结论",
		agent.StopMaxToolCalls:  "达到工具调用次数上限，模型没有提交结论",
		agent.StopMaxDuration:   "达到调查的总时长上限，模型没有提交结论",
		agent.StopMaxTokens:     "模型的回答被截断，没有提交结论",
	}
	reason, ok := reasons[res.StopReason]
	if !ok {
		reason = "模型没有提交结构化结论"
	}
	code := res.StopReason
	if code == "" {
		code = agent.StopNoFinalAnswer
	}
	return outcome{status: StatusInconclusive, reasonCode: code, reason: reason + "。下面是调查中取得的依据，可以重新分析。", evidence: collected(steps)}
}

func submitted(res agent.Result, steps []agent.Step) outcome {
	var in submission
	_ = json.Unmarshal(res.Final, &in) // it passed check
	byRef, _ := citable(steps)
	out := outcome{
		candidate:  in.Candidate,
		refutation: in.Refutation,
		ruledOut:   append([]RuledOut{}, in.RuledOut...),
		object:     in.Object,
		gaps:       append([]string{}, in.Gaps...),
		actions:    append([]Action{}, in.Actions...),
	}
	out.windowStart, _ = parseWindow(in.WindowStart)
	out.windowEnd, _ = parseWindow(in.WindowEnd)
	for _, e := range in.Evidence {
		step := byRef[e.Ref]
		item := Evidence{Ref: e.Ref, StepID: step.ID, Tool: step.Name, Finding: e.Finding}
		source := origin(step, byRef)
		switch source.Name {
		case "read_knowledge":
			if title, heading, link, ok := agenttools.KnowledgeSource(source.Result); ok {
				item.Source = &EvidenceSource{Title: title, Heading: heading, Link: link}
			}
		case "search_knowledge": // its hits carry their sections: the one the finding names, or the only one
			if title, heading, link, ok := agenttools.KnowledgeHitSource(source.Result, e.Finding); ok {
				item.Source = &EvidenceSource{Title: title, Heading: heading, Link: link}
			}
		}
		out.evidence = append(out.evidence, item)
	}
	if res.Status == agent.StatusLimit {
		out.gaps = append(out.gaps, gapAfterLimit)
	}
	if in.Conclusion == conclusionRootCause {
		out.status, out.rootCause = StatusPending, in.RootCause
	} else {
		out.status, out.reasonCode, out.reason = StatusInconclusive, "model_inconclusive", "模型判断证据不足以确定根因"
	}
	return out
}

// collected is every successful tool call of the run, as evidence the system recorded itself.
func collected(steps []agent.Step) []Evidence {
	evidence := []Evidence{}
	for _, s := range steps {
		if s.Kind == agent.StepTool && s.Status == agent.StepOK && s.Ref != "" {
			finding := s.Summary
			if strings.TrimSpace(finding) == "" {
				finding = noSummary
			}
			evidence = append(evidence, Evidence{Ref: s.Ref, StepID: s.ID, Tool: s.Name, Finding: finding})
		}
	}
	return evidence
}
