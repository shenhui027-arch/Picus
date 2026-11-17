package investeval

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/incidents"
	"picus/internal/investigate"
)

// Redactor masks what must not leave the site in an exported question: passwords, keys, tokens.
// It is applied to every text an export writes.
type Redactor func(string) string

// secretWords are what a key naming a secret contains.
const secretWords = `password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|auth`

var (
	// key=value, key: value and "key": "value", where the key names a secret.
	secretPair = regexp.MustCompile(`(?i)("?[a-z0-9_.-]*(?:` + secretWords + `)[a-z0-9_.-]*"?\s*[:=]\s*)((?i:bearer|basic)\s+[^\s,;&"'}\]]+|"(?:[^"\\]|\\.)*"|'[^']*'|[^\s,;&"'}\]]+)`)
	secretKey  = regexp.MustCompile(`(?i)` + secretWords)
	bearer     = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[a-z0-9._~+/=-]{8,}`)
	userinfo   = regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`)
)

// SecretName reports whether a key (a label name, a parameter name) names a secret, so that its
// value is masked whole, whatever it looks like.
func SecretName(key string) bool { return secretKey.MatchString(key) }

// redactValue is the value of key as exported: masked whole when the key names a secret, otherwise
// through redact.
func redactValue(redact Redactor, key, value string) string {
	if SecretName(key) {
		return "***"
	}
	return redact(value)
}

