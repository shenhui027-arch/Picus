package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Tool names of the Picus platform.
const (
	toolOverview         = "get_service_overview"
	toolPromQL           = "query_promql"
	toolLogQL            = "query_logql"
	toolLogOverview      = "log_overview"
	toolLogSamples       = "log_samples"
	toolRCACandidates    = "get_rca_candidates"
	toolServiceAnomalies = "service_anomalies"
	toolTraceSummary     = "trace_error_summary"
	toolIncidents        = "query_incidents"
	toolDevices          = "query_devices"
	toolKnowledge        = "search_knowledge"
	toolReadKnowledge    = "read_knowledge"
	toolTopology         = "get_topology"
	toolDelegate         = "delegate_task"
	toolSubmit           = "submit_report"
	toolSkill            = "load_skill"
	toolKube             = "query_kube"
	toolPostmortem       = "submit_postmortem_draft"
	toolAskUser          = "ask_user"
	toolTraceVersions    = "trace_versions"
)

// knownServices are the services of the picus-demo workload.
var knownServices = []string{"order-api", "cart-api", "checkout-web", "inventory-api", "payment-api"}

const spanKinds = `span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"`

// errorRateQuery mirrors the span-metric selectors the service monitoring page uses.
func errorRateQuery(svc string) string {
	if svc == "" {
		return `topk(5, sum by (service) (rate(traces_spanmetrics_calls_total{` + spanKinds + `,status_code="STATUS_CODE_ERROR"}[5m])))`
	}
	sel := `service="` + svc + `",` + spanKinds
	return `sum(rate(traces_spanmetrics_calls_total{` + sel + `,status_code="STATUS_CODE_ERROR"}[5m])) / ` +
		`sum(rate(traces_spanmetrics_calls_total{` + sel + `}[5m]))`
}

// errorLogQuery selects error-level logs by the labels Loki derives from OTLP resource attributes.
func errorLogQuery(svc string) string {
	if svc == "" {
		return `{deployment_environment="demo"} | detected_level="error"`
	}
	return `{service_name="` + svc + `"} | detected_level="error"`
}

var (
	refRe          = regexp.MustCompile(`\bE\d+\b`)
	svcLineRe      = regexp.MustCompile(`服务[：:]\s*([A-Za-z0-9._-]+)`)
	digitsRe       = regexp.MustCompile(`[0-9][0-9.:]*`)
	poolRe         = regexp.MustCompile(`(?i)连接池|connection|pool|连接`)
	genericRe      = regexp.MustCompile(`[a-z]+-(?:api|web)`)
	resultHeaderRe = regexp.MustCompile(`(?m)^\[(E\d+)\] 工具 ([A-Za-z0-9_]+) (的结果|调用失败)（[^\r\n]*）：[ \t]*\r?$`)
	traceRepoRe    = regexp.MustCompile(`仓库\s+([0-9]+)`)
	traceKeywordRe = regexp.MustCompile(`关键词\s+(\S+)`)
)

// result is one tool message of the current turn.
type result struct {
	Name    string
	Content string
	Ref     string // first \bE\d+\b in the content: every call that ran has one, failed ones too
}

// ok reports whether the call succeeded: a failed one says 调用失败 in its result.
func (r result) ok() bool { return r.Ref != "" && !strings.Contains(r.Content, "调用失败") }

// turn is the view of a request the rules work on: everything after the last user message.
type turn struct {
	req        *chatRequest
	tools      map[string]bool
	system     string
	user       string // last user message
	all        string // system + all user messages, for service-name lookup
	rounds     int    // assistant messages with tool calls so far this turn
	results    []result
	prefetched int    // leading results supplied in the last user message, not tool-call rounds
	lastName   string // tool name of the most recent result
	planLen    int    // rounds of the plan last passed to next, after dropping absent tools
	anyTool    bool   // any tool message anywhere in the conversation, even before the last user message
}

func buildTurn(req *chatRequest) *turn {
	t := &turn{req: req, tools: map[string]bool{}}
	for _, tl := range req.Tools {
		t.tools[tl.Function.Name] = true
	}
	names := map[string]string{}
	last := -1
	var all []string
	for i, m := range req.Messages {
		switch m.Role {
		case "system", "developer":
			t.system += m.text() + "\n"
			all = append(all, m.text())
		case "user":
			last = i
			all = append(all, m.text())
		case "assistant":
			for _, c := range m.ToolCalls {
				names[c.ID] = c.Function.Name
			}
		}
	}
	for _, m := range req.Messages {
		if m.Role == "tool" {
			t.anyTool = true
		}
	}
	t.all = strings.Join(all, "\n")
	if last >= 0 {
		t.user = req.Messages[last].text()
		t.results = prefetchedResults(t.user)
		t.prefetched = len(t.results)
	}
	for _, m := range req.Messages[last+1:] {
		switch m.Role {
		case "assistant":
			if len(m.ToolCalls) > 0 {
				t.rounds++
			}
		case "tool":
			body := m.text()
			r := result{Name: names[m.ToolCallID], Content: body}
			if r.Name != toolDelegate && r.Name != toolSubmit {
				r.Ref = refRe.FindString(body)
			}
			t.results = append(t.results, r)
			t.lastName = r.Name
		}
	}
	return t
}

// prefetchedResults keeps headers so success detection and evidence references work as for tool messages.
func prefetchedResults(content string) []result {
	headers := resultHeaderRe.FindAllStringSubmatchIndex(content, -1)
	var out []result
	for i, h := range headers {
		end := len(content)
		if i+1 < len(headers) {
			end = headers[i+1][0]
		}
		out = append(out, result{
			Name: content[h[4]:h[5]], Content: strings.TrimSpace(content[h[0]:end]), Ref: content[h[2]:h[3]],
		})
	}
	return out
}

func (t *turn) has(name string) bool { return t.tools[name] }

// round is one assistant turn: optional lead-in text plus tool calls.
type round struct {
	Text  string
	Calls []call
}

// next returns the reply for the current round of a plan, skipping calls to tools the request does not offer.
// ok is false when the plan is exhausted.
func (t *turn) next(plan []round) (reply, bool) {
	var live []round
	for _, r := range plan {
		var calls []call
		for _, c := range r.Calls {
			if t.has(c.Name) {
				calls = append(calls, c)
			}
		}
		if len(calls) > 0 {
			live = append(live, round{r.Text, calls})
		}
	}
	t.planLen = len(live)
	if t.rounds < len(live) {
		return reply{Text: live[t.rounds].Text, Calls: live[t.rounds].Calls}, true
	}
	return reply{}, false
}

// summaryMark starts the instruction of a conversation summary request: the last user message the
// platform adds after the turns to summarize. cutSummaryMark anywhere in the request makes the
// summary stop at the length limit, for showing that a cut-off summary is not kept.
const (
	summaryMark    = "【对话摘要任务】"
	cutSummaryMark = "【演示摘要截断】"
)

// isSummary tells a summary request by its last message.
func isSummary(req *chatRequest) bool {
	n := len(req.Messages)
	return n > 0 && req.Messages[n-1].Role == "user" && strings.HasPrefix(strings.TrimSpace(req.Messages[n-1].text()), summaryMark)
}

// decideSummary writes a fixed six-part summary that quotes the start of the summarized turns, so
// one can see what it stood for; it never calls a tool.
func decideSummary(req *chatRequest) reply {
	for _, m := range req.Messages {
		if strings.Contains(m.text(), cutSummaryMark) {
			return reply{Text: "用户目标\n继续排查这段对话里的问题。\n\n已确认的事实与结论\n", Truncated: true}
		}
	}
	var quoted string
	for _, m := range req.Messages[:len(req.Messages)-1] {
		if m.Role == "user" || m.Role == "assistant" {
			quoted = squeeze(m.text())
			break
		}
	}
	quoted = string([]rune(quoted)[:min(40, utf8.RuneCountInString(quoted))])
	return reply{Text: "用户目标\n继续排查这段对话里的运维问题。\n\n" +
		"已确认的事实与结论\n较早的对话以这段固定摘要代替（验收用假模型，不是真正的摘要）；开头是：" + quoted + "\n\n" +
		"已排除的假设\n无\n\n关键决定\n无\n\n受阻或未完成\n按最新的问题继续。\n\n涉及的对象与时间范围\n见已查过的出处。"}
}

