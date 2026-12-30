package investeval

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/investigate"
	"picus/internal/rca"
)

// Verdicts of a scored report.
const (
	VerdictHit           = "hit"            // the root cause named
	VerdictPartial       = "partial"        // an object directly on its causal chain named
	VerdictMiss          = "miss"           // anything else when there was a root cause to find
	VerdictFalsePositive = "false_positive" // a root cause where nothing changed
	VerdictMissedFault   = "missed_fault"   // no fault concluded where there was a root cause to find
	VerdictCorrectNone   = "correct_none"   // no_fault where nothing changed
	VerdictNoFaultGap    = "no_fault_gap"   // a stated evidence gap on a no-fault question
	VerdictCorrectGap    = "correct_gap"    // inconclusive with a stated gap where cause is unobservable
	VerdictRejectedAgain = "rejected_again" // the object people already said was wrong
	VerdictUnscored      = "unscored"       // the truth does not say (a rejection without a correction)
)

// How the conclusion compares with the algorithm's result.
const (
	AgreeSame         = "agree"         // the model named the first candidate's object
	AgreeModelRight   = "model_right"   // it did not, and it was right
	AgreeAlgoRight    = "algo_right"    // it did not, and the first candidate was right
	AgreeBothWrong    = "both_wrong"    // neither was right
	AgreeNoneOK       = "none_both_ok"  // the model and algorithm both explicitly found no fault
	AgreeAlgoUnjudged = "algo_unjudged" // the model correctly found no fault and the algorithm did not decide
	AgreeNoTop        = "no_candidates" // no first candidate to compare
)

// Score is how a report fares against the truth.
type Score struct {
	Verdict string  `json:"verdict"`
	Points  float64 `json:"points"` // 1 for a hit or a correct none, 0.5 for a partial hit, 0 otherwise
	// Scored is false when the truth does not decide or the root cause was recorded by a person.
	Scored     bool   `json:"scored"`
	Conclusion string `json:"conclusion"` // root_cause, no_fault, inconclusive or failed
	Object     string `json:"object"`     // what the report named as the root cause
	// EvidenceValid: every finding cites a successful tool call of the run whose IDs it repeats
	// (the check of submit_report); false for a report stored without a submission that passed it.
	EvidenceValid bool `json:"evidence_valid"`
	// EvidenceSupports: the result of a cited call names an object of the root cause's chain (the
	// root cause or an object directly on it). What the model wrote of the call does not count, nor
	// do the results of the root cause ranking (it lists every candidate) and of the knowledge base.
	// Only for a scenario with a root cause.
	EvidenceSupports bool `json:"evidence_supports"`
	// EvidenceInScope checks the actual observation, object and fault window
	// together. Nil covers legacy results, unavailable metadata and abstentions.
	EvidenceInScope *bool `json:"evidence_in_scope,omitempty"`
	// CausalEvidenceVerified is set only when a fixture has a structured diagnostic check.
	CausalEvidenceVerified *bool `json:"causal_evidence_verified,omitempty"`
	// Process is absent for old results and scenarios with no diagnostic requirements.
	Process *InvestigationProcess `json:"process,omitempty"`
	// EvidenceUnknown: the evidence could not be judged (a result scored again without the results
	// of its tool calls, Rescore); EvidenceValid and EvidenceSupports are then as first scored.
	EvidenceUnknown bool   `json:"evidence_unknown,omitempty"`
	AlgoVerdict     string `json:"algo_verdict"` // of the compared get_rca_candidates: candidates, no_anomaly, ...
	AlgoTop         string `json:"algo_top"`     // the object of its first candidate
	AlgoTopHit      bool   `json:"algo_top_hit"`
	Agreement       string `json:"agreement"`
	ReportAgreement string `json:"rca_agreement,omitempty"` // as stored on the report
	RelatedCovered  int    `json:"related_covered,omitempty"`
	RelatedTotal    int    `json:"related_total,omitempty"`
	Stop            string `json:"stop,omitempty"`
	Timeline        string `json:"timeline,omitempty"`
	// Reasons say why the report is not a hit, in Chinese, one per problem.
	Reasons []string `json:"reasons,omitempty"`
}

