package knowledge

import (
	"sort"
	"strings"
)

// symbolPathSep joins the parts of a symbol path.
const symbolPathSep = " › "

// codeUnit is a declaration or a piece of syntax within one. Its byte offsets cover the node
// and any attached comments and decorators. The end offset is exclusive.
type codeUnit struct {
	start, end int
	syms       []symbol // what the unit declares, usually one; nil for anything else
	// inner holds the nested units in source order.
	inner []codeUnit
}

// symbol is a declaration extracted for the graph.
type symbol struct {
	name string
	// kind is one of function, method, class, interface, struct, type, enum, const, var.
	kind string
	// parent is a symbol path the declaration belongs to although it is not nested in it, such as
	// the receiver type of a Go method; empty for nested declarations, whose path comes from where
	// they sit.
	parent string
	// container is the full symbol path of the enclosing declaration, "" at file level; filled
	// in by collectSymbols, not by the language adapters.
	container          string
	startLine, endLine int // from 1, the declaration's own lines
}

// scope reports whether the symbol's members or statements sit inside it in the symbol path:
// a type or function does, a constant does not.
func (s symbol) scope() bool {
	switch s.kind {
	case "function", "method", "class", "interface", "struct", "type", "enum":
		return true
	}
	return false
}

// symbolRef is a name a file uses, and the line it uses it on (from 1).
type symbolRef struct {
	name string
	line int
}

// collectSymbols lists every symbol the units declare, depth first in source order, with its
// container path: the path of the enclosing units' scope symbols, then the symbol's own parent.
// A unit declaring more than one symbol is not a scope for its inner units.
func collectSymbols(units []codeUnit) []symbol {
	var symbols []symbol
	var collect func([]codeUnit, string)
	collect = func(level []codeUnit, scope string) {
		for _, u := range level {
			for _, s := range u.syms {
				s.container = symbolPath(scope, s.parent)
				symbols = append(symbols, s)
			}
			collect(u.inner, unitScope(scope, u))
		}
	}
	collect(units, "")
	return symbols
}

func symbolPath(parts ...string) string {
	var path []string
	for _, part := range parts {
		if part != "" {
			path = append(path, part)
		}
	}
	return strings.Join(path, symbolPathSep)
}

func unitScope(scope string, u codeUnit) string {
	if len(u.syms) == 1 && u.syms[0].scope() {
		return symbolPath(scope, u.syms[0].parent, u.syms[0].name)
	}
	return scope
}

// lineIndex maps byte offsets of a text to lines, from 1.
type lineIndex []int // byte offset where each line starts

func newLineIndex(text string) lineIndex {
	lines := lineIndex{0}
	for i := range text {
		if text[i] == '\n' {
			lines = append(lines, i+1)
		}
	}
	return lines
}

// line returns the line, from 1, holding byte offset off.
func (l lineIndex) line(off int) int {
	return sort.Search(len(l), func(i int) bool { return l[i] > off })
}