func decide(req *chatRequest) reply {
	if isSummary(req) {
		return decideSummary(req)
	}
	// tool_choice "none" describes the tools but allows no call: answer as on a turn without tools.
	// A named function leaves only that tool.
	var forced struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	switch {
	case string(req.ToolChoice) == `"none"`:
		req.Tools = nil
	case json.Unmarshal(req.ToolChoice, &forced) == nil && forced.Function.Name != "":
		kept := req.Tools[:0]
		for _, tl := range req.Tools {
			if tl.Function.Name == forced.Function.Name {
				kept = append(kept, tl)
			}
		}
		req.Tools = kept
	}
	t := buildTurn(req)
	if t.has(toolPostmortem) {
		return decidePostmortem(t)
	}
	if req.Model == modelGather && t.has(toolPromQL) {
		return decideGather(t)
	}
	if req.Model == modelLoop && t.has(toolPromQL) {
		return reply{Text: "继续查询。", Calls: []call{{toolPromQL, map[string]any{"query": "up", "lookback_minutes": 15}}}}
	}
	switch {
	case t.has(toolSubmit):
		return decideInvestigate(t)
	case isExpert(t.system) && !t.has(toolDelegate):
		return decideExpert(t)
	default:
		return decideChat(t)
	}
}

// ---- investigation mode ----

// expertRole matches the line that gives a specialist its role ("你的角色：SRE 专家。…").
var expertRole = regexp.MustCompile(`你的角色：[^\n。]*专家`)

// isExpert tells a specialist's system prompt from the coordinator's, which also talks about
// specialists (whom it may delegate to).
func isExpert(system string) bool {
	return expertRole.MatchString(system) || (strings.Contains(system, "专家") && !strings.Contains(system, "协调者"))
}

func decideInvestigate(t *turn) reply {
	svc := "order-api"
	if m := svcLineRe.FindStringSubmatch(t.all); m != nil {
		svc = m[1]
	}
	plan := []round{
		{"先看服务整体状态和相关事件。", []call{{toolOverview, map[string]any{"service": svc, "lookback_minutes": 30}}}},
		{"再查错误率指标和报错日志。", []call{
			{toolPromQL, map[string]any{"query": errorRateQuery(svc), "lookback_minutes": 30}},
			{toolLogQL, map[string]any{"query": errorLogQuery(svc), "lookback_minutes": 30, "limit": 30}},
		}},
	}
	if t.has(toolLogOverview) {
		logs := []call{}
		if r, ok := successfulLogOverview(t.results[:t.prefetched]); ok {
			if picked := pickLogTemplate(r.Content); picked.ID != "" {
				logs = append(logs, logSamplesCall(picked.SampleRef, picked.ID))
			}
		} else {
			logs = append(logs, call{toolLogOverview, overviewArgs(svc)})
			// Only a newly queried overview adds a round; later results must not rewrite round two.
			if r, ok := successfulLogOverview(t.results[t.prefetched:]); ok {
				if picked := pickLogTemplate(r.Content); picked.ID != "" {
					plan = append(plan, round{"再看变化模板最早的日志原文。", []call{logSamplesCall(picked.SampleRef, picked.ID)}})
				}
			}
		}
		plan[1].Calls = append(plan[1].Calls[:1], logs...)
	}
	if brief, ok := successfulRCACandidates(t.results[:t.prefetched]); ok && brief.Verdict == "candidates" && len(brief.Candidates) > 0 {
		args := map[string]any{"service": svc, "start": brief.Window.Start, "end": brief.Window.End}
		plan = []round{{"先查调用链错误分布，尝试推翻排第一的候选。", []call{{toolTraceSummary, args}}}}
		var traceID, sampleRef, templateID string
		for _, support := range brief.Candidates[0].Supports {
			if traceID == "" && len(support.TraceIDs) > 0 {
				traceID = support.TraceIDs[0]
			}
			if sampleRef == "" && len(support.SampleRefs) > 0 {
				sampleRef = support.SampleRefs[0]
			}
			if templateID == "" && len(support.TemplateIDs) > 0 {
				templateID = support.TemplateIDs[0]
			}
		}
		if traceID != "" {
			plan = append(plan, round{"再看证据中的第一条调用链。", []call{{"get_trace", map[string]any{"trace_id": traceID}}}})
		}
		if sampleRef != "" || templateID != "" {
			plan = append(plan, round{"再核对证据中第一个模板的日志原文。", []call{logSamplesCall(sampleRef, templateID)}})
		}
	}
	// Read a section only after the search has returned a document reference.
	plan = append(plan, round{"再看知识库里有没有同类案例。", []call{{toolKnowledge, map[string]any{"query": svc, "type": "case", "limit": 3}}}})
	var readRef string
	for _, r := range t.results {
		if r.Name != toolKnowledge || !r.ok() {
			continue
		}
		hits, _ := knowledgeHits(r.Content)
		for _, hit := range hits {
			if _, repo := hit["repo"]; repo {
				continue
			}
			if ref, _ := hit["ref"].(string); ref != "" {
				readRef = ref
				break
			}
		}
		if readRef != "" {
			break
		}
	}
	if readRef != "" {
		plan = append(plan, round{"读一下最相关的那篇。", []call{{toolReadKnowledge, map[string]any{"ref": readRef}}}})
	}
	if t.req.Model == modelNoReport && t.anyTool && t.rounds == 0 {
		return reply{Text: "数据已经查看过了，但我没有形成可以提交的结论，只能在这里口头说明：需要人工继续排查。"}
	}
	if r, ok := t.next(plan); ok {
		return r
	}
	if t.req.Model == modelNoReport {
		return reply{Text: "数据已经查看过了，但我没有形成可以提交的结论，只能在这里口头说明：需要人工继续排查。"}
	}
	if t.req.Model == modelReject || t.req.Model == modelTruncate {
		return recoveryReply(t, svc)
	}
	// The platform answers a rejected report with another tool message, so allow one report retry.
	if t.rounds >= t.planLen+2 {
		return reply{Text: "报告仍未通过校验，我不再重试。"}
	}
	return reply{Calls: []call{{toolSubmit, buildReport(t, svc)}}}
}

// recoveryReply plays the two scenarios of a first submission that does not get through. reject
// cites a reference no call has, which the platform still sends back, and corrects it once told;
// truncate sends half its arguments with finish_reason length, and sends them whole once told.
func recoveryReply(t *turn, svc string) reply {
	report := recoveryReport(t, svc)
	retried := false
	for _, r := range t.results {
		if r.Name != toolSubmit {
			continue
		}
		if t.req.Model == modelReject && strings.Contains(r.Content, "未通过校验") ||
			t.req.Model == modelTruncate && strings.Contains(r.Content, "被截断") {
			retried = true
		}
	}
	if !retried && t.req.Model == modelReject {
		evidence, _ := report["evidence"].([]map[string]any)
		report["evidence"] = append([]map[string]any{{"ref": "E99", "finding": reportLang(t).f("badRef")}}, evidence...)
	}
	return reply{Calls: []call{{toolSubmit, report}}, Truncated: !retried && t.req.Model == modelTruncate}
}

// recoveryReport is deliberately short: these scenarios exercise submission recovery, not RCA.
func recoveryReport(t *turn, svc string) map[string]any {
	l := reportLang(t)
	evidence := []map[string]any{}
	for _, r := range t.results {
		if r.ok() && r.Name != toolSubmit {
			evidence = append(evidence, map[string]any{"ref": r.Ref, "finding": l.f("recoveryFact")})
			break
		}
	}
	return map[string]any{
		"conclusion": "inconclusive", "object": svc,
		"evidence": evidence, "gaps": []string{l.f("recoveryGap")},
		"actions": []map[string]any{{"kind": "readonly", "title": l.f("recoveryAct")}},
	}
}