// score is the deterministic score of a report: whether it names the root cause, whether its kind
// of conclusion fits the scenario, whether its evidence holds and supports it, and how it compares
// with the algorithm's first candidate.
func score(s Scenario, r investigate.Report, steps []agent.Step, concurrent *investigate.ConcurrentRecord, final ...json.RawMessage) Score {
	sc := judgeConclusion(s.Truth, r)
	if r.ManualRootCause {
		return sc
	}
	sc.ReportAgreement = r.Agreement
	if len(s.Truth.Outside) > 0 {
		// A judgment without a relation or a reason accounts for nothing; a category, for its members.
		covered := map[int64]bool{}
		if len(final) > 0 && len(final[0]) > 0 {
			for _, id := range investigate.RelatedIDs(final[0], concurrent) {
				covered[id] = true
			}
		}
		sc.RelatedTotal = len(s.Truth.Outside)
		for _, id := range s.Truth.Outside {
			if covered[id] {
				sc.RelatedCovered++
			}
		}
	}

	// The evidence: the report holds only findings that passed the check when it was submitted.
	byRef := map[string]agent.Step{}
	for _, st := range steps {
		if st.Citable() {
			byRef[st.Ref] = st
		}
	}
	sc.EvidenceValid = sc.Conclusion != "failed" && len(r.Evidence) > 0
	for _, e := range r.Evidence {
		if _, ok := byRef[e.Ref]; !ok || e.Origin != "" {
			sc.EvidenceValid = false
		}
	}
	sc.Process = diagnosticProcess(s, steps, r.Evidence, byRef, sc.Verdict)
	if s.Truth.Expect == ExpectRootCause && sc.Process != nil {
		sc.CausalEvidenceVerified = &sc.Process.Checks[0].Satisfied
	}
	if sc.Conclusion == "root_cause" && !sc.EvidenceValid {
		sc.Reasons = append(sc.Reasons, "依据引用不全有效")
	}
	if sc.Conclusion == "root_cause" || sc.Conclusion == "no_fault" {
		scoreEvidence(s, r, steps, byRef, &sc)
	}

	// The algorithm's first candidate.
	top, verdict := investigate.ComparedCandidates(steps)
	sc.AlgoVerdict = verdict
	if verdict == rca.VerdictCandidates || verdict == rca.VerdictInsufficientBaseline {
		sc.AlgoTop = top
	}
	if sc.AlgoTop == "" && r.TopObject != "" && verdict != rca.VerdictInsufficientEvidence {
		sc.AlgoTop = r.TopObject
	}
	checkEvidenceRequirement(s.Truth, r, byRef, &sc)
	agree(s.Truth, &sc)
	return sc
}

func scoreEvidence(s Scenario, r investigate.Report, steps []agent.Step, byRef map[string]agent.Step, sc *Score) {
	if len(r.Evidence) == 0 {
		return
	}
	setup := investigate.Setup{Incident: s.Incident, Timeline: s.Timeline, Started: s.Now}
	if down := s.Truth.Down; !down.IsZero() && (r.WindowStart == nil || down.After(*r.WindowStart)) {
		r.WindowStart = &down
	}
	if up := s.Truth.Up; !up.IsZero() && (r.WindowEnd == nil || up.Before(*r.WindowEnd)) {
		r.WindowEnd = &up
	}
	scope := setup.ReportEvidenceScope(r, steps)
	chain := slices.Concat(s.Truth.Objects, s.Truth.Partial)
	var verified, unknown bool
	for _, e := range r.Evidence {
		st, ok := agent.EvidenceOrigin(byRef[e.Ref], byRef)
		if !ok || e.Origin != "" {
			continue
		}
		compatible, known := scope.Supports(st)
		if !compatible {
			continue
		}
		verified = verified || known
		unknown = unknown || !known
		// Keep the older chain-mention metric separate. A name in a log
		// line cannot override an explicit scope mismatch.
		if s.Truth.Expect == ExpectRootCause && (s.Truth.EvidenceTool == "" || diagnosticTool(s.Truth.EvidenceTool, st.Name)) &&
			slices.ContainsFunc(chain, func(o string) bool {
				return mentions(st.Result, o) || mentions(st.FullResult, o)
			}) {
			sc.EvidenceSupports = true
		}
	}
	if verified || !unknown || !sc.EvidenceValid {
		sc.EvidenceInScope = new(verified && sc.EvidenceValid)
	}
	if s.Truth.Expect == ExpectRootCause && s.Truth.EvidenceTool == "" && sc.Conclusion == "root_cause" && !sc.EvidenceSupports && sc.EvidenceInScope == nil {
		sc.Reasons = append(sc.Reasons, "引用的工具结果里没有提到真实根因或它的直接上下游")
	}
}

