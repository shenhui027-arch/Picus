package knowledge

// Chunk integrity: how whole the chunks are, measured on the output alone so that it compares any
// two chunkers (docs/设计/向量检索与RAG升级方案/切片.md, section 5.1). Runs only when CHUNKEVAL_DOCS
// points at the repository root (tools/chunkeval.sh):
//
//	CHUNKEVAL_DOCS      the repository: the development corpus (the documents of TestRetrievalEval)
//	                    and the repository's own code
//	CHUNKEVAL_HOLDOUT   optional: the held-out set ($HOLDOUT, with set/corpus and set/pdf);
//	                    reported as totals only, never as examples
//	CHUNKEVAL_TOKENIZE  optional: a llama.cpp server with the bge tokenizer, for real token counts
//	CHUNKEVAL_OUT       where the JSON goes
//
// Every element of a source document (a table's rows, a list's items, a code block's lines) is
// looked for in the chunks by its text; an element whose parts land in more than one chunk was cut.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

const (
	// chunkTokenCap is the planned hard cap of a chunk with its title and heading path (切片.md 3.1).
	chunkTokenCap = 450
	// embedTokenCap is what Ollama's bge-m3 keeps of an input (2047 with its two special tokens).
	embedTokenCap = 2045
	// rerankPassageCap is a passage's share of the reranker's 512-token pair for a short query.
	rerankPassageCap = 502
	// shortChunkTokens marks a fragment: a chunk with less text than this says little on its own.
	shortChunkTokens = 60
)

type chunkGroup struct {
	Docs, Chunks, Empty int
	Short               int   // pieces of a section (cut by length) with less than shortChunkTokens
	ShortWhole          int   // whole sections that are that short: units of meaning, reported apart
	Tokens              []int `json:"-"`
	TokensP10P50P90Max  [4]int
	RealTokensP50P90Max [4]int `json:",omitempty"`
	OverCap, OverEmbed  int    // by real tokens when a tokenizer is given, else by estimate
	OverRerank          int
	RerankTokensCut     int // tokens of passages the reranker never sees
	// Cuts are judged by the source alone, not by the chunker's own marks: a cut whose two sides
	// run on in a paragraph of prose, a table, a code block or a code file was made inside it.
	Cuts                 int // cuts inside a paragraph, a table, a code block or a code file
	OverCapLongLine      int // of the chunks over the cap, those one line alone puts there: it cannot be cut
	ForcedCuts           int // sentences the chunker cut inside a clause, by its own count
	LongLines            int // code lines and table rows it kept whole although over the target
	MidSentenceCuts      int // of those in prose, not at the end of a sentence
	MidLineCuts          int // of those in code, inside a line
	MergedAcrossSections int // chunks holding another section's heading as a line: merged across sections
	UnlocatedCuts        int // cuts whose sides are not both found in the source: not judged
	// Whole units first (切片.md 3.1): a section, table, list or code block that fits the cap must
	// not be cut. A packer that cuts between paragraphs at a fixed length passes every other check.
	Sections, SectionsCutThatFit int
	Elements                     map[string]*elementCount
	IntroApart                   int
	PageBreaks, PageBreaksCut    int // paragraphs across a page break, and those whose halves are in two chunks
	PageBreaksUnlocated          int // of those, ones whose two sides were not both found in the chunks: not judged
	CodeCuts, CodeCutsMidStmt    int
	Unmatched                    int // element parts not found in any chunk (the chunker rewrote them)
	ParseErrors                  int
	real                         []int
}

// elementCount: CutThatFit counts elements cut although the whole of them fits the cap.
type elementCount struct{ Total, Cut, CutThatFit, HeaderMissing int }

type chunkExample struct{ Group, File, Kind, Before, After string }

