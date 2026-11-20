package agent

import (
	"fmt"

	"picus/internal/llm"
)

// coordinator sets up the tools of the run and returns the coordinator's loop without messages:
// its tools (those to be loaded on demand among them), the specialists it may ask, and its system
// prompt. The tools of the run are fixed here, against the role the run acts for. Nothing in the
// system prompt changes with the time or from turn to turn; the time goes with the newest message.
func (r *run) coordinator() *loop {
	r.tools = map[string]Tool{}
	l := &loop{label: "协调者", final: r.req.Final}
	var tools []Tool
	for _, tool := range r.req.Tools {
		if r.req.User.Can(tool.MinRole) {
			tools = append(tools, tool)
			r.tools[tool.Name] = tool
			l.tools = append(l.tools, tool.Name)
		}
	}
	var delegation string
	if offered, toolsBySpecialist := offeredSpecialists(tools); len(offered) > 0 {
		l.specialists = offered
		r.specialistTools = toolsBySpecialist
		delegation = fmt.Sprintf(promptDelegation, specialistLines(offered))
	}
	var finalPrompt string
	if r.req.Final != nil {
		finalPrompt = fmt.Sprintf(promptFinal, r.req.Final.Name)
	}
	role, resident := r.req.Role, r.req.Resident
	switch {
	case llm.FixedPrefix(r.req.Model):
		// Loading would change the tools in the middle of a run, which such a model refuses: every
		// tool is in full from the start.
		role, resident = "", nil
	case llm.StableTools(r.req.Model) && resident == nil:
		// A service that caches the prefix reads it afresh when the tools change: loading is worth it
		// only against a set fixed for the run, so without one every tool is in full.
		role = ""
	}
	loadable := r.declare(l, role, resident, r.req.Loaded)
	l.system = joinPrompt(promptRules, promptCoordinator, delegation, finalPrompt, loadable, r.req.Instructions)
	return l
}

// Prefix is what every request of the coordinator of req starts with: its system prompt and its
// tool definitions, as Run will send them on its first turn. A caller that sends a request of its
// own before the run (a conversation summary) sends the same prefix, so a service's prompt cache
// can serve both.
func (e *Engine) Prefix(req *Request) (system string, specs []llm.ToolSpec) {
	r := &run{e: e, req: *req}
	l := r.coordinator()
	return l.system, r.specs(l)
}

// EstimateTokens is the expected input of a request, estimated from its size the way a run does
// before the provider has counted any of its turns.
func EstimateTokens(system string, specs []llm.ToolSpec, messages []llm.Message) int {
	return measure(system, specs, messages, 0).total() / BytesPerToken
}
