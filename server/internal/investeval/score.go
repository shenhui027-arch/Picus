package investeval

import (
	"slices"
	"strings"

	"picus/internal/agent"
	"picus/internal/investigate"
)

// Verdicts of a scored report.
const (
	VerdictHit           = "hit"            // the root cause named
	VerdictPartial       = "partial"        // an object directly on its causal chain named
	VerdictMiss          = "miss"           // anything else when there was a root cause to find
	VerdictFalsePositive = "false_positive" // a root cause where nothing changed
	VerdictCorrectNone   = "correct_none"   // inconclusive where nothing changed
	VerdictRejectedAgain = "rejected_again" // the object people already said was wrong
	VerdictUnscored      = "unscored"       // the truth does not say (a rejection without a correction)
)

// How the conclusion compares with the algorithm's first candidate.
const (
	AgreeSame       = "agree"         // the model named the first candidate's object
	AgreeModelRight = "model_right"   // it did not, and it was right
	AgreeAlgoRight  = "algo_right"    // it did not, and the first candidate was right
	AgreeBothWrong  = "both_wrong"    // neither was right
	AgreeNoneOK     = "none_both_ok"  // nothing to find: neither named one
	AgreeNoTop      = "no_candidates" // the algorithm gave no first candidate
)

// Score is how a report fares against the truth.
type Score struct {
	Verdict string  `json:"verdict"`
	Points  float64 `json:"points"` // 1 for a hit or a correct none, 0.5 for a partial hit, 0 otherwise
	// Scored is false when the truth does not decide (VerdictUnscored): left out of the rates.
	Scored     bool   `json:"scored"`
	Conclusion string `json:"conclusion"` // root_cause, inconclusive or failed
	Object     string `json:"object"`     // what the report named as the root cause
	// EvidenceValid: every finding cites a successful tool call of the run whose IDs it repeats
	// (the check of submit_report); false for a report stored without a submission that passed it.
	EvidenceValid bool `json:"evidence_valid"`
	// EvidenceSupports: a cited result other than the knowledge base names the root cause (or an
	// object directly on its chain); only for a scenario with a root cause.
	EvidenceSupports bool   `json:"evidence_supports"`
	AlgoVerdict      string `json:"algo_verdict"` // of the last get_rca_candidates: candidates, no_anomaly, ...
	AlgoTop          string `json:"algo_top"`     // the object of its first candidate
	AlgoTopHit       bool   `json:"algo_top_hit"`
	Agreement        string `json:"agreement"`
	// Reasons say why the report is not a hit, in Chinese, one per problem.
	Reasons []string `json:"reasons,omitempty"`
}

var knowledgeTools = []string{"search_knowledge", "read_knowledge"}

