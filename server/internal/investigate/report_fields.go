package investigate

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/pages"
	"picus/internal/rca"
)

func checksRefute(checks []RefutationCheck, candidate comparison, steps map[string]agent.Step) bool {
	return slices.ContainsFunc(checks, func(c RefutationCheck) bool {
		return c.Result == "refuted" && refutes(strings.Join(c.Refs, " "), candidate, steps)
	})
}

func checkPageFields(args json.RawMessage, steps []agent.Step) error {
	in, _ := decodeSubmission(args)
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

type rankingMessages struct {
	Candidates map[string]json.RawMessage `json:"candidates,omitempty"`
	Excluded   []json.RawMessage          `json:"excluded,omitempty"`
}

// Evidence is keyed by the candidate ID, never by its position in a sorted view.
// Old rows and unknown versions have no presentation and retain the original text.
func candidateMessages(step agent.Step) *rankingMessages {
	if !isCandidatesCall(step) || len(step.Presentation) == 0 {
		return nil
	}
	var display struct {
		Kind       string
		Version    int
		Candidates []json.RawMessage
		Excluded   []json.RawMessage
	}
	if json.Unmarshal(step.Presentation, &display) != nil || display.Kind != "rca_evidence" || display.Version != 1 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(display.Candidates))
	for _, raw := range display.Candidates {
		var entry struct{ ID string }
		if json.Unmarshal(raw, &entry) != nil || entry.ID == "" || out[entry.ID] != nil {
			return nil
		}
		out[entry.ID] = raw
	}
	return &rankingMessages{out, display.Excluded}
}

// pageStep uses the original call after origin resolved reuse and result pages. The agent masks both
// Result and FullResult before either is saved. A successful call alone does not mean normal.
func pageStep(ref string, step agent.Step, reportID int64) pages.Source {
	var raw json.RawMessage
	if value := step.ResultContent(); json.Valid([]byte(value)) {
		raw = json.RawMessage(value)
	}
	var candidates map[string]json.RawMessage
	if messages := candidateMessages(step); messages != nil {
		candidates = messages.Candidates
	}
	return pages.Source{Ref: ref, Kind: step.Name, MinRole: "viewer", SourceType: "report",
		SourceID: reportID, Summary: step.Summary, State: pageStepState(step, raw), Result: raw, Meta: pages.StepSourceMeta(step),
		CandidateMessages: candidates,
		Observed:          step.Observation == agent.ObservationNotFound,
		Truncated:         step.Truncated && step.FullResult == ""}
}

func pageStepState(step agent.Step, raw json.RawMessage) string {
	if step.Status == agent.StepError || step.Status == agent.StepDenied || step.Error != "" {
		return "error"
	}
	switch step.Observation {
	case agent.ObservationNoData, agent.ObservationNotFound:
		return "empty"
	case "", agent.ObservationPartialScan:
	default:
		return "unknown"
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return "unknown"
	}
	state := evidenceResultState(result)
	if step.Observation == agent.ObservationPartialScan && (state == "normal" || state == "empty") {
		return "unknown"
	}
	return state
}

func unverifiedEvidenceScope(result map[string]any) bool {
	conflicts, _ := result["ambiguous_scope"].([]any)
	return result["scope_unverified"] == true || len(conflicts) != 0 || result["verdict"] == "ambiguous_scope"
}

