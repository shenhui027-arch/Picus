package investeval

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/investigate"
	"picus/internal/skills"
)

// engineTools are carried out by the engine itself, so a recording never holds them and a replay
// leaves them to the engine; submit_report is the end of the run, not a call to replay. load_skill
// is not one of them: a recorded call of it is replayed, and run.go lets the built-in skills answer
// the others.
var engineTools = []string{agent.LoadToolsName, agent.SearchToolsName, "read_result", "delegate_task", investigate.SubmitName}

// MsgUnrecorded leads the error a replayed call gets when the recording has no such call.
const MsgUnrecorded = "未录制"

// windowArgs are the arguments that only say over what time or how much, not about what.
var windowArgs = []string{"start", "end", "lookback_minutes", "limit", "step"}

// nearest picks, among the recorded calls of one tool, one about exactly the same objects as args
// (every non-window argument equal, strings up to surrounding spaces). It picks the shortest recorded
// window that covers the requested one, from the hour before the investigation began (the requested
// start when later) to its end, and returns false if none does: a recording made around the fault
// answers a longer look back, never a window it does not reach. Comparisons allow one second
// of slack because recorded timestamps are in whole seconds.
func nearest(recorded []Call, args json.RawMessage, now time.Time) (Call, bool) {
	const slack = time.Second
	objects := func(raw json.RawMessage) (map[string]string, time.Time, time.Time, bool) {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil || m == nil {
			return nil, time.Time{}, time.Time{}, false
		}
		var start time.Time
		end := now
		lookback := 60.0
		out := map[string]string{}
		for k, v := range m {
			switch k {
			case "lookback_minutes":
				if json.Unmarshal(v, &lookback) != nil {
					return nil, time.Time{}, time.Time{}, false
				}
			case "start", "end":
				var value string
				if json.Unmarshal(v, &value) != nil {
					return nil, time.Time{}, time.Time{}, false
				}
				if value == "" {
					continue
				}
				at, err := time.Parse(time.RFC3339, value)
				if err != nil {
					return nil, time.Time{}, time.Time{}, false
				}
				if k == "start" {
					start = at
				} else {
					end = at
				}
			}
			if slices.Contains(windowArgs, k) {
				continue
			}
			switch v[0] {
			case '"':
				var value string
				_ = json.Unmarshal(v, &value)
				trimmed, _ := json.Marshal(strings.TrimSpace(value))
				out[k] = string(trimmed)
			case 'n':
				out[k] = "null"
			default:
				out[k] = canonical(v)
			}
		}
		if start.IsZero() {
			start = end.Add(-time.Duration(lookback * float64(time.Minute)))
		}
		return out, start, end, !end.Before(start)
	}
	want, wantStart, wantEnd, ok := objects(args)
	if !ok {
		return Call{}, false
	}
	// What a window must cover: the part of the requested one in the hour before the investigation
	// began, where this fault is; a request that lies wholly before that hour needs all of it.
	// Nothing is recorded after the investigation began: a window reaching past it ends there.
	if wantEnd.After(now) {
		wantEnd = now
	}
	if !wantStart.Before(wantEnd) {
		return Call{}, false
	}
	need := wantStart
	if around := now.Add(-time.Hour); around.After(need) && around.Before(wantEnd) {
		need = around
	}
	var best Call
	var bestWindow time.Duration
	found := false
	for _, c := range recorded {
		have, start, end, ok := objects(c.Args)
		// A recording that runs on well past the requested end would show what came after it.
		if !ok || start.After(need.Add(slack)) || end.Before(wantEnd.Add(-slack)) || end.After(wantEnd.Add(2*time.Minute)) || !maps.Equal(want, have) {
			continue
		}
		window := end.Sub(start)
		if !found || window < bestWindow {
			best, bestWindow, found = c, window, true
		}
	}
	return best, found
}

const equalityMatcher = `[[:space:]]*[a-zA-Z_][a-zA-Z0-9_]*[[:space:]]*=[[:space:]]*"(?:[^"\\]|\\.)*"[[:space:]]*`

