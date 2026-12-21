package knowledge

// Questions to a source's graph: definitions, by-name references, callers and callees, imports
// and importers, coverage. They read facts from PostgreSQL for the published snapshot; a rev
// naming another commit is answered knowledge.graph_not_built (with the commit that has a graph),
// never with another commit's graph. Lines of code (signatures, call lines) are not in the graph:
// with lines=1 they are read from the Git server (gitfetch, one ReadBlob per file asked); when it
// cannot be reached the answer still has every location, and source_error says why the lines are
// missing.
//
// Resolution is done here, per question, against the snapshot (resolveCall, resolveImport): the
// graph stores what each file says, not what it points at, so a file that did not change keeps its
// parse while what it points at may.

// Resolution tiers, best first. A call (or import) resolves when the best tier holding candidates
// holds exactly one; otherwise the answer carries up to graphCandidates candidates and reason
// "ambiguous" (several in the best tier or an ambiguous import) or "unresolved" (only speculative
// candidates or none at all). Expanding further (depth > 1) follows resolved edges only.
const (
	tierSameFile    = "same_file"
	tierSamePkg     = "same_package" // Go: same directory; Java: same package; py/js/ts: same directory
	tierImported    = "imported"     // through an import of the calling file
	tierByName      = "by_name"      // only the name matches, anywhere in the source
	graphCandidates = 5
	graphDepthMax   = 2
	graphNodesMax   = 50
	graphLimitMax   = 200
)

// graphDef is a declaration in the snapshot.
type graphDef struct {
	Path      string `json:"path"`
	Lang      string `json:"lang"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Container string `json:"container,omitempty"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Signature string `json:"signature,omitempty"` // its first line, with lines=1
	parseID   int64
	ord       int
	parent    int
	pkg       string
}

// graphCall is one call site and what it resolves to.
type graphCall struct {
	Path   string     `json:"path"`
	Line   int        `json:"line"`
	Text   string     `json:"text,omitempty"`   // the line, with lines=1
	Caller *graphDef  `json:"caller,omitempty"` // the declaration holding it (nil: file level)
	Target *graphDef  `json:"target,omitempty"` // resolved
	Tier   string     `json:"tier,omitempty"`
	Reason string     `json:"reason,omitempty"` // ambiguous, unresolved
	Others []graphDef `json:"candidates,omitempty"`
	Name   string     `json:"name"`
	Qual   string     `json:"qualifier,omitempty"`
}

// fileScope is what resolution needs about one file: its path, language, package and imports.
type fileScope struct {
	Path, Lang, Package string
	Imports             []factImport
}
