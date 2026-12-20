package investigate

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/redact"
)

// Report statuses. A report that reached a conclusion is awaiting review: the conclusion is a
// candidate until a person confirms or rejects it.
const (
	StatusQueued         = "queued"
	StatusInvestigating  = "investigating"
	StatusAwaitingReview = "awaiting_review"
	StatusConfirmed      = "confirmed"
	StatusRejected       = "rejected"
	StatusInconclusive   = "inconclusive"
	StatusFailed         = "failed"
	StatusSkipped        = "skipped"
)

// Report is one investigation of an incident, as the API returns it.
type Report struct {
	ID          int64  `json:"id"`
	IncidentID  int64  `json:"incident_id"`
	Trigger     string `json:"trigger"`
	RequestedBy string `json:"requested_by"`
	Status      string `json:"status"`
	ReasonCode  string `json:"reason_code"`
	// ReasonParams are the values the console uses to render the reason, including its variant.
	ReasonParams map[string]any `json:"reason_params"`
	// Language is what the report was asked to be written in (zh-CN, zh-TW, en); empty for reports from before it was recorded.
	Language string `json:"-"`
	// Reason is the server's Chinese wording for logs and evaluation. The console renders
	// reason_code and reason_params.
	Reason          string `json:"-"`
	ModelName       string `json:"model_name"`
	PromptHash      string `json:"prompt_hash,omitempty"`
	RunID           *int64 `json:"run_id"`
	Mode            string `json:"mode,omitempty"`
	ManualRootCause bool   `json:"manual_root_cause,omitempty"`
	RootCause       string `json:"root_cause"`
	// NoFault is why the investigation found that the alert reflects no fault, in one sentence; set only
	// for a report concluding no_fault, whose RootCause, Candidate, Object and Agreement are then empty.
	NoFault   string `json:"no_fault"`
	Candidate string `json:"candidate"`
	// Agreement is how the root cause stands to the algorithm's candidates (AgreementTop, ...); "" without
	// a root cause.
	Agreement string `json:"rca_agreement"`
	// TopObject is the object of the first candidate the root cause was compared with; "" when none was.
	TopObject      string        `json:"rca_top_object"`
	Refutation     string        `json:"refutation"`
	RuledOut       []RuledOut    `json:"ruled_out"`
	Object         string        `json:"object"`
	WindowStart    *time.Time    `json:"window_start"`
	WindowEnd      *time.Time    `json:"window_end"`
	Evidence       []Evidence    `json:"evidence"`
	Gaps           []string      `json:"gaps"`
	SystemGaps     []Gap         `json:"system_gaps"`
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
	// ProcessPurgedAt is when the steps of the run were deleted after the retention period; the
	// calls the evidence and candidates point at stay.
	ProcessPurgedAt *time.Time `json:"process_purged_at"`
	// TruncatedFields names the fields the platform cut short as the report was stored: a text field
	// ("root_cause", "evidence[2].finding", indexes from 0) or a whole list ("evidence", "gaps").
	TruncatedFields []string `json:"truncated_fields"`
	// Retry is set while the model call of a running investigation waits to be sent again; it is
	// known to the process running it only, and gone once the call goes through or the run ends.
	Retry *agent.Retry `json:"retry,omitempty"`
	// ModelRetries is how often the investigation was queued again after the model was briefly
	// unavailable or the server stopped under it; RetryAt is when the latest such retry may start.
	ModelRetries int        `json:"model_retries"`
	RetryAt      *time.Time `json:"retry_at"`
	// EarlierRuns are the runs of the attempts before the one RunID points at, oldest first: a report
	// queued again starts a new run. Their steps are purged with the report.
	EarlierRuns []int64 `json:"earlier_runs"`
	// SteerNotes are the clues people added during earlier attempts (or while it waited to be tried
	// again), oldest first, which the next attempt starts with; at most maxSteerNotes of them and
	// maxSteerNoteRunes of text in all (retry.go).
	SteerNotes []SteerNote `json:"steer_notes"`
	// InputTokens and OutputTokens add up the model tokens of every attempt (EarlierRuns and RunID);
	// ToolCalls and DurationMS likewise count the calls and the run time of every attempt.
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	// CacheReadTokens is nil unless the cache counts cover all of those input tokens.
	CacheReadTokens *int64 `json:"cache_read_tokens"`
	// ActionResults are the approval requests the investigation filed (propose_action), newest first,
	// with what became of them, read live; an action of the report points at one by RequestID.
	ActionResults []actions.Result `json:"action_results,omitempty"`

	Headline         string            `json:"headline"`
	RefutationChecks []RefutationCheck `json:"refutation_checks"`
}

// Gap is a gap the platform adds to a report: a code and its params, which the console words;
// GapText words it in Chinese for whoever reads the report as text (the evaluation's judge).
type Gap struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

// GapText returns the report wording for a system gap.
func GapText(g Gap) string {
	switch g.Code {
	case "tools_missing":
		return "有一组工具当时不可用"
	case "related_incomplete":
		return "关联告警评估未完成：模型多次没有交代全部同期告警，已保存它的结论，没交代的告警记为判断不了"
	case "group_unaccounted":
		return fmt.Sprintf("融合分析不完整：有 %v 个故障组成员调查没有交代，已记为判断不了", g.Params["count"])
	case "outside_unaccounted":
		return fmt.Sprintf("%v 条组外同期告警未完成评估", g.Params["count"])
	case "version_trace":
		return fmt.Sprintf("版本追溯：已追溯 %v 个版本区间，未继续（自动调查里没有人确认）；可在控制台对话里接着追溯", g.Params["looked"])
	case "draft_rejected":
		detail, _ := g.Params["detail"].(string)
		return "报告草稿未通过校验：" + detail
	case "check_waived":
		problems, ok := g.Params["problems"].([]draftProblem)
		if !ok {
			// Stored gaps are decoded through map[string]any.
			if raw, err := json.Marshal(g.Params["problems"]); err == nil {
				_ = json.Unmarshal(raw, &problems)
			}
		}
		return "报告提交时有校验项未满足，已按现有证据出报告：" + draftProblemsText(problems)
	case "late_clues":
		var clues []string
		switch values := g.Params["clues"].(type) {
		case []string:
			clues = values
		case []any:
			for _, value := range values {
				if clue, ok := value.(string); ok {
					clues = append(clues, clue)
				}
			}
		}
		return "调查结束后才收到、没来得及用上的补充线索：" + strings.Join(clues, "；")
	}
	return ""
}

// SteerNote is a clue a person added to an investigation: when, who, and what they said.
type SteerNote struct {
	At   time.Time `json:"at"`
	Who  string    `json:"who"`
	Text string    `json:"text"`
}

// String is the note as the run is given it: signed, as a person says it in the middle of a run.
func (n SteerNote) String() string {
	if n.Who == "" {
		return n.Text
	}
	return n.Who + "：" + n.Text
}

