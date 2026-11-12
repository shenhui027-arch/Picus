package knowledge

import (
	"fmt"
	"regexp"
	"strings"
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
	heading string
	section int // index of the heading among all headings of the Markdown, -1 when none
	content string
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

// markdownChunks cuts Markdown at every heading that sits directly in the document: a chunk is the
// heading and the blocks up to the next one. It also returns the first level-1 heading.
func markdownChunks(body string) ([]chunk, string) {
	src := []byte(body)
	doc := markdown.Parser().Parse(text.NewReader(src))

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
	current := chunk{section: -1}
	var blocks []string
	flush := func(always bool) {
		pieces := packBlocks(blocks, maxChunkRunes, blockSep)
		if len(pieces) == 0 && always {
			pieces = []string{""}
		}
		for _, piece := range pieces {
			chunks = append(chunks, chunk{heading: current.heading, section: current.section, content: piece})
		}
	}
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok {
			flush(current.section >= 0)
			current = chunk{heading: strings.TrimSpace(inlineText(h, src)), section: index[n]}
			blocks = nil
			continue
		}
		if block := strings.TrimSpace(blockText(n, src)); block != "" {
			blocks = append(blocks, block)
		}
	}
	flush(current.section >= 0)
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

// textChunks cuts plain text at blank lines and packs neighbouring paragraphs together.
func textChunks(body string) []chunk {
	var paragraphs []string
	for _, p := range blankLines.Split(body, -1) {
		if p = strings.TrimSpace(p); p != "" {
			paragraphs = append(paragraphs, p)
		}
	}
	var chunks []chunk
	for _, piece := range packBlocks(paragraphs, textChunkRunes, "\n\n") {
		chunks = append(chunks, chunk{section: -1, content: piece})
	}
	return chunks
}

// pageChunks makes one chunk per PDF page with text, splitting long pages.
func pageChunks(pages []string) []chunk {
	var chunks []chunk
	for i, page := range pages {
		heading := fmt.Sprintf("第 %d 页", i+1)
		for _, piece := range splitLong(strings.TrimSpace(page), maxChunkRunes) {
			chunks = append(chunks, chunk{heading: heading, section: -1, content: piece})
		}
	}
	return chunks
}

// packBlocks joins consecutive blocks into pieces of at most limit runes, splitting a block that
// is longer on its own.
func packBlocks(blocks []string, limit int, sep string) []string {
	var out []string
	var cur strings.Builder
	curLen := 0
	sepLen := utf8.RuneCountInString(sep)
	for _, block := range blocks {
		for _, piece := range splitLong(block, limit) {
			n := utf8.RuneCountInString(piece)
			if curLen > 0 && curLen+sepLen+n > limit {
				out = append(out, cur.String())
				cur.Reset()
				curLen = 0
			}
			if curLen > 0 {
				cur.WriteString(sep)
				curLen += sepLen
			}
			cur.WriteString(piece)
			curLen += n
		}
	}
	if curLen > 0 {
		out = append(out, cur.String())
	}
	return out
}

// splitLong cuts text longer than limit runes, at the last line break in the second half of the
// window when there is one.
func splitLong(s string, limit int) []string {
	rs := []rune(s)
	var out []string
	for len(rs) > limit {
		cut := limit
		for i := limit - 1; i > limit/2; i-- {
			if rs[i] == '\n' {
				cut = i
				break
			}
		}
		if piece := strings.TrimSpace(string(rs[:cut])); piece != "" {
			out = append(out, piece)
		}
		rs = rs[cut:]
	}
	if piece := strings.TrimSpace(string(rs)); piece != "" {
		out = append(out, piece)
	}
	return out
}
