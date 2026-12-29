package investeval

// Rescore scores the results of a stored run again by the current rules, from what results.json
// keeps of each question: the report and the truth. The truth of a simulated question is drawn
// again from the simulation, as the rules that derive it may have changed too. Whether the evidence
// supports the root cause needs the results of the tool calls, which are not kept: it is marked
// unknown (Score.EvidenceUnknown) and left as first scored. The algorithm's first candidate is kept
// as it was; the agreement with it is judged again.
func Rescore(o Outcome) Outcome {
	out := o
	out.Results = make([]Result, len(o.Results))
	for i, r := range o.Results {
		out.Results[i] = r
		if r.SkipReason != "" || r.Cancelled || r.Error != "" || r.Report == nil {
			continue
		}
		if t, ok := simTruth(r); ok {
			r.Truth = t
		}
		old := r.Score
		sc := judgeConclusion(r.Truth, *r.Report)
		if r.Report.ManualRootCause {
			r.Score = sc
			out.Results[i] = r
			continue
		}
		// The submitted judgments are not stored, and rescoring does not call the judge.
		sc.RelatedCovered, sc.RelatedTotal = old.RelatedCovered, old.RelatedTotal
		sc.Stop, sc.Timeline = old.Stop, old.Timeline
		sc.EvidenceValid, sc.EvidenceSupports, sc.EvidenceUnknown = old.EvidenceValid, old.EvidenceSupports, true
		sc.EvidenceInScope = old.EvidenceInScope // keep a recorded rejection, never infer a new match from the report text
		sc.CausalEvidenceVerified = old.CausalEvidenceVerified
		if old.Process != nil {
			process := *old.Process
			process.AnswerVerdict = sc.Verdict
			sc.Process = &process
		}
		sc.AlgoVerdict, sc.AlgoTop, sc.ReportAgreement = old.AlgoVerdict, old.AlgoTop, r.Report.Agreement
		if sc.AlgoTop == "" && r.Report.TopObject != "" {
			sc.AlgoTop = r.Report.TopObject
		}
		checkEvidenceRequirement(r.Truth, *r.Report, nil, &sc)
		agree(r.Truth, &sc)
		r.Score = sc
		out.Results[i] = r
	}
	out.Summary = Summarize(out.Results)
	return out
}

// simTruth regenerates the truth of a simulated result from its simulation spec.
func simTruth(r Result) (Truth, bool) {
	spec := r.Sim
	if r.Source != SourceSim || spec == nil {
		return Truth{}, false
	}
	s, _, err := Simulate(spec.Class, spec.Seed, spec.End)
	if err != nil {
		return Truth{}, false
	}
	return s.Truth, true
}
