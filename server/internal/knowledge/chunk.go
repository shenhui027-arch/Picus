package knowledge

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"picus/internal/textutil"
)

const (
	blockSep       = "\n\n" // between Markdown blocks: a single break would join CJK across them
	maxChunkRunes  = 1500   // a PDF page longer than this is split; chunks of code and of files cut by lines stop here too
	textChunkRunes = 800    // plain text paragraphs are packed up to this size
)

// chunk is one searchable piece of a document.
type chunk struct {
	heading     string
	level       int
	section     int // index of the heading among all headings of the Markdown, -1 when none
	content     string
	headingPath string
	// continues is set when the text runs on from the chunk before (a long section, page or text
	// cut in pieces), glue being what stood between them; the chunk before indexes the start of
	// this one too, so a phrase across the cut is found.
	continues          bool
	glue               string
	startLine, endLine int
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

// markdownChunks keeps headings as section boundaries so a small neighbouring section cannot
// erase the context of a hit. Empty parents stay until finishChunks has built their paths.
// cutCounts are the cuts a document forced where nothing better was left: sentences cut inside a
// clause, and lines or table rows kept whole although over the target.
type cutCounts struct{ Forced, LongLines int }

func markdownChunks(body, title string) ([]chunk, string, cutCounts) {
	src := []byte(body)
	doc := markdown.Parser().Parse(text.NewReader(src))
	lines := newLineIndex(body)
	sourceLines := strings.Split(body, "\n")

	// Count every heading in document order, nested ones included, the way the console's
	// renderer numbers them.
	index := map[ast.Node]int{}
	firstH1 := ""
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if h, ok := n.(*ast.Heading); ok && entering {
			index[n] = len(index)
			if h.Level == 1 && firstH1 == "" {
				firstH1 = strings.TrimSpace(inlineText(h, src))
			}
		}
		return ast.WalkContinue, nil
	})

	type section struct {
		heading chunk
		nodes   []ast.Node
	}
	sections := []section{{heading: chunk{section: -1, startLine: 1}}}
	nextLine := 1
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		current := &sections[len(sections)-1]
		if h, ok := n.(*ast.Heading); ok {
			startLine := nextLine
			if h.Lines().Len() > 0 {
				startLine = lines.line(h.Lines().At(0).Start)
			} else {
				// Skip preceding block contents: a code line containing only # is not this heading.
				for startLine < len(sourceLines) && (strings.TrimSpace(sourceLines[startLine-1]) == "" || strings.Trim(strings.TrimSpace(sourceLines[startLine-1]), "#") != "") {
					startLine++
				}
			}
			sections = append(sections, section{heading: chunk{heading: textutil.CutRunes(strings.TrimSpace(inlineText(h, src)), maxTitleRunes), level: h.Level, section: index[n], startLine: startLine}})
			nextLine = startLine + 1
			continue
		}
		current.nodes = append(current.nodes, n)
		_, endLine := blockLines(n, src, lines)
		nextLine = max(nextLine, endLine+1)
	}
	title = textutil.CutRunes(cmp.Or(title, firstH1), maxTitleRunes)
	headings := make([]chunk, len(sections))
	for i, s := range sections {
		headings[i] = s.heading
	}
	paths := headingPaths(title, headings)
	var chunks []chunk
	forced, longLines := 0, 0
	for i, s := range sections {
		// headingPaths keeps the title and path within headingPathTokens, a long title alone aside.
		budget := max(chunkTargetTokens-chunkTokens(title+headingSeparator+paths[i])-2, headingPathTokens)
		pieces, cuts := packSection(sectionBlocks(s.nodes, src, lines), budget)
		forced += cuts
		// A heading with nothing under it is a chunk of its own; one without text either is nothing.
		if len(pieces) == 0 && s.heading.section >= 0 && s.heading.heading != "" {
			pieces = []piece{{startLine: s.heading.startLine, endLine: s.heading.startLine}}
		}
		for j, p := range pieces {
			c := s.heading
			c.content, c.continues, c.glue = p.text, j > 0, p.glue
			c.startLine, c.endLine = p.startLine, p.endLine
			if j == 0 && c.section >= 0 {
				c.startLine = s.heading.startLine
			}
			chunks = append(chunks, c)
			longLines += p.longLines
		}
	}
	return chunks, firstH1, cutCounts{Forced: forced, LongLines: longLines}
}