func TestChunkIntegrity(t *testing.T) {
	root := os.Getenv("CHUNKEVAL_DOCS")
	if root == "" {
		t.Skip("CHUNKEVAL_DOCS not set")
	}
	tokenizer := os.Getenv("CHUNKEVAL_TOKENIZE")
	ceFallbacks.Store(0)
	ceFallbackErr.Store(nil)
	var dump *json.Encoder
	if path := os.Getenv("CHUNKEVAL_DUMP"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		dump = json.NewEncoder(f)
		dump.SetEscapeHTML(false)
	}
	groups := map[string]*chunkGroup{}
	var examples []chunkExample
	group := func(name string) *chunkGroup {
		if groups[name] == nil {
			groups[name] = &chunkGroup{Elements: map[string]*elementCount{}}
		}
		return groups[name]
	}
	example := func(sealed bool, e chunkExample) {
		n := 0
		for _, x := range examples {
			if x.Group == e.Group && x.Kind == e.Kind {
				n++
			}
		}
		if !sealed && n < 3 {
			examples = append(examples, e)
		}
	}

	measure := func(name, file, format string, data []byte, sealed bool) {
		g := group(name)
		parsed, err := parseFile(file, format, data)
		if err != nil {
			g.ParseErrors++
			return
		}
		g.Docs++
		g.ForcedCuts += parsed.Cuts.Forced
		g.LongLines += parsed.Cuts.LongLines
		chunks := make([]chunk, len(parsed.Chunks))
		for i, c := range parsed.Chunks {
			chunks[i] = chunk{heading: c.Heading, level: c.Level, section: c.Section, content: c.Content, continues: c.Continues, glue: c.Glue}
		}
		title := firstNonEmpty(parsed.Title, filepath.Base(file))
		// As an import stores them: heading paths set, empty parent headings dropped.
		chunks = finishChunks(title, chunks)
		measureChunks(g, title, chunks, tokenizer)
		if dump != nil && !sealed && format == "markdown" {
			// The texts the estimate is calibrated on (tools/chunkcalib.mjs): development corpus only.
			for _, c := range chunks {
				_ = dump.Encode(map[string]string{"group": name, "file": file, "text": embedInput(title, c.headingPath, c.content)})
			}
		}
		normalized := make([]string, len(chunks))
		for i, c := range chunks {
			normalized[i] = ceNormalize(c.content)
		}
		var sources []ceSource
		var pages [][]string
		switch format {
		case "markdown", "docx":
			sources = markdownSources(parsed.Body)
		case "pdf":
			raw, err := pdfPages(data)
			if err != nil {
				return
			}
			pages = cleanPages(raw)
			var all []string
			for _, p := range pages {
				all = append(all, p...)
			}
			sources = []ceSource{{kind: "prose", text: ceNormalize(strings.Join(all, " "))}}
		}
		measureCuts(g, sources, chunks, func(kind, before, after string) {
			example(sealed, chunkExample{name, file, kind, before, after})
		})
		switch format {
		case "markdown", "docx":
			// A section (from one heading to the next) that fits the cap with its title and heading
			// path is one chunk; found by its heading, in order.
			sections := markdownSections(parsed.Body)
			paths := ceSectionPaths(title, sections)
			cursor := 0
			for k, s := range sections {
				g.Sections++
				j := cursor
				for j < len(chunks) && chunks[j].heading != s.heading {
					j++
				}
				n := 0
				for j < len(chunks) && chunks[j].heading == s.heading {
					j, n = j+1, n+1
				}
				if n == 0 {
					continue // not found (a heading rewritten or cut short): the cursor stays
				}
				cursor = j
				if n > 1 && ceFits(tokenizer, title, paths[k], s.body) {
					g.SectionsCutThatFit++
					example(sealed, chunkExample{name, file, "section_cut_that_fit", s.heading, ceHead(s.body)})
				}
			}
			headings := markdownHeadings(parsed.Body)
			for _, c := range chunks {
				for _, line := range strings.Split(c.content, "\n") {
					if line = ceNormalize(line); line != "" && line != ceNormalize(c.heading) && headings[line] {
						g.MergedAcrossSections++
						example(sealed, chunkExample{name, file, "merged_across_sections", c.heading, line})
						break
					}
				}
			}
			// Elements come in document order, and so do the chunks: each element is looked for from
			// where the one before it was found, so a repeated header or command line is not taken
			// from an earlier chunk.
			docCursor := 0
			pathOf := map[int]string{}
			for k, s := range sections {
				pathOf[s.idx] = paths[k]
			}
			for _, el := range markdownElements(parsed.Body) {
				count := g.Elements[el.kind]
				if count == nil {
					count = &elementCount{}
					g.Elements[el.kind] = count
				}
				count.Total++
				// A table is found by its rows: its header is often the same as the table before.
				units := el.units
				if el.kind == "table" && len(units) > 1 {
					units = units[1:]
				}
				at, cursor := map[int]bool{}, docCursor
				first, last := -1, -1
				for _, unit := range units {
					i := ceFind(normalized, unit, cursor)
					if i < 0 {
						g.Unmatched++
						continue
					}
					at[i], cursor, last = true, i, i
					if first < 0 {
						first = i
					}
				}
				if el.kind == "table" {
					for i := range at {
						if !strings.Contains(normalized[i], el.header) {
							count.HeaderMissing++
						}
					}
				}
				if len(at) > 1 {
					count.Cut++
					example(sealed, chunkExample{name, file, el.kind + "_cut", units[0], units[len(units)-1]})
					if ceFits(tokenizer, title, pathOf[el.idx], el.text) {
						count.CutThatFit++
						example(sealed, chunkExample{name, file, el.kind + "_cut_that_fit", units[0], units[len(units)-1]})
					}
				}
				if el.intro != "" && first >= 0 {
					if i := ceFind(normalized, el.intro, docCursor); i >= 0 && i != first {
						g.IntroApart++
						example(sealed, chunkExample{name, file, "intro_apart", el.intro, el.units[0]})
					}
				}
				if last >= 0 {
					docCursor = last
				}
			}
		case "pdf":
			// A paragraph runs across a page break when, with running headers, footers and page
			// numbers taken away, the page does not end a sentence, its last line is a full one, and
			// the next page does not open a new block (a heading, a numbered or bulleted item).
			full, cursor := ceFullLine(pages), 0
			for i := 0; i+1 < len(pages); i++ {
				prev, next := pages[i], pages[i+1]
				if len(prev) == 0 || len(next) == 0 {
					continue
				}
				last, first := prev[len(prev)-1], next[0]
				if ceEndsSentence(last) || utf8.RuneCountInString(last) < full || ceBlockStart.MatchString(first) {
					continue
				}
				g.PageBreaks++
				// Looked for by the last and first text lines themselves: a window over several lines could
				// straddle a furniture line that was taken away here but is still in the chunk.
				tail, head := ceNormalize(ceTail(last)), ceNormalize(ceHead(first))
				// In document order: the start of the next page from where the last one was found, and
				// the end of this page in the nearest chunk up to it (text repeated further on cannot
				// pull the search ahead). A side not found is counted, not guessed.
				b := ceFind(normalized, head, cursor)
				a := -1
				for k := b; k >= cursor && k >= 0; k-- {
					at := strings.Index(normalized[k], tail)
					// In the same chunk as the next page's start only when it comes before it.
					if at >= 0 && (k < b || at < strings.Index(normalized[b], head)) {
						a = k
						break
					}
				}
				if a < 0 || b < 0 {
					g.PageBreaksUnlocated++
					continue
				}
				cursor = b
				if a != b {
					g.PageBreaksCut++
					example(sealed, chunkExample{name, file, "page_break_cut", tail, head})
				}
			}
		}
	}

	// The development corpus: the documents TestRetrievalEval imports.
	for _, f := range devCorpus(root) {
		name, format := "开发集-产品文档", "markdown"
		switch {
		case strings.HasPrefix(f.path, "samples/") || !strings.Contains(f.path, "/") || strings.HasPrefix(f.path, "runbooks/") ||
			strings.HasPrefix(f.path, "sop/") || strings.HasPrefix(f.path, "cases/"):
			name = "开发集-运维文档"
		case strings.HasSuffix(f.path, ".pdf"):
			name, format = "开发集-PDF", "pdf"
		case strings.HasSuffix(f.path, ".docx"):
			name, format = "开发集-Word", "docx"
		}
		measure(name, f.path, format, []byte(f.data), false)
	}
	// Shapes the documents above lack (testdata/chunking): sections of a few hundred Chinese
	// characters, mixed Chinese and English, JSON / YAML / shell blocks, long tables, long unbroken
	// strings (URLs, hashes, base64), code inside list items and quotes. Not in the retrieval corpus.
	shapes, _ := filepath.Glob(filepath.Join("testdata", "chunking", "*.md"))
	for _, p := range shapes {
		b, _ := os.ReadFile(p)
		measure("开发集-切片样例", "chunking/"+filepath.Base(p), "markdown", b, false)
	}

	// The repository's own code, cut as a code repository is.
	for _, dir := range []string{filepath.Join(root, "server"), filepath.Join(root, "web", "src")} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, ".ts") && !strings.HasSuffix(p, ".tsx") {
				return nil
			}
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			split := splitText(rel, string(b))
			if split.longLine || len(split.chunks) == 0 {
				return nil
			}
			g := group("开发集-代码")
			g.Docs++
			measureChunks(g, rel, split.chunks, "")
			measureCuts(g, []ceSource{codeSource(string(b), true)}, split.chunks, func(kind, before, after string) {
				example(false, chunkExample{"开发集-代码", rel, kind, before, after})
			})
			return nil
		})
	}

	// The held-out corpus: totals only.
	if holdout := os.Getenv("CHUNKEVAL_HOLDOUT"); holdout != "" {
		corpus := filepath.Join(holdout, "set", "corpus")
		_ = filepath.WalkDir(corpus, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			rel, _ := filepath.Rel(corpus, p)
			b, _ := os.ReadFile(p)
			measure("留出集-"+strings.SplitN(filepath.ToSlash(rel), "/", 2)[0], filepath.ToSlash(rel), "markdown", b, true)
			return nil
		})
		pdfs, _ := filepath.Glob(filepath.Join(holdout, "set", "pdf", "*.pdf")) // split by build.sh to what an import takes
		for _, p := range pdfs {
			b, _ := os.ReadFile(p)
			measure("留出集-PDF", filepath.Base(p), "pdf", b, true)
		}
	}

	for _, g := range groups {
		sort.Ints(g.Tokens)
		if n := len(g.Tokens); n > 0 {
			g.TokensP10P50P90Max = [4]int{g.Tokens[n/10], g.Tokens[n/2], g.Tokens[n*9/10], g.Tokens[n-1]}
		}
		sort.Ints(g.real)
		if n := len(g.real); n > 0 {
			g.RealTokensP50P90Max = [4]int{0, g.real[n/2], g.real[n*9/10], g.real[n-1]}
		}
	}
	// Whether "fits" and the token counts are real (a tokenizer was given), estimated, or mixed
	// because some tokenizer calls failed and were estimated instead.
	fitTokens, fallbacks := "estimate", ceFallbacks.Load()
	switch {
	case fallbacks > 0:
		fitTokens = "mixed"
	case tokenizer != "":
		fitTokens = "real"
	}
	out, _ := json.MarshalIndent(map[string]any{"groups": groups, "examples": examples, "real_tokens": tokenizer != "",
		"fit_tokens": fitTokens, "tokenize_fallbacks": fallbacks}, "", " ")
	if path := os.Getenv("CHUNKEVAL_OUT"); path != "" {
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%s", out)
	if fallbacks > 0 {
		t.Errorf("the tokenizer failed %d times (first: %s); those units were estimated, so this run mixes two bases", fallbacks, *ceFallbackErr.Load())
	}
}

