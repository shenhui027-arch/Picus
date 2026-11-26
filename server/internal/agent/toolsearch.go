package agent

import "picus/internal/llm"

// Tool search (docs/设计/技能路由与工具搜索.md §2): the model finds tools it has not been given in
// full by describing what it needs. Matches are loaded the same way load_tools loads them (in full
// from the next turn, callable at once). Only tools of the run that are neither resident nor loaded
// are searched, so search changes what the model sees, never what the run may do.

// SearchToolsName is the tool the model searches other tools with.
const SearchToolsName = "search_tools"

const (
	searchDefaultLimit = 5
	searchMaxLimit     = 10
	// declareAll bounds the loadable tools listed one per line; above it the system prompt lists
	// categories with counts and points to search_tools.
	declareAll = 30
)

// toolIndex is a BM25 index over a run's loadable tools: name, Brief, Description, Category and
// Tags. Chinese text is indexed by character bigrams as well as words. Built once per run; the
// order of results is stable (score, then name).
type toolIndex struct {
	// TODO(codex)
}

func newToolIndex(tools []Tool) *toolIndex {
	_ = tools
	panic("TODO(codex)")
}

// search returns up to limit tools matching query, restricted to category when it is not "".
func (ix *toolIndex) search(query, category string, limit int) []Tool {
	_ = query
	_ = category
	_ = limit
	panic("TODO(codex)")
}

func searchToolsSpec() llm.ToolSpec {
	panic("TODO(codex)")
}