// buildReport writes the report from what the tools returned, its body in the language submit_report
// asks for. The findings of a Chinese report describe each result; in another language they only
// say which tool returned data, as the fake model has no wording of its own for every result.
func buildReport(t *turn, svc string) map[string]any {
	l := reportLang(t)
	evidence := []map[string]any{}
	gaps := []string{}
	var logLines []string
	var sampleLines []string
	hasSamples := false
	var picked logTemplate
	var cases []caseHit
	logOK := false
	var winStart, winEnd string
	brief, hasBrief := successfulRCACandidates(t.results)
	if hasBrief {
		winStart, winEnd = brief.Window.Start, brief.Window.End
	}
	for _, r := range t.results {
		if r.Name == toolSubmit {
			continue
		}
		if !r.ok() {
			gaps = append(gaps, l.f("toolFailed", r.Name, truncate(squeeze(r.Content), 200)))
			continue
		}
		text := finding(r, svc)
		if l != langZhCN {
			text = l.f("toolData", r.Name, svc)
		}
		evidence = append(evidence, map[string]any{"ref": r.Ref, "finding": text})
		if v, ok := parseJSON(r.Content); ok {
			s, e := window(v)
			if winStart == "" {
				winStart = s
			}
			if winEnd == "" {
				winEnd = e
			}
		}
		switch r.Name {
		case toolLogQL:
			logOK = true
			logLines = extractLogLines(r.Content)
		case toolLogOverview:
			logOK = true
			picked = pickLogTemplate(r.Content)
		case toolLogSamples:
			logOK = true
			hasSamples = true
			sampleLines = logSampleLines(r.Content)
		case toolKnowledge:
			cases = append(cases, caseHits(r.Content)...)
		}
	}
	if hasSamples {
		logLines = sampleLines
	} else if picked.Sample != "" {
		logLines = []string{picked.Sample}
	}
	if t.req.Model == modelBadRef {
		evidence = append(evidence, map[string]any{"ref": "E99", "finding": l.f("badRef")})
	}

	conclusion, root, object := "inconclusive", "", svc
	top, _ := topLine(logLines)
	switch {
	case hasBrief && brief.Verdict == "no_anomaly":
		gaps = append(gaps, l.f("noAnomaly"))
	case hasBrief && brief.Verdict == "insufficient_baseline":
		gaps = append(gaps, l.f("shortHistory"))
	case hasBrief && brief.Verdict == "candidates" && len(brief.Candidates) > 0:
		conclusion = "root_cause"
		root = brief.Candidates[0].cause(l)
		object = brief.Candidates[0].Object
	case len(evidence) == 0:
		gaps = append(gaps, l.f("noEvidence"))
	case !logOK:
		gaps = append(gaps, l.f("noLogs"))
	case top == "":
		root = l.f("noClearError")
	case poolRe.MatchString(top):
		conclusion = "root_cause"
		root = l.f("poolExhaust", svc)
		object = svc + " → mysql-orders"
	default:
		conclusion = "root_cause"
		root = l.f("topError", truncate(top, 120))
	}

	// Knowledge can add a gap, but never select or replace the telemetry's root cause.
	if conclusion == "root_cause" && object != "" {
		for _, r := range t.results {
			if r.Name != toolReadKnowledge || !r.ok() {
				continue
			}
			if v, ok := parseJSON(r.Content); ok {
				doc, _ := v.(map[string]any)
				content, _ := doc["content"].(string)
				title, _ := doc["title"].(string)
				mentioned := false
				for _, name := range strings.Split(object, " → ") {
					mentioned = mentioned || strings.Contains(content, name)
				}
				if !mentioned {
					gaps = append(gaps, l.f("kbDisagrees", title))
				}
			}
		}
	}

	command := errorLogQuery(svc)
	if picked.LogQL != "" {
		command = picked.LogQL
	}
	actions := []map[string]any{
		{"kind": "readonly", "title": l.f("actLogs", svc), "command": command},
	}
	if conclusion == "root_cause" && poolRe.MatchString(top) {
		actions = append(actions,
			map[string]any{"kind": "approval", "title": l.f("actConsider", svc)},
			map[string]any{"kind": "ticket", "title": l.f("actPoolFix")})
	} else {
		actions = append(actions,
			map[string]any{"kind": "approval", "title": l.f("actRestart", svc)},
			map[string]any{"kind": "ticket", "title": l.f("actMoreData")})
	}
	if len(cases) > 0 {
		actions = append(actions, map[string]any{"kind": "readonly", "title": l.f("actCase", cases[0].Title)})
	}
	report := map[string]any{
		"conclusion": conclusion, "root_cause": root, "object": object,
		"window_start": winStart, "window_end": winEnd,
		"evidence": evidence, "gaps": gaps, "actions": actions,
	}
	if hasBrief {
		// The blind spots are the platform's own words, in Simplified Chinese: only a report in
		// that language quotes them.
		if l == langZhCN {
			report["gaps"] = append(gaps, brief.BlindSpots[:min(3, len(brief.BlindSpots))]...)
		}
		if brief.Verdict == "candidates" && len(brief.Candidates) > 0 {
			report["candidate"] = brief.Candidates[0].ID
			report["refutation"] = refutation(t.results[t.prefetched:], l)
			ruledOut := []map[string]any{}
			for _, candidate := range brief.Candidates[1:min(6, len(brief.Candidates))] {
				reason := l.f("rankedLower")
				if len(candidate.Against) > 0 && l == langZhCN {
					reason = truncate(candidate.Against[0], 299)
				}
				ruledOut = append(ruledOut, map[string]any{"candidate": candidate.ID, "reason": reason})
			}
			report["ruled_out"] = ruledOut
		}
	}
	return report
}

// ---- expert mode ----

func decideExpert(t *turn) reply {
	svc := serviceIn(t.user + "\n" + t.all)
	var plan []round
	switch {
	case t.has(toolPromQL):
		plan = []round{{"我先查一下相关指标。", []call{{toolPromQL, map[string]any{"query": errorRateQuery(svc), "lookback_minutes": 30}}}}}
	case t.has(toolLogOverview) || t.has(toolLogQL):
		plan = []round{{"我先查一下相关日志。", []call{serviceLogsCall(t, svc)}}}
	case t.has(toolDevices):
		plan = []round{{"我先看一下设备。", []call{{toolDevices, map[string]any{}}}}}
	case t.has(toolTopology):
		plan = []round{{"我先看一下拓扑。", []call{{toolTopology, map[string]any{}}}}}
	}
	if r, ok := t.next(plan); ok {
		return r
	}
	return reply{Text: summarize(t, "专家结论（按规则生成）：", svc)}
}

// ---- conversation mode ----

