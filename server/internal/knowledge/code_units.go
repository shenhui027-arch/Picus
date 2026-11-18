package knowledge

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Source files are cut along their syntax tree, the way cAST (arXiv 2506.15655) and LlamaIndex's
// CodeSplitter do: a declaration that fits is one chunk, a declaration that is too long is cut at
// its members or statements, and neighbouring small pieces are packed together. Each chunk's
// heading is the symbol path it sits in ("Server › Start"); the file path is the document title,
// so title › heading reads "path › type › function", like a document's "title › section".

// symbolPathSep joins the parts of a symbol path, as headings join a document's sections.
const symbolPathSep = " › "

// smallUnitRunes is the size under which two declarations may share a chunk: a run of one-line
// helpers or constants is one chunk, a function of real size keeps a chunk of its own.
const smallUnitRunes = 400

// unit is a piece of a source file the chunker keeps whole or cuts further: a declaration,
// a member, a statement, or other top-level text. Offsets are byte offsets into the file, end
// exclusive, and cover the node only (its doc comment and decorators included, not the blank
// lines around it).
type codeUnit struct {
	start, end int
	syms       []symbol // what the unit declares, usually one; nil for anything else
	// inner are the units it can be cut into when it is too long, in order and within
	// [start, end): a type's members, a function's statements, the specs of a declaration group.
	inner []codeUnit
}

// symbol is a declaration as the symbol index stores it.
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

// cutUnits turns the top-level units of a file into chunks.
//
// The units of one level, together with the text between them, tile the range they cover: the
// text before a unit (blank lines, comments not attached to it) goes with that unit, the text after
// the last one goes with the last, and a parent's own text before its first inner unit (a
// signature, "class Foo:") and after its last one (a closing brace) goes with its first and last
// inner unit. So no text is lost and the chunks' lines follow one another.
//
// Units of one level are packed greedily, in order, into chunks of at most maxChunkRunes runes and
// repoChunkLines lines. Two units share a chunk only when the result fits and they are not two
// declarations of which one is at least smallUnitRunes long. A unit that does not fit on its own is
// cut at its inner units, recursively, with its symbol path as their scope; one without inner units
// is cut by lines (see lineChunks). Every chunk after the first piece of a cut unit continues it
// (continues true, glue "\n"); the first chunk of each unit does not.
//
// A chunk's heading is the scope's symbol path, followed by the names of the symbols the chunk's
// own units declare, joined by ", " (so "Server › Start", "Server › Start, Stop", or just
// "Server › Start" for every piece of a long Start). The path is truncated to maxTitleRunes.
// Content is the source text of the chunk with blank lines at both ends trimmed; startLine and
// endLine are the lines of that trimmed text, from 1.
func cutUnits(text string, units []codeUnit) []chunk {
	lines := newLineIndex(text)
	heading := func(scope string, syms []symbol) string {
		names := make([]string, 0, len(syms))
		for _, s := range syms {
			names = append(names, symbolPath(s.parent, s.name))
		}
		return truncateRunes(symbolPath(scope, strings.Join(names, ", ")), maxTitleRunes)
	}
	fits := func(start, end int) bool {
		return utf8.RuneCountInString(text[start:end]) <= maxChunkRunes &&
			lines.line(end-1)-lines.line(start)+1 <= repoChunkLines
	}
	makeChunk := func(start, end int, title string) chunk {
		parts := strings.Split(text[start:end], "\n")
		first, last := 0, len(parts)
		for first < last && strings.TrimSpace(parts[first]) == "" {
			first++
		}
		for last > first && strings.TrimSpace(parts[last-1]) == "" {
			last--
		}
		c := chunk{heading: title, section: -1, content: strings.Join(parts[first:last], "\n")}
		if first < last {
			c.startLine = lines.line(start) + first
			c.endLine = c.startLine + last - first - 1
		}
		return c
	}
	var cut func([]codeUnit, int, int, string) []chunk
	cut = func(level []codeUnit, start, end int, scope string) []chunk {
		if len(level) == 0 {
			level = []codeUnit{{start: start, end: end}}
		}
		var chunks []chunk
		packedStart, packedEnd := start, start
		var syms []symbol
		largeDeclaration := false
		flush := func() {
			c := makeChunk(packedStart, packedEnd, heading(scope, syms))
			if c.content != "" {
				chunks = append(chunks, c)
			}
			packedStart = packedEnd
			syms = nil
			largeDeclaration = false
		}
		unitStart := start
		for i, u := range level {
			unitEnd := end
			if i+1 < len(level) {
				unitEnd = u.end
			}
			size := utf8.RuneCountInString(text[u.start:u.end])
			if !fits(unitStart, unitEnd) {
				flush()
				var pieces []chunk
				if len(u.inner) > 0 {
					pieces = cut(u.inner, unitStart, unitEnd, unitScope(scope, u))
				} else {
					pieces, _ = lineChunks(text[unitStart:unitEnd])
					title := heading(scope, u.syms)
					if len(u.syms) == 1 && u.syms[0].scope() {
						title = heading(unitScope(scope, u), nil)
					}
					for j := range pieces {
						pieces[j].heading = title
						pieces[j].startLine += lines.line(unitStart) - 1
						pieces[j].endLine += lines.line(unitStart) - 1
					}
				}
				for j := range pieces {
					pieces[j].continues = j > 0
					pieces[j].glue = ""
					if j > 0 {
						pieces[j].glue = "\n"
					}
				}
				chunks = append(chunks, pieces...)
				packedStart, packedEnd = unitEnd, unitEnd
			} else {
				if !fits(packedStart, unitEnd) ||
					(len(syms) > 0 && len(u.syms) > 0 && (largeDeclaration || size >= smallUnitRunes)) {
					flush()
				}
				packedEnd = unitEnd
				syms = append(syms, u.syms...)
				if len(u.syms) > 0 && size >= smallUnitRunes {
					largeDeclaration = true
				}
			}
			unitStart = unitEnd
		}
		flush()
		return chunks
	}
	return cut(units, 0, len(text), "")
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