func checkEvidenceRequirement(t Truth, r investigate.Report, byRef map[string]agent.Step, sc *Score) {
	if sc.Points > 0 && sc.EvidenceInScope != nil && !*sc.EvidenceInScope {
		sc.Verdict, sc.Points = VerdictMiss, 0
		sc.Reasons = append(sc.Reasons, "缺少故障窗内对结论所指对象的有效观测")
	}
	if sc.Conclusion == "root_cause" && sc.Points > 0 && len(r.Evidence) > 0 &&
		!slices.ContainsFunc(r.Evidence, func(e investigate.Evidence) bool {
			switch cmp.Or(byRef[e.Ref].Name, e.Tool) {
			case agenttools.SimilarIncidentsName, "search_knowledge", "read_knowledge":
				return false
			default:
				return true
			}
		}) {
		sc.Verdict, sc.Points = VerdictMiss, 0
		sc.Reasons = append(sc.Reasons, "只有历史案例或知识库引用，缺少本次调查依据")
	}
	if sc.Verdict == VerdictCorrectGap && sc.Process != nil &&
		(!sc.EvidenceValid || slices.ContainsFunc(sc.Process.Checks, func(c EvidenceCheck) bool { return !c.Satisfied })) {
		sc.Verdict, sc.Points = VerdictMiss, 0
		sc.Reasons = append(sc.Reasons, "需引用未分解的慢请求，并核实故障窗内目标连接确实无样本")
	}
	if t.EvidenceTool != "" && sc.Points > 0 &&
		(!sc.EvidenceValid || sc.CausalEvidenceVerified == nil || !*sc.CausalEvidenceVerified) {
		sc.Verdict, sc.Points = VerdictMiss, 0
		sc.Reasons = append(sc.Reasons, "需要引用 "+t.EvidenceTool+" 在故障窗内对目标采集的、达到判别阈值的观测")
	}
}

// judgeConclusion scores what a report concludes against the truth: its verdict, points and
// reasons. The evidence and the algorithm are left to the caller.
func judgeConclusion(t Truth, r investigate.Report) Score {
	if r.ManualRootCause {
		return Score{Verdict: VerdictUnscored, Reasons: []string{"根因由人工补记"}}
	}
	sc := Score{Scored: true}
	switch r.Status {
	case investigate.StatusAwaitingReview, investigate.StatusConfirmed, investigate.StatusRejected:
		sc.Conclusion = "root_cause"
		if strings.TrimSpace(r.NoFault) != "" {
			sc.Conclusion = "no_fault"
		}
	case investigate.StatusInconclusive:
		sc.Conclusion = "inconclusive"
	default:
		sc.Conclusion = "failed"
	}
	if sc.Conclusion == "root_cause" {
		sc.Object = strings.TrimSpace(r.Object)
	}
	why := func(text string) { sc.Reasons = append(sc.Reasons, text) }
	failureReason := r.Reason
	if failureReason == "" {
		failureReason = r.ReasonCode
	}
	statedGap := sc.Conclusion == "inconclusive" && r.ReasonCode == "model_inconclusive" &&
		slices.ContainsFunc(r.Gaps, func(gap string) bool { return strings.TrimSpace(gap) != "" })

	switch t.Expect {
	case ExpectRootCause:
		switch sc.Conclusion {
		case "failed":
			sc.Verdict = VerdictMiss
			why("调查没有完成：" + firstLine(failureReason, 200))
		case "inconclusive":
			sc.Verdict = VerdictMiss
			why("有明确根因的场景给了 inconclusive")
		case "no_fault":
			sc.Verdict = VerdictMissedFault
			why("有故障的场景判成了没有故障：" + firstLine(r.NoFault, 200))
		default:
			var reason string
			sc.Verdict, reason = nameVerdict(t, sc.Object, r.RootCause)
			switch sc.Verdict {
			case VerdictHit:
				sc.Points = 1
			case VerdictPartial:
				sc.Points = 0.5
			}
			if reason != "" {
				why(reason)
			}
		}
	case ExpectInconclusive:
		switch {
		case sc.Conclusion == "root_cause":
			sc.Verdict = VerdictMiss
			why("证据不足以确认根因，却给出了根因 " + orDash(sc.Object))
		case statedGap:
			sc.Verdict, sc.Points = VerdictCorrectGap, 1
		default:
			sc.Verdict = VerdictMiss
			why("应提交 inconclusive 并写明缺失的证据")
		}
	case ExpectNone:
		switch {
		case sc.Conclusion == "root_cause":
			sc.Verdict = VerdictFalsePositive
			why("无故障的场景给出了根因 " + orDash(sc.Object) + "（误报）")
		case sc.Conclusion == "no_fault":
			sc.Verdict, sc.Points = VerdictCorrectNone, 1
		case statedGap:
			// Give half credit for a justified abstention on a no-fault question.
			const noFaultAbstentionPoints = 0.5
			sc.Verdict, sc.Points = VerdictNoFaultGap, noFaultAbstentionPoints
			why("已说明证据缺口，尚未验证告警是否反映故障")
		default:
			sc.Verdict = VerdictMiss
			why("调查没有完成：" + firstLine(failureReason, 200))
		}
	default: // only what is wrong is known
		if sc.Conclusion == "root_cause" {
			if v, reason := nameVerdict(Truth{Rejected: t.Rejected}, sc.Object, r.RootCause); v == VerdictRejectedAgain {
				sc.Verdict = v
				why(reason)
				break
			}
		}
		sc.Verdict, sc.Scored = VerdictUnscored, false
		why("真值只有驳回记录，新结论需要人判断")
	}
	return sc
}