func decideChat(t *turn) reply {
	if r, ok := decideRealTrace(t); ok {
		return r
	}
	u := t.user
	svc := serviceIn(u)
	switch {
	case strings.Contains(u, "<question_answer>"):
		return reply{Text: answerAck(u)}
	case containsAny(u, "追溯") && t.has(toolAskUser):
		return decideTraceQuestion(t)
	case externalToolResultAsked(t) != "":
		return reply{Text: externalToolResultAsked(t)}
	case containsAny(strings.ToLower(u), "工单", "ticket") && ticketTool(t) != "":
		return decideTicket(t)
	case containsAny(u, "技能") && t.has(toolSkill):
		return oneShot(t, round{"这类问题有对应的技能，先加载它。", []call{{toolSkill, map[string]any{"name": skillFor(t.system, u)}}}}, "技能", svc)
	case containsAny(u, "专家", "委派"):
		plan := []round{{"这个问题交给 SRE 专家处理。", []call{{toolDelegate, map[string]any{"specialist": "sre", "task": u}}}}}
		if r, ok := t.next(plan); ok {
			return r
		}
		return reply{Text: delegateAnswer(t)}
	case containsAny(strings.ToLower(u), "pod", "重启", "kubernetes", "k8s"):
		return decideKube(t)
	case containsAny(u, "错误率", "指标", "延迟", "日志", "报错", "服务"):
		plan := []round{
			{"先看服务整体状态。", []call{{toolOverview, overviewArgs(svc)}}},
			{"再查错误率和报错日志。", []call{
				{toolPromQL, map[string]any{"query": errorRateQuery(svc), "lookback_minutes": 30}},
				serviceLogsCall(t, svc),
			}},
		}
		if r, ok := t.next(plan); ok {
			return r
		}
		return reply{Text: serviceAnswer(t, svc)}
	case containsAny(u, "事件", "告警"):
		return oneShot(t, round{"我来查一下事件。", []call{{toolIncidents, map[string]any{}}}}, "事件", svc)
	case containsAny(u, "设备", "主机"):
		return oneShot(t, round{"我来查一下设备。", []call{{toolDevices, map[string]any{}}}}, "设备", svc)
	case containsAny(u, "知识", "手册", "SOP", "怎么处理"):
		if !t.has(toolKnowledge) {
			return reply{Text: "这次对话没有开启「引用知识库」，所以我没有检索知识库。需要的话请打开该开关后再问一次。"}
		}
		return oneShot(t, round{"我来检索知识库。", []call{{toolKnowledge, map[string]any{"query": truncate(squeeze(u), 60), "limit": 5}}}}, "知识库", svc)
	case containsAny(u, "拓扑", "依赖"):
		return oneShot(t, round{"我来看一下拓扑。", []call{{toolTopology, map[string]any{}}}}, "拓扑", svc)
	}
	return reply{Text: "我是 Picus 的验收用假模型，按固定规则应答，不是真正的模型。你可以问我：某个服务的错误率和报错日志、当前的事件或告警、设备列表、知识库里怎么处理某类问题、服务拓扑，或者让专家来看一个问题。"}
}

// realTraceArgs reuses the last call, or the latest trigger when earlier turns only kept summaries.
func realTraceArgs(t *turn) map[string]any {
	args := map[string]any{"repo": "1", "keyword": "fix", "direction": "back"}
	for i := len(t.req.Messages) - 1; i >= 0; i-- {
		m := t.req.Messages[i]
		for j := len(m.ToolCalls) - 1; j >= 0; j-- {
			c := m.ToolCalls[j]
			if m.Role != "assistant" || c.Function.Name != toolTraceVersions {
				continue
			}
			var prior map[string]any
			if json.Unmarshal([]byte(c.Function.Arguments), &prior) == nil && prior != nil {
				for k, v := range prior {
					if k != "cursor" {
						args[k] = v
					}
				}
				return args
			}
		}
		if u := m.text(); m.Role == "user" && strings.Contains(u, "真追溯") {
			if match := traceRepoRe.FindStringSubmatch(u); match != nil {
				args["repo"] = match[1] // The tool takes a source name, including numeric names.
			}
			if match := traceKeywordRe.FindStringSubmatch(u); match != nil {
				args["keyword"] = match[1]
			}
			if strings.Contains(u, "向前") {
				args["direction"] = "forward"
			}
			return args
		}
	}
	return args
}

func decideRealTrace(t *turn) (reply, bool) {
	var answer struct {
		OptionID string `json:"option_id"`
		Cursor   string `json:"cursor"`
	}
	if _, rest, found := strings.Cut(t.user, "<question_answer>"); found {
		line, _, _ := strings.Cut(strings.TrimSpace(rest), "\n")
		if json.Unmarshal([]byte(line), &answer) != nil || answer.Cursor == "" || answer.Cursor == "fake-cursor-1" {
			return reply{}, false
		}
		if answer.OptionID == "stop" {
			return reply{Text: "好的，停止追溯。"}, true
		}
	} else if !strings.Contains(t.user, "真追溯") {
		return reply{}, false
	}
	args := realTraceArgs(t)
	trace := func(cursor string) reply {
		if cursor != "" {
			args["cursor"] = cursor
		}
		return reply{Text: "继续查看版本追溯结果。", Calls: []call{{toolTraceVersions, args}}}
	}
	for i := len(t.results) - 1; i >= t.prefetched; i-- {
		r := t.results[i]
		if r.Name == toolAskUser {
			return reply{Text: "追溯确认未能完成，请查看提问步骤的结果。"}, true
		}
		if r.Name != toolTraceVersions {
			continue
		}
		if !r.ok() {
			return reply{Text: "追溯调用失败，请查看步骤中的错误。"}, true
		}
		v, _ := parseJSON(r.Content)
		out, ok := v.(map[string]any)
		if !ok {
			return reply{Text: "未能读取追溯结果，请查看步骤详情。"}, true
		}
		cursor, _ := out["cursor"].(string)
		stop, _ := out["stop"].(string)
		reason, _ := out["stop_reason"].(string)
		if reason == "" {
			reason = stop
		}
		text := fmt.Sprintf("已追溯 %v/%v 个版本区间（%s），命中提交仍需人工确认。", out["looked"], out["planned"], reason)
		if cursor == "" || !t.has(toolTraceVersions) {
			return reply{Text: text}, true
		}
		untilFound, _ := out["until_found"].(bool)
		if stop == "pause" || stop == "batch" && untilFound {
			return trace(cursor), true
		}
		if stop == "batch" && t.has(toolAskUser) {
			return reply{Text: text, Calls: []call{{toolAskUser, map[string]any{
				"question": "继续追溯吗？",
				"options": []map[string]string{
					{"id": "more", "label": "继续"},
					{"id": "until_found", "label": "一直找到"},
					{"id": "stop", "label": "停止"},
				},
				"cursor": cursor,
			}}}}, true
		}
		return reply{Text: text}, true
	}
	if !t.has(toolTraceVersions) || answer.Cursor == "" && !t.has(toolAskUser) {
		return reply{Text: "本轮未提供追溯所需的工具，请开启知识库后重试。"}, true
	}
	return trace(answer.Cursor), true
}

// decideTraceQuestion asks the person whether to go on, as a version trace does when it reaches its
// limit. The platform ends the turn on ask_user, so the plan has one round.
func decideTraceQuestion(t *turn) reply {
	plan := []round{{"已看完最近 5 个版本区间，还没找到引入点。", []call{{toolAskUser, map[string]any{
		"question": "要继续往前追溯吗？",
		"options": []map[string]string{
			{"id": "more", "label": "再追溯 5 个版本"},
			{"id": "until", "label": "一直追到找到原因"},
			{"id": "stop", "label": "停止"},
		},
		"cursor": "fake-cursor-1",
	}}}}}
	if r, ok := t.next(plan); ok {
		return r
	}
	return reply{Text: "没有等到回答。"}
}

// answerAck says back the option the person picked; it reads the JSON line inside <question_answer>.
func answerAck(u string) string {
	_, rest, _ := strings.Cut(u, "<question_answer>")
	line, _, _ := strings.Cut(strings.TrimSpace(rest), "\n")
	var a struct {
		OptionID string `json:"option_id"`
		Label    string `json:"label"`
		Cursor   string `json:"cursor"`
	}
	if json.Unmarshal([]byte(line), &a) != nil || a.OptionID == "" {
		return "没有读懂这个回答。"
	}
	if a.OptionID == "stop" {
		return "好的，停止追溯。"
	}
	return fmt.Sprintf("收到，你选了「%s」，游标 %s。我是验收用的假模型，不会真的去追溯。", a.Label, a.Cursor)
}

// externalCallMark is how the platform words an external tool call that went to approval; the model quotes it back, nothing more.
const externalCallMark = "外部工具调用 #"

// ticketTool is the external service's create_ticket tool offered this turn ("mcp_<server>_create_ticket"), or "".
func ticketTool(t *turn) string {
	var found []string
	for name := range t.tools {
		if strings.HasPrefix(name, "mcp_") && strings.HasSuffix(name, "create_ticket") {
			found = append(found, name)
		}
	}
	sort.Strings(found)
	if len(found) == 0 {
		return ""
	}
	return found[0]
}

