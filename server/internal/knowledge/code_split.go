package knowledge

import (
	"context"
	"path"
	"strings"
	"unicode/utf8"
)

// How a repository file was cut, as knowledge_documents.repo_chunker records it.
const (
	chunkedBySyntax       = "syntax"        // at declarations, by the file's syntax tree
	chunkedByMarkdown     = "markdown"      // at headings, by the document chunker
	chunkedByLines        = "lines"         // by lines: no parser for the file type
	chunkedBySyntaxFailed = "syntax_failed" // by lines: the parser failed or ran into its limits
)

// symbolRef is a name a file uses, and the line it uses it on (from 1).
type symbolRef struct {
	name string
	line int
}

// repoSplit is what one repository file yields.
type repoSplit struct {
	chunks    []chunk
	chunkedBy string
	symbols   []symbol    // declarations, for chunkedBySyntax only
	refs      []symbolRef // names used, for chunkedBySyntax only; one per name and line
	// longLine is set when a line is too long for a code or text file (minified or generated):
	// the file is skipped.
	longLine bool
}

// codeParser parses one language: the file's top-level units and the names it uses.
type codeParser func(text string) ([]codeUnit, []symbolRef, error)

// codeParsers maps a lower-case file extension to its parser.
var codeParsers = map[string]codeParser{
	"go": goUnits,
}

// splitRepoFile cuts a repository file for the sync. A file in a language with a syntax parser, and
// Markdown, is cut by splitText in a parse worker (worker.go): a crafted or pathological file can
// hold a parser for minutes or take its memory, and the worker's wall clock and memory limits end
// that (a loop in process could not be stopped, whatever the sync's own time limit); when the
// worker fails for any reason the file is cut by lines here (chunkedBySyntaxFailed, longLine as
// lineChunks says). Other files are cut by splitText in process. A worker runs in one of the
// module's import slots, shared with uploads. The error is ctx's when the sync ends meanwhile.
func (m *Module) splitRepoFile(ctx context.Context, filePath, text string) (repoSplit, error) {
	if !hasSyntaxParser(filePath) && !isMarkdownPath(filePath) {
		return splitText(filePath, text), nil
	}
	select {
	case m.importSlots <- struct{}{}:
		defer func() { <-m.importSlots }()
	case <-ctx.Done():
		return repoSplit{}, ctx.Err()
	}
	split, err := m.parser.parseRepo(ctx, filePath, text)
	if ctx.Err() != nil {
		return repoSplit{}, ctx.Err()
	}
	if err != nil {
		chunks, longLine := lineChunks(text)
		return repoSplit{chunks: chunks, chunkedBy: chunkedBySyntaxFailed, longLine: longLine}, nil
	}
	return split, nil
}

// hasSyntaxParser reports whether filePath is in a language splitText parses.
func hasSyntaxParser(filePath string) bool {
	_, ok := codeParsers[strings.TrimPrefix(strings.ToLower(path.Ext(filePath)), ".")]
	return ok
}

func isMarkdownPath(filePath string) bool {
	ext := strings.ToLower(path.Ext(filePath))
	return ext == ".md" || ext == ".markdown"
}

// splitText cuts a repository file: Markdown at its headings with the document chunker, a file in
// a language with a parser at its declarations, anything else, or a file the parser fails on, by
// lines. Markdown with nothing to search (a template of HTML comments, say) is cut by lines too,
// so a file with text is never dropped.
//
// Markdown keeps long lines (a paragraph is often one line); other files with a line longer than
// repoLineMaxRunes are skipped (longLine). Markdown chunks carry their own block ranges.
func splitText(filePath, text string) repoSplit {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(filePath)), ".")
	if ext == "md" || ext == "markdown" {
		if checkNesting(text) != nil {
			chunks, longLine := lineChunks(text)
			return repoSplit{chunks: chunks, chunkedBy: chunkedByLines, longLine: longLine}
		}
		chunks, _, _ := markdownChunks(text, truncateRunes(filePath, maxTitleRunes))
		if !searchable(chunks) {
			chunks, longLine := lineChunks(text)
			return repoSplit{chunks: chunks, chunkedBy: chunkedByLines, longLine: longLine}
		}
		return repoSplit{chunks: chunks, chunkedBy: chunkedByMarkdown}
	}
	if parse, ok := codeParsers[ext]; ok {
		for line := range strings.SplitSeq(text, "\n") {
			if utf8.RuneCountInString(line) > repoLineMaxRunes {
				return repoSplit{longLine: true}
			}
		}
		units, refs, err := parse(text)
		if err == nil {
			if chunks := cutUnits(text, units); len(chunks) > 0 {
				return repoSplit{chunks: chunks, chunkedBy: chunkedBySyntax, symbols: collectSymbols(units), refs: refs}
			}
		}
		chunks, longLine := lineChunks(text)
		return repoSplit{chunks: chunks, chunkedBy: chunkedBySyntaxFailed, longLine: longLine}
	}
	chunks, longLine := lineChunks(text)
	return repoSplit{chunks: chunks, chunkedBy: chunkedByLines, longLine: longLine}
}
