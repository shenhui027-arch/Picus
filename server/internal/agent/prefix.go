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
	role := r.req.Role
	if llm.StableTools(r.req.Model) {
		// Loading would change the tools in the middle of a run, which a model that checks its prefix
		// refuses and a service that caches it reads afresh: every tool is in full from the start.
		role = ""
	}
	loadable := r.declare(l, role, r.req.Loaded)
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