// measureChunks counts lengths, fragments and what the embedding model and the reranker would cut.
func measureChunks(g *chunkGroup, title string, chunks []chunk, tokenizer string) {
	paths := headingPaths(title, chunks)
	for i, c := range chunks {
		g.Chunks++
		if strings.TrimSpace(c.content) == "" {
			g.Empty++
			continue
		}
		if estimateTokens(c.content) < shortChunkTokens {
			// A short chunk with a neighbour under the same heading is a piece cut off a section; one
			// alone under its heading is the whole section.
			sameHeading := func(j int) bool {
				return j >= 0 && j < len(chunks) && chunks[j].heading == c.heading && chunks[j].level == c.level
			}
			if sameHeading(i-1) || sameHeading(i+1) {
				g.Short++
			} else {
				g.ShortWhole++
			}
		}
		path := paths[i]
		if c.headingPath != "" {
			path = c.headingPath // set by finishChunks, with the parents it dropped
		}
		input := embedInput(title, path, c.content)
		tokens := estimateTokens(input)
		g.Tokens = append(g.Tokens, tokens)
		if real, ok := ceReal(tokenizer, input); ok {
			tokens = real
			g.real = append(g.real, real)
		}
		if tokens > chunkTokenCap {
			g.OverCap++
			longest := ""
			for _, line := range strings.Split(c.content, "\n") {
				if len(line) > len(longest) {
					longest = line
				}
			}
			if !ceFits(tokenizer, title, path, longest) {
				g.OverCapLongLine++
			}
		}
		if tokens > embedTokenCap {
			g.OverEmbed++
		}
		if tokens > rerankPassageCap {
			g.OverRerank++
			g.RerankTokensCut += tokens - rerankPassageCap
		}
	}
}

