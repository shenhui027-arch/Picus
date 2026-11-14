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
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
	Docs, Chunks, Empty       int
	Short                     int   // pieces of a section (cut by length) with less than shortChunkTokens
	ShortWhole                int   // whole sections that are that short: units of meaning, reported apart
	Tokens                    []int `json:"-"`
	TokensP10P50P90Max        [4]int
	RealTokensP50P90Max       [4]int `json:",omitempty"`
	OverCap, OverEmbed        int    // by real tokens when a tokenizer is given, else by estimate
	OverRerank                int
	RerankTokensCut           int // tokens of passages the reranker never sees
	Cuts, MidLineCuts         int // cuts between consecutive chunks of one section, and those inside a line
	MidSentenceCuts           int
	Elements                  map[string]*elementCount
	IntroApart                int
	PageBreaks, PageBreaksCut int // paragraphs across a page break, and those whose halves are in two chunks
	CodeCuts, CodeCutsMidStmt int
	Unmatched                 int // element parts not found in any chunk (the chunker rewrote them)
	ParseErrors               int
	real                      []int
}

type elementCount struct{ Total, Cut, HeaderMissing int }

type chunkExample struct{ Group, File, Kind, Before, After string }

func TestChunkIntegrity(t *testing.T) {
	root := os.Getenv("CHUNKEVAL_DOCS")
	if root == "" {
		t.Skip("CHUNKEVAL_DOCS not set")
	}
	tokenizer := os.Getenv("CHUNKEVAL_TOKENIZE")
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
		chunks := make([]chunk, len(parsed.Chunks))
		for i, c := range parsed.Chunks {
			chunks[i] = chunk{heading: c.Heading, level: c.Level, section: c.Section, content: c.Content, continues: c.Continues, glue: c.Glue}
		}
		title := firstNonEmpty(parsed.Title, filepath.Base(file))
		measureChunks(g, title, chunks, tokenizer)
		for i := 1; i < len(chunks); i++ {
			if !chunks[i].continues {
				continue
			}
			g.Cuts++
			midLine := !strings.Contains(chunks[i].glue, "\n")
			if midLine {
				g.MidLineCuts++
			}
			if midLine && !ceEndsSentence(chunks[i-1].content) {
				g.MidSentenceCuts++
				example(sealed, chunkExample{name, file, "mid_sentence", ceTail(chunks[i-1].content), ceHead(chunks[i].content)})
			}
		}
		normalized := make([]string, len(chunks))
		for i, c := range chunks {
			normalized[i] = ceNormalize(c.content)
		}
		switch format {
		case "markdown", "docx":
			// Elements come in document order, and so do the chunks: each element is looked for from
			// where the one before it was found, so a repeated header or command line is not taken
			// from an earlier chunk.
			docCursor := 0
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
			pages, err := pdfPages(data)
			if err != nil {
				return
			}
			var kept []string
			for _, p := range pages {
				if p = strings.TrimSpace(p); p != "" {
					kept = append(kept, p)
				}
			}
			for i := 0; i+1 < len(kept); i++ {
				if ceEndsSentence(kept[i]) {
					continue
				}
				g.PageBreaks++
				tail, head := ceNormalize(ceTail(kept[i])), ceNormalize(ceHead(kept[i+1]))
				a, b := ceFind(normalized, tail, 0), ceFind(normalized, head, 0)
				if a >= 0 && b >= 0 && a != b {
					g.PageBreaksCut++
					example(sealed, chunkExample{name, file, "page_break_cut", ceTail(kept[i]), ceHead(kept[i+1])})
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
			for i := 1; i < len(split.chunks); i++ {
				if !split.chunks[i].continues {
					continue
				}
				g.CodeCuts++
				lines := strings.Split(strings.TrimRight(split.chunks[i-1].content, "\n"), "\n")
				last := strings.TrimSpace(lines[len(lines)-1])
				if last != "" && !strings.HasSuffix(last, "}") && !strings.HasSuffix(last, ";") && !strings.HasSuffix(last, ")") {
					g.CodeCutsMidStmt++
					example(false, chunkExample{"开发集-代码", rel, "code_mid_statement", ceTail(split.chunks[i-1].content), ceHead(split.chunks[i].content)})
				}
			}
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
	out, _ := json.MarshalIndent(map[string]any{"groups": groups, "examples": examples, "real_tokens": tokenizer != ""}, "", " ")
	if path := os.Getenv("CHUNKEVAL_OUT"); path != "" {
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%s", out)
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
			if c.continues || (i+1 < len(chunks) && chunks[i+1].continues) {
				g.Short++
			} else {
				g.ShortWhole++
			}
		}
		input := embedInput(title, paths[i], c.content)
		tokens := estimateTokens(input)
		g.Tokens = append(g.Tokens, tokens)
		if tokenizer != "" {
			if real, err := ceTokenize(tokenizer, input); err == nil {
				tokens = real
				g.real = append(g.real, real)
			}
		}
		if tokens > chunkTokenCap {
			g.OverCap++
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
}

// markdownElements lists the tables, lists and code blocks of a Markdown body with the text of
// their parts, as the chunks show them (table rows as "cell | cell").
func markdownElements(body string) []sourceElement {
	src := []byte(body)
	doc := markdown.Parser().Parse(text.NewReader(src))
	var out []sourceElement
	var previous ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		var el sourceElement
		switch n := n.(type) {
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
		if len(el.units) > 1 {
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

func ceTokenize(url, content string) (int, error) {
	body, _ := json.Marshal(map[string]any{"content": content, "add_special": false})
	resp, err := http.Post(strings.TrimRight(url, "/")+"/tokenize", "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var out struct {
		Tokens []any `json:"tokens"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	return len(out.Tokens), nil
}