// Evidence is one fact backed by one successful tool call of the run.
type Evidence struct {
	Ref     string `json:"ref"`
	StepID  int64  `json:"step_id"`
	Tool    string `json:"tool"`
	Finding string `json:"finding"`
	// Source is where a piece of evidence read from the knowledge base came from; nil for every other.
	Source *EvidenceSource `json:"source,omitempty"`
	// Origin is set only in a report stored without a submission that passed check: "draft" for a
	// finding of the model's last draft, "platform" for a tool call the platform listed itself.
	Origin string `json:"origin,omitempty"`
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

// RefutationCheck describes one attempt to disprove a candidate and cites this run's observations.
type RefutationCheck struct {
	Check  string   `json:"check"`
	Result string   `json:"result"`
	Refs   []string `json:"refs"`
}

// Action is a suggested next step. Nothing is ever carried out by the investigation itself.
type Action struct {
	Kind    string `json:"kind"` // readonly | approval | ticket
	Title   string `json:"title"`
	Command string `json:"command"`
	// RequestID is the approval request propose_action filed for it in the run, 0 when none; the report
	// shows what became of it (Report.ActionResults).
	RequestID int64 `json:"request_id,omitempty"`
}

// redactActionCommands redacts commands in report suggestions only, leaving approval requests intact.
func redactActionCommands(items []Action) {
	for i := range items {
		items[i].Command, _ = redact.String(items[i].Command)
	}
}

const (
	conclusionRootCause    = "root_cause"
	conclusionInconclusive = "inconclusive"
	// conclusionNoFault says the results of the run show the alert reflects no fault: a false alarm,
	// an ordinary swing within the baseline, planned work, or something that recovered with no effect.
	// Finding nothing is not it: that stays inconclusive.
	conclusionNoFault = "no_fault"

	// A report keeps at most this many items of each list; what goes past is cut and the report
	// says so (truncated_fields). The model is not sent back for it.
	maxEvidence = 20
	maxGaps     = 10
	maxActions  = 8
	maxRuledOut = 5
	// maxCollected is how many tool calls the platform lists itself in a report stored without a
	// submission that passed check; past it they are cut and the report says so.
	maxCollected = 30

	// maxText is the width, in characters, a report keeps of each text field. A longer one is cut as
	// it is stored and marked, never sent back.
	maxText = 4000
)

// submission is the arguments of submit_report.
type submission struct {
	Conclusion  string     `json:"conclusion"`
	RootCause   string     `json:"root_cause"`
	NoFault     string     `json:"no_fault"`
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

	Headline         string            `json:"headline"`
	RefutationChecks []RefutationCheck `json:"refutation_checks"`
}

const submitName = "submit_report"

const submitDescription = `提交本次事件调查的结构化结论，调查到此结束。
正文（headline、root_cause、no_fault、refutation_checks 的 check、evidence 的 finding、gaps、actions 的 title、ruled_out 的 reason）一律按首条消息指定的回答语言写，简洁直接，只写关键信息。
- conclusion：root_cause（证据足以支持一个根因）、no_fault（本次工具结果正面表明这次告警不对应真实故障）或 inconclusive（证据不足，没能确定）；依据不足时如实提交已有依据和缺口。
- no_fault：conclusion 为 no_fault 时必填，一句话写明为什么不是故障、属于哪种情况。这时 candidate 留空串、不写 root_cause；依据至少一条来自指标、日志、调用链等工具；有排第一的候选时要在 ruled_out 里排除它并带引用号。没查到问题、工具失败或数据缺失都不是 no_fault，提交 inconclusive。
- root_cause：选择根因时，先写 {"conclusion":"root_cause","root_cause":"故障对象、失败机制及影响"}，用本次证据支持的具体内容替换示例，再补其他字段。headline、object 和 candidate 均不能代替 root_cause。无法写明根因时选 inconclusive。
- candidate：选中的候选编号，只写编号（如 C1），必须来自本次运行里最后一次成功的 get_rca_candidates 结果；根因不在候选里、或没有候选时留空串。给了 candidate 时，报告的对象由平台按该候选填写。
- headline：页首结论，最多 40 字，超出会被截短。数字可用 {{E5:series.max}} 或 {{E5:value}} 引用已在 evidence 或 refutation_checks 声明的单序列、单值结果，由平台回填。
- refutation_checks：为推翻排第一的候选查了什么、结果如何。最多 5 条，每条 check 最多 40 字；result 写 held（仍成立）、refuted（已推翻）或 inconclusive（未能判断）；refs 写本次成功调用的引用号，前两种须有支持判定的依据。最后一次成功的 get_rca_candidates 的 verdict 为 candidates 或 insufficient_baseline 且 conclusion 为 root_cause 时，至少写一条。基线不足的线索查不清时填 inconclusive，根因须引用独立观测。
- ruled_out：没选的候选为什么不是，格式为 [{"candidate":"C2","reason":"…"}]；candidate 只写编号，必须来自最后一次成功的 get_rca_candidates 结果。
- object：根因对象名。没有 candidate 时填写；给了 candidate 时由平台按候选填写。
- window_start / window_end：问题的时间窗，RFC3339 格式并带时区，如 2026-11-13T10:05:00+08:00；不确定就留空串。
- evidence：依据，每条 ref 必须是本次运行里一次成功工具调用的引用号（如 E2），finding 只写那次调用里看到的事实，提到的候选编号和日志模板编号必须出现在那次调用的结果里；同一个引用号可以被多条依据引用，只列关键的几条。root_cause 至少引用一条本次实际观测到目标状态的结果。技能、候选、知识库、代码、空查询和仅供旁证的结果不能单独支持根因。引用知识库内容时写明文档和节，并标明仅供参考。
- gaps：没查到、工具失败或没能确认的部分。
- actions：建议的后续操作，只是建议，不代表已经执行。kind 必填，取 readonly（只读查询，可以直接做）、approval（会改动环境，需要审批）或 ticket（变更类，走工单）；title 必填，command 可选。已用 propose_action 提交成审批单的，写上它返回的 request_id，报告里会显示它的审批和执行结果；没有提交成审批单的 approval 建议需要人工执行，title 里注明「需人工执行」。`

// submitSchema describes the arguments. It holds only what the engine checks before the report is
// read: the types, and the fields without which a report cannot be checked at all. Lengths, counts
// and the wording of a field are tolerated as the report is stored.
var submitSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["conclusion"],
  "properties": {
    "conclusion": {"type": "string", "enum": ["root_cause", "no_fault", "inconclusive"], "description": "选择 root_cause 时必须同时填写非空 root_cause 正文，选择 no_fault 时必须填写非空 no_fault 正文。依据不足选 inconclusive。"},
    "root_cause": {"type": "string", "description": "按指定的回答语言写，一句话根因及对象的补充说明；conclusion 为 root_cause 时必填"},
    "no_fault": {"type": "string", "description": "按指定的回答语言写，一句话说明为什么这次告警不是故障；conclusion 为 no_fault 时必填"},
    "candidate": {"type": "string", "description": "只写最后一次成功的 get_rca_candidates 中的候选编号，如 C1；不在候选里时留空串。给了它，对象由平台按候选填写"},
    "headline": {"type": "string", "maxLength": 40, "description": "填写对应的结论正文后再写页首短标题，可用 {{E5:value}} 引用有依据的数字"},
    "refutation_checks": {"type": "array", "maxItems": 5, "items": {
      "type": "object", "additionalProperties": false, "required": ["check", "result", "refs"],
      "properties": {
        "check": {"type": "string", "maxLength": 40, "description": "按指定的回答语言写核验问题与结果"},
        "result": {"type": "string", "enum": ["held", "refuted", "inconclusive"]},
        "refs": {"type": "array", "items": {"type": "string"}, "description": "支持该核验结果的本次工具调用引用号"}
      }}},
    "refutation": {"type": "string", "description": "按指定的回答语言写，为推翻排第一的候选查了什么、有没有推翻；基线历史不足时写明本次其它工具的独立证据"},
    "ruled_out": {"type": "array", "description": "没选的候选及理由", "items": {
      "type": "object", "additionalProperties": false, "required": ["candidate"],
      "properties": {"candidate": {"type": "string", "description": "最后一次成功的 get_rca_candidates 中未选的候选编号，如 C2"}, "reason": {"type": "string", "description": "按指定的回答语言写未选该候选的理由"}}}},
    "object": {"type": "string", "description": "没有 candidate 时写涉及的对象名，例如 order-api。给了 candidate 时可以不写；候选是服务、而故障落在它的某一个实例上时，写到这个实例，例如 kafka@node-3:9092"},
    "window_start": {"type": "string", "description": "RFC3339，带时区；不确定就留空串"},
    "window_end": {"type": "string", "description": "RFC3339，带时区；不确定就留空串"},
    "evidence": {"type": "array", "description": "依据，按指定的回答语言写；根因至少引用一条本次实际观测到目标状态的结果", "items": {
      "type": "object", "additionalProperties": false, "required": ["ref"],
      "properties": {"ref": {"type": "string", "description": "本次成功工具调用的引用号，如 E2"}, "finding": {"type": "string", "description": "按指定的回答语言写引用结果里的事实；提到的候选或日志模板编号须出现在该结果中"}}}},
    "gaps": {"type": "array", "description": "按指定的回答语言写没查到或没能确认的部分", "items": {"type": "string"}},
    "actions": {"type": "array", "description": "建议的后续操作，title 按指定的回答语言写", "items": {
      "type": "object", "additionalProperties": false, "required": ["kind"],
      "properties": {
        "kind": {"type": "string", "enum": ["readonly", "approval", "ticket"], "description": "readonly（只读）、approval（需审批）或 ticket（工单）"},
        "title": {"type": "string", "description": "按指定的回答语言写建议操作"},
        "command": {"type": "string", "description": "可选，只是建议命令，不代表执行过"},
        "request_id": {"type": "integer", "description": "这条建议已用 propose_action 提交成审批单时，写它返回的 request_id；没提交就不填"}}}}
  }
}`)

func submitTool() *agent.FinalTool {
	return &agent.FinalTool{
		Name:        submitName,
		Description: submitDescription,
		Schema:      submitSchema,
		Check:       check,
	}
}

// citable maps the ref of every successful tool call of the run to its step.
func citable(steps []agent.Step) (map[string]agent.Step, []string) {
	byRef := map[string]agent.Step{}
	var refs []string
	for _, s := range steps {
		if s.Citable() {
			byRef[s.Ref] = s
			refs = append(refs, s.Ref)
		}
	}
	return byRef, refs
}

// origin follows result pages and reused steps back to the call that produced their evidence.
// It returns the first step and false when arguments cannot be read, a reference loops, or a call
// is absent from byRef.
func origin(step agent.Step, byRef map[string]agent.Step) (agent.Step, bool) {
	return agent.EvidenceOrigin(step, byRef)
}

// notObservations are the tools whose results do not observe the system: what the platform holds
// about itself (candidates, skills, versions, approvals, earlier incidents) rather than the state
// the incident is about. A no_fault or a root cause that leans on them alone is sent back.
var notObservations = []string{"get_rca_candidates", "load_skill", "load_tools", "ask_user", "propose_action",
	"get_metric_capabilities", agent.SearchToolsName,
	"repo_versions", "trace_versions", "version_commits", "commit_detail",
	"get_action_status", "concurrent_alerts", "similar_incidents"}

// observes reports whether source, the call a finding traces back to, observed the system this
// time. An empty query or an inconclusive partial scan leaves the target state unobserved.
// A result that bounds coverage, such as an ambiguous scope, is no observation of the target.
func observes(source agent.Step) bool {
	if source.Observation != "" || reference(source.Name) || slices.Contains(notObservations, source.Name) {
		return false
	}
	if source.Name == TransportCheckName {
		// Only a link history covers the fault. A point sample cannot replace it.
		return source.Span != nil && source.Span.End.After(source.Span.Start)
	}
	if _, body, ok := transportSkillCall(source); ok {
		_, measured := transportScriptObservation(edgeproto.SkillToolResult{Output: body})
		return measured
	}
	raw := strings.TrimSpace(source.ResultContent())
	switch raw {
	case "":
		// Short step listings omit the archive, but keep the observed conclusion or preview.
		return (source.Concluded || source.Truncated) && strings.TrimSpace(source.Result) != "" ||
			source.Result == "" && strings.TrimSpace(source.Summary) != ""
	case "null", "[]", "{}", `""`:
		return false
	}
	// Replayed queries may lack Observation. Zero-valued samples are still data.
	if source.Name == "query_promql" || source.Name == "query_logql" {
		var result map[string]any
		if json.Unmarshal([]byte(raw), &result) == nil {
			switch evidenceResultState(result) {
			case "empty", "error":
				return false
			}
		}
	}
	return true
}

var (
	candidateIDPattern      = regexp.MustCompile(`"id"\s*:\s*"(C[0-9]+)"`)
	candidateVerdictPattern = regexp.MustCompile(`"verdict"\s*:\s*"([^"]*)"`)
	candidateObjectPattern  = regexp.MustCompile(`"id"\s*:\s*"(C[0-9]+)"\s*,\s*"object"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	reportIDPattern         = regexp.MustCompile(`C[0-9]+|T-[0-9a-f]{6}`)
)

// mentionedIDs finds candidate and template IDs delimited by non-alphanumeric characters.
func mentionedIDs(s string) []string {
	return delimited(reportIDPattern, s)
}

// delimited finds the matches of pattern in s that stand on their own: not run into an ASCII letter
// or digit on either side (RE2 has no lookbehind), so C2 is found in "[C2]" or "C2、C3" but not in
// "ABC2", and E3 not in "TYPE3".
func delimited(pattern *regexp.Regexp, s string) []string {
	isAlnum := func(c byte) bool {
		return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
	}
	var found []string
	for _, match := range pattern.FindAllStringIndex(s, -1) {
		if match[0] > 0 && isAlnum(s[match[0]-1]) || match[1] < len(s) && isAlnum(s[match[1]]) {
			continue
		}
		found = append(found, s[match[0]:match[1]])
	}
	return found
}

// candidatesOf reads the last successful get_rca_candidates of the run: its candidate IDs in order,
// the object of each, and its verdict. Candidate IDs are numbered per result, so C1 of one call and
// C1 of a later call may be different objects; only the last result counts, as on the report page.
func candidatesOf(steps []agent.Step) (ids []string, objects map[string]string, verdict string) {
	for step := range candidateCalls(steps) {
		return readCandidates(cmp.Or(step.FullResult, step.Result))
	}
	return nil, map[string]string{}, ""
}

// candidateCalls visits successful calls newest first. A fixed-window reuse selects
// the original ranking again, even if a different window was queried in between.
func candidateCalls(steps []agent.Step) iter.Seq[agent.Step] {
	return func(yield func(agent.Step) bool) {
		var byRef map[string]agent.Step
		for _, step := range slices.Backward(steps) {
			if !isCandidatesCall(step) {
				continue
			}
			if step.Origin != "" {
				if byRef == nil {
					byRef, _ = citable(steps)
				}
				source, ok := origin(step, byRef)
				if !ok || !isCandidatesCall(source) {
					continue
				}
				step = source
			}
			if !yield(step) {
				return
			}
		}
	}
}

func isCandidatesCall(s agent.Step) bool {
	return s.Kind == agent.StepTool && s.Status == agent.StepOK && s.Name == "get_rca_candidates"
}

// elevatedOf reports whether the last successful candidates call names any elevated objects.
func elevatedOf(steps []agent.Step) bool {
	for step := range candidateCalls(steps) {
		result := cmp.Or(step.FullResult, step.Result)
		if start := strings.IndexByte(result, '{'); start >= 0 {
			var v struct {
				Elevated []json.RawMessage `json:"elevated"`
			}
			if err := json.NewDecoder(strings.NewReader(result[start:])).Decode(&v); err == nil {
				return len(v.Elevated) > 0
			}
		}
		return false
	}
	return false
}

// readCandidates reads one get_rca_candidates result: its candidate IDs in order, the object of
// each, and its verdict.
func readCandidates(result string) (ids []string, objects map[string]string, verdict string) {
	objects = map[string]string{}
	if i := strings.IndexByte(result, '{'); i >= 0 {
		var v struct {
			Verdict    string `json:"verdict"`
			Candidates []struct {
				ID     string `json:"id"`
				Object string `json:"object"`
			} `json:"candidates"`
		}
		if err := json.NewDecoder(strings.NewReader(result[i:])).Decode(&v); err == nil {
			for _, candidate := range v.Candidates {
				if !slices.Contains(ids, candidate.ID) {
					ids = append(ids, candidate.ID)
				}
				if candidate.Object != "" {
					objects[candidate.ID] = candidate.Object
				}
			}
			return ids, objects, v.Verdict
		}
	}
	if match := candidateVerdictPattern.FindStringSubmatch(result); match != nil {
		verdict = match[1]
	}
	for _, match := range candidateIDPattern.FindAllStringSubmatch(result, -1) {
		if !slices.Contains(ids, match[1]) {
			ids = append(ids, match[1])
		}
	}
	for _, match := range candidateObjectPattern.FindAllStringSubmatch(result, -1) {
		if object, err := strconv.Unquote(`"` + match[2] + `"`); err == nil {
			objects[match[1]] = object
		}
	}
	return ids, objects, verdict
}

// decodeSubmission reads a submission. A field of the wrong type is left empty rather than refused:
// the engine has already checked the types against the schema, so that only happens to a draft
// read back from the record.
func decodeSubmission(args json.RawMessage) (submission, bool) {
	var in submission
	err := json.Unmarshal(args, &in)
	var typeErr *json.UnmarshalTypeError
	return in, err == nil || errors.As(err, &typeErr)
}

// tidy applies what the platform tolerates in a submission instead of sending it back: entries
// without content are dropped, a time that cannot be read is left out, a reversed window is turned
// round, and lists are cut to what a report keeps (cut names those that were). When a candidate
// is given, the object is the one the candidates result gives it, unless the model named an
// instance of it (kafka@node-3:9092 of kafka): a service-level candidate whose fault is one of its
// instances is reported at that instance. Anything else the model wrote there is dropped, as it is
// told to put any further detail in root_cause.
func tidy(in submission, objects map[string]string) (out submission, cut []string) {
	out = in
	out.Conclusion = strings.TrimSpace(in.Conclusion)
	if out.Conclusion == conclusionNoFault {
		out.RootCause = ""
	}
	out.Candidate = strings.TrimSpace(in.Candidate)
	if object := objects[out.Candidate]; out.Candidate != "" && object != "" {
		out.Object = object
		if named := strings.TrimSpace(in.Object); instanceOf(named, object) != "" {
			out.Object = named
		} else if only := instancesIn(in.RootCause, object); len(only) == 1 {
			// The root cause names one instance of the candidate: that is where the fault is.
			out.Object = only[0]
		}
	}
	start, end := windowTime(in.WindowStart), windowTime(in.WindowEnd)
	if start != nil && end != nil && start.After(*end) {
		start, end = end, start
	}
	out.WindowStart, out.WindowEnd = formatWindow(start), formatWindow(end)

	keep := func(name string, n, limit int) int {
		if n > limit {
			cut = append(cut, name)
			return limit
		}
		return n
	}
	out.Evidence = out.Evidence[:0:0]
	for _, e := range in.Evidence {
		if strings.TrimSpace(e.Finding) != "" {
			e.Ref = strings.TrimSpace(e.Ref)
			out.Evidence = append(out.Evidence, e)
		}
	}
	out.Evidence = out.Evidence[:keep("evidence", len(out.Evidence), maxEvidence)]
	out.Gaps = nil
	for _, g := range in.Gaps {
		if strings.TrimSpace(g) != "" {
			out.Gaps = append(out.Gaps, g)
		}
	}
	out.Gaps = out.Gaps[:keep("gaps", len(out.Gaps), maxGaps)]
	out.Actions = nil
	for _, a := range in.Actions {
		if strings.TrimSpace(a.Title) == "" {
			continue
		}
		out.Actions = append(out.Actions, a)
	}
	out.Actions = out.Actions[:keep("actions", len(out.Actions), maxActions)]
	out.RuledOut = nil
	for _, r := range in.RuledOut {
		if r.Candidate = strings.TrimSpace(r.Candidate); r.Candidate != "" {
			out.RuledOut = append(out.RuledOut, r)
		}
	}
	out.RuledOut = out.RuledOut[:keep("ruled_out", len(out.RuledOut), maxRuledOut)]
	return out, cut
}

// check is the strict check of submit_report. It only refuses what would leave a conclusion unfounded or
// impossible to match to the run; every problem found is listed, so the model can fix them in one
// go. Short page copy and structured checks also have limits at the report boundary.
func check(args json.RawMessage, steps []agent.Step) error {
	ps := draftProblems(args, steps)
	if len(ps) != 0 {
		return errors.New(submissionProblemsText(args, ps))
	}
	return checkPageFields(args, steps)
}

const waiveAfterRejections = 2

// reportCloseAtPercent mirrors closeAtPercent in agent/closing.go.
const reportCloseAtPercent = 80

var waivableProblems = map[string]bool{
	"ruled_out_uncited":      true,
	"earlier_top_root_cause": true,
}

func waivableRootCause(args json.RawMessage) bool {
	in, ok := decodeSubmission(args)
	return ok && strings.TrimSpace(in.Conclusion) == conclusionRootCause
}

func checkWithWaiver(args json.RawMessage, steps []agent.Step, limits agent.Limits) error {
	problems := draftProblems(args, steps)
	if slices.ContainsFunc(problems, func(p draftProblem) bool { return waivableProblems[p.Code] }) &&
		waivableRootCause(args) && waiverDue(args, steps, limits) {
		problems = slices.DeleteFunc(problems, func(p draftProblem) bool { return waivableProblems[p.Code] })
	}
	if len(problems) != 0 {
		return errors.New(submissionProblemsText(args, problems))
	}
	return checkPageFields(args, steps)
}

func waiverDue(args json.RawMessage, steps []agent.Step, limits agent.Limits) bool {
	maxRejections := limits.MaxFinalRejections
	if maxRejections <= 0 {
		maxRejections = agent.DefaultFinalRejections
	}
	rejections, inputTokens := 0, 0
	var lastRejected json.RawMessage
	for _, step := range steps {
		if step.Name == submitName && step.Status == agent.StepError {
			rejections++
			lastRejected = step.Arguments
		}
		if step.Kind == agent.StepModel && step.Usage != nil && step.Usage.InputTokens != nil {
			inputTokens += *step.Usage.InputTokens
		}
	}
	return rejections >= min(waiveAfterRejections, maxRejections-1) ||
		(limits.MaxInputTokens > 0 && inputTokens >= limits.MaxInputTokens*reportCloseAtPercent/100) ||
		sameSubmission(args, lastRejected)
}

func sameSubmission(a, b json.RawMessage) bool {
	decode := func(raw json.RawMessage) map[string]any {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var args map[string]any
		if decoder.Decode(&args) != nil {
			return nil
		}
		return args
	}
	left := decode(a)
	return left != nil && reflect.DeepEqual(left, decode(b))
}

// draftProblem is one reason a submit_report call was sent back: a code and its params, which the
// console words (investigate draftProblems.<code>); text words it in Chinese, as the model reads it.
type draftProblem struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

const alternativeRefutations = "；也可引用按名称查该对象、结果为平台里查不到的调用，或该对象带 recurring 且 onset.end 早于故障窗起点的候选结果。复发依据须来自给出第一候选的调用，或告警服务、告警时刻和故障窗都相同的候选调用"

func (p draftProblem) text() string {
	param := func(key string) string {
		value, _ := p.Params[key].(string)
		return value
	}
	available := func() string {
		ids, _ := p.Params["available"].([]string)
		if text := strings.Join(ids, "、"); text != "" {
			return text
		}
		return "无"
	}
	switch p.Code {
	case "args_not_object":
		return "参数不是合法的 JSON 对象"
	case "root_cause_empty":
		return "conclusion 为 root_cause 时 root_cause 不能为空。请仅补交 root_cause 字段，用证据说明故障机制和影响，不能只写标题或候选编号。证据不足时改为 inconclusive 并说明缺口"
	case "root_cause_no_evidence":
		return "conclusion 为 root_cause 时至少要有一条依据"
	case "object_unseen":
		return fmt.Sprintf("object 写的实例 %s 没有出现在本次的工具结果里；写本次查到的实例，或只写候选对象", param("object"))
	case "no_fault_empty":
		return "conclusion 为 no_fault 时 no_fault 不能为空，请用一句话说明为什么不是故障"
	case "no_fault_with_candidate":
		return "conclusion 为 no_fault 时不选候选，candidate 留空串；如果某个候选就是原因，请把 conclusion 改为 root_cause"
	case "no_fault_no_evidence":
		return "conclusion 为 no_fault 时至少要有一条依据，写出本次工具结果里表明没有故障的事实"
	case "no_fault_elevated":
		return "根因候选带 elevated：有对象的错误率长期偏高，故障可能已经持续占据了基线，不能判为没有故障，请把 conclusion 设为 inconclusive 并在 gaps 里写明"
	case "conclusion_invalid":
		return "conclusion 只能是 root_cause、no_fault 或 inconclusive"
	case "candidate_unknown":
		return fmt.Sprintf("candidate %q 不是本次运行里最后一次成功的 get_rca_candidates 返回的候选编号，可用的编号：%s", param("candidate"), available())
	case "refutation_required":
		return "本次运行已有候选，conclusion 为 root_cause 时 refutation 不能为空，请说明为推翻排第一的候选查了什么、有没有推翻"
	case "baseline_needs_evidence":
		return "基线历史不足，候选只是线索；要认定根因，必须写明本次其它工具结果里的独立证据"
	case "ruled_out_unknown":
		index, _ := p.Params["index"].(int)
		return fmt.Sprintf("第 %d 条 ruled_out 的 candidate %q 不是本次运行里最后一次成功的 get_rca_candidates 返回的候选编号，可用的编号：%s", index, param("candidate"), available())
	case "evidence_id_unseen":
		index, _ := p.Params["index"].(int)
		return fmt.Sprintf("第 %d 条依据的编号 %s 没有出现在引用 %s 的结果里", index, param("id"), param("ref"))
	case "no_fault_unobserved":
		return "判为没有故障要有本次指标、日志、调用链等工具实际取到数据的结果作依据；知识库、历史案例、根因候选、代码、审批状态、同期告警、没有读全的日志概览、作用域有歧义的结果和没有数据的查询都不算。没查到问题不等于没有故障，证据不足请把 conclusion 设为 inconclusive"
	case "root_cause_references_only":
		return "根因的依据不能只有知识库或代码，请至少引用一条本次的指标、日志、调用链等工具结果，或把 conclusion 设为 inconclusive"
	case "root_cause_unobserved":
		return "认定根因须引用本次实际观测到目标状态的结果。技能、候选、未取到数据的查询和仅供旁证的结果不能单独支持根因，证据不足请把 conclusion 设为 inconclusive 并说明缺口"
	case "root_cause_not_found_only":
		return "平台里查不到对象的结果可用于排除候选；认定根因还需引用本次实际观测到故障的工具结果，证据不足请把 conclusion 设为 inconclusive"
	case "baseline_unobserved":
		return "基线历史不足时，根因必须有候选结果之外的依据：请引用本次其它工具（指标、日志、调用链等）实际观测到目标状态的结果，或把 conclusion 设为 inconclusive"
	case "scope_unobserved":
		return "同名服务落在多个作用域，作用域有歧义的结果只说明覆盖受限，不能作为根因的依据：请按目标作用域补查（例如给 query_promql 带上命名空间或环境标签）并引用取到数据的结果，或把 conclusion 设为 inconclusive"
	case "no_tool_calls":
		return "还没有任何成功的工具调用，不能提交根因，请先取证或把 conclusion 设为 inconclusive"
	case "evidence_ref_unknown":
		refs, _ := p.Params["refs"].([]string)
		quoted := make([]string, len(refs))
		for i, ref := range refs {
			quoted[i] = strconv.Quote(ref)
		}
		return fmt.Sprintf("依据引用的 %s 不是本次运行里成功工具调用的引用号，可用的引用号：%s", strings.Join(quoted, "、"), available())
	case "action_request_unknown":
		index, _ := p.Params["index"].(int)
		requestID, _ := p.Params["request_id"].(int64)
		return fmt.Sprintf("第 %d 条建议操作的 request_id %d 不是本次运行里 propose_action 成功返回的审批单号；没有提交就不要填", index, requestID)
	case "earlier_top_no_fault", "earlier_top_root_cause":
		top, same := "排第一的候选", ""
		if object := param("top_object"); object != "" {
			top, same = fmt.Sprintf("排第一的是 %s", object), fmt.Sprintf("；如果根因就是它，把 object 填成 %s", object)
		}
		if p.Code == "earlier_top_no_fault" {
			return fmt.Sprintf("最后一次 get_rca_candidates 没有给出候选，但本次运行更早的一次给出了，%s：判为没有故障，请在 refutation 里说明为什么它不是故障，并带上支撑理由的成功调用的引用号，如 [E3]；这次调用要查的是该对象、时间窗与故障窗重叠、并实际取到了数据%s（候选编号只认最后一次结果，这时 candidate 和 ruled_out 不用写）", top, alternativeRefutations)
		}
		return fmt.Sprintf("最后一次 get_rca_candidates 没有给出候选，但本次运行更早的一次给出了，%s：如果根因不是它，请在 refutation 里说明为什么排除，并带上支撑理由的成功调用的引用号，如 [E3]；这次调用要查的是该对象、时间窗与故障窗重叠、并实际取到了数据%s%s（候选编号只认最后一次结果，这时 candidate 和 ruled_out 不用写）", top, alternativeRefutations, same)
	case "top_not_ruled_out_no_fault":
		top := param("top")
		return fmt.Sprintf("判为没有故障，但算法排第一的候选是 %s：请在 ruled_out 里写一条 {\"candidate\":\"%s\",\"reason\":\"…\"}，说明为什么它不是故障；如果它就是原因，请把 conclusion 改为 root_cause 并把 candidate 填成 %s", top, top, top)
	case "top_not_ruled_out":
		top := param("top")
		return fmt.Sprintf("根因不是算法排第一的候选 %s：请在 ruled_out 里写一条 {\"candidate\":\"%s\",\"reason\":\"…\"}，说明为什么排除它；如果根因就是 %s，把 candidate 填成 %s", top, top, top, top)
	case "ruled_out_uncited":
		object := param("top_object")
		if object == "" {
			object = "该候选的对象"
		}
		return fmt.Sprintf("排除第一候选 %s 的理由要带证据：在它的 ruled_out reason 或 refutation 里写出支撑理由的成功调用的引用号，如 [E3]；这次调用要查的是 %s、时间窗与故障窗重叠、并实际取到了数据，普通候选列表、没有数据、作用域有歧义、没有读全的日志概览和查别的对象的结果都不算%s", param("top"), object, alternativeRefutations)
	}
	return ""
}

func draftProblemsText(ps []draftProblem) string {
	texts := make([]string, len(ps))
	for i, p := range ps {
		texts[i] = p.text()
	}
	return strings.Join(texts, "；")
}

func submissionProblemsText(args json.RawMessage, problems []draftProblem) string {
	text := draftProblemsText(problems)
	in, _ := decodeSubmission(args)
	if in.Headline == "" && in.RefutationChecks == nil {
		return text
	}
	return strings.NewReplacer(
		"refutation 不能为空", "refutation_checks 不能为空",
		"refutation 里", "refutation_checks 里",
	).Replace(text)
}

func draftProblems(args json.RawMessage, steps []agent.Step) []draftProblem {
	raw, ok := decodeSubmission(args)
	if !ok {
		return []draftProblem{{Code: "args_not_object"}}
	}
	candidates, objects, verdict := candidatesOf(steps)
	in, _ := tidy(raw, objects)
	byRef, refs := citable(steps)

	var problems []draftProblem

	switch in.Conclusion {
	case conclusionRootCause:
		if strings.TrimSpace(in.RootCause) == "" {
			problems = append(problems, draftProblem{Code: "root_cause_empty"})
		}
		if len(in.Evidence) == 0 {
			problems = append(problems, draftProblem{Code: "root_cause_no_evidence"})
		}
		// An instance of the candidate must be one this run saw, not a guess.
		if at := instanceOf(in.Object, objects[in.Candidate]); in.Candidate != "" && at != "" {
			host, _, _ := strings.Cut(at, ":")
			// The host as a whole name: node-1 is not seen in node-10.
			named := regexp.MustCompile(`(^|[^A-Za-z0-9._-])` + regexp.QuoteMeta(host) + `($|[^A-Za-z0-9_-]|\.[^A-Za-z0-9])`)
			if !slices.ContainsFunc(steps, func(s agent.Step) bool {
				if s.Kind != agent.StepTool || s.Status != agent.StepOK || !named.MatchString(s.Result+"\n"+s.FullResult) {
					return false
				}
				source, _ := origin(s, byRef)
				return source.Observation != agent.ObservationNotFound
			}) {
				problems = append(problems, draftProblem{Code: "object_unseen", Params: map[string]any{"object": in.Object}})
			}
		}
	case conclusionNoFault:
		if strings.TrimSpace(in.NoFault) == "" {
			problems = append(problems, draftProblem{Code: "no_fault_empty"})
		}
		if in.Candidate != "" {
			problems = append(problems, draftProblem{Code: "no_fault_with_candidate"})
		}
		if len(in.Evidence) == 0 {
			problems = append(problems, draftProblem{Code: "no_fault_no_evidence"})
		}
		if elevatedOf(steps) {
			problems = append(problems, draftProblem{Code: "no_fault_elevated"})
		}
	case conclusionInconclusive:
	default:
		problems = append(problems, draftProblem{Code: "conclusion_invalid"})
	}

	if candidates == nil {
		candidates = []string{}
	}
	if in.Candidate != "" && !slices.Contains(candidates, in.Candidate) {
		problems = append(problems, draftProblem{Code: "candidate_unknown", Params: map[string]any{"candidate": in.Candidate, "available": candidates}})
	}
	if in.Conclusion == conclusionRootCause && strings.TrimSpace(in.Refutation) == "" && len(in.RefutationChecks) == 0 {
		switch verdict {
		case "candidates":
			problems = append(problems, draftProblem{Code: "refutation_required"})
		case "insufficient_baseline":
			// A short baseline cannot establish novelty, so a root cause needs independent evidence.
			problems = append(problems, draftProblem{Code: "baseline_needs_evidence"})
		}
	}
	for i, r := range in.RuledOut {
		if !slices.Contains(candidates, r.Candidate) {
			problems = append(problems, draftProblem{Code: "ruled_out_unknown", Params: map[string]any{"index": i + 1, "candidate": r.Candidate, "available": candidates}})
		}
	}

	var unknown []string
	onlyReferences := len(in.Evidence) > 0
	observed := false
	scopeLimited := false
	citedNotFound := false
	for i, e := range in.Evidence {
		step, ok := byRef[e.Ref]
		if !ok {
			unknown = append(unknown, e.Ref)
			onlyReferences = false
			continue
		}
		source, traced := origin(step, byRef)
		if !reference(source.Name) {
			onlyReferences = false
		}
		if !observed && traced && observes(source) {
			observed = true
		}
		if traced && source.Observation == agent.ObservationAmbiguousScope {
			scopeLimited = true
		}
		if traced && source.Observation == agent.ObservationNotFound {
			citedNotFound = true
		}
		if id, ok := foreignID(e.Finding, step, steps, byRef); !ok {
			problems = append(problems, draftProblem{Code: "evidence_id_unseen", Params: map[string]any{"index": i + 1, "id": id, "ref": e.Ref}})
		}
	}
	if in.Conclusion == conclusionNoFault && len(in.Evidence) > 0 && !observed {
		problems = append(problems, draftProblem{Code: "no_fault_unobserved"})
	}
	if in.Conclusion == conclusionRootCause && onlyReferences {
		problems = append(problems, draftProblem{Code: "root_cause_references_only"})
	}
	if in.Conclusion == conclusionRootCause && verdict == "insufficient_baseline" && !observed {
		problems = append(problems, draftProblem{Code: "baseline_unobserved"})
	} else if in.Conclusion == conclusionRootCause && !observed && (verdict == "ambiguous_scope" || scopeLimited) {
		problems = append(problems, draftProblem{Code: "scope_unobserved"})
	} else if in.Conclusion == conclusionRootCause && !observed && citedNotFound {
		problems = append(problems, draftProblem{Code: "root_cause_not_found_only"})
	} else if in.Conclusion == conclusionRootCause && !observed && !onlyReferences && len(in.Evidence) > 0 && len(unknown) == 0 {
		problems = append(problems, draftProblem{Code: "root_cause_unobserved"})
	}
	if len(unknown) > 0 {
		if len(refs) == 0 {
			problems = append(problems, draftProblem{Code: "no_tool_calls"})
		} else {
			problems = append(problems, draftProblem{Code: "evidence_ref_unknown", Params: map[string]any{"refs": unknown, "available": refs}})
		}
	}
	// An action tied to a request names one this run filed.
	filed := proposedRequests(steps)
	for i, a := range in.Actions {
		if a.RequestID != 0 && !slices.Contains(filed, a.RequestID) {
			problems = append(problems, draftProblem{Code: "action_request_unknown", Params: map[string]any{"index": i + 1, "request_id": a.RequestID}})
		}
	}
	// A root cause other than the algorithm's first candidate says, with evidence, why that one is not it.
	// When the last candidates call found none but an earlier one did (calling again must not get round
	// the comparison), a root cause on another object than the earlier first candidate rules that one
	// out in refutation, citing a successful call: ruled_out can only name candidates of the last result.
	switch cmp := compareWithCandidates(in, steps); {
	case cmp.clueOnly && in.Conclusion == conclusionRootCause && in.Candidate == "" && observed:
		// Independent observations can explain the incident without disproving a short-baseline clue.
	case cmp.earlier:
		if cmp.agreement == AgreementOutside && !refutes(in.Refutation, cmp, byRef) && !checksRefute(in.RefutationChecks, cmp, byRef) {
			if in.Conclusion == conclusionNoFault {
				problems = append(problems, draftProblem{Code: "earlier_top_no_fault", Params: map[string]any{"top_object": cmp.topObject}})
			} else {
				problems = append(problems, draftProblem{Code: "earlier_top_root_cause", Params: map[string]any{"top_object": cmp.topObject}})
			}
		}
	case cmp.agreement == AgreementLower || cmp.agreement == AgreementOutside:
		top := candidates[0]
		var reasons []string // a candidate ruled out twice counts if any of its reasons holds up
		for _, r := range in.RuledOut {
			if reason := strings.TrimSpace(r.Reason); r.Candidate == top && reason != "" {
				reasons = append(reasons, reason)
			}
		}
		refutesTop := func(text string) bool { return refutes(text, cmp, byRef) }
		switch {
		case len(reasons) == 0:
			if in.Conclusion == conclusionNoFault {
				problems = append(problems, draftProblem{Code: "top_not_ruled_out_no_fault", Params: map[string]any{"top": top}})
			} else {
				problems = append(problems, draftProblem{Code: "top_not_ruled_out", Params: map[string]any{"top": top}})
			}
		case !slices.ContainsFunc(reasons, refutesTop) && !refutesTop(in.Refutation) && !checksRefute(in.RefutationChecks, cmp, byRef):
			problems = append(problems, draftProblem{Code: "ruled_out_uncited", Params: map[string]any{"top": top, "top_object": cmp.topObject}})
		}
	}

	return problems
}

// foreignID finds a candidate or template ID the finding names that the cited result does not
// hold as the model saw it; ok is true when there is none. Of a concluded step the model saw the
// conclusion, of a truncated one the head of the result, and of the rest only the pages it fetched
// with read_result after it (steps, in the order they were taken). For a reused step, the model
// saw the earlier result and may have fetched pages under either ref.
func foreignID(finding string, step agent.Step, steps []agent.Step, byRef map[string]agent.Step) (id string, ok bool) {
	from := step.Origin
	ids := mentionedIDs(step.Result)
	if source, ok := byRef[from]; ok {
		// A reused read_result still exposes just that page, never the other
		// pages of the underlying call. Resolve chained candidate reuses only.
		if isCandidatesCall(step) && source.Origin != "" {
			if original, traced := origin(step, byRef); traced && isCandidatesCall(original) {
				source = original
			}
		}
		ids = mentionedIDs(source.Result)
		if source.Concluded || source.Truncated {
			for _, page := range readsOf(source, steps) {
				ids = append(ids, mentionedIDs(page.Result)...)
			}
		}
	}
	if from != "" || step.Concluded || step.Truncated {
		for _, page := range readsOf(step, steps) {
			ids = append(ids, mentionedIDs(page.Result)...)
		}
	}
	for _, id := range mentionedIDs(finding) {
		if !slices.Contains(ids, id) {
			return id, false
		}
	}
	return "", true
}

// windowTime reads one end of the time window; nil when it is empty or cannot be read.
func windowTime(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	return &t
}

func formatWindow(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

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
	out, _, _, _ := settleRun(res, steps, nil)
	return out
}

// settleRun returns the arguments and steps used for the report, so related judgments use the same
// submission. A recovered draft with omitted judgments can only suggest group changes.
func settleRun(res agent.Result, steps []agent.Step, run *concurrentRun) (outcome, agent.Result, []agent.Step, bool) {
	res, steps, suggestOnly := recoverSubmission(res, steps, run)
	out := settleFinal(res, steps)
	if suggestOnly {
		out.systemGaps = append(out.systemGaps, Gap{Code: "related_incomplete"})
	}
	return out, res, steps, suggestOnly
}

func recoverSubmission(res agent.Result, steps []agent.Step, run *concurrentRun) (agent.Result, []agent.Step, bool) {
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
	problems := draftProblems(args, before)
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
func settleFinal(res agent.Result, steps []agent.Step) (out outcome) {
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
		fromDraft(&out, steps)
		return out
	case res.Status == agent.StatusCancelled:
		out = outcome{status: StatusFailed, reasonCode: "cancelled", reason: "服务停止，调查中断，可以重新分析"}
		fromDraft(&out, steps)
		return out
	case res.Final != nil:
		return submitted(res, steps)
	}
	return unsubmitted(res, steps)
}

func submitted(res agent.Result, steps []agent.Step) outcome {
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
	if in.Conclusion == conclusionRootCause {
		out.status, out.rootCause = StatusAwaitingReview, in.RootCause
		problems := slices.DeleteFunc(draftProblems(res.Final, steps), func(p draftProblem) bool { return !waivableProblems[p.Code] })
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
func unsubmitted(res agent.Result, steps []agent.Step) outcome {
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
	fromDraft(&out, steps)
	return out
}

// fromDraft adds to the report of a run that ended without a submission that passed check what the
// run still leaves: the findings of the model's last readable draft whose citations hold up, marked
// as from the draft, then every other successful tool call, as the platform lists it; the draft's
// gaps, and why it was sent back as one more gap. Lists cut to what a report keeps are named in
// out.truncated.
func fromDraft(out *outcome, steps []agent.Step) {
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
		if problems := rejectionProblems(steps, rejectedAt); len(problems) > 0 {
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
func rejectionProblems(steps []agent.Step, at int) (problems []draftProblem) {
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
	ps := draftProblems(args, steps[:at])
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

// How a report's root cause stands to the algorithm's candidates (ranked C1 first), stored as
// rca_agreement so the agreement rate can be counted. A report without a root cause is not compared: "".
//
// The candidates compared with are those of the last successful get_rca_candidates of the run. When
// that call found none but an earlier successful call did, calling the tool again until it finds
// nothing does not make a report no_candidates: it is compared with the first candidate of the latest
// earlier call that found some. As candidate and ruled_out can only name candidates of the last
// result, the report's object stands for its choice there: the same object as that first candidate
// (see sameObject) is top, any other is outside, and such a report rules the earlier first candidate
// out in refutation instead of ruled_out (see check). Lower is not told apart there.
const (
	AgreementTop          = "top"           // the root cause is the first candidate
	AgreementLower        = "lower"         // it is a candidate ranked lower
	AgreementOutside      = "outside"       // it is none of the candidates
	AgreementNoCandidates = "no_candidates" // there was no candidate to compare with
)

// comparison is how a submission's root cause stands to the algorithm's candidates.
type comparison struct {
	agreement string
	// topObject is the object of the first candidate compared with (rca_top_object), kept so the
	// report still names it once the run's process has been purged; "" when nothing was compared.
	topObject string
	topCall   candidateCall // the call that ranked topObject first
	clueOnly  bool          // the comparison is against a short-baseline clue
	// earlier is set when the candidates compared with are from an earlier call than the last
	// successful one, which found none.
	earlier bool
}

// compareWithCandidates compares a tidied submission's root cause with the candidates of the run.
// A no_fault conclusion is compared as a root cause outside the candidates, without an object.
func compareWithCandidates(in submission, steps []agent.Step) comparison {
	if in.Conclusion == conclusionNoFault {
		in.Conclusion, in.Candidate, in.Object = conclusionRootCause, "", ""
	}
	if in.Conclusion != conclusionRootCause {
		return comparison{}
	}
	last := true
	for step := range candidateCalls(steps) {
		ids, objects, verdict := readCandidates(cmp.Or(step.FullResult, step.Result))
		if len(ids) == 0 {
			last = false
			continue
		}
		cmp := comparison{topObject: objects[ids[0]], topCall: readCandidateCall(step), clueOnly: verdict == "insufficient_baseline"}
		if last {
			cmp.agreement = agreementOf(in.Conclusion, in.Candidate, ids)
			return cmp
		}
		cmp.earlier = true
		cmp.agreement = AgreementOutside
		if sameObject(in.Object, cmp.topObject) {
			cmp.agreement = AgreementTop
		}
		return cmp
	}
	return comparison{agreement: AgreementNoCandidates}
}

type candidateCall struct {
	ref          string
	window       *[2]time.Time
	alertAt      *time.Time
	alertService string
}

// readCandidateCall reads the investigation scope from a get_rca_candidates result.
func readCandidateCall(step agent.Step) candidateCall {
	call := candidateCall{ref: step.Ref}
	result := cmp.Or(step.FullResult, step.Result)
	i := strings.IndexByte(result, '{')
	if i < 0 {
		return call
	}
	var v struct {
		Window struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"window"`
		AlertAt      json.RawMessage `json:"alert_at"`
		AlertService json.RawMessage `json:"alert_service"`
	}
	if err := json.NewDecoder(strings.NewReader(result[i:])).Decode(&v); err != nil {
		return call
	}
	start, end := windowTime(v.Window.Start), windowTime(v.Window.End)
	if start != nil && end != nil && !end.Before(*start) {
		call.window = &[2]time.Time{*start, *end}
	}
	// Missing or malformed alert fields do not invalidate the window for ordinary observations.
	var alertAt string
	_ = json.Unmarshal(v.AlertAt, &alertAt)
	_ = json.Unmarshal(v.AlertService, &call.alertService)
	call.alertAt = windowTime(alertAt)
	return call
}