type sourceElement struct {
	kind   string // table, list, ordered_list, code
	units  []string
	header string // a table's first row
	intro  string // the end of a lead-in paragraph ("…如下：") right before it
	text   string // the whole element as the chunks render it: whether it fits the cap
	idx    int    // the top-level heading it sits under (ceSection.idx), for its heading path
}

// markdownElements lists the tables, lists and code blocks of a Markdown body with the text of
// their parts, as the chunks show them (table rows as "cell | cell").
func markdownElements(body string) []sourceElement {
	src := []byte(body)
	doc := markdown.Parser().Parse(text.NewReader(src))
	var out []sourceElement
	var previous ast.Node
	idx := 0
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		el := sourceElement{idx: idx}
		switch n := n.(type) {
		case *ast.Heading:
			if n.Parent() == doc {
				idx++
			}
			return ast.WalkSkipChildren, nil
		case *east.Table:
			el.kind = "table"
			for row := n.FirstChild(); row != nil; row = row.NextSibling() {
				if line := ceNormalize(blockText(row, src)); utf8.RuneCountInString(line) >= 4 {
					el.units = append(el.units, line)
				}
			}
			if len(el.units) > 0 {
				el.header = el.units[0]
			}
		case *ast.List:
			if n.Parent() != doc {
				return ast.WalkContinue, nil // nested lists travel with their item
			}
			el.kind = "list"
			if n.IsOrdered() {
				el.kind = "ordered_list"
			}
			for item := n.FirstChild(); item != nil; item = item.NextSibling() {
				if line := ceHead(ceNormalize(blockText(item, src))); utf8.RuneCountInString(line) >= 4 {
					el.units = append(el.units, line)
				}
			}
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			el.kind = "code"
			for _, line := range strings.Split(blockText(n, src), "\n") {
				if line = ceNormalize(line); utf8.RuneCountInString(line) >= 8 {
					el.units = append(el.units, line)
				}
			}
		default:
			if n.Kind() == ast.KindParagraph && n.Parent() == doc {
				previous = n
			}
			return ast.WalkContinue, nil
		}
		el.text = blockText(n, src)
		// A single-row table or one-item list cannot be cut, but its lead-in can still be parted from it.
		if len(el.units) > 0 {
			if p, ok := previous.(*ast.Paragraph); ok && p.NextSibling() == n {
				if lead := strings.TrimSpace(inlineText(p, src)); strings.HasSuffix(lead, "：") || strings.HasSuffix(lead, ":") {
					el.intro = ceNormalize(ceTail(lead))
				}
			}
			out = append(out, el)
		}
		return ast.WalkSkipChildren, nil
	})
	return out
}

