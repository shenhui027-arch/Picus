package agent

import (
	"context"
	"strings"
)

// Source offers tools to runs: the built-in tools, the skills, the MCP servers. It is asked once
// when a run starts, so what it returns then is what the run has until it ends.
type Source interface {
	// Tools returns the tools on offer right now and, when the source has something the
	// coordinator should know up front (the list of skills), text for its system prompt.
	Tools(ctx context.Context) (tools []Tool, instructions string, err error)
}

// Static is a Source with a fixed list of tools and nothing to say.
type Static []Tool

func (s Static) Tools(context.Context) ([]Tool, string, error) { return s, "", nil }

// Toolbox is every Source a run draws from, in order.
type Toolbox []Source

// Collect asks every source. A source that fails (an MCP server that is down) costs the run its
// tools, not the run itself: its error is returned in problems so the caller can tell people what
// is missing. When two sources offer a tool of the same name the first one wins.
func (t Toolbox) Collect(ctx context.Context) (tools []Tool, instructions string, problems []error) {
	seen := map[string]bool{}
	var notes []string
	for _, source := range t {
		offered, note, err := source.Tools(ctx)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		for _, tool := range offered {
			if !seen[tool.Name] {
				seen[tool.Name] = true
				tools = append(tools, tool)
			}
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	return tools, strings.Join(notes, "\n\n"), problems
}