// evidenceResultState looks at verdicts and observations in the payload, independently of
// the tool that returned it. Counts of ordinary rows describe presence, not health.
func evidenceResultState(result map[string]any) string {
	if message, _ := result["error"].(string); strings.TrimSpace(message) != "" || result["success"] == false {
		return "error"
	}
	if unverifiedEvidenceScope(result) {
		return "unknown"
	}
	var normal, empty, unknown bool
	for _, key := range []string{"verdict", "health", "liveness", "state", "status"} {
		code, _ := result[key].(string)
		switch strings.ToLower(strings.TrimSpace(code)) {
		case "error", "failed", "denied":
			return "error"
		case "abnormal", "anomalous", "degraded", "unhealthy", "down", "offline", "firing", "warn", "warning", "critical":
			return "abnormal"
		case "candidates":
			if rows, ok := result["candidates"].([]any); ok && len(rows) > 0 {
				return "abnormal"
			}
		case "normal", "no_anomaly", "healthy", "online", "alive":
			normal = true
		case "empty", "no_data", "not_found":
			empty = true
		case "unknown", "ambiguous_scope", "insufficient", "insufficient_baseline", "insufficient_evidence", "missing", "partial", "partial_scan":
			unknown = true
		}
	}
	if rows, _ := result["anomalies"].([]any); len(rows) > 0 {
		return "abnormal"
	}
	if level, ok := result["level"].(string); ok {
		if n, counted := result["count"].(float64); (!counted || n > 0) && evidenceCountState(level) == "abnormal" {
			return "abnormal"
		}
	}
	if sampling, ok := result["sampling"].(map[string]any); ok {
		failed, _ := sampling["failed"].(float64)
		slow, _ := sampling["slow"].(float64)
		if failed > 0 || slow > 0 {
			return "abnormal"
		}
		// Older archives have only "normal", which counts baseline requests
		// (including failures). It says nothing about the fault window.
		known, _ := sampling["fault_known"].(float64)
		unclassified, _ := sampling["fault_unknown"].(float64)
		_, threshold := sampling["slow_threshold_ms"].(float64)
		if !rca.FaultCoverageComplete(int(known), int(unclassified), threshold, incompleteEvidence(result), false) {
			return "unknown"
		}
		normal = true
	}
	for _, key := range []string{"abnormal", "has_anomaly", "has_error"} {
		if found, ok := result[key].(bool); ok {
			if found {
				return "abnormal"
			}
			normal = true
		}
	}
	observed, noRows := false, false
	for _, key := range []string{"total", "returned", "span_count", "series_total"} {
		if n, ok := result[key].(float64); ok {
			observed = observed || n > 0
			noRows = noRows || n == 0
		}
	}
	for _, key := range []string{"items", "services", "resources", "edges", "metrics", "traces", "series", "lines", "levels"} {
		rows, ok := result[key].([]any)
		if !ok {
			continue
		}
		observed = observed || len(rows) > 0
		if key != "edges" && key != "metrics" {
			noRows = noRows || len(rows) == 0
		}
		allNormal := len(rows) > 0
		for _, row := range rows {
			sample, _ := row.(map[string]any)
			state := evidenceResultState(sample)
			if state == "abnormal" || state == "error" {
				return "abnormal"
			}
			allNormal = allNormal && state == "normal"
		}
		normal = normal || allNormal
	}
	for _, key := range []string{"abnormal_count", "anomaly_count", "error_count", "error_spans", "traces_with_error"} {
		if n, ok := result[key].(float64); ok {
			if n > 0 {
				return "abnormal"
			}
			normal = normal || n == 0 && observed
		}
	}
	// Only status counts classify health. Log levels can show an anomaly in the rows seen.
	for _, key := range []string{"status_counts", "level_counts"} {
		counts, _ := result[key].(map[string]any)
		for code, value := range counts {
			if n, ok := value.(float64); !ok || n <= 0 {
				continue
			}
			switch evidenceCountState(code) {
			case "abnormal":
				return "abnormal"
			case "normal":
				normal = normal || key == "status_counts"
			default:
				unknown = unknown || key == "status_counts"
			}
		}
	}
	coverage, _ := result["coverage"].(map[string]any)
	coverageState, _ := coverage["state"].(string)
	if unknown || coverageState != "" && coverageState != "observed" || incompleteEvidence(result) ||
		result["partial"] == true || result["has_more"] == true || result["search_limit_reached"] == true {
		return "unknown"
	}
	if rows, _ := result["normal"].([]any); len(rows) > 0 {
		normal = true
	}
	if empty || result["has_data"] == false || result["configured"] == false || !normal && !observed && noRows {
		return "empty"
	}
	if normal {
		return "normal"
	}
	return "unknown"
}

func incompleteEvidence(result map[string]any) bool {
	// Compaction promotes budget.incomplete to the top level.
	budget, _ := result["budget"].(map[string]any)
	limited, _ := budget["incomplete"].([]any)
	incomplete, _ := result["incomplete"].([]any)
	missing, _ := result["missing"].([]any)
	return len(limited) > 0 || len(incomplete) > 0 || len(missing) > 0
}

func evidenceCountState(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "abnormal", "anomalous", "down", "degraded", "warn", "warning", "error", "fatal", "critical", "panic":
		return "abnormal"
	case "ok", "normal":
		return "normal"
	default:
		return "unknown"
	}
}

// maxHeadline is how long a headline may be; a longer one is shortened, never sent back: a run
// out of budget must not lose its conclusion over the length of its title.
const maxHeadline = 40

// shortHeadline cuts a headline over maxHeadline runes at the last clause break that fits, else at
// the limit with an ellipsis, never inside a {{...}} reference.
func shortHeadline(h string) string {
	runes := []rune(h)
	if len(runes) <= maxHeadline {
		return h
	}
	inRef := func(i int) bool { // whether a cut before runes[i] falls inside {{...}}
		before := string(runes[:i])
		if strings.HasSuffix(before, "{") {
			return true
		}
		open := strings.LastIndex(before, "{{")
		return open >= 0 && !strings.Contains(before[open:], "}}")
	}
	for i := maxHeadline; i > maxHeadline/2; i-- {
		if strings.ContainsRune("，,；;：:、。（(", runes[i-1]) && !inRef(i) {
			return strings.TrimRight(string(runes[:i-1]), " ")
		}
	}
	cut := maxHeadline - 1
	for cut > 0 && inRef(cut) {
		cut--
	}
	return strings.TrimRight(string(runes[:cut]), " ") + "…"
}