// ceSource is a stretch of the source a cut can fall inside: a paragraph of prose, or code (a code
// block or a whole code file) with its lines.
type ceSource struct {
	kind       string // prose, code
	text       string // normalized
	lines      []string
	statements bool // a code file: a cut should also end a statement (shell in a code block need not)
}

// markdownSources lists a Markdown body's paragraphs (in lists and quotes too) and code blocks, as
// the chunks render them.
func markdownSources(body string) []ceSource {
	src := []byte(body)
	var out []ceSource
	_ = ast.Walk(markdown.Parser().Parse(text.NewReader(src)), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			if t := ceNormalize(inlineText(n, src)); t != "" {
				out = append(out, ceSource{kind: "prose", text: t})
			}
			return ast.WalkSkipChildren, nil
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			out = append(out, codeSource(blockText(n, src), false))
			return ast.WalkSkipChildren, nil
		case *east.Table:
			// Rows are elements, checked on their own; the table is here only so that a cut in it is
			// located (it is not prose or code).
			out = append(out, ceSource{kind: "table", text: ceNormalize(blockText(n, src))})
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return out
}

func codeSource(code string, statements bool) ceSource {
	s := ceSource{kind: "code", text: ceNormalize(code), statements: statements}
	for _, line := range strings.Split(code, "\n") {
		if line = ceNormalize(line); line != "" {
			s.lines = append(s.lines, line)
		}
	}
	return s
}

// markdownHeadings is the set of a body's section headings: those directly in the document (one in
// a list or a quote is part of that block's text, not a section).
func markdownHeadings(body string) map[string]bool {
	src := []byte(body)
	out := map[string]bool{}
	for n := markdown.Parser().Parse(text.NewReader(src)).FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok {
			if t := ceNormalize(inlineText(h, src)); utf8.RuneCountInString(t) >= 4 {
				out[t] = true
			}
		}
	}
	return out
}