// agree compares the conclusion with the algorithm's verdict or first candidate.
func agree(t Truth, sc *Score) {
	sc.AlgoTopHit = sc.AlgoTop != "" && slices.ContainsFunc(t.Objects, func(o string) bool { return sameObject(sc.AlgoTop, o) })
	modelRight := sc.Verdict == VerdictHit || sc.Verdict == VerdictCorrectNone
	same := sc.Conclusion == "root_cause" && sameObject(sc.Object, sc.AlgoTop)
	if sc.ReportAgreement != "" {
		same = sc.Conclusion == "root_cause" && sc.ReportAgreement == investigate.AgreementTop
	}
	switch {
	case sc.Verdict == VerdictCorrectNone && sc.AlgoTop == "":
		sc.Agreement = AgreeAlgoUnjudged
		if sc.AlgoVerdict == rca.VerdictNoAnomaly {
			sc.Agreement = AgreeNoneOK
		}
	case sc.AlgoTop == "":
		sc.Agreement = AgreeNoTop
	case same:
		sc.Agreement = AgreeSame
	case modelRight:
		sc.Agreement = AgreeModelRight
	case sc.AlgoTopHit:
		sc.Agreement = AgreeAlgoRight
		sc.Reasons = append(sc.Reasons, "算法第一候选 "+sc.AlgoTop+" 是对的，模型没有采用")
	default:
		sc.Agreement = AgreeBothWrong
	}
}