func sectionBlocks(nodes []ast.Node, src []byte, lines lineIndex) []block {
	var blocks []block
	for _, n := range nodes {
		content := strings.TrimSpace(blockText(n, src))
		if content == "" {
			continue
		}
		b := block{kind: packParagraph}
		b.startLine, b.endLine = blockLines(n, src, lines)
		_ = ast.Walk(n, func(child ast.Node, entering bool) (ast.WalkStatus, error) {
			if code, ok := child.(*ast.CodeSpan); ok && entering {
				// Use the renderer's exact bytes: resolving entities here would lose the protected span.
				var text strings.Builder
				for t := code.FirstChild(); t != nil; t = t.NextSibling() {
					if part, ok := t.(*ast.Text); ok {
						text.Write(part.Segment.Value(src))
					}
				}
				b.code = append(b.code, text.String())
			}
			if child != n && entering && (child.Kind() == ast.KindFencedCodeBlock || child.Kind() == ast.KindCodeBlock) {
				segments := child.Lines()
				for i := 0; i < segments.Len(); i++ {
					segment := segments.At(i)
					if line := strings.TrimSpace(string(segment.Value(src))); line != "" {
						if b.codeLines == nil {
							b.codeLines = map[string]bool{}
						}
						b.codeLines[line] = true
					}
				}
			}
			return ast.WalkContinue, nil
		})
		switch n.(type) {
		case *ast.List:
			b.kind, b.sep = packList, blockSep
			for item := n.FirstChild(); item != nil; item = item.NextSibling() {
				if text := strings.TrimSpace(blockText(item, src)); text != "" {
					b.units = append(b.units, text)
				}
			}
		case *east.Table:
			// Rows apart by a blank line, as every block was before: a single line break lets the
			// keyword index read the end of one row and the start of the next as one CJK word.
			b.kind, b.sep = packTable, blockSep
			for row := n.FirstChild(); row != nil; row = row.NextSibling() {
				text := strings.TrimSpace(blockText(row, src))
				if _, header := row.(*east.TableHeader); header {
					b.header = text
				} else {
					b.units = append(b.units, text)
				}
			}
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			b.kind = packCode
			start := 0
			for _, blank := range blankLines.FindAllStringIndex(content, -1) {
				b.units = append(b.units, content[start:blank[1]])
				start = blank[1]
			}
			if start < len(content) {
				b.units = append(b.units, content[start:])
			}
		default:
			if _, quote := n.(*ast.Blockquote); quote {
				b.kind = packQuote
			} else {
				b.intro = strings.HasSuffix(content, "：") || strings.HasSuffix(content, ":")
			}
			b.units = sentencesProtected(content, b.code)
			if b.kind == packQuote {
				b.units = splitAfter(content, blankLines) // its paragraphs; cut finer as a list item is
			}
		}
		blocks = append(blocks, b)
	}
	return blocks
}

// Containers have no source lines of their own; include their descendants so list and table
// fragments point at the original block instead of inheriting the entire section's range.
func blockLines(node ast.Node, src []byte, lines lineIndex) (int, int) {
	start, end := len(src), 0
	include := func(from, to int) {
		if from < to {
			start, end = min(start, from), max(end, to)
		}
	}
	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if n.Type() == ast.TypeBlock {
			segments := n.Lines()
			if segments != nil {
				for i := 0; i < segments.Len(); i++ {
					segment := segments.At(i)
					include(segment.Start, segment.Stop)
				}
			}
		}
		if text, ok := n.(*ast.Text); ok {
			include(text.Segment.Start, text.Segment.Stop)
		}
		return ast.WalkContinue, nil
	})
	if start >= end {
		return 0, 0
	}
	return lines.line(start), lines.line(end - 1)
}

