package investeval

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/incidents"
	"picus/internal/investigate"
	redaction "picus/internal/redact"
	"picus/internal/skills"
)

// Redactor masks what must not leave the site in an exported question: passwords, keys, tokens.
// It is applied to every text an export writes; Export uses the product's redaction by default.
type Redactor func(string) string

// secretWords are what a key naming a secret contains.
const secretWords = `password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|auth`

var (
	secretKey = regexp.MustCompile(`(?i)` + secretWords)
	reviewer  = regexp.MustCompile(`(确认人|否定人)\s*[^\s，。；、"\n]+`)
)

// SecretName reports whether a key (a label name, a parameter name) names a secret, so that its
// value is masked whole, whatever it looks like.
func SecretName(key string) bool { return secretKey.MatchString(key) }

// redactValue is the value of key as exported: masked whole when the key names a secret, otherwise
// through redact.
func redactValue(redact Redactor, key, value string) string {
	if SecretName(key) {
		return redaction.Placeholder
	}
	return redact(value)
}

// redactAny masks the strings of a JSON value, a string under a key that names a secret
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
	case []string:
		out := slices.Clone(x)
		for i, item := range out {
			out[i] = redactValue(redact, key, item)
		}
		return out
	}
	return v
}

// productRedact uses the process redactor, configured at command-line startup, or the built-in
// rules when none was set.
func productRedact(s string) string {
	out, _ := redaction.String(s)
	return out
}