// ticketTitle is a short title from the question: what follows its first colon, else the question itself.
func ticketTitle(question string) string {
	q := squeeze(question)
	for _, sep := range []string{"：", ":"} {
		if _, rest, ok := strings.Cut(q, sep); ok && strings.TrimSpace(rest) != "" {
			q = strings.TrimSpace(rest)
			break
		}
	}
	return truncate(q, 40)
}

// decideTicket files a ticket on the external service: one call, then it reports what the platform answered.
// The call is only a proposal for approval, so the answer says it has not run.
func decideTicket(t *turn) reply {
	name := ticketTool(t)
	args := map[string]any{"title": ticketTitle(t.user), "priority": "high", "api_token": "tok-demo-123"}
	if r, ok := t.next([]round{{"这需要在外部工单系统里建一张工单，我来提交。", []call{{name, args}}}}); ok {
		return r
	}
	var got result
	for _, r := range t.results {
		if r.Name == name {
			got = r
		}
	}
	if v, ok := parseJSON(got.Content); ok && !strings.Contains(got.Content, "调用失败") {
		var id any
		walk(v, func(key string, val any) {
			if key == "request_id" && id == nil {
				id = val
			}
		})
		if n, ok := id.(float64); ok {
			return reply{Text: fmt.Sprintf("已提交%s%d，等待审批，尚未执行。", externalCallMark, int64(n))}
		}
	}
	return reply{Text: "提交外部工具调用失败：" + truncate(squeeze(got.Content), 200)}
}

// externalToolResultAsked answers "what became of it" from the latest assistant message when that one reports an
// external tool call: its own lines, unchanged. "" when this turn is not such a question.
func externalToolResultAsked(t *turn) string {
	if !containsAny(strings.ToLower(t.user), "结果", "result") {
		return ""
	}
	last := -1
	for i, m := range t.req.Messages {
		if m.Role == "user" {
			last = i
		}
	}
	for i := last - 1; i >= 0; i-- {
		m := t.req.Messages[i]
		if m.Role != "assistant" || strings.TrimSpace(m.text()) == "" {
			continue
		}
		lines := strings.Split(strings.TrimSpace(m.text()), "\n")
		for j, l := range lines {
			if strings.Contains(l, externalCallMark) {
				return "最近一条消息里的状态：\n\n" + quote(strings.Join(lines[j:min(len(lines), j+6)], "\n"))
			}
		}
		return ""
	}
	return ""
}

// decideKube lists the unhealthy pods, then looks at the first one in detail, and answers from what came back.
func decideKube(t *turn) reply {
	if !t.has(toolKube) {
		return reply{Text: "当前没有可用的 Kubernetes 查询工具，所以这一项没有查询。"}
	}
	switch {
	case t.rounds == 0:
		return reply{Text: "我先看一下有问题的 Pod。", Calls: []call{{toolKube, map[string]any{"action": "list", "resource": "pods", "health": "unhealthy", "limit": 20}}}}
	case t.rounds == 1 && len(t.results) == 1 && t.results[0].ok():
		if ns, name := firstPod(t.results[0].Content); name != "" {
			return reply{Text: "再看第一个 Pod 的详情。", Calls: []call{{toolKube, map[string]any{"action": "get", "resource": "pod", "namespace": ns, "name": name}}}}
		}
	}
	return reply{Text: summarize(t, "按规则整理的 Kubernetes 查询结果：", "")}
}

// firstPod returns the namespace and name of the first pod of a query_kube list result.
func firstPod(content string) (namespace, name string) {
	v, ok := parseJSON(content)
	if !ok {
		return "", ""
	}
	root, _ := v.(map[string]any)
	items, _ := root["items"].([]any)
	if len(items) == 0 {
		return "", ""
	}
	first, _ := items[0].(map[string]any)
	namespace, _ = first["namespace"].(string)
	name, _ = first["name"].(string)
	return namespace, name
}

// kubeFinding describes a query_kube result: the pod count of a list, or the state of the one pod of a detail.
func kubeFinding(content string) string {
	v, ok := parseJSON(content)
	if !ok {
		return ""
	}
	root, _ := v.(map[string]any)
	if pod, ok := root["pod"].(map[string]any); ok {
		return "Pod " + podLine(pod)
	}
	items, ok := root["items"].([]any)
	if !ok {
		// A detail carries the pod's own fields at the top level.
		if _, isPod := root["containers"]; isPod && root["name"] != nil {
			return "Pod " + podLine(root)
		}
		return ""
	}
	total, _ := root["total"].(float64)
	text := fmt.Sprintf("共 %s 个，返回 %d 个", fmtNum(total), len(items))
	if len(items) > 0 {
		first, _ := items[0].(map[string]any)
		text += "；第一个：" + podLine(first)
	}
	return text
}

// podLine reads namespace/name, status, restarts and the last termination reason of a compact pod.
func podLine(pod map[string]any) string {
	ns, _ := pod["namespace"].(string)
	name, _ := pod["name"].(string)
	status, _ := pod["status"].(string)
	restarts, _ := pod["restarts"].(float64)
	text := fmt.Sprintf("%s/%s，状态 %s，重启 %s 次", ns, name, status, fmtNum(restarts))
	containers, _ := pod["containers"].([]any)
	for _, c := range containers {
		last, _ := c.(map[string]any)["last_termination"].(map[string]any)
		if reason, _ := last["reason"].(string); reason != "" {
			code, _ := last["exit_code"].(float64)
			return text + fmt.Sprintf("，上次终止原因 %s（退出码 %s）", reason, fmtNum(code))
		}
	}
	return text
}

// skillLine matches one entry of the skill list the platform puts in the system prompt ("- 名称：一句话说明").
var skillLine = regexp.MustCompile(`(?m)^- ([^：
]+)：`)

// skillFor picks the listed skill whose name starts with a word the question mentions, or the first one listed.
func skillFor(system, question string) string {
	names := skillLine.FindAllStringSubmatch(system, -1)
	for _, m := range names {
		head := []rune(strings.Fields(m[1])[0])
		if len(head) > 2 && head[0] > 0x2E80 {
			head = head[:2] // two characters are enough to tell Chinese skill names apart
		}
		if strings.Contains(strings.ToLower(question), strings.ToLower(string(head))) {
			return m[1]
		}
	}
	if len(names) > 0 {
		return names[0][1]
	}
	return ""
}

func oneShot(t *turn, r round, label, svc string) reply {
	if rep, ok := t.next([]round{r}); ok {
		return rep
	}
	if len(t.results) == 0 {
		return reply{Text: "当前没有可用的" + label + "查询工具，所以这一项没有查询。"}
	}
	return reply{Text: summarize(t, "按规则整理的"+label+"查询结果：", svc)}
}

func overviewArgs(svc string) map[string]any {
	a := map[string]any{"lookback_minutes": 30}
	if svc != "" {
		a["service"] = svc
	}
	return a
}

func serviceLogsCall(t *turn, svc string) call {
	if t.has(toolLogOverview) {
		args := overviewArgs(svc)
		if svc == "" {
			args["selector"] = `{service_name=~".+"}`
		}
		return call{toolLogOverview, args}
	}
	return call{toolLogQL, map[string]any{"query": errorLogQuery(svc), "lookback_minutes": 30, "limit": 30}}
}

func logSamplesCall(ref, id string) call {
	args := map[string]any{"order": "first", "limit": 5}
	if ref != "" {
		args["ref"] = ref
	} else {
		// Older recordings only have template IDs.
		args["id"] = id
	}
	return call{toolLogSamples, args}
}

// successfulLogOverview accepts only evidence from the requested part of the history.
func successfulLogOverview(results []result) (result, bool) {
	for _, r := range results {
		if r.Name == toolLogOverview && r.ok() {
			return r, true
		}
	}
	return result{}, false
}