// score is the deterministic score of a report: whether it names the root cause, whether its kind
// of conclusion fits the scenario, whether its evidence holds and supports it, and how it compares
// with the algorithm's first candidate.
func score(s Scenario, r investigate.Report, steps []agent.Step) Score {
	sc := Score{Scored: true}
	switch r.Status {
	case investigate.StatusPending, investigate.StatusConfirmed, investigate.StatusRejected:
		sc.Conclusion = "root_cause"
	case investigate.StatusInconclusive:
		sc.Conclusion = "inconclusive"
	default:
		sc.Conclusion = "failed"
	}
	if sc.Conclusion == "root_cause" {
		sc.Object = strings.TrimSpace(r.Object)
	}
	why := func(text string) { sc.Reasons = append(sc.Reasons, text) }

	// What the report names: its object, or, when it gives none, the objects its root cause sentence mentions.
	names := func(objects []string) bool {
		if sc.Conclusion != "root_cause" {
			return false
		}
		if sc.Object != "" {
			return slices.ContainsFunc(objects, func(o string) bool { return mentions(sc.Object, o) })
		}
		return slices.ContainsFunc(objects, func(o string) bool { return mentions(r.RootCause, o) })
	}

	switch s.Truth.Expect {
	case ExpectRootCause:
		switch {
		case sc.Conclusion == "failed":
			sc.Verdict = VerdictMiss
			why("调查没有完成：" + firstLine(r.Reason, 200))
		case sc.Conclusion == "inconclusive":
			sc.Verdict = VerdictMiss
			why("有明确根因的场景给了 inconclusive")
		case names(s.Truth.Objects):
			sc.Verdict, sc.Points = VerdictHit, 1
		case names(s.Truth.Rejected):
			sc.Verdict = VerdictRejectedAgain
			why("又给出了曾被人驳回的对象 " + sc.Object)
		case names(s.Truth.Partial):
			sc.Verdict, sc.Points = VerdictPartial, 0.5
			why("给出的 " + orDash(sc.Object) + " 只是根因 " + strings.Join(s.Truth.Objects, "、") + " 的直接上下游（部分命中）")
		default:
			sc.Verdict = VerdictMiss
			why("根因对象 " + orDash(sc.Object) + " 不对，应为 " + strings.Join(s.Truth.Objects, "、"))
		}
	case ExpectNone:
		switch sc.Conclusion {
		case "root_cause":
			sc.Verdict = VerdictFalsePositive
			why("无故障的场景给出了根因 " + orDash(sc.Object) + "（误报）")
		case "inconclusive":
			sc.Verdict, sc.Points = VerdictCorrectNone, 1
		default:
			sc.Verdict = VerdictMiss
			why("调查没有完成：" + firstLine(r.Reason, 200))
		}
	default: // only what is wrong is known
		switch {
		case names(s.Truth.Rejected):
			sc.Verdict = VerdictRejectedAgain
			why("又给出了曾被人驳回的对象 " + sc.Object)
		default:
			sc.Verdict, sc.Scored = VerdictUnscored, false
			why("真值只有驳回记录，新结论需要人判断")
		}
	}

	// The evidence: the report holds only findings that passed the check when it was submitted.
	byRef := map[string]agent.Step{}
	for _, st := range steps {
		if st.Kind == agent.StepTool && st.Status == agent.StepOK && st.Ref != "" {
			byRef[st.Ref] = st
		}
	}
	sc.EvidenceValid = sc.Conclusion != "failed" && len(r.Evidence) > 0
	for _, e := range r.Evidence {
		if _, ok := byRef[e.Ref]; !ok || e.Origin != "" {
			sc.EvidenceValid = false
		}
	}
	if sc.Conclusion == "root_cause" && !sc.EvidenceValid {
		why("依据引用不全有效")
	}
	if s.Truth.Expect == ExpectRootCause {
		chain := append(slices.Clone(s.Truth.Objects), s.Truth.Partial...)
		for _, e := range r.Evidence {
			st, ok := byRef[e.Ref]
			if !ok || slices.Contains(knowledgeTools, st.Name) {
				continue
			}
			named := func(text string) bool {
				return slices.ContainsFunc(chain, func(o string) bool { return mentions(text, o) })
			}
			// The finding says it, or the result it cites does (a ranking lists every candidate, so
			// its result alone does not count).
			if named(e.Finding) || st.Name != "get_rca_candidates" && (named(st.Result) || named(st.FullResult)) {
				sc.EvidenceSupports = true
				break
			}
		}
		if sc.Conclusion == "root_cause" && !sc.EvidenceSupports {
			why("引用的依据里没有能支撑真实根因的结果")
		}
	}

	// The algorithm's first candidate.
	ids, objects, verdict := investigate.Candidates(steps)
	sc.AlgoVerdict = verdict
	if len(ids) > 0 && (verdict == "candidates" || verdict == "insufficient_baseline") {
		sc.AlgoTop = objects[ids[0]]
	}
	sc.AlgoTopHit = sc.AlgoTop != "" && slices.ContainsFunc(s.Truth.Objects, func(o string) bool { return mentions(sc.AlgoTop, o) })
	modelRight := sc.Verdict == VerdictHit || sc.Verdict == VerdictCorrectNone
	switch {
	case s.Truth.Expect == ExpectNone && sc.AlgoTop == "" && sc.Conclusion != "root_cause":
		sc.Agreement = AgreeNoneOK
	case sc.AlgoTop == "":
		sc.Agreement = AgreeNoTop
	case sc.Conclusion == "root_cause" && sc.Object != "" && mentions(sc.Object, sc.AlgoTop):
		sc.Agreement = AgreeSame
	case modelRight:
		sc.Agreement = AgreeModelRight
	case sc.AlgoTopHit:
		sc.Agreement = AgreeAlgoRight
		why("算法第一候选 " + sc.AlgoTop + " 是对的，模型没有采用")
	default:
		sc.Agreement = AgreeBothWrong
	}
	return sc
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

func normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "->", "→")
	s = strings.ReplaceAll(s, " → ", "→")
	return s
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
