package investigate

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"picus/internal/actions"
	"picus/internal/agent"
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

func masked(s string) string {
	out, _ := redact.String(s)
	return out
}

// Apply the same site rules before storage and when replaying older clues.
func (n SteerNote) redacted() SteerNote {
	n.Who, n.Text = masked(n.Who), masked(n.Text)
	return n
}

// The report preserves authorship for human review. Model input does not
// need an operator's identity. Keep a stable role prefix for the interrupted
// run fallback, which splits historical signed clues at the first delimiter.
func (n SteerNote) modelText() string {
	return "值班人员：" + masked(n.Text)
}

// String formats a note for the site's own record.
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