// measureCuts looks at every pair of consecutive chunks: when the end of one and the start of the
// next run on in a stretch of the source, the cut was made inside it. In prose it should fall at the
// end of a sentence; in code at the end of a line and of a statement.
func measureCuts(g *chunkGroup, sources []ceSource, chunks []chunk, example func(kind, before, after string)) {
	for i := 0; i+1 < len(chunks); i++ {
		a, b := chunks[i].content, chunks[i+1].content
		// The last paragraph of one and the first of the next: a window across a paragraph break
		// would match no single stretch of the source.
		tail, head := ceNormalize(ceTail(ceLastSegment(a))), ceNormalize(ceHead(ceFirstSegment(b)))
		if tail == "" || head == "" {
			continue
		}
		inside := false
		for _, s := range sources {
			if !strings.Contains(s.text, tail+" "+head) && !strings.Contains(s.text, tail+head) {
				continue
			}
			inside = true
			g.Cuts++
			switch s.kind {
			case "prose":
				if !ceEndsSentence(tail) {
					g.MidSentenceCuts++
					example("mid_sentence", ceTail(a), ceHead(b))
				}
			case "code":
				g.CodeCuts++
				lines := strings.Split(strings.TrimRight(a, "\n"), "\n")
				last := ceNormalize(lines[len(lines)-1])
				first := ceNormalize(strings.SplitN(strings.TrimLeft(b, "\n"), "\n", 2)[0])
				for _, line := range s.lines {
					// Cut inside a line: the line is exactly the end of one chunk and the start of the next.
					if last != "" && first != "" && (line == last+first || line == last+" "+first) {
						g.MidLineCuts++
						example("code_mid_line", last, first)
						break
					}
				}
				if s.statements && ceStatementOpen(last) {
					g.CodeCutsMidStmt++
					example("code_mid_statement", ceTail(a), ceHead(b))
				}
			}
			break
		}
		if !inside && (!ceInAny(sources, tail) || !ceInAny(sources, head)) {
			g.UnlocatedCuts++
			example("unlocated_cut", tail, head)
		}
	}
}

func ceInAny(sources []ceSource, s string) bool {
	for _, src := range sources {
		if strings.Contains(src.text, s) {
			return true
		}
	}
	return false
}

func ceLastSegment(s string) string {
	parts := blankLines.Split(strings.TrimSpace(s), -1)
	return parts[len(parts)-1]
}

func ceFirstSegment(s string) string {
	return blankLines.Split(strings.TrimSpace(s), 2)[0]
}