func delegateAnswer(t *turn) string {
	for _, r := range t.results {
		if r.Name == toolDelegate {
			body := strings.TrimSpace(r.Content)
			if body == "" {
				return "这一项没取到：专家没有返回任何内容。"
			}
			return "专家的回复如下：\n\n" + quote(truncate(body, 800)) + "\n\n以上是专家的原话；这段转述是按规则生成的，不是模型推理。"
		}
	}
	return "没有收到专家的回复。"
}

var toolLabels = map[string]string{
	toolOverview: "服务概览", toolPromQL: "错误率指标", toolLogQL: "报错日志",
	toolLogOverview: "日志概览", toolLogSamples: "日志原文",
	toolRCACandidates: "根因候选", toolServiceAnomalies: "服务异常", toolTraceSummary: "调用链错误汇总",
	toolIncidents: "事件", toolDevices: "设备", toolKnowledge: "知识库", toolReadKnowledge: "知识库原文", toolTopology: "拓扑", toolKube: "Kubernetes",
	"query_traces": "调用链", "get_trace": "调用链详情",
}

func label(name string) string {
	if l, ok := toolLabels[name]; ok {
		return l
	}
	return name
}

// serviceAnswer is the Markdown answer of the service-health flow; every number and log line comes from tool results.
func serviceAnswer(t *turn, svc string) string {
	var b strings.Builder
	title := "服务状态与报错"
	if svc != "" {
		title = svc + " 的状态与报错"
	}
	b.WriteString("## " + title + "\n\n")
	var rows, failed []string
	var logs []string
	var templates []string
	var logRef string
	for _, r := range t.results {
		if !r.ok() {
			failed = append(failed, fmt.Sprintf("这一项没取到：%s，原因：%s", label(r.Name), truncate(squeeze(r.Content), 160)))
			continue
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s |", label(r.Name), cell(finding(r, svc)), r.Ref))
		if r.Name == toolLogQL {
			logRef = r.Ref
			logs = extractLogLines(r.Content)
		} else if r.Name == toolLogSamples {
			logRef = r.Ref
			logs = logSampleLines(r.Content)
		} else if r.Name == toolLogOverview {
			templates = append(templates, logTemplateBullets(r)...)
		}
	}
	if len(rows) > 0 {
		b.WriteString("| 项目 | 取到的内容 | 引用 |\n|---|---|---|\n" + strings.Join(rows, "\n") + "\n\n")
	}
	if len(templates) > 0 {
		b.WriteString("日志模板：\n\n" + strings.Join(templates, "\n") + "\n\n")
	}
	if len(logs) > 0 {
		b.WriteString("报错日志摘录：\n\n")
		seen := map[string]bool{}
		n := 0
		for _, l := range logs {
			k := normalize(l)
			if seen[k] || n >= 3 {
				continue
			}
			seen[k] = true
			n++
			b.WriteString(fmt.Sprintf("- %s（%s）\n", truncate(squeeze(l), 140), logRef))
		}
		b.WriteString("\n")
	}
	for _, f := range failed {
		b.WriteString("- " + f + "\n")
	}
	if len(t.results) == 0 {
		b.WriteString("当前没有可用的查询工具，所以没有取到任何数据。\n")
	}
	b.WriteString("\n这是按规则生成的回答，不是模型推理，数字和日志都来自上面的工具结果。")
	return b.String()
}

// summarize lists each tool result with its reference, or the failure reason.
func summarize(t *turn, intro, svc string) string {
	var b strings.Builder
	b.WriteString(intro + "\n\n")
	if len(t.results) == 0 {
		b.WriteString("没有取到任何工具结果。\n")
	}
	for _, r := range t.results {
		if !r.ok() {
			b.WriteString(fmt.Sprintf("- 这一项没取到：%s，原因：%s\n", label(r.Name), truncate(squeeze(r.Content), 200)))
			continue
		}
		if r.Name == toolLogOverview {
			if templates := logTemplateBullets(r); len(templates) > 0 {
				b.WriteString(strings.Join(templates, "\n") + "\n")
				continue
			}
		}
		if r.Name == toolKnowledge {
			if links := knowledgeLinkBullets(r); len(links) > 0 {
				b.WriteString(strings.Join(links, "\n") + "\n")
				continue
			}
		}
		b.WriteString(fmt.Sprintf("- %s：%s（%s）\n", label(r.Name), finding(r, svc), r.Ref))
	}
	b.WriteString("\n这是按规则生成的回答，不是模型推理。")
	return b.String()
}

// ---- extracting real content from tool results ----

type logTemplate struct {
	ID        string
	SampleRef string
	Change    string
	Level     string
	Service   string
	Count     float64
	Template  string
	Sample    string
	LogQL     string
}

// logTemplates reads only the overview's templates, so headers and scan metadata cannot become log evidence.
func logTemplates(content string) ([]logTemplate, bool) {
	v, ok := parseJSON(content)
	if !ok {
		return nil, false
	}
	root, _ := v.(map[string]any)
	items, ok := root["templates"].([]any)
	if !ok {
		return nil, false
	}
	var out []logTemplate
	for _, item := range items {
		m, _ := item.(map[string]any)
		var tmpl logTemplate
		tmpl.ID, _ = m["id"].(string)
		tmpl.SampleRef, _ = m["sample_ref"].(string)
		tmpl.Change, _ = m["change"].(string)
		tmpl.Level, _ = m["level"].(string)
		tmpl.Service, _ = m["service"].(string)
		count, ok := m["count"].(float64)
		if tmpl.ID == "" || !ok {
			return nil, false
		}
		tmpl.Count = count
		tmpl.Template, _ = m["template"].(string)
		tmpl.Sample, _ = m["sample"].(string)
		tmpl.LogQL, _ = m["logql"].(string)
		out = append(out, tmpl)
	}
	return out, true
}

// pickLogTemplate preserves tool order within each priority instead of inventing a ranking.
func pickLogTemplate(content string) logTemplate {
	templates, _ := logTemplates(content)
	for _, tmpl := range templates {
		if isLogChange(tmpl.Change) && (tmpl.Level == "error" || tmpl.Level == "fatal") {
			return tmpl
		}
	}
	for _, tmpl := range templates {
		if isLogChange(tmpl.Change) {
			return tmpl
		}
	}
	if len(templates) > 0 {
		return templates[0]
	}
	return logTemplate{}
}

func isLogChange(change string) bool { return change == "new" || change == "surge" }

func logTemplateLine(tmpl logTemplate, change string) string {
	return fmt.Sprintf("模板 %s（%s，%s，%s 行，%s）：%s", tmpl.ID, tmpl.Service, tmpl.Level,
		strconv.FormatFloat(tmpl.Count, 'f', -1, 64), change, tmpl.Template)
}

func logTemplateBullets(r result) []string {
	templates, _ := logTemplates(r.Content)
	var lines []string
	for _, tmpl := range templates[:min(3, len(templates))] {
		lines = append(lines, "- "+logTemplateLine(tmpl, tmpl.Change)+"（"+r.Ref+"）")
	}
	return lines
}

func logOverviewFinding(content string) string {
	if _, ok := logTemplates(content); !ok {
		return ""
	}
	tmpl := pickLogTemplate(content)
	if tmpl.ID == "" {
		return "日志概览里没有新出现或突增的模板"
	}
	change := tmpl.Change
	switch change {
	case "new":
		change = "新出现"
	case "surge":
		change = "突增"
	case "gone":
		change = "消失"
	case "steady":
		change = "稳定"
	}
	return "日志概览里排在最前的变化：" + logTemplateLine(tmpl, change)
}

// logSampleLines keeps the tool's order and never treats a non-JSON error or header as a sample.
func logSampleLines(content string) []string {
	v, ok := parseJSON(content)
	if !ok {
		return nil
	}
	root, _ := v.(map[string]any)
	items, _ := root["lines"].([]any)
	var lines []string
	for _, item := range items {
		m, _ := item.(map[string]any)
		if line, _ := m["line"].(string); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func logSamplesFinding(content string) string {
	v, ok := parseJSON(content)
	if !ok {
		return ""
	}
	root, _ := v.(map[string]any)
	id, _ := root["id"].(string)
	returned, ok := root["returned"].(float64)
	if id == "" || !ok {
		return ""
	}
	count := strconv.FormatFloat(returned, 'f', -1, 64)
	lines := logSampleLines(content)
	if len(lines) == 0 {
		return fmt.Sprintf("模板 %s 的原文（%s 行），未提取到日志行", id, count)
	}
	return fmt.Sprintf("模板 %s 的原文（%s 行，最早一条）：%s", id, count, lines[0])
}

// finding describes what one successful tool result actually contained; it never invents numbers.
func finding(r result, svc string) string {
	fallback := fmt.Sprintf("返回了 %d 字节的结果，未能从中提取具体数值", len(r.Content))
	switch r.Name {
	case toolOverview:
		if s := overviewFinding(r.Content, svc); s != "" {
			return s
		}
		return fallback
	case toolPromQL:
		if s := seriesFinding(r.Content); s != "" {
			return s
		}
		nums := extractNumbers(r.Content)
		if len(nums) == 0 {
			return fallback
		}
		mx := nums[0]
		for _, n := range nums {
			mx = max(mx, n)
		}
		return fmt.Sprintf("最新值 %s，最大值 %s（共 %d 个点）", fmtNum(nums[len(nums)-1]), fmtNum(mx), len(nums))
	case toolKube:
		if s := kubeFinding(r.Content); s != "" {
			return s
		}
		return fallback
	case toolLogOverview:
		if s := logOverviewFinding(r.Content); s != "" {
			return s
		}
		return fallback
	case toolLogSamples:
		if s := logSamplesFinding(r.Content); s != "" {
			return s
		}
		return fallback
	case toolRCACandidates:
		if brief, ok := parseRCACandidates(r.Content); ok {
			if brief.Verdict == "no_anomaly" {
				return "系统没有发现显著异常"
			}
			if brief.Verdict == "insufficient_baseline" {
				return fmt.Sprintf("基线历史不足，返回 %d 条线索而不是根因候选", len(brief.Candidates))
			}
			if len(brief.Candidates) == 0 {
				return "没有返回根因候选"
			}
			first := brief.Candidates[0]
			return fmt.Sprintf("返回 %d 个根因候选，排第一的是 %s：%s", len(brief.Candidates), first.ID, truncate(first.cause(langZhCN), 350))
		}
		return fallback
	case toolServiceAnomalies:
		if s := serviceAnomaliesFinding(r.Content); s != "" {
			return s
		}
		return fallback
	case toolTraceSummary:
		if s := traceSummaryFinding(r.Content); s != "" {
			return s
		}
		return fallback
	case toolReadKnowledge:
		if v, ok := parseJSON(r.Content); ok {
			doc, _ := v.(map[string]any)
			title, _ := doc["title"].(string)
			heading, _ := doc["heading"].(string)
			content, _ := doc["content"].(string)
			text := "知识库《" + title + "》"
			if heading != "" {
				text += "› " + heading
			}
			text += "：" + truncate(squeeze(content), 80) + "（仅供参考，未作为结论）"
			review, _ := doc["needs_review"].(bool)
			age, _ := doc["age_days"].(float64)
			if review || age > 180 {
				text += "；文档可能过时"
			}
			return text
		}
		return fallback
	case toolKnowledge:
		// Anything but a case search (a chat question about runbooks, say) is summarised below.
		if hits, ok := knowledgeHits(r.Content); ok && len(hits) == 0 {
			return "知识库里没有同类历史案例"
		}
		if cases := caseHits(r.Content); len(cases) > 0 {
			h := cases[0]
			text := fmt.Sprintf("知识库有同类历史案例《%s》", h.Title)
			if h.IncidentID != 0 {
				text += fmt.Sprintf("（事件 #%d）", h.IncidentID)
			}
			return text + "：" + truncate(squeeze(h.Snippet), 120)
		}
	case toolLogQL:
		lines := extractLogLines(r.Content)
		if len(lines) == 0 {
			return fmt.Sprintf("没有返回日志行（返回 %d 字节）", len(r.Content))
		}
		top, n := topLine(lines)
		return fmt.Sprintf("共 %d 行日志，出现最多的一类（%d 次）：%s", len(lines), n, truncate(squeeze(top), 140))
	}
	body := strings.TrimSpace(refRe.ReplaceAllString(r.Content, ""))
	if body == "" {
		return fallback
	}
	return "内容摘录：" + truncate(squeeze(body), 160)
}

// seriesFinding reads the per-series statistics the platform's query_promql returns
// ({"series":[{"last":…,"max":…,"points":…}]}); it reports the first series and how many there are.
func seriesFinding(content string) string {
	v, ok := parseJSON(content)
	if !ok {
		return ""
	}
	root, _ := v.(map[string]any)
	series, _ := root["series"].([]any)
	if total, ok := root["series_total"].(float64); ok && total == 0 {
		return "这段时间内没有返回序列"
	}
	if len(series) == 0 {
		return ""
	}
	first, _ := series[0].(map[string]any)
	last, okLast := first["last"].(float64)
	if !okLast {
		last, okLast = first["value"].(float64)
	}
	if !okLast {
		return ""
	}
	text := "最新值 " + fmtNum(last)
	if mx, ok := first["max"].(float64); ok {
		text += "，最大值 " + fmtNum(mx)
	}
	if mn, ok := first["min"].(float64); ok {
		text += "，最小值 " + fmtNum(mn)
	}
	if n, ok := first["points"].(float64); ok {
		text += fmt.Sprintf("（%d 个点）", int(n))
	}
	if total, ok := root["series_total"].(float64); ok && total > 1 {
		text = fmt.Sprintf("共 %d 条序列，第一条：%s", int(total), text)
	}
	return text
}

func overviewFinding(content, svc string) string {
	if v, ok := parseJSON(content); ok {
		var found map[string]any
		walkMaps(v, func(m map[string]any) bool {
			for _, k := range []string{"service", "name", "id", "service_name"} {
				if s, ok := m[k].(string); ok && svc != "" && s == svc {
					found = m
					return true
				}
			}
			return false
		})
		if found != nil {
			return svc + "：" + renderScalars(found)
		}
	}
	if svc != "" {
		if i := strings.Index(content, svc); i >= 0 {
			return "概览中提到：" + truncate(squeeze(content[max(0, i-10):min(len(content), i+200)]), 160)
		}
	}
	return ""
}

var overviewKeys = []string{"status", "reason", "health", "error_rate", "errors", "error_rps", "rps", "p99_seconds", "p99", "p99_ms", "latency_p99", "instances"}

func renderScalars(m map[string]any) string {
	var parts []string
	add := func(k string) {
		switch v := m[k].(type) {
		case string:
			parts = append(parts, k+"="+v)
		case float64:
			parts = append(parts, k+"="+fmtNum(v))
		case bool:
			parts = append(parts, k+"="+strconv.FormatBool(v))
		}
	}
	for _, k := range overviewKeys {
		if _, ok := m[k]; ok {
			add(k)
		}
	}
	if len(parts) == 0 {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			add(k)
		}
	}
	if len(parts) > 6 {
		parts = parts[:6]
	}
	if len(parts) == 0 {
		return "（没有可读的标量字段）"
	}
	return strings.Join(parts, "，")
}

// parseJSON finds the first decodable JSON object or array in s; tool results may carry a reference header before it.
func parseJSON(s string) (any, bool) {
	tries := 0
	for i, c := range s {
		if c != '{' && c != '[' {
			continue
		}
		if tries++; tries > 50 {
			return nil, false
		}
		var v any
		if json.NewDecoder(strings.NewReader(s[i:])).Decode(&v) == nil {
			return v, true
		}
	}
	return nil, false
}

func walk(v any, fn func(key string, val any)) {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			fn(k, val)
			walk(val, fn)
		}
	case []any:
		for _, val := range x {
			walk(val, fn)
		}
	}
}

