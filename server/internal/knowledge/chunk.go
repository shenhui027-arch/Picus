package knowledge

import (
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
)

const (
	blockSep       = "\n\n" // between Markdown blocks: a single break would join CJK across them
	maxChunkRunes  = 1500   // a Markdown section or PDF page longer than this is split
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

// markdownChunks cuts Markdown at every heading that sits directly in the document: a chunk is the
// heading and the blocks up to the next one. It also returns the first level-1 heading.
//
// Every chunk carries the lines of its section in body (from 1): from the heading's line to the
// last non-blank line before the next top-level heading; the text before the first heading runs
// from its first non-blank line. The pieces of a long section all carry the section's lines.
func markdownChunks(body string) ([]chunk, string) {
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

	var chunks []chunk
	current := chunk{section: -1, startLine: 1}
	var blocks []string
	flush := func(endLine int, always bool) {
		startLine := current.startLine
		if current.section < 0 {
			for startLine <= endLine && strings.TrimSpace(sourceLines[startLine-1]) == "" {
				startLine++
			}
		}
		for endLine >= startLine && strings.TrimSpace(sourceLines[endLine-1]) == "" {
			endLine--
		}
		pieces := packBlocks(blocks, maxChunkRunes, blockSep)
		if len(pieces) == 0 && always {
			pieces = []piece{{}}
		}
		for i, p := range pieces {
			chunks = append(chunks, chunk{heading: current.heading, level: current.level, section: current.section, content: p.text, continues: i > 0, glue: p.glue, startLine: startLine, endLine: endLine})
		}
	}
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok {
			startLine := 1
			if current.section >= 0 {
				startLine = current.startLine + 1
			}
			if h.Lines().Len() > 0 {
				startLine = lines.line(h.Lines().At(0).Start)
			} else {
				// An empty heading ("#" alone) has no text to place it by: it is the next line of only #.
				for startLine < len(sourceLines) && (strings.TrimSpace(sourceLines[startLine-1]) == "" || strings.Trim(strings.TrimSpace(sourceLines[startLine-1]), "#") != "") {
					startLine++
				}
			}
			flush(startLine-1, current.section >= 0)
			current = chunk{heading: truncateRunes(strings.TrimSpace(inlineText(h, src)), maxTitleRunes), level: h.Level, section: index[n], startLine: startLine}
			blocks = nil
			continue
		}
		if block := strings.TrimSpace(blockText(n, src)); block != "" {
			blocks = append(blocks, block)
		}
	}
	flush(len(sourceLines), current.section >= 0)
	return chunks, firstH1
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
	text, glue string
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
		lead := len(rs) - len([]rune(strings.TrimLeftFunc(string(rs), unicode.IsSpace)))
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