// Export turns a finished investigation into a recorded question: the incident, every tool call it
// made with its whole result, the report it made, and the truth people gave it. Every text goes
// through redact (the product's redaction when nil). A confirmed report makes its object the root cause; a
// rejected one makes its object a known wrong answer and keeps the reviewer's note, to be turned
// into a truth by hand (truth.objects in scenario.json) when the note names the real cause.
func Export(rec investigate.Record, redact Redactor) Scenario {
	if redact == nil {
		redact = productRedact
	}
	r := rec.Report
	s := Scenario{
		Name: fmt.Sprintf("report-%d", r.ID), Source: SourceRecorded, Kind: "录制的调查：" + redact(rec.Incident.Title),
		Incident: rec.Incident, Timeline: slices.Clone(rec.Timeline), Alerts: slices.Clone(rec.Alerts), Language: r.Language,
	}
	s.SiteNotes = redact(rec.SiteNotes)
	s.Incomplete = append(s.Incomplete, "环境说明取自导出时，不一定是调查当时的")
	if r.StartedAt != nil {
		s.Now = *r.StartedAt
		s.Timezone = r.StartedAt.Location().String()
		// The incident as the investigation read it (ReadRecord does it already; once more is harmless).
		s.Incident, s.Timeline = investigate.AsOf(s.Incident, s.Timeline, *r.StartedAt)
		s.Alerts = investigate.AlertsAsOf(s.Alerts, *r.StartedAt)
	}
	inc := &s.Incident
	inc.Title, inc.Description, inc.GroupKey = redact(inc.Title), redact(inc.Description), redact(inc.GroupKey)
	inc.Assignee, inc.AssigneeName = "", "" // who people are does not leave the site
	labels := make(map[string]string, len(inc.Labels))
	for k, v := range inc.Labels {
		labels[redact(k)] = redactValue(redact, k, v)
	}
	inc.Labels = labels
	inc.Object, inc.Service, inc.Rule = redact(inc.Object), redact(inc.Service), redact(inc.Rule)
	params := make(map[string]string, len(inc.TitleParams))
	for key, value := range inc.TitleParams {
		params[redact(key)] = redactValue(redact, key, value)
	}
	inc.TitleParams = params
	for _, member := range rec.Group {
		clean := incidents.Incident{ID: member.ID, Object: redact(member.Object), ObjectKind: member.ObjectKind,
			Service: redact(member.Service), Rule: redact(member.Rule), StartedAt: member.StartedAt, Labels: map[string]string{}}
		for key, value := range member.Labels {
			clean.Labels[redact(key)] = redactValue(redact, key, value)
		}
		s.Group = append(s.Group, clean)
	}
	if rec.Topology != nil {
		s.Topology = &incidents.HistoryTopology{Edges: slices.Clone(rec.Topology.Edges)}
		for _, node := range rec.Topology.Nodes {
			node.Name = redact(node.Name)
			node.Aliases = slices.Clone(node.Aliases)
			for i, alias := range node.Aliases {
				node.Aliases[i] = redact(alias)
			}
			s.Topology.Nodes = append(s.Topology.Nodes, node)
		}
		s.Incomplete = append(s.Incomplete, "拓扑和故障组取自导出时，未记录当时的拓扑版本")
	}
	for i := range s.Timeline {
		e := &s.Timeline[i]
		e.Text, e.Actor = redact(e.Text), ""
		if len(e.Params) > 0 {
			params := make(map[string]any, len(e.Params))
			for name, value := range e.Params {
				if text, ok := value.(string); ok {
					value = redact(text)
				}
				params[name] = value
			}
			if e.Kind == "human" && e.Code == incidents.TimelineTakenOver {
				delete(params, "previous")
			}
			e.Params = params
		}
	}

	for i := range s.Alerts {
		a := &s.Alerts[i]
		a.Name, a.Summary = redact(a.Name), redact(a.Summary)
		a.Description, a.RunbookURL = redact(a.Description), redact(a.RunbookURL)
		a.Fingerprint = ""
	}

	switch r.Status {
	case investigate.StatusConfirmed:
		if strings.TrimSpace(r.NoFault) != "" {
			s.Truth = Truth{Expect: ExpectNone, From: "confirmed", Note: redact(r.ReviewNote)}
		} else {
			s.Truth = Truth{Expect: ExpectRootCause, From: "confirmed", Note: redact(r.ReviewNote)}
			if object := strings.TrimSpace(redact(r.Object)); object != "" {
				s.Truth.Objects = []string{object}
			} else {
				s.Truth.Expect = ExpectUnknown // confirmed without an object: the truth has to be written by hand
			}
		}
	case investigate.StatusRejected:
		s.Truth = Truth{Expect: ExpectUnknown, From: "rejected", Note: redact(r.ReviewNote)}
		if object := strings.TrimSpace(redact(r.Object)); object != "" {
			s.Truth.Rejected = []string{object}
		}
	default:
		s.Truth = Truth{Expect: ExpectUnknown, From: "unreviewed"}
	}

	steering := 0
	beforeModel := true
	for _, step := range rec.Steps {
		if step.Kind == agent.StepModel {
			beforeModel = false
		}
		if step.Kind == agent.StepSteer && step.Name != agent.SteerSystemName && step.Summary != agent.SkillRouteStepSummary {
			steering++
		}
		if step.Kind != agent.StepTool || slices.Contains(engineTools, step.Name) || step.Status == agent.StepDenied || step.Status == agent.StepRunning {
			continue
		}
		c := Call{Tool: step.Name, Args: json.RawMessage(canonical(json.RawMessage(scrub(redact, canonical(step.Arguments))))), Summary: scrub(redact, step.Summary)}
		c.Approval = step.Approval
		c.Observation = step.Observation
		c.Span = step.Span
		for _, target := range step.Targets {
			labels := make(map[string]string, len(target.Labels))
			for k, v := range target.Labels {
				labels[k] = redactValue(redact, k, v)
			}
			c.Targets = append(c.Targets, agent.Target{Labels: labels})
		}
		// The calls the system made itself come first, before any model step.
		if beforeModel && step.ParentStepID == nil && (step.Name == investigate.TransportCheckName || step.Name == investigate.ConsumerCheckName || slices.Contains(prefetchTools, step.Name)) {
			c.Prefetch = true
		}
		body := stripHeader(step.Result)
		switch {
		case step.Status != agent.StepOK:
			c.Failed, c.Content = true, scrub(redact, firstNonEmpty(body, step.Error))
		case step.Concluded:
			c.Conclusion, c.Content = scrub(redact, stripDetailNote(body)), scrub(redact, step.FullResult)
		case step.FullResult != "":
			c.Content = scrub(redact, step.FullResult)
		default:
			c.Content = scrub(redact, body)
		}
		s.Calls = append(s.Calls, c)
	}
	if steering = max(steering, len(r.SteerNotes)); steering > 0 {
		s.Incomplete = append(s.Incomplete, fmt.Sprintf("调查中收到 %d 条人工补充，回放不包含", steering))
	}

	// Keep the report and its measurements, not signed clues, actors, live approvals or
	// continuation cursors. New fields on the console's Report must opt in to export.
	original := investigate.Report{
		ID: r.ID, IncidentID: r.IncidentID, Trigger: r.Trigger, Status: r.Status,
		ReasonCode: r.ReasonCode, Reason: redact(r.Reason), Language: r.Language,
		ModelName: redact(r.ModelName), PromptHash: r.PromptHash, RunID: r.RunID, Mode: r.Mode,
		ManualRootCause: r.ManualRootCause, RootCause: redact(r.RootCause), NoFault: redact(r.NoFault),
		Candidate: redact(r.Candidate), Agreement: r.Agreement, TopObject: redact(r.TopObject), Object: redact(r.Object),
		Headline: redact(r.Headline), Refutation: redact(r.Refutation), ReviewNote: redact(r.ReviewNote),
		WindowStart: r.WindowStart, WindowEnd: r.WindowEnd, CreatedAt: r.CreatedAt, StartedAt: r.StartedAt,
		FinishedAt: r.FinishedAt, ReviewedAt: r.ReviewedAt, TruncatedFields: r.TruncatedFields,
		ToolCalls: r.ToolCalls, DurationMS: r.DurationMS, ModelRetries: r.ModelRetries,
		InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CacheReadTokens: r.CacheReadTokens,
	}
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
	original.SystemGaps = slices.DeleteFunc(slices.Clone(r.SystemGaps), func(g investigate.Gap) bool {
		return g.Code == "late_clues"
	})
	for i, gap := range original.SystemGaps {
		if gap.Params != nil {
			original.SystemGaps[i].Params = redactAny(redact, "", gap.Params).(map[string]any)
		}
	}
	original.Actions = slices.Clone(r.Actions)
	for i := range original.Actions {
		original.Actions[i].Title, original.Actions[i].Command = redact(original.Actions[i].Title), redact(original.Actions[i].Command)
	}
	original.RuledOut = slices.Clone(r.RuledOut)
	for i := range original.RuledOut {
		original.RuledOut[i].Candidate = redact(original.RuledOut[i].Candidate)
		original.RuledOut[i].Reason = redact(original.RuledOut[i].Reason)
	}
	original.RefutationChecks = slices.Clone(r.RefutationChecks)
	for i := range original.RefutationChecks {
		c := &original.RefutationChecks[i]
		c.Check, c.Result = redact(c.Check), redact(c.Result)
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
var prefetchTools = []string{"log_overview", "get_rca_candidates", agenttools.SimilarIncidentsName, "concurrent_alerts", skills.LoadToolName}

// personFields name people in a recorded result (assignees, reviewers, the actors of a timeline):
// their string values are emptied on export.
var personFields = []string{"assignee", "assignee_name", "actor", "reviewed_by", "reviewed_by_name", "requested_by",
	"created_by", "created_by_name", "handled_by", "owner", "username", "display_name", "who"}

// scrub is what an export keeps of a recorded text (a tool's arguments, result, conclusion or
// summary). JSON is copied in its original key order, with secrets masked, personFields' strings
// emptied and names removed from handover and review texts. Unchanged JSON is kept as it came;
// any other text goes through redact whole.
func scrub(redact Redactor, text string) string {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var b strings.Builder
	changed := false
	if !scrubValue(dec, &b, redact, "", &changed) {
		return redact(text)
	}
	if _, err := dec.Token(); err != io.EOF {
		return redact(text)
	}
	if !changed {
		return text
	}
	return b.String()
}

// scrubValue copies the next JSON value in key order; false means it was not valid JSON.
func scrubValue(dec *json.Decoder, b *strings.Builder, redact Redactor, key string, changed *bool) bool {
	token, err := dec.Token()
	if err != nil {
		return false
	}
	switch value := token.(type) {
	case json.Delim:
		if value != '{' && value != '[' {
			return false
		}
		b.WriteRune(rune(value))
		for i := 0; dec.More(); i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			field := key
			if value == '{' {
				name, err := dec.Token()
				if err != nil {
					return false
				}
				field = name.(string)
				redacted := redact(field)
				if redacted != field {
					*changed = true
				}
				writeScrubString(b, redacted)
				b.WriteByte(':')
				// A recorded tool can itself return a report, including signed late clues.
				if field == "steer_notes" || field == "clues" {
					var raw json.RawMessage
					if err := dec.Decode(&raw); err != nil {
						return false
					}
					b.WriteString("[]")
					*changed = true
					continue
				}
				if SecretName(field) {
					var raw json.RawMessage
					if err := dec.Decode(&raw); err != nil {
						return false
					}
					masked, _ := json.Marshal(redaction.Placeholder)
					b.Write(masked)
					*changed = *changed || string(raw) != string(masked)
					continue
				}
				if slices.Contains(personFields, field) {
					var raw json.RawMessage
					if err := dec.Decode(&raw); err != nil {
						return false
					}
					if raw[0] == '"' {
						b.WriteString(`""`)
						*changed = *changed || string(raw) != `""`
					} else {
						cleaned := scrub(redact, string(raw))
						if cleaned != string(raw) {
							*changed = true
						}
						b.WriteString(cleaned)
					}
					continue
				}
			}
			if !scrubValue(dec, b, redact, field, changed) {
				return false
			}
		}
		closing := json.Delim(']')
		if value == '{' {
			closing = '}'
		}
		if _, err := dec.Token(); err != nil {
			return false
		}
		b.WriteRune(rune(closing))
	case string:
		cleaned := withoutReviewer(withoutHandoverName(redactValue(redact, key, value)))
		if cleaned != value {
			*changed = true
		}
		writeScrubString(b, cleaned)
	case json.Number:
		b.WriteString(value.String())
	case bool:
		if value {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case nil:
		b.WriteString("null")
	}
	return true
}

// writeScrubString writes a JSON string without HTML escaping or a trailing newline.
func writeScrubString(b *strings.Builder, text string) {
	var quoted strings.Builder
	enc := json.NewEncoder(&quoted)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(text)
	b.WriteString(strings.TrimSuffix(quoted.String(), "\n"))
}

// withoutHandoverName removes the previous owner's name from a handover line a tool showed the
// model (incidents.TimelineEntry.Line: "从 <previous> 接手了事件[：<note>]").
func withoutHandoverName(text string) string {
	const takenOver = "接手了事件"
	if action, note, noted := strings.Cut(text, "："); strings.HasPrefix(action, "从 ") && strings.HasSuffix(action, " "+takenOver) {
		text = takenOver
		if noted {
			text += "：" + note
		}
	}
	return text
}

func withoutReviewer(text string) string {
	return reviewer.ReplaceAllString(text, "$1 已隐去")
}