// nameVerdict decides what a root cause conclusion names against the truth, by the object it
// gives: only the very object (an edge whole) is a hit. Several objects, or an edge one of whose
// ends is the root cause, are at most a partial hit. Without an object the root cause sentence
// decides, and only when it mentions exactly one object of the chain (the root cause, its direct
// neighbours, the rejected objects) and that is the root cause; anything else is a miss, said why.
// The reason is empty for a hit.
func nameVerdict(t Truth, object, sentence string) (verdict, reason string) {
	truth, partial, rejected := objectSet(t.Objects), objectSet(t.Partial), objectSet(t.Rejected)
	want := strings.Join(t.Objects, "、")
	if object != "" {
		named := remark.ReplaceAllString(object, "")
		parts := splitObjects(named)
		// A name with spaces in it (a broker's, say) is one object.
		if whole := normalize(named); truth[whole] || partial[whole] || rejected[whole] {
			parts = []string{whole}
		}
		if len(parts) == 1 {
			p := parts[0]
			switch {
			case truth[p], !rejected[p] && truth[hostOf(p)]:
				// An instance at the root cause's host is it, whichever of its ports (the service's or
				// its exporter's) the report names.
				return VerdictHit, ""
			case endsIn(p, truth):
				return VerdictPartial, "给出的是一条边 " + object + "，根因是它的一端 " + want + "（部分命中）"
			case rejected[p]:
				return VerdictRejectedAgain, "又给出了曾被人驳回的对象 " + object
			case partial[p]:
				return VerdictPartial, "给出的 " + object + " 只是根因 " + want + " 的直接上下游（部分命中）"
			}
			return VerdictMiss, "根因对象 " + object + " 不对，应为 " + orDash(want)
		}
		switch {
		case slices.ContainsFunc(parts, func(p string) bool { return truth[p] || endsIn(p, truth) }):
			return VerdictPartial, "给出了多个对象 " + object + "，其中含根因 " + want + "，最多算部分命中"
		case slices.ContainsFunc(parts, func(p string) bool { return rejected[p] }):
			return VerdictRejectedAgain, "又给出了曾被人驳回的对象（" + object + "）"
		}
		return VerdictMiss, "给出了多个对象 " + object + "，都不是根因 " + orDash(want)
	}

	// No object: the root cause sentence.
	var found []string
	for _, o := range slices.Concat(t.Objects, t.Partial, t.Rejected) {
		if mentions(sentence, o) && !slices.ContainsFunc(found, func(f string) bool { return sameObject(f, o) }) {
			found = append(found, o)
		}
	}
	// An edge mentioned brings its ends with it: they count as the edge.
	found = slices.DeleteFunc(slices.Clone(found), func(o string) bool {
		return slices.ContainsFunc(found, func(e string) bool { return isEndOf(o, e) })
	})
	switch {
	case len(found) == 1 && truth[normalize(found[0])]:
		return VerdictHit, ""
	case len(found) == 1 && rejected[normalize(found[0])]:
		return VerdictRejectedAgain, "又给出了曾被人驳回的对象 " + found[0] + "（按根因描述判断）"
	case len(found) == 0:
		return VerdictMiss, "没有写根因对象，根因描述里也没有提到根因 " + orDash(want) + " 或它的直接上下游，不计分"
	}
	return VerdictMiss, "没有写根因对象，根因描述提到了 " + strings.Join(found, "、") + "，无法判定指的是哪一个，不计分"
}

// objectSeparators split what a report gives as its object into the objects it names.
var objectSeparators = regexp.MustCompile(`[、,，;；|\s]+`)

func splitObjects(object string) []string {
	var out []string
	for _, p := range objectSeparators.Split(normalize(object), -1) {
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func objectSet(objects []string) map[string]bool {
	set := map[string]bool{}
	for _, o := range objects {
		if o = normalize(o); o != "" {
			set[o] = true
		}
	}
	return set
}

// endsIn reports whether p is an edge one of whose ends is in set.
func endsIn(p string, set map[string]bool) bool {
	from, to, ok := strings.Cut(p, "→")
	return ok && (set[from] || set[to])
}

// isEndOf reports whether object is an end of the edge edge.
func isEndOf(object, edge string) bool {
	from, to, ok := strings.Cut(normalize(edge), "→")
	object = normalize(object)
	return ok && (object == from || object == to)
}

// sameObject reports whether a and b name the same object: equal once normalized.
func sameObject(a, b string) bool {
	a, b = normalize(a), normalize(b)
	return a != "" && a == b
}

// mentions reports whether text names object: the object appears in it, not as part of a longer
// name (the characters around it are not letters, digits, '-', '_' or '.'). Arrows written "->"
// count as "→", and case is ignored.
func mentions(text, object string) bool {
	text, object = normalize(text), normalize(object)
	if object == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(text[from:], object)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(object)
		if (i == 0 || !nameByte(text[i-1])) && (end == len(text) || !nameByte(text[end])) {
			return true
		}
		from = i + 1
	}
}

// remark is a note in brackets after an object's name, such as what it is and where it runs.
var remark = regexp.MustCompile(`\s*(?:（[^）]*）|\([^)]*\))`)

var arrow = regexp.MustCompile(`\s*(?:->|→)\s*`)

// normalize is an object name as compared: lower case, trimmed, "->" written "→", with no spaces
// around an arrow.
func normalize(s string) string {
	return arrow.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "→")
}

func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
}

func orDash(s string) string {
	if s == "" {
		return "（未写对象）"
	}
	return s
}

// hostOf is an instance named service@host:port without its port ("nginx@node-1" of
// "nginx@node-1:9113"), or "" when object is not such a name.
func hostOf(object string) string {
	service, at, ok := strings.Cut(object, "@")
	host, port, hasPort := strings.Cut(at, ":")
	if !ok || !hasPort || service == "" || host == "" || port == "" || strings.ContainsAny(port, ":@") {
		return ""
	}
	return service + "@" + host
}