// redactAny masks the strings of a decoded JSON value, a string under a key that names a secret
// whole.
func redactAny(redact Redactor, key string, v any) any {
	switch x := v.(type) {
	case string:
		return redactValue(redact, key, x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[redact(k)] = redactAny(redact, k, item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = redactAny(redact, key, item)
		}
		return out
	}
	return v
}

// DefaultRedact masks the values of key-value pairs whose key names a secret, bearer and basic
// credentials, and the password of a URL. The product's own masking replaces it where it is set up
// (investeval.Export takes any Redactor).
func DefaultRedact(s string) string {
	s = secretPair.ReplaceAllStringFunc(s, func(m string) string {
		parts := secretPair.FindStringSubmatch(m)
		value := parts[2]
		switch {
		case strings.HasPrefix(value, `"`):
			return parts[1] + `"***"`
		case strings.HasPrefix(value, `'`):
			return parts[1] + `'***'`
		}
		return parts[1] + "***"
	})
	s = bearer.ReplaceAllString(s, "$1 ***")
	return userinfo.ReplaceAllString(s, "$1***@")
}

// Export turns a finished investigation into a recorded question: the incident, every tool call it
// made with its whole result, the report it made, and the truth people gave it. Every text goes
// through redact (DefaultRedact when nil). A confirmed report makes its object the root cause; a
// rejected one makes its object a known wrong answer and keeps the reviewer's note, to be turned
// into a truth by hand (truth.objects in scenario.json) when the note names the real cause.
func Export(rec investigate.Record, redact Redactor) Scenario {
	if redact == nil {
		redact = DefaultRedact
	}
	r := rec.Report
	s := Scenario{
		Name: fmt.Sprintf("report-%d", r.ID), Source: SourceRecorded, Kind: "录制的调查：" + redact(rec.Incident.Title),
		Incident: rec.Incident, Timeline: slices.Clone(rec.Timeline), Language: r.Language,
	}
	if r.StartedAt != nil {
		s.Now = *r.StartedAt
		s.Timezone = r.StartedAt.Location().String()
		// The incident as the investigation read it (ReadRecord does it already; once more is harmless).
		s.Incident, s.Timeline = investigate.AsOf(s.Incident, s.Timeline, *r.StartedAt)
	}
	inc := &s.Incident
	inc.Title, inc.Description, inc.GroupKey = redact(inc.Title), redact(inc.Description), redact(inc.GroupKey)
	inc.Assignee, inc.AssigneeName = "", "" // who people are does not leave the site
	labels := make(map[string]string, len(inc.Labels))
	for k, v := range inc.Labels {
		labels[redact(k)] = redactValue(redact, k, v)
	}
	inc.Labels = labels
	for i := range s.Timeline {
		e := &s.Timeline[i]
		e.Text, e.Actor = redact(e.Text), ""
		// "从 <previous> 接手了事件": the name of the previous owner goes too.
		if action, note, noted := strings.Cut(e.Text, "："); e.Kind == "human" && strings.HasSuffix(action, incidents.TimelineTakenOver) {
			e.Text = incidents.TimelineTakenOver
			if noted {
				e.Text += "：" + note
			}
		}
	}

	switch r.Status {
	case investigate.StatusConfirmed:
		s.Truth = Truth{Expect: ExpectRootCause, From: "confirmed", Note: redact(r.ReviewNote)}
		if object := strings.TrimSpace(r.Object); object != "" {
			s.Truth.Objects = []string{object}
		} else {
			s.Truth.Expect = ExpectUnknown // confirmed without an object: the truth has to be written by hand
		}
	case investigate.StatusRejected:
		s.Truth = Truth{Expect: ExpectUnknown, From: "rejected", Note: redact(r.ReviewNote)}
		if object := strings.TrimSpace(r.Object); object != "" {
			s.Truth.Rejected = []string{object}
		}
	default:
		s.Truth = Truth{Expect: ExpectUnknown, From: "unreviewed"}
	}

	prefetched := 0
	for _, step := range rec.Steps {
		if step.Kind != agent.StepTool || slices.Contains(engineTools, step.Name) || step.Status == agent.StepDenied || step.Status == agent.StepRunning {
			continue
		}
		c := Call{Tool: step.Name, Args: json.RawMessage(redact(canonical(step.Arguments))), Summary: redact(step.Summary)}
		c.Approval = step.Approval
		// The calls the system made itself come first, under no delegate step, numbered prefetch_<n>.
		if step.ParentStepID == nil && prefetched < 3 && slices.Contains(prefetchTools, step.Name) && step.Seq == prefetched+1 {
			c.Prefetch = true
			prefetched++
		}
		body := stripHeader(step.Result)
		switch {
		case step.Status != agent.StepOK:
			c.Failed, c.Content = true, redact(firstNonEmpty(body, step.Error))
		case step.Concluded:
			c.Conclusion, c.Content = redact(stripDetailNote(body)), redact(step.FullResult)
		case step.FullResult != "":
			c.Content = redact(step.FullResult)
		default:
			c.Content = redact(body)
		}
		s.Calls = append(s.Calls, c)
	}

	original := r
	original.RootCause, original.Refutation, original.ReviewNote = redact(r.RootCause), redact(r.Refutation), redact(r.ReviewNote)
	original.Reason, original.ReviewedByName, original.RequestedBy = redact(r.Reason), "", ""
	if r.ReasonParams != nil {
		original.ReasonParams = redactAny(redact, "", r.ReasonParams).(map[string]any)
	}
	original.Evidence = slices.Clone(r.Evidence)
	for i := range original.Evidence {
		e := &original.Evidence[i]
		e.Finding = redact(e.Finding)
		if e.Source != nil {
			e.Source = &investigate.EvidenceSource{Title: redact(e.Source.Title), Heading: redact(e.Source.Heading), Link: redact(e.Source.Link)}
		}
	}
	original.Gaps = slices.Clone(r.Gaps)
	for i := range original.Gaps {
		original.Gaps[i] = redact(original.Gaps[i])
	}
	original.Actions = slices.Clone(r.Actions)
	for i := range original.Actions {
		original.Actions[i].Title, original.Actions[i].Command = redact(original.Actions[i].Title), redact(original.Actions[i].Command)
	}
	original.RuledOut = slices.Clone(r.RuledOut)
	for i := range original.RuledOut {
		original.RuledOut[i].Reason = redact(original.RuledOut[i].Reason)
	}
	s.Original = &original
	return s
}

// stripHeader takes off the line the engine puts before a result ("[E1] 工具 x 的结果（引用号 E1；…）：").
func stripHeader(result string) string {
	if !strings.HasPrefix(result, "[") {
		return result
	}
	if _, body, ok := strings.Cut(result, "）：\n"); ok {
		return body
	}
	return result
}

// stripDetailNote takes off the note after a conclusion that says how to fetch its detail.
func stripDetailNote(text string) string {
	if i := strings.Index(text, "\n（明细未给出；"); i >= 0 {
		return text[:i]
	}
	return text
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// prefetchTools are the tools an investigation calls itself before the model's first turn.
var prefetchTools = []string{"log_overview", "get_rca_candidates", agenttools.SimilarIncidentsName}