// blockText is the plain text of a block. Blocks (paragraphs, list items, table rows) are
// separated by a blank line, so the index never reads two of them as one wrapped line; a soft
// break inside a paragraph stays a single line break, and code is kept verbatim. HTML is skipped.
func blockText(n ast.Node, src []byte) string {
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock, *ast.Heading:
		return inlineText(n, src)
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		var b strings.Builder
		lines := n.Lines()
		for i := 0; i < lines.Len(); i++ {
			segment := lines.At(i)
			b.Write(segment.Value(src))
		}
		return strings.TrimRight(b.String(), "\n")
	case *ast.HTMLBlock, *ast.ThematicBreak:
		return ""
	case *east.TableHeader, *east.TableRow:
		var cells []string
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			cells = append(cells, strings.TrimSpace(inlineText(c, src)))
		}
		return strings.Join(cells, " | ")
	}
	var lines []string
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if line := strings.TrimSpace(blockText(c, src)); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, blockSep)
}

// inlineText is the text of inline content: code spans, link text and image alt text kept,
// raw HTML dropped.
func inlineText(n ast.Node, src []byte) string {
	var b strings.Builder
	var walk func(ast.Node)
	walk = func(n ast.Node) {
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			switch c := c.(type) {
			case *ast.Text:
				b.Write(util.UnescapePunctuations(util.ResolveEntityNames(util.ResolveNumericReferences(c.Segment.Value(src)))))
				if c.SoftLineBreak() || c.HardLineBreak() {
					b.WriteByte('\n')
				}
			case *ast.String:
				b.Write(c.Value)
			case *ast.CodeSpan:
				for t := c.FirstChild(); t != nil; t = t.NextSibling() {
					if segment, ok := t.(*ast.Text); ok {
						b.Write(segment.Segment.Value(src))
					}
				}
			case *ast.AutoLink:
				b.Write(c.Label(src))
			case *ast.RawHTML:
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return b.String()
}

var blankLines = regexp.MustCompile(`\n[ \t]*\n`)

// textChunks cuts plain text at blank lines and packs neighbouring paragraphs together. Every
// chunk after the first continues the one before it.
func textChunks(body string) []chunk {
	var paragraphs []string
	for _, p := range blankLines.Split(body, -1) {
		if p = strings.TrimSpace(p); p != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	var chunks []chunk
	for i, p := range packBlocks(paragraphs, textChunkRunes, "\n\n") {
		chunks = append(chunks, chunk{section: -1, content: p.text, continues: i > 0, glue: p.glue})
	}
	return chunks
}

// pageChunks makes one chunk per PDF page with text, splitting long pages. Text runs on from one
// page to the next, so every chunk after the first continues the one before it, across a page
// break as across a line break.
func pageChunks(pages []string) []chunk {
	var chunks []chunk
	for i, page := range pages {
		heading := fmt.Sprintf("第 %d 页", i+1)
		for k, p := range splitLong(strings.TrimSpace(page), maxChunkRunes) {
			if k == 0 {
				p.glue = "\n"
			}
			chunks = append(chunks, chunk{heading: heading, section: -1, content: p.text, continues: len(chunks) > 0, glue: p.glue})
		}
	}
	return chunks
}

// piece is a cut of a longer text; glue is the text that stood between it and the piece before.
type piece struct {
	text, glue         string
	startLine, endLine int
	longLines          int
}

// packBlocks joins consecutive blocks into pieces of at most limit runes, splitting a block that
// is longer on its own.
func packBlocks(blocks []string, limit int, sep string) []piece {
	var out []piece
	var cur strings.Builder
	curLen := 0
	glue := ""
	sepLen := utf8.RuneCountInString(sep)
	for _, block := range blocks {
		for k, p := range splitLong(block, limit) {
			if k == 0 {
				p.glue = sep
			}
			n := utf8.RuneCountInString(p.text)
			if curLen > 0 && curLen+sepLen+n > limit {
				out = append(out, piece{text: cur.String(), glue: glue})
				cur.Reset()
				curLen = 0
			}
			if curLen > 0 {
				cur.WriteString(p.glue)
				curLen += utf8.RuneCountInString(p.glue)
			} else {
				glue = p.glue
			}
			cur.WriteString(p.text)
			curLen += n
		}
	}
	if curLen > 0 {
		out = append(out, piece{text: cur.String(), glue: glue})
	}
	if len(out) > 0 {
		out[0].glue = "" // nothing comes before the first piece
	}
	return out
}

// splitLong cuts text longer than limit runes, at the last line break in the second half of the
// window when there is one. Each piece is trimmed; the white space trimmed away at a cut becomes
// the next piece's glue.
func splitLong(s string, limit int) []piece {
	rs := []rune(s)
	var out []piece
	glue := ""
	for len(rs) > limit {
		cut := limit
		for i := limit - 1; i > limit/2; i-- {
			if rs[i] == '\n' {
				cut = i
				break
			}
		}
		left := string(rs[:cut])
		if text := strings.TrimSpace(left); text != "" {
			out = append(out, piece{text: text, glue: glue})
			glue = ""
		}
		glue += left[len(strings.TrimRightFunc(left, unicode.IsSpace)):]
		rs = rs[cut:]
		lead := 0
		for lead < len(rs) && unicode.IsSpace(rs[lead]) {
			lead++
		}
		glue += string(rs[:lead])
		rs = rs[lead:]
	}
	if text := strings.TrimSpace(string(rs)); text != "" {
		out = append(out, piece{text: text, glue: glue})
	}
	return out
}

// lookAheadRunes is how much of the next chunk a chunk indexes when the text runs on across them.
const lookAheadRunes = 30

// continuation is what chunk i indexes beyond its own content: the glue and the first runes of
// the next chunk when that one continues it, extended to the end of a word cut there.
func continuation(chunks []chunk, i int) string {
	if i+1 >= len(chunks) || !chunks[i+1].continues {
		return ""
	}
	next := []rune(chunks[i+1].content)
	end := min(lookAheadRunes, len(next))
	for end < len(next) && (isWordRune(next[end]) || next[end] == '.' || next[end] == '-') && isWordRune(next[end-1]) {
		end++
	}
	return chunks[i+1].glue + string(next[:end])
}

// maxMarkdownNesting bounds block quote and list nesting. goldmark's time grows with the square
// of the nesting depth, so a short line of a few thousand ">" would hold a parser for minutes.
const maxMarkdownNesting = 100

// checkNesting refuses Markdown nested deeper than maxMarkdownNesting, before goldmark sees it.
// Depth is counted per line from the container markers at its start (">", "-", "*", "+", "1." and
// "1)") plus its indentation, two columns per level, which is how nested list items are written.
func checkNesting(body string) error {
	for line := range strings.SplitSeq(body, "\n") {
		if markdownDepth(line) > maxMarkdownNesting {
			return userErrorf("Markdown 的引用 / 列表嵌套超过 %d 层，无法导入", maxMarkdownNesting)
		}
	}
	return nil
}

func markdownDepth(line string) int {
	markers, columns := 0, 0
	blankAfter := func(i int) bool { return i >= len(line) || line[i] == ' ' || line[i] == '\t' }
	for i := 0; i < len(line); {
		switch c := line[i]; {
		case (c == ' ' || c == '\t') && markers > 0:
			i++ // white space between markers; only the indentation before the first one counts
		case c == ' ':
			columns++
			i++
		case c == '\t':
			columns += 4
			i++
		case c == '>':
			markers++
			i++
		case (c == '-' || c == '*' || c == '+') && blankAfter(i+1):
			markers++
			i++
		case c >= '0' && c <= '9':
			j := i
			for j < len(line) && j-i < 9 && line[j] >= '0' && line[j] <= '9' {
				j++
			}
			if j >= len(line) || (line[j] != '.' && line[j] != ')') || !blankAfter(j+1) {
				return markers + columns/2
			}
			markers++
			i = j + 1
		default:
			return markers + columns/2
		}
	}
	return markers + columns/2
}