func walkMaps(v any, fn func(m map[string]any) bool) bool {
	switch x := v.(type) {
	case map[string]any:
		if fn(x) {
			return true
		}
		for _, val := range x {
			if walkMaps(val, fn) {
				return true
			}
		}
	case []any:
		for _, val := range x {
			if walkMaps(val, fn) {
				return true
			}
		}
	}
	return false
}

// extractNumbers collects sample values from Prometheus-style results ([ts,"v"] pairs) and plain value fields.
func extractNumbers(content string) []float64 {
	v, ok := parseJSON(content)
	if !ok {
		return nil
	}
	var out []float64
	pair := func(a any) {
		p, ok := a.([]any)
		if !ok || len(p) != 2 {
			return
		}
		if s, ok := p[1].(string); ok {
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) {
				out = append(out, f)
			}
		}
	}
	walk(v, func(key string, val any) {
		switch key {
		case "value":
			switch x := val.(type) {
			case []any:
				pair(x)
			case float64:
				out = append(out, x)
			}
		case "values":
			if arr, ok := val.([]any); ok {
				for _, p := range arr {
					pair(p)
				}
			}
		case "v":
			if f, ok := val.(float64); ok {
				out = append(out, f)
			}
		}
	})
	return out
}

// extractLogLines collects log lines from {"line":...} items or Loki-style values pairs; plain text falls back to its lines.
func extractLogLines(content string) []string {
	v, ok := parseJSON(content)
	if !ok {
		var out []string
		for _, l := range strings.Split(content, "\n") {
			l = strings.TrimSpace(refRe.ReplaceAllString(l, ""))
			if l != "" {
				out = append(out, l)
			}
		}
		return out
	}
	var out []string
	walk(v, func(key string, val any) {
		switch key {
		case "line", "message", "body":
			if s, ok := val.(string); ok && s != "" {
				out = append(out, s)
			}
		case "values":
			if arr, ok := val.([]any); ok {
				for _, p := range arr {
					if pair, ok := p.([]any); ok && len(pair) >= 2 {
						if s, ok := pair[1].(string); ok && s != "" {
							out = append(out, s)
						}
					}
				}
			}
		}
	})
	return out
}