func (call candidateCall) sameScope(other candidateCall) bool {
	return call.window != nil && other.window != nil &&
		call.window[0].Equal(other.window[0]) && call.window[1].Equal(other.window[1]) &&
		call.alertAt != nil && other.alertAt != nil && call.alertAt.Equal(*other.alertAt) &&
		call.alertService != "" && call.alertService == other.alertService
}

// sameObject reports whether a report's object names the candidate object, ignoring case and how
// white space is written. Only the object field is compared, not root_cause: a root cause often
// names the objects it affects too, so finding a name there does not say it is the cause.
func sameObject(object, candidate string) bool {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	return candidate != "" && norm(object) == norm(candidate)
}

// agreementOf compares a conclusion and its chosen candidate with the candidates, first first.
func agreementOf(conclusion, candidate string, candidates []string) string {
	switch {
	case conclusion != conclusionRootCause:
		return ""
	case len(candidates) == 0:
		return AgreementNoCandidates
	case candidate == candidates[0]:
		return AgreementTop
	case slices.Contains(candidates, candidate):
		return AgreementLower
	}
	return AgreementOutside
}

// refMention matches a reference number as a report writes it, E3 or [E3]; refutes only takes it
// standing on its own, so TYPE1 or PE12 is no reference.
var refMention = regexp.MustCompile(`E[0-9]+`)

