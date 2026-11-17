package investeval

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/investigate"
)

// engineTools are carried out by the engine itself, so a recording never holds them and a replay
// leaves them to the engine; submit_report is the end of the run, not a call to replay. load_skill
// is not one of them: it is the skills module's tool, recorded and replayed like any other (with
// the bare definition of a recorded tool, as the evaluation has no skills module).
var engineTools = []string{agent.LoadToolsName, "read_result", "delegate_task", investigate.SubmitName}

// MsgUnrecorded leads the error a replayed call gets when the recording has no such call.
const MsgUnrecorded = "未录制"

// replayEnvironment answers every call from the recording, by tool name and canonical arguments.
// The tools are those the product has now (their descriptions and schemas are part of what is
// evaluated); a tool of the recording the evaluation has no definition of (one the product dropped,
// or one of a module the evaluation does not run, as load_skill) keeps a bare definition. Calls with
// the same name and arguments are answered in the order they were recorded, the last answer again
// once they are used up. A call the recording does not hold fails with MsgUnrecorded and is listed.
func replayEnvironment(s Scenario, now func() time.Time, verdicts agenttools.Verdicts, asked *atomic.Bool) environment {
	type key struct{ tool, args string }
	answers := map[key][]Call{}
	recorded := map[string]bool{}
	files := map[string]bool{} // the tools whose calls filed approval requests
	prefetch := map[string]Call{}
	for _, c := range s.Calls {
		k := key{c.Tool, canonical(c.Args)}
		answers[k] = append(answers[k], c)
		recorded[c.Tool] = true
		if c.Approval != "" {
			files[c.Tool] = true
		}
		if c.Prefetch {
			prefetch[c.Tool] = c
		}
	}
	var mu sync.Mutex
	used := map[key]int{}
	var missed []string
	answer := func(name string) func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
		return func(_ context.Context, _ auth.User, args json.RawMessage) (agent.ToolResult, error) {
			k := key{name, canonical(args)}
			mu.Lock()
			calls := answers[k]
			if c, ok := prefetch[name]; ok && len(calls) == 0 && !asked.Load() {
				delete(prefetch, name)
				calls = []Call{c}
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
			return agent.ToolResult{Content: c.Content, Summary: c.Summary, Conclusion: c.Conclusion}, nil
		}
	}
	// The definitions of the tools as the product builds them; their API is never reached.
	defs := agenttools.BuiltinWith(http.NotFoundHandler(), nil, now, verdicts)
	var tools []agent.Tool
	for _, t := range defs {
		// A tool the investigation calls itself first that the recording never called was not there
		// when it was recorded (a prefetch added since): leaving it out keeps the replay as it ran,
		// instead of opening with a call that can only fail.
		if slices.Contains(prefetchTools, t.Name) && !recorded[t.Name] {
			continue
		}
		t.Run = answer(t.Name)
		tools = append(tools, t)
	}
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
		tools = append(tools, agent.Tool{
			Name: name, Description: "（录制中的工具，评测里没有它的产品定义）", Brief: "录制中的工具 " + name,
			Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", ReadOnly: true,
			Resident: []string{agent.RoleInvestigation}, FilesApproval: files[name], Run: answer(name),
		})
	}
	return environment{
		tools: tools,
		close: func() {},
		unrecorded: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(missed)
		},
	}
}