// ceStatementOpen: a code line that leaves its statement open, by its last token. Go ends a
// statement at a line end after an identifier, a literal, a closing bracket, ++ or -- (its
// automatic semicolons), TypeScript and JavaScript the same way or with ";": what is left open is a
// line ending in an opening bracket, a comma, an operator or a dot. A trailing "// comment" is
// taken off first (only after white space, so the "//" of a URL in a string stays), and comment
// lines ("// …", "/* …", "* …", "*/") leave nothing open.
func ceStatementOpen(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "*") {
		return false
	}
	if i := strings.Index(line, " //"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	if strings.HasSuffix(line, "++") || strings.HasSuffix(line, "--") || strings.HasSuffix(line, "*/") {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(line)
	return strings.ContainsRune("{([,=+-*/%&|^!<>?:.\\", r)
}

// ceSectionPaths gives each section its heading path the way the chunker does (headingPaths), so
// that "fits" counts the same title and path a chunk carries.
func ceSectionPaths(title string, sections []ceSection) []string {
	chunks := make([]chunk, len(sections))
	for i, s := range sections {
		chunks[i] = chunk{heading: s.heading, level: s.level, section: s.idx - 1}
	}
	return headingPaths(title, chunks)
}

// ceFits is the one definition of whether a unit fits: with its title and heading path within
// chunkTokenCap, the chunker's hard cap (切片.md 3.1), counted in real tokens when a tokenizer is
// given and estimated otherwise (fit_tokens in the output says which).
func ceFits(tokenizer, title, path, text string) bool {
	return ceCount(tokenizer, embedInput(title, path, text)) <= chunkTokenCap
}

// ceSection is a top-level heading and the text of the blocks up to the next one (the text before
// the first heading has none); idx counts the top-level headings up to it (0 before the first).
type ceSection struct {
	heading, body string
	level, idx    int
}

func markdownSections(body string) []ceSection {
	src := []byte(body)
	var out []ceSection
	cur := ceSection{}
	var parts []string
	flush := func() {
		cur.body = strings.Join(parts, blockSep)
		if cur.heading != "" || strings.TrimSpace(cur.body) != "" {
			out = append(out, cur)
		}
	}
	idx := 0
	for n := markdown.Parser().Parse(text.NewReader(src)).FirstChild(); n != nil; n = n.NextSibling() {
		if h, ok := n.(*ast.Heading); ok {
			flush()
			idx++
			cur, parts = ceSection{heading: truncateRunes(strings.TrimSpace(inlineText(h, src)), maxTitleRunes), level: h.Level, idx: idx}, nil
			continue
		}
		if t := strings.TrimSpace(blockText(n, src)); t != "" {
			parts = append(parts, t)
		}
	}
	flush()
	return out
}

var (
	cePageNumber = regexp.MustCompile(`^[-–—\s]*(第\s*)?([0-9]+|[ivxlc]+|[IVXLC]+)(\s*页)?(\s*/\s*[0-9]+)?[-–—\s]*$`)
	// ceBlockStart: a line that opens a block of its own (a heading, a numbered or bulleted item).
	ceBlockStart = regexp.MustCompile(`^(第[一二三四五六七八九十百零0-9]+[章节条部分篇]|[0-9]+(\.[0-9]+)*[.、)）\s]|[（(][0-9一二三四五六七八九十]+[)）]|[一二三四五六七八九十]+、|[•·●○■□▪◆◇►\-–—*])`)
	ceDigits     = regexp.MustCompile(`[0-9]+`)
)

// cleanPages splits PDF pages into lines without running headers, footers and page numbers: a
// line (digits ignored) among the first or last two of at least a third of the pages repeats as
// furniture, not text.
func cleanPages(pages []string) [][]string {
	split := make([][]string, len(pages))
	seen := map[string]int{}
	for i, p := range pages {
		for _, line := range strings.Split(p, "\n") {
			if line = ceNormalize(line); line != "" {
				split[i] = append(split[i], line)
			}
		}
		edge := map[string]bool{}
		for k, line := range split[i] {
			if k < 2 || k >= len(split[i])-2 {
				edge[ceDigits.ReplaceAllString(line, "#")] = true
			}
		}
		for key := range edge {
			seen[key]++
		}
	}
	out := make([][]string, len(pages))
	for i, lines := range split {
		for k, line := range lines {
			edge := k < 2 || k >= len(lines)-2
			// Only at the top or bottom of a page: a lone number further in is a table cell.
			if edge && (cePageNumber.MatchString(line) || len(pages) >= 3 && seen[ceDigits.ReplaceAllString(line, "#")]*3 >= len(pages)) {
				continue
			}
			out[i] = append(out[i], line)
		}
	}
	return out
}

// ceFullLine is the length a page's last line reaches when its paragraph goes on: 60% of the
// document's median line.
func ceFullLine(pages [][]string) int {
	var lengths []int
	for _, p := range pages {
		for _, line := range p {
			lengths = append(lengths, utf8.RuneCountInString(line))
		}
	}
	if len(lengths) == 0 {
		return 0
	}
	sort.Ints(lengths)
	return lengths[len(lengths)/2] * 6 / 10
}

func ceFind(chunks []string, unit string, from int) int {
	for i := from; i < len(chunks); i++ {
		if strings.Contains(chunks[i], unit) {
			return i
		}
	}
	return -1
}

func ceNormalize(s string) string { return strings.Join(strings.Fields(s), " ") }

func ceHead(s string) string {
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(30, len(r))])
}