var plainSelector = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*(?:[[:space:]]*\{(?:` + equalityMatcher + `(?:,` + equalityMatcher + `)*,?)?[[:space:]]*\})?$`)

// selectorUnion says whether query is plain selectors joined by "or", which filters no series out.
func selectorUnion(query string) bool {
	for _, part := range strings.Split(query, " or ") {
		if !plainSelector.MatchString(strings.TrimSpace(part)) {
			return false
		}
	}
	return true
}

// fromSeries answers one metric name with optional label="value" matchers from the first recorded
// result with matching series. The caller supplies recordings whose windows cover the request.
func fromSeries(recorded []Call, args json.RawMessage) (Call, bool) {
	var queryArgs struct {
		Query   string          `json:"query"`
		Instant json.RawMessage `json:"instant"`
	}
	if json.Unmarshal(args, &queryArgs) != nil {
		return Call{}, false
	}
	query := strings.TrimSpace(queryArgs.Query)
	if !plainSelector.MatchString(query) {
		return Call{}, false
	}
	matchers, err := parser.ParseMetricSelector(query)
	if err != nil {
		return Call{}, false
	}
	for _, c := range recorded {
		var recordedArgs map[string]json.RawMessage
		if c.Failed || json.Unmarshal(c.Args, &recordedArgs) != nil || string(queryArgs.Instant) != string(recordedArgs["instant"]) {
			continue
		}
		// Only a union of plain selectors holds each metric's whole result, and only one shown in full.
		var recordedQuery string
		if json.Unmarshal(recordedArgs["query"], &recordedQuery) != nil || !selectorUnion(recordedQuery) {
			continue
		}
		var result map[string]json.RawMessage
		if json.Unmarshal([]byte(c.Content), &result) != nil || string(result["series_total"]) != string(result["series_shown"]) || result["omitted_series"] != nil {
			continue
		}
		var series []json.RawMessage
		if json.Unmarshal(result["series"], &series) != nil {
			continue
		}
		matched := series[:0]
		var last json.RawMessage
		for _, raw := range series {
			var row struct {
				Labels map[string]string `json:"labels"`
				Last   json.RawMessage   `json:"last"`
			}
			if json.Unmarshal(raw, &row) != nil || slices.ContainsFunc(matchers, func(m *labels.Matcher) bool {
				value, ok := row.Labels[m.Name]
				return !ok || value != m.Value
			}) {
				continue
			}
			if len(matched) == 0 {
				last = row.Last
			}
			matched = append(matched, raw)
		}
		if len(matched) == 0 {
			continue
		}
		result["query"], _ = json.Marshal(query)
		result["series"], _ = json.Marshal(matched)
		result["series_total"], _ = json.Marshal(len(matched))
		result["series_shown"] = result["series_total"]
		content, _ := json.Marshal(result)
		c.Content = string(content)
		c.Summary = fmt.Sprintf("%d 条序列", len(matched))
		if len(last) != 0 && string(last) != "null" {
			c.Summary += "，最新值 " + string(last)
		}
		c.Conclusion = ""
		return c, true
	}
	return Call{}, false
}

// replayEnvironment answers calls from the recording, preferring canonical matches of their arguments.
// The tools are those the product has now (their descriptions and schemas are part of what is
// evaluated); a recorded tool with no definition in the evaluation keeps a bare definition. Calls
// with the same name and arguments are answered in the order they were recorded, the last answer
// again once they are used up. A call without a matching recording fails with MsgUnrecorded and is listed.
func replayEnvironment(s Scenario, now func() time.Time, verdicts agenttools.Verdicts, asked *atomic.Bool) environment {
	type key struct{ tool, args string }
	answers := map[key][]Call{}
	recorded := map[string][]Call{}
	files := map[string]bool{} // the tools whose calls filed approval requests
	prefetch := map[string]Call{}
	for _, c := range s.Calls {
		k := key{c.Tool, canonical(c.Args)}
		answers[k] = append(answers[k], c)
		recorded[c.Tool] = append(recorded[c.Tool], c)
		if c.Approval != "" {
			files[c.Tool] = true
		}
		if c.Prefetch && c.Tool != skills.LoadToolName {
			prefetch[c.Tool] = c
		}
	}
	record := &investigate.ConcurrentRecord{}
	var mu sync.Mutex
	used := map[key]int{}
	var missed, approximated []string
	answer := func(name string) func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
		return func(_ context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
			k := key{name, canonical(args)}
			mu.Lock()
			calls := answers[k]
			if c, ok := prefetch[name]; ok && len(calls) == 0 && !asked.Load() {
				delete(prefetch, name)
				calls = []Call{c}
			}
			// A skill tool is recorded once per host: a call that differs only in a number (a row limit)
			// is answered by that recording.
			if len(calls) == 0 && name == "run_skill_tool" {
				if c, ok := sameSkillTool(recorded[name], args); ok {
					approximated = append(approximated, name+" "+k.args)
					calls = []Call{c}
					k.args = "tool~" + canonical(c.Args)
				}
			}
			// The nearest recorded call answers as it was: its content says over what window, and the
			// product parses some contents, so nothing is put in front of it.
			if len(calls) == 0 {
				at := now()
				if c, ok := nearest(recorded[name], args, at); ok {
					approximated = append(approximated, name+" "+k.args)
					calls = answers[key{name, canonical(c.Args)}]
					// Its own turn through the answers: it does not use up those of the exact call.
					k.args = "~" + canonical(c.Args)
				} else if name == "query_promql" {
					var request map[string]json.RawMessage
					if json.Unmarshal(args, &request) == nil {
						var covered []Call
						for _, c := range recorded[name] {
							var candidate map[string]json.RawMessage
							if json.Unmarshal(c.Args, &candidate) != nil || candidate == nil {
								continue
							}
							// Keep the recorded objects so nearest only checks window coverage.
							for _, arg := range windowArgs {
								delete(candidate, arg)
								if value, ok := request[arg]; ok {
									candidate[arg] = value
								}
							}
							requestWindow, _ := json.Marshal(candidate)
							if _, ok := nearest([]Call{c}, requestWindow, at); ok {
								covered = append(covered, c)
							}
						}
						if c, ok := fromSeries(covered, args); ok {
							approximated = append(approximated, name+" "+k.args)
							calls = []Call{c}
							k.args = "series~" + canonical(c.Args)
						}
					}
				}
			}
			if len(calls) == 0 {
				missed = append(missed, name+" "+k.args)
				mu.Unlock()
				return agent.ToolResult{}, &agent.UserError{Message: fmt.Sprintf("%s：这次评测的录制里没有这次调用（工具 %s，参数 %s），没有结果。换用录制里有的查询，或根据已有结果下结论。", MsgUnrecorded, name, k.args)}
			}
			c := calls[min(used[k], len(calls)-1)]
			used[k]++
			mu.Unlock()
			if c.Failed {
				return agent.ToolResult{}, &agent.UserError{Message: c.Content}
			}
			if name == "concurrent_alerts" {
				record.Shown(c.Content)
			}
			return agent.ToolResult{Content: c.Content, Summary: c.Summary, Conclusion: c.Conclusion, Observation: c.Observation, Span: c.Span, Targets: c.Targets}, nil
		}
	}
	// The definitions of the tools as the product builds them; their API is never reached.
	api := http.NotFoundHandler()
	defs := agenttools.BuiltinWith(api, nil, now, verdicts)
	var tools []agent.Tool
	for _, t := range defs {
		// An opening call can be absent if the tool was unavailable or the run stopped early.
		if slices.Contains(prefetchTools, t.Name) && len(recorded[t.Name]) == 0 &&
			(t.Name != agenttools.SimilarIncidentsName || s.Library == nil) {
			continue
		}
		t.Run = answer(t.Name)
		tools = append(tools, t)
	}
	// Keep the same validation and per-investigation limits as live tools.
	tools = append(tools, agenttools.InvestigationReplay(answer)...)
	var names []string
	for name := range recorded {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if slices.Contains(engineTools, name) || slices.ContainsFunc(tools, func(t agent.Tool) bool { return t.Name == name }) {
			continue
		}
		// Resident: the recording called it without loading it first, so the replay lets it be called alike.
		tool := agent.Tool{
			Name: name, Description: "（录制中的工具，评测里没有它的产品定义）", Brief: "录制中的工具 " + name,
			Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", ReadOnly: true,
			Resident: []string{agent.RoleInvestigation}, FilesApproval: files[name], Run: answer(name),
		}
		if name == "concurrent_alerts" {
			tool.Digest = investigate.DigestConcurrent
			tool.ReadOnly = false // Keep latest-view category keys in call order, as in a live run.
		}
		tools = append(tools, tool)
	}
	return environment{
		tools:      tools,
		close:      func() {},
		concurrent: record,
		unrecorded: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(missed)
		},
		approximate: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(approximated)
		},
	}
}

// sameSkillTool finds the recorded call of the same skill tool on the same host: skill, tool, host
// (whatever its case), container, connection and every argument that is not a number are equal.
func sameSkillTool(recorded []Call, args json.RawMessage) (Call, bool) {
	type call struct {
		Skill      string         `json:"skill"`
		Tool       string         `json:"tool"`
		Host       string         `json:"host"`
		Container  string         `json:"container"`
		Connection string         `json:"connection"`
		Args       map[string]any `json:"args"`
	}
	words := func(c call) map[string]any {
		out := map[string]any{}
		for name, value := range c.Args {
			if _, number := value.(float64); !number {
				out[name] = value
			}
		}
		return out
	}
	var want call
	if json.Unmarshal(args, &want) != nil {
		return Call{}, false
	}
	for _, c := range recorded {
		var have call
		if json.Unmarshal(c.Args, &have) != nil {
			continue
		}
		if have.Skill == want.Skill && have.Tool == want.Tool && strings.EqualFold(have.Host, want.Host) &&
			have.Container == want.Container && have.Connection == want.Connection && reflect.DeepEqual(words(have), words(want)) {
			return c, true
		}
	}
	return Call{}, false
}