// observedNames lists the object names recorded by the tool, including short names used for exact
// matches. For calls with unknown targets it returns nil.
func observedNames(source agent.Step) []string {
	var names []string
	seen := map[string]bool{}
	for _, target := range source.Targets {
		for _, name := range incidents.ExactObjectNames(target.Labels, "") {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	return names
}

// refutes follows citations to the original call. Observations must cover the candidate's fault
// window when it is known. A lookup that found no matching object and a prior recurrence are also
// evidence for ruling out that candidate.
func refutes(text string, cmp comparison, byRef map[string]agent.Step) bool {
	object := strings.ToLower(strings.TrimSpace(cmp.topObject))
	if object == "" {
		return false
	}
	names := []string{object}
	if service, _, ok := strings.Cut(object, "@"); ok && service != "" {
		if at := instanceOf(object, service); strings.Contains(at, ":") {
			names = append(names, service)
		}
	}
	var topRef string
	if step, ok := byRef[cmp.topCall.ref]; ok {
		if source, traced := origin(step, byRef); traced {
			topRef = source.Ref
		}
	}
	for _, ref := range delimited(refMention, text) {
		step, ok := byRef[ref]
		if !ok {
			continue
		}
		source, traced := origin(step, byRef)
		if !traced {
			continue
		}
		switch {
		case source.Observation == agent.ObservationNotFound:
			if !slices.Contains(observedNames(source), object) {
				continue
			}
		case isCandidatesCall(source):
			// Candidate IDs and recurrence are relative to the call's window. A recurrence
			// in another window cannot establish that this run's top candidate is old.
			if source.Ref != topRef && !cmp.topCall.sameScope(readCandidateCall(source)) {
				continue
			}
			if !priorRecurrence(source.Result, object) {
				continue
			}
		default:
			if !observes(source) || !slices.ContainsFunc(observedNames(source), func(name string) bool { return slices.Contains(names, name) }) {
				continue
			}
			if window := cmp.topCall.window; window != nil {
				span := source.Span
				if span == nil || span.Instant() || span.End.Before(span.Start) || span.Start.After(window[1]) || span.End.Before(window[0]) {
					continue
				}
			}
		}
		return true
	}
	return false
}

// priorRecurrence uses the candidate for this object in the cited result. Recovery before the
// window is currently only against text and is not used as structured evidence.
func priorRecurrence(result, object string) bool {
	i := strings.IndexByte(result, '{')
	if i < 0 {
		return false
	}
	var v struct {
		Window struct {
			Start string `json:"start"`
		} `json:"window"`
		Candidates []struct {
			Object string `json:"object"`
			Onset  struct {
				End string `json:"end"`
			} `json:"onset"`
			Recurring struct {
				Earlier []string `json:"earlier"`
			} `json:"recurring"`
		} `json:"candidates"`
	}
	if err := json.NewDecoder(strings.NewReader(result[i:])).Decode(&v); err != nil {
		return false
	}
	start := windowTime(v.Window.Start)
	if start == nil {
		return false
	}
	for _, candidate := range v.Candidates {
		if !sameObject(candidate.Object, object) || len(candidate.Recurring.Earlier) == 0 {
			continue
		}
		if end := windowTime(candidate.Onset.End); end != nil && end.Before(*start) {
			return true
		}
	}
	return false
}

// requestIDPattern reads the request a propose_action result names, when the result is not whole JSON.
var requestIDPattern = regexp.MustCompile(`"request_id"\s*:\s*([0-9]+)`)

// proposedRequests are the requests the successful propose_action calls of the run filed or were
// given back (the same proposal still waiting, "existing"): either is the run's. A result is its
// reference ("[E5] 工具 propose_action 的结果：") and a JSON object; the object is read, and only
// where it does not parse (cut short) is the request id looked for in the text.
func proposedRequests(steps []agent.Step) []int64 {
	var ids []int64
	add := func(id int64) {
		if id > 0 && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, s := range steps {
		if s.Kind != agent.StepTool || s.Status != agent.StepOK || s.Name != "propose_action" {
			continue
		}
		if start := strings.IndexByte(s.Result, '{'); start >= 0 {
			var filed struct {
				RequestID int64 `json:"request_id"`
			}
			if err := json.NewDecoder(strings.NewReader(s.Result[start:])).Decode(&filed); err == nil {
				add(filed.RequestID)
				continue
			}
		}
		for _, match := range requestIDPattern.FindAllStringSubmatch(s.Result, -1) {
			if id, err := strconv.ParseInt(match[1], 10, 64); err == nil {
				add(id)
			}
		}
	}
	return ids
}

// instanceAt is where an instance of a service is: a host, with a port when given.
var instanceAt = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(?::([0-9]{1,5}))?$`)

// instanceOf returns where named is an instance of object ("node-3:9092" of "kafka@node-3:9092"
// for "kafka"), or "" when named is not one.
func instanceOf(named, object string) string {
	at, ok := strings.CutPrefix(named, object+"@")
	m := instanceAt.FindStringSubmatch(at)
	if !ok || m == nil {
		return ""
	}
	if m[1] != "" {
		if port, err := strconv.Atoi(m[1]); err != nil || port < 1 || port > 65535 {
			return ""
		}
	}
	return at
}

// instancesIn lists the distinct instances of object ("kafka@node-3:9092" of "kafka") that text names.
func instancesIn(text, object string) []string {
	var out []string
	pattern := regexp.MustCompile(`(?:^|[^A-Za-z0-9._-])(` + regexp.QuoteMeta(object) + `@[A-Za-z0-9][A-Za-z0-9._-]*(?::[0-9]{1,5})?)`)
	for _, m := range pattern.FindAllStringSubmatch(text, -1) {
		name := strings.TrimRight(m[1], ".")
		if instanceOf(name, object) != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}