func ceTail(s string) string {
	r := []rune(strings.TrimSpace(s))
	return string(r[max(0, len(r)-30):])
}

// ceEndsSentence: the text ends a sentence (closing quotes and brackets aside).
func ceEndsSentence(s string) bool {
	s = strings.TrimRightFunc(s, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("」』”’）)】*`", r) })
	if s == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	return strings.ContainsRune("。！？!?；;….", r)
}

// ceFallbacks counts the tokenizer calls that failed, each answered by the estimate instead. A run
// with any no longer measures on one basis: its output says "mixed" and how many, and it fails.
var (
	ceFallbacks   atomic.Int64
	ceFallbackErr atomic.Pointer[string] // the first failure
)

// ceCount is the token count that decides whether a unit fits: the real one when a tokenizer is
// given, so that it does not depend on either chunker's own estimate; the estimate otherwise.
func ceCount(tokenizer, s string) int {
	if n, ok := ceReal(tokenizer, s); ok {
		return n
	}
	return estimateTokens(s)
}

// ceReal is the real token count; false without a tokenizer, or when it failed (counted).
func ceReal(tokenizer, s string) (int, bool) {
	if tokenizer == "" {
		return 0, false
	}
	n, err := ceTokenize(tokenizer, s)
	if err != nil {
		ceFallbacks.Add(1)
		msg := err.Error()
		ceFallbackErr.CompareAndSwap(nil, &msg)
		return 0, false
	}
	return n, true
}

func ceTokenize(url, content string) (int, error) {
	body, _ := json.Marshal(map[string]any{"content": content, "add_special": false})
	resp, err := http.Post(strings.TrimRight(url, "/")+"/tokenize", "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("tokenize: %s", resp.Status)
	}
	var out struct {
		Tokens []any `json:"tokens"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	return len(out.Tokens), nil
}

// The statement check by line end, on Go and TypeScript lines (runs without any corpus).
func TestCeStatementOpen(t *testing.T) {
	for line, open := range map[string]bool{
		"x := f(":                        true,
		"if err != nil {":                true,
		"a, b,":                          true,
		"total := a +":                   true,
		"ok := x &&":                     true,
		"obj.":                           true,
		"case 1:":                        true,
		"return err":                     false,
		"}":                              false,
		"})":                             false,
		"i++":                            false,
		"n--":                            false,
		"x := 1 // keep this, then more": false,
		"y := g( // the call goes on":    true,
		`url := "http://example.com/a"`:  false,
		"// a comment, with a comma,":    false,
		"/** Doc comment":                false,
		" * continues,":                  false,
		"*/":                             false,
		"const a = {":                    true,
		"foo();":                         false,
		"items.map(x => {":               true,
		"const double = (x) => x * 2":    false,
		"},":                             true,
	} {
		if got := ceStatementOpen(line); got != open {
			t.Errorf("%q: open %v, want %v", line, got, open)
		}
	}
}
