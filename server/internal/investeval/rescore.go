package investeval

import (
	"regexp"
	"strconv"
)

// simName is the name of a simulated question: class and seed ("c01-6").
var simName = regexp.MustCompile(`^(c[0-9]+)-([0-9]+)$`)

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
		if r.Cancelled || r.Error != "" || r.Report == nil {
			continue
		}
		if t, ok := simTruth(r); ok {
			r.Truth = t
		}
		old := r.Score
		sc := judgeConclusion(r.Truth, *r.Report)
		// The submitted judgments are not stored, and rescoring does not call the judge.
		sc.RelatedCovered, sc.RelatedTotal = old.RelatedCovered, old.RelatedTotal
		sc.Stop, sc.Timeline = old.Stop, old.Timeline
		sc.EvidenceValid, sc.EvidenceSupports, sc.EvidenceUnknown = old.EvidenceValid, old.EvidenceSupports, true
		sc.AlgoVerdict, sc.AlgoTop, sc.ReportAgreement = old.AlgoVerdict, old.AlgoTop, r.Report.Agreement
		if sc.AlgoTop == "" && r.Report.TopObject != "" {
			sc.AlgoTop = r.Report.TopObject
		}
		agree(r.Truth, &sc)
		r.Score = sc
		out.Results[i] = r
	}
	out.Summary = Summarize(out.Results)
	return out
}

// simTruth is the truth of a simulated result drawn again: from its simulation spec, or for a
// result stored before it was kept, from its name and the built-in end.
func simTruth(r Result) (Truth, bool) {
	if r.Source != SourceSim {
		return Truth{}, false
	}
	spec := r.Sim
	if spec == nil {
		m := simName.FindStringSubmatch(r.Name)
		if m == nil {
			return Truth{}, false
		}
		seed, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil {
			return Truth{}, false
		}
		spec = &SimSpec{Class: m[1], Seed: seed, End: SimEnd}
	}
	s, _, err := Simulate(spec.Class, spec.Seed, spec.End)
	if err != nil {
		return Truth{}, false
	}
	return s.Truth, true
}
