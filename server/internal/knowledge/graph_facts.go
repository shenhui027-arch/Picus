package knowledge

import (
	"context"
	"errors"
	"path"
	"strings"
	"unicode/utf8"
)

// What the code graph reads out of one file: its declarations, imports, call sites and the names
// it uses. Facts depend on the file's content and language only, never on the rest of the commit,
// so they are stored by blob (code_parses) and shared by every commit and source holding that
// blob; what they point at is worked out when a question is asked (graph_resolve.go).

// graphParserVersion changes whenever what a parser reads out of a file changes: blobs parsed by
// an older version are parsed again at the next sync.
const graphParserVersion = 1

// codeFacts is one file's facts.
type codeFacts struct {
	Package string       `json:"package,omitempty"` // Go and Java package clause
	Symbols []factSymbol `json:"symbols"`
	Imports []factImport `json:"imports"`
	Calls   []factCall   `json:"calls"`
	Names   []factName   `json:"names"`
}

// factSymbol is a declaration; Ord is its index in Symbols (source order, depth first), Parent the
// Ord of the enclosing declaration or -1.
type factSymbol struct {
	Ord       int    `json:"ord"`
	Parent    int    `json:"parent"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Container string `json:"container"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

type factImport struct {
	Spec  string   `json:"spec"`
	Alias string   `json:"alias,omitempty"`
	Names []string `json:"names,omitempty"`
	Line  int      `json:"line"`
}

// factCall is a call site; Caller is the Ord of the innermost declaration holding it, or -1.
type factCall struct {
	Line      int    `json:"line"`
	Col       int    `json:"col"`
	Caller    int    `json:"caller"`
	Name      string `json:"name"`
	Qualifier string `json:"qualifier,omitempty"`
}

// unknownQualifier marks calls through a complex receiver, a local receiver or a local function
// value. It matches no import, so the call only gets candidates.
const unknownQualifier = "?"

type factName struct {
	Name  string `json:"name"`
	Lines []int  `json:"lines"`
}

// graphLangs are the languages with a parser, by languageOf's names. Calls and imports are read
// for all of them; resolution quality differs (graph_resolve.go).
var graphLangs = map[string]bool{"go": true, "python": true, "javascript": true, "typescript": true, "java": true}

// graphFormat asks a parse worker for a file's facts (worker.go), like repoFormat asks for chunks.
const graphFormat = "graph"

// errNoParser: the file's language has no parser; it is listed without facts.
var errNoParser = errors.New("no parser for this language")

// errGraphSyntax marks syntax failures that can be reused across sources.
var errGraphSyntax = errors.New("invalid source syntax")

// readFacts parses one file into its facts. It runs in the parse worker only: Go with goFacts,
// the tree-sitter languages with syntaxLang.facts, chosen by the path's extension. A file with a
// line over repoLineMaxRunes is not parsed (errLongLines).
func readFacts(filePath, text string) (codeFacts, error) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	for line := range strings.SplitSeq(text, "\n") {
		if utf8.RuneCountInString(line) > repoLineMaxRunes {
			return codeFacts{}, errLongLines
		}
	}
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(filePath)), ".")
	if ext == "go" {
		return goFacts(text)
	}
	if lang := syntaxLangs[ext]; lang != nil {
		return lang.facts(text)
	}
	return codeFacts{}, errNoParser
}

var errLongLines = errors.New("a line is too long")

// parseFacts runs readFacts in a parse worker (one of the module's import slots, the repository
// timeout and memory limits): a crafted file cannot hold the sync or take its memory. A worker
// failure is returned as an error (the file is listed as failed); ctx ending returns ctx's error.
func (m *Module) parseFacts(ctx context.Context, filePath, text string) (codeFacts, error) {
	select {
	case m.importSlots <- struct{}{}:
		defer func() { <-m.importSlots }()
	case <-ctx.Done():
		return codeFacts{}, ctx.Err()
	}
	facts, err := m.parser.parseFacts(ctx, filePath, text)
	if ctx.Err() != nil {
		return codeFacts{}, ctx.Err()
	}
	return facts, err
}
