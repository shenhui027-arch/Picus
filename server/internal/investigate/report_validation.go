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

	"picus/internal/agent"
	"picus/internal/edgeproto"
)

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

// Old recordings do not carry an Observation tag. A named environment that
// could not be verified is context only, even when the result has rows.
func unverifiedRCAScope(source agent.Step) bool {
	switch source.Name {
	case "get_rca_candidates", "service_anomalies", "trace_error_summary", "log_overview", "log_samples":
		var result map[string]any
		return json.Unmarshal([]byte(source.ResultContent()), &result) == nil && unverifiedEvidenceScope(result)
	}
	return false
}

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
	if source.Name == "query_apm" {
		// Capabilities and rule templates describe what can be queried, even
		// when they carry the service and window. Older records may retain
		// the structured view only in the result.
		var apm struct{ View string }
		if json.Unmarshal(source.Arguments, &apm) != nil || apm.View == "" {
			_ = json.Unmarshal([]byte(raw), &apm)
		}
		if apm.View == "capabilities" || apm.View == "alert-templates" {
			return false
		}
	}
	if source.Name == "trace_error_summary" || source.Name == "service_anomalies" {
		// Older replays may have no Observation. Require the archived payload
		// to establish that an object in the target scope was actually judged.
		var result map[string]any
		if json.Unmarshal([]byte(raw), &result) != nil || unverifiedEvidenceScope(result) {
			return false
		}
		if source.Name == "trace_error_summary" {
			if _, ok := result["sampling"].(map[string]any); !ok {
				return false
			}
		} else {
			// Only anomalous edges and observed state changes are listed.
			for _, key := range []string{"edges", "changes"} {
				if rows, _ := result[key].([]any); len(rows) > 0 {
					return true
				}
			}
		}
		state := evidenceResultState(result)
		return state == "normal" || state == "abnormal"
	}
	if unverifiedRCAScope(source) {
		return false
	}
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
	} else {
		out.NoFault = ""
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

func (b Setup) checkWithWaiver(args json.RawMessage, steps []agent.Step) error {
	problems := b.draftProblems(args, steps)
	if slices.ContainsFunc(problems, func(p draftProblem) bool { return waivableProblems[p.Code] }) &&
		waivableRootCause(args) && waiverDue(args, steps, b.Limits) {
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
	return Setup{}.draftProblems(args, steps)
}

func (b Setup) draftProblems(args json.RawMessage, steps []agent.Step) []draftProblem {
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
	scope := b.ReportEvidenceScope(Report{Object: in.Object, NoFault: in.NoFault,
		WindowStart: windowTime(in.WindowStart), WindowEnd: windowTime(in.WindowEnd)}, steps)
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
		if !observed && traced {
			observed, _ = scope.Supports(source)
		}
		if traced && (source.Observation == agent.ObservationAmbiguousScope || unverifiedRCAScope(source)) {
			scopeLimited = true
		}
		if traced && source.Observation == agent.ObservationNotFound {
			citedNotFound = true
		}
		if id, ok := foreignID(e.Finding, step, steps, byRef); !ok {
			problems = append(problems, draftProblem{Code: "evidence_id_unseen", Params: map[string]any{"index": i + 1, "id": id, "ref": e.Ref}})
		}
	}
	if in.Conclusion == conclusionRootCause && scope.instance != "" && !observed {
		problems = append(problems, draftProblem{Code: "object_unseen", Params: map[string]any{"object": in.Object}})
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
