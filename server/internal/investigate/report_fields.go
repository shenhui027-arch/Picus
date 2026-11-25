package investigate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/pages"
)

func checksRefute(checks []RefutationCheck, candidate comparison, steps map[string]agent.Step) bool {
	return slices.ContainsFunc(checks, func(c RefutationCheck) bool {
		return c.Result == "refuted" && refutes(strings.Join(c.Refs, " "), candidate, steps)
	})
}

func checkPageFields(args json.RawMessage, steps []agent.Step) error {
	in, _ := decodeSubmission(args)
	if utf8.RuneCountInString(in.Headline) > 40 {
		return fmt.Errorf("headline：最多 40 字")
	}
	if len(in.RefutationChecks) > 5 {
		return fmt.Errorf("refutation_checks：最多 5 条核验")
	}
	if in.Headline == "" && len(in.RefutationChecks) == 0 {
		return nil // submissions recorded before these fields were added
	}
	byRef, _ := citable(steps)
	sources := make(map[string]pages.Source)
	add := func(ref string) (agent.Step, bool) {
		step, ok := byRef[ref]
		if !ok {
			return step, false
		}
		source, ok := origin(step, byRef)
		if ok {
			sources[ref] = pageStep(ref, source, 0)
		}
		return source, ok
	}
	refs := make([]string, 0, len(in.Evidence))
	for _, e := range in.Evidence {
		ref := strings.TrimSpace(e.Ref)
		if _, ok := add(ref); ok {
			refs = append(refs, ref)
		}
	}
	for i, c := range in.RefutationChecks {
		if strings.TrimSpace(c.Check) == "" || utf8.RuneCountInString(c.Check) > 40 {
			return fmt.Errorf("refutation_checks[%d].check：填写 1～40 字的核验说明", i)
		}
		observed := false
		for _, ref := range c.Refs {
			source, ok := add(ref)
			if !ok {
				return fmt.Errorf("refutation_checks[%d].refs：%s 不是本次运行的有效引用", i, ref)
			}
			refs = append(refs, ref)
			observed = observed || observes(source)
		}
		switch c.Result {
		case "held", "refuted":
			if !observed {
				cmp := compareWithCandidates(in, steps)
				if c.Result != "refuted" || !checksRefute([]RefutationCheck{c}, cmp, byRef) {
					return fmt.Errorf("refutation_checks[%d].refs：判定须引用有观测依据的成功调用；证据不足时填写 inconclusive", i)
				}
			}
		case "inconclusive":
		default:
			return fmt.Errorf("refutation_checks[%d].result：可选 held、refuted、inconclusive", i)
		}
		if _, _, _, err := pages.Interpolate(c.Check, c.Refs, sources); err != nil {
			return fmt.Errorf("refutation_checks[%d].check：%w", i, err)
		}
	}
	if _, _, _, err := pages.Interpolate(in.Headline, refs, sources); err != nil {
		return fmt.Errorf("headline：%w", err)
	}
	for i, e := range in.Evidence {
		if _, _, _, err := pages.Interpolate(e.Finding, []string{strings.TrimSpace(e.Ref)}, sources); err != nil {
			return fmt.Errorf("evidence[%d].finding：%w", i, err)
		}
	}
	for i, r := range in.RuledOut {
		reasonRefs := delimited(refMention, r.Reason)
		for _, ref := range reasonRefs {
			add(ref)
		}
		if _, _, _, err := pages.Interpolate(r.Reason, reasonRefs, sources); err != nil {
			return fmt.Errorf("ruled_out[%d].reason：%w", i, err)
		}
	}
	return nil
}

// pageStep uses the original call after origin resolved reuse and result pages. The agent masks both
// Result and FullResult before either is saved. A successful call alone does not mean normal.
func pageStep(ref string, step agent.Step, reportID int64) pages.Source {
	var raw json.RawMessage
	if value := step.ResultContent(); json.Valid([]byte(value)) {
		raw = json.RawMessage(value)
	}
	state := "unknown"
	switch {
	case step.Observation == agent.ObservationNoData || agenttools.NoData(step.Summary):
		state = "empty"
	case step.Observation == agent.ObservationNotFound:
		state = "empty"
	case step.Observation != "":
	case step.Concluded && !step.Truncated && strings.Contains(step.Result, "）无异常："):
		state = "normal"
	case step.Name == candidatesTool:
		if ids, _, verdict := readCandidates(string(raw)); verdict == "candidates" && len(ids) > 0 {
			state = "abnormal"
		}
	}
	return pages.Source{Ref: ref, Kind: step.Name, MinRole: "viewer", SourceType: "report",
		SourceID: reportID, Summary: step.Summary, State: state, Result: raw, Meta: pages.StepSourceMeta(step),
		Observed:  step.Observation == agent.ObservationNotFound,
		Truncated: step.Truncated && step.FullResult == ""}
}
