package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"picus/internal/llm"
)

// DefinitionHash fingerprints the templates and the definitions the run can load, independent
// of the model, the selected resident tools and the data seen during the investigation.
func DefinitionHash(req Request, instructions string) string {
	type definition struct {
		Description, Brief, Category string
		Tags                         []string
		Schema                       any
	}
	tools := map[string]definition{}
	add := func(name, description, brief, category string, tags []string, schema json.RawMessage) {
		var value any
		dec := json.NewDecoder(strings.NewReader(string(schema)))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			value = string(schema)
		}
		tools[name] = definition{description, brief, category, tags, value}
	}
	var allowed []Tool
	for _, tool := range req.Tools {
		if req.User.Can(tool.MinRole) {
			allowed = append(allowed, tool)
			add(tool.Name, tool.Description, tool.brief(), tool.Category, tool.Tags, tool.Schema)
		}
	}
	if len(allowed) > 0 {
		for _, spec := range []llm.ToolSpec{readResultSpec(), loadToolsSpec(), searchToolsSpec()} {
			add(spec.Name, spec.Description, "", "", nil, spec.Schema)
		}
	}
	offered, _ := offeredSpecialists(allowed)
	if len(offered) > 0 {
		description, schema := delegateSpec(offered)
		add(delegateToolName, description, "", "", nil, schema)
	}
	if req.Final != nil {
		add(req.Final.Name, req.Final.Description, "", "", nil, req.Final.Schema)
	}
	content, _ := json.Marshal(struct {
		Templates   []string
		Specialists []specialist
		Tools       map[string]definition
	}{[]string{promptRules, promptCoordinator, promptDelegation, promptFinal, promptSpecialistTail,
		promptLoadable, promptLoadableCategories, promptNowTemplate, prefetchIntro, msgClosing, msgClosingRefused, instructions}, offered, tools})
	return fmt.Sprintf("%x", sha256.Sum256(content))
}

// RoleResidentTools returns the names of tools resident for role, in registration order,
// or nil when role is empty or no tool declares it.
func RoleResidentTools(tools []Tool, role string) []string {
	if role == "" {
		return nil
	}
	var names []string
	for _, tool := range tools {
		if tool.ResidentFor(role) {
			names = append(names, tool.Name)
		}
	}
	return names
}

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
	if !r.req.NoDelegation {
		if offered, toolsBySpecialist := offeredSpecialists(tools); len(offered) > 0 {
			l.specialists = offered
			r.specialistTools = toolsBySpecialist
			delegation = fmt.Sprintf(promptDelegation, specialistLines(offered))
		}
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
		// A service that caches the prefix reads it afresh when the tools change: when the role has
		// declared resident tools, pin that compact set for the run; otherwise keep every tool in full.
		if roleResident := RoleResidentTools(tools, role); len(roleResident) > 0 {
			resident = roleResident
		} else {
			role = ""
		}
	}
	loadable := r.declare(l, role, resident, r.req.Loaded)
	if len(l.declared) > 0 {
		var fixed, loaded, waiting []string
		for _, name := range l.tools {
			switch {
			case !l.declared[name]:
				fixed = append(fixed, name)
			case l.loaded[name]:
				loaded = append(loaded, name)
			default:
				waiting = append(waiting, name)
			}
		}
		l.tools = slices.Concat(fixed, loaded, waiting)
	}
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