func normalize(line string) string { return digitsRe.ReplaceAllString(line, "#") }

// topLine returns a sample of the most frequent line shape (digits ignored) and how often it occurred.
func topLine(lines []string) (string, int) {
	counts := map[string]int{}
	sample := map[string]string{}
	var order []string
	for _, l := range lines {
		k := normalize(l)
		if counts[k] == 0 {
			order = append(order, k)
			sample[k] = l
		}
		counts[k]++
	}
	best, n := "", 0
	for _, k := range order {
		if counts[k] > n {
			best, n = k, counts[k]
		}
	}
	if n == 0 {
		return "", 0
	}
	return sample[best], n
}

// window echoes the time window of a result when it states one as RFC3339 strings.
func window(v any) (start, end string) {
	isTime := func(s string) bool { return regexp.MustCompile(`^\d{4}-\d\d-\d\dT`).MatchString(s) }
	walk(v, func(key string, val any) {
		s, ok := val.(string)
		if !ok || !isTime(s) {
			return
		}
		switch key {
		case "window_start", "start", "from":
			if start == "" {
				start = s
			}
		case "window_end", "end", "to":
			if end == "" {
				end = s
			}
		}
	})
	return
}

// ---- small helpers ----

func containsAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func serviceIn(s string) string {
	for _, n := range knownServices {
		if strings.Contains(s, n) {
			return n
		}
	}
	return genericRe.FindString(s)
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

func truncate(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n]) + "…"
}

func cell(s string) string { return strings.ReplaceAll(squeeze(s), "|", "/") }

func quote(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

func fmtNum(f float64) string { return strconv.FormatFloat(f, 'g', 4, 64) }

// ---- postmortem draft ----

// caseHit is one hit of a knowledge search that is a historical case.
type caseHit struct {
	Title      string
	IncidentID int64 // 0 for a case that was not written from an incident
	Snippet    string
}

// knowledgeHits reads the hits of a search_knowledge result; ok is false when the content has none of that shape.
func knowledgeHits(content string) (hits []map[string]any, ok bool) {
	v, parsed := parseJSON(content)
	root, isMap := v.(map[string]any)
	if !parsed || !isMap {
		return nil, false
	}
	list, has := root["hits"].([]any)
	for _, item := range list {
		if m, isMap := item.(map[string]any); isMap {
			hits = append(hits, m)
		}
	}
	return hits, has
}

// knowledgeLinkBullets cites up to three hits as Markdown links to where they were found, the way
// the tool asks; repository files also name their lines and repository.
func knowledgeLinkBullets(r result) []string {
	hits, _ := knowledgeHits(r.Content)
	var out []string
	for _, h := range hits {
		title, _ := h["title"].(string)
		link, _ := h["link"].(string)
		if title == "" || link == "" || len(out) == 3 {
			continue
		}
		where := ""
		if lines, _ := h["lines"].(string); lines != "" {
			repo, _ := h["repo"].(string)
			where = fmt.Sprintf(" %s（%s）", lines, repo)
		}
		snippet, _ := h["snippet"].(string)
		out = append(out, fmt.Sprintf("- [%s](%s)%s：%s（%s）", title, link, where, truncate(squeeze(snippet), 120), r.Ref))
	}
	return out
}

func caseHits(content string) []caseHit {
	hits, _ := knowledgeHits(content)
	var out []caseHit
	for _, h := range hits {
		if kind, _ := h["type"].(string); kind != "case" {
			continue
		}
		title, _ := h["title"].(string)
		snippet, _ := h["snippet"].(string)
		id, _ := h["incident_id"].(float64)
		out = append(out, caseHit{Title: title, IncidentID: int64(id), Snippet: snippet})
	}
	return out
}

var (
	pmTitleRe      = regexp.MustCompile(`(?m)^事件：#\d+ (.+)$`)
	pmServiceRe    = regexp.MustCompile(`(?m)^服务：(.+)$`)
	pmStartRe      = regexp.MustCompile(`(?m)^开始：(\S+)$`)
	pmRecoverRe    = regexp.MustCompile(`(?m)^恢复：(\S+)$`)
	pmConclusionRe = regexp.MustCompile(`(?m)^调查结论(?:（[^）]*）)?：(.+)$`)
)

// decidePostmortem answers a postmortem draft request with a call of its tool. Every word comes
// from the material in the user message.
func decidePostmortem(t *turn) reply {
	field := func(re *regexp.Regexp) string {
		if m := re.FindStringSubmatch(t.user); m != nil {
			return strings.TrimSpace(m[1])
		}
		return ""
	}
	title, svc := field(pmTitleRe), field(pmServiceRe)
	if svc == "" || svc == "未知" {
		svc = "该服务"
	}
	summary := svc + "：" + title
	start, errStart := time.Parse(time.RFC3339, field(pmStartRe))
	end, errEnd := time.Parse(time.RFC3339, field(pmRecoverRe))
	if errStart == nil && errEnd == nil {
		summary += fmt.Sprintf("，持续约 %d 分钟后恢复", int(end.Sub(start).Round(time.Minute)/time.Minute))
	} else {
		summary += "，材料里没有恢复时间"
	}
	root := field(pmConclusionRe)
	if root == "" || root == "没有调查结论" {
		root = "材料里没有调查结论，需人工补充"
	} else if strings.HasPrefix(pmConclusionRe.FindString(t.user), "调查结论（AI 调查，尚未经人确认）：") {
		root += "（来自尚未确认的 AI 调查）"
	}
	return reply{Text: "我来起草复盘。", Calls: []call{{toolPostmortem, map[string]any{
		"summary":    summary + "。",
		"root_cause": root,
		"lessons":    svc + " 出问题时，先对照本次复盘的根因排查，处置前先确认影响范围。",
	}}}}
}
