package investigate

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
)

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
