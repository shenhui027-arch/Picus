package knowledge

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	errDocxBroken = "文件损坏，或者不是有效的 Word 文档（.docx）"
	errDocxOLE    = "这看起来是旧版 Word（.doc）文件或设了密码的文档，请在 Word 里另存为不加密的 .docx 后再导入"
	errDocxHuge   = "这份 Word 文档的内容太大，无法解析，请拆分后再导入"

	// maxDocxPartBytes caps the decompressed size of word/document.xml (zip bomb guard).
	maxDocxPartBytes = 64 << 20
	// maxDocxAuxBytes caps styles.xml and numbering.xml; larger ones are ignored.
	maxDocxAuxBytes = 16 << 20

	errDocxDeep = "文档结构过于复杂（嵌套超过 100 层），无法导入"
	// maxDocxNesting bounds the nesting of the structures parsed recursively (content
	// controls, tracked changes, hyperlinks, fields, nested tables …). Deeper input would
	// otherwise overflow the goroutine stack, which is a fatal error recover cannot catch.
	maxDocxNesting = 100
	// maxDocxXMLDepth bounds raw element depth for every XML part, including subtrees that
	// are skipped; the XML decoder keeps a record per open element.
	maxDocxXMLDepth = 1000
	// maxDocxColumns and maxDocxCells bound table sizes: a cell can claim a gridSpan, and
	// rows are padded to the widest one, so a small file could ask for billions of cells.
	// Word itself allows 63 columns.
	maxDocxColumns = 1000
	maxDocxCells   = 2 << 20
)

var (
	errDocxNesting      = errors.New("docx: nesting too deep")
	errDocxTooManyCells = errors.New("docx: table too large")
)

// docxDepthLimiter feeds an xml.Decoder raw tokens and fails once elements nest deeper
// than its limit.
type docxDepthLimiter struct {
	d     *xml.Decoder
	depth int
}

func (l *docxDepthLimiter) Token() (xml.Token, error) {
	tok, err := l.d.RawToken()
	switch tok.(type) {
	case xml.StartElement:
		if l.depth++; l.depth > maxDocxXMLDepth {
			return nil, errDocxNesting
		}
	case xml.EndElement:
		l.depth--
	}
	return tok, err
}

// newDocxDecoder returns a namespace-aware decoder over r whose element depth is limited.
func newDocxDecoder(r io.Reader) *xml.Decoder {
	return xml.NewTokenDecoder(&docxDepthLimiter{d: xml.NewDecoder(r)})
}

// enter counts one more level of recursive parsing; the returned function undoes it.
func (p *docxParser) enter() (func(), error) {
	if p.depth++; p.depth > maxDocxNesting {
		p.depth--
		return nil, errDocxNesting
	}
	return func() { p.depth-- }, nil
}

// addCells counts table cells against maxDocxCells.
func (p *docxParser) addCells(n int) error {
	if p.cells += n; p.cells > maxDocxCells {
		return errDocxTooManyCells
	}
	return nil
}

// docxToMarkdown converts a Word document into Markdown: headings, paragraphs, lists and tables.
func docxToMarkdown(data []byte) (md string, err error) {
	defer func() {
		if r := recover(); r != nil {
			md, err = "", userErrorf(errDocxBroken)
		}
	}()

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		if bytes.HasPrefix(data, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) {
			return "", userErrorf(errDocxOLE)
		}
		return "", userErrorf(errDocxBroken)
	}
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[f.Name] = f
	}

	mainPart := "word/document.xml"
	if files[mainPart] == nil {
		mainPart = mainPartFromRels(files)
	}
	docFile := files[mainPart]
	if docFile == nil {
		return "", userErrorf(errDocxBroken)
	}
	dir := path.Dir(mainPart)

	p := &docxParser{styles: map[string]*docxStyle{}, numbering: docxNumbering{}, counters: map[string][]int{}}
	if b, err := readZipPart(files[dir+"/styles.xml"], maxDocxAuxBytes); err == nil && b != nil {
		p.styles = parseDocxStyles(b)
	}
	if b, err := readZipPart(files[dir+"/numbering.xml"], maxDocxAuxBytes); err == nil && b != nil {
		p.numbering = parseDocxNumbering(b)
	}

	rc, err := docFile.Open()
	if err != nil {
		return "", userErrorf(errDocxBroken)
	}
	defer rc.Close()
	lr := &io.LimitedReader{R: rc, N: maxDocxPartBytes + 1}
	if err := p.parseDocument(newDocxDecoder(lr)); err != nil {
		switch {
		case errors.Is(err, errDocxNesting):
			return "", userErrorf(errDocxDeep)
		case errors.Is(err, errDocxTooManyCells):
			return "", userErrorf(errDocxHuge)
		}
		if lr.N <= 0 {
			return "", userErrorf(errDocxHuge)
		}
		return "", userErrorf(errDocxBroken)
	}
	if lr.N <= 0 {
		return "", userErrorf(errDocxHuge)
	}
	return renderDocx(p.blocks), nil
}

// mainPartFromRels finds the main document part through _rels/.rels, for packages that do not
// use the conventional word/document.xml name. It returns "" when there is none.
func mainPartFromRels(files map[string]*zip.File) string {
	b, err := readZipPart(files["_rels/.rels"], 1<<20)
	if err != nil || b == nil {
		return ""
	}
	d := newDocxDecoder(bytes.NewReader(b))
	for {
		tok, err := d.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			if strings.HasSuffix(docxAttr(se, "Type"), "/officeDocument") {
				return strings.TrimPrefix(docxAttr(se, "Target"), "/")
			}
		}
	}
}

// readZipPart reads a whole zip entry, refusing entries that decompress beyond limit.
// A nil file yields (nil, nil).
func readZipPart(f *zip.File, limit int64) ([]byte, error) {
	if f == nil {
		return nil, nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("part too large")
	}
	return b, nil
}

// ---- styles and numbering ----

type docxStyle struct {
	name    string
	basedOn string
	outline int // 0-based outline level, -1 when unset
	numID   string
	ilvl    int // -1 when unset
}

// docxNumbering answers "is this list level ordered?" from numbering.xml.
type docxNumbering map[string]map[int]bool // numId -> ilvl -> ordered

func docxAttr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func parseDocxStyles(b []byte) map[string]*docxStyle {
	styles := map[string]*docxStyle{}
	d := newDocxDecoder(bytes.NewReader(b))
	var stack []string
	var cur *docxStyle
	for {
		tok, err := d.Token()
		if err != nil {
			break // a damaged styles part only costs us the style information
		}
		switch t := tok.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			stack = append(stack, t.Name.Local)
			switch t.Name.Local {
			case "style":
				if id := docxAttr(t, "styleId"); id != "" {
					cur = &docxStyle{outline: -1, ilvl: -1}
					styles[id] = cur
				}
			case "name":
				if cur != nil && parent == "style" {
					cur.name = docxAttr(t, "val")
				}
			case "basedOn":
				if cur != nil && parent == "style" {
					cur.basedOn = docxAttr(t, "val")
				}
			case "outlineLvl":
				if cur != nil && parent == "pPr" {
					if n, err := strconv.Atoi(docxAttr(t, "val")); err == nil {
						cur.outline = n
					}
				}
			case "numId":
				if cur != nil && parent == "numPr" {
					cur.numID = docxAttr(t, "val")
				}
			case "ilvl":
				if cur != nil && parent == "numPr" {
					if n, err := strconv.Atoi(docxAttr(t, "val")); err == nil {
						cur.ilvl = n
					}
				}
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			if t.Name.Local == "style" {
				cur = nil
			}
		}
	}
	return styles
}

func parseDocxNumbering(b []byte) docxNumbering {
	abstract := map[string]map[int]bool{}
	nums := map[string]string{}
	d := newDocxDecoder(bytes.NewReader(b))
	var stack []string
	var absID, numID string
	lvl := -1
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			stack = append(stack, t.Name.Local)
			switch t.Name.Local {
			case "abstractNum":
				absID = docxAttr(t, "abstractNumId")
				abstract[absID] = map[int]bool{}
			case "lvl":
				if absID != "" {
					n, err := strconv.Atoi(docxAttr(t, "ilvl"))
					if err != nil {
						n = -1
					}
					lvl = n
				}
			case "numFmt":
				if absID != "" && lvl >= 0 && parent == "lvl" {
					f := docxAttr(t, "val")
					abstract[absID][lvl] = f != "bullet" && f != "none"
				}
			case "num":
				numID = docxAttr(t, "numId")
			case "abstractNumId":
				if numID != "" && parent == "num" {
					nums[numID] = docxAttr(t, "val")
				}
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			switch t.Name.Local {
			case "abstractNum":
				absID, lvl = "", -1
			case "lvl":
				lvl = -1
			case "num":
				numID = ""
			}
		}
	}
	out := docxNumbering{}
	for n, a := range nums {
		out[n] = abstract[a]
	}
	return out
}

func (n docxNumbering) ordered(numID string, ilvl int) bool {
	return n[numID][ilvl]
}

var (
	headingNameRE = regexp.MustCompile(`^(?:heading|标题)([1-9])$`)
	codeStyleName = map[string]bool{
		"sourcecode": true, "code": true, "代码": true, "代码块": true,
		"htmlpreformatted": true, "preformattedtext": true,
	}
	quoteStyleName = map[string]bool{"blocktext": true, "quote": true, "引用": true}
	tocNameRE      = regexp.MustCompile(`^(?:toc|目录)[1-9]$`)
	monoFonts      = map[string]bool{
		"consolas": true, "courier new": true, "courier": true, "menlo": true, "monaco": true,
		"lucida console": true, "source code pro": true, "dejavu sans mono": true, "cascadia code": true,
		"cascadia mono": true, "fira code": true, "jetbrains mono": true,
	}
)

func docxNormStyleName(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
}

// docx_chain returns the style and its ancestors (nearest first). An unknown style ID is treated as
// a style named after the ID, which covers files without a styles part.
func docxChain(styles map[string]*docxStyle, id string) []*docxStyle {
	var out []*docxStyle
	seen := map[string]bool{}
	for id != "" && !seen[id] && len(out) < 12 {
		seen[id] = true
		s := styles[id]
		if s == nil {
			s = &docxStyle{name: id, outline: -1, ilvl: -1}
		}
		out = append(out, s)
		id = s.basedOn
	}
	return out
}

func headingLevelOf(styles map[string]*docxStyle, id string) int {
	for _, s := range docxChain(styles, id) {
		n := docxNormStyleName(s.name)
		if m := headingNameRE.FindStringSubmatch(n); m != nil {
			l, _ := strconv.Atoi(m[1])
			return min(l, 6)
		}
		if n == "title" || n == "标题" {
			return 1
		}
		if s.outline >= 0 && s.outline <= 5 {
			return s.outline + 1
		}
	}
	return 0
}

func styleNameMatches(styles map[string]*docxStyle, id string, set map[string]bool, re *regexp.Regexp) bool {
	for _, s := range docxChain(styles, id) {
		n := docxNormStyleName(s.name)
		if set != nil && set[n] || re != nil && re.MatchString(n) {
			return true
		}
	}
	return false
}

func styleNum(styles map[string]*docxStyle, id string) (numID string, ilvl int) {
	ilvl = -1
	for _, s := range docxChain(styles, id) {
		if numID == "" {
			numID = s.numID
		}
		if ilvl < 0 {
			ilvl = s.ilvl
		}
	}
	return numID, ilvl
}

// ---- document parsing ----

type docxPiece struct {
	text string
	bold bool
	code bool
}

type docxPara struct {
	styleID  string
	numID    string // direct numbering, "0" disables
	ilvl     int    // -1 when not given
	outline  int    // -1 when not given
	pieces   []docxPiece
	hasNumPr bool
}

type docxBlockKind int

const (
	blockPara docxBlockKind = iota
	blockHeading
	blockList
	blockCode
	blockQuote
	blockTable
)

type docxBlock struct {
	kind    docxBlockKind
	level   int  // heading level or list nesting level
	ordered bool // list items
	number  int  // list item number when ordered
	text    string
	rows    [][]string // tables
	indent  int        // list items: columns before the marker
	marker  string
	lines   []string // code blocks: one entry per paragraph
}

type docxParser struct {
	styles    map[string]*docxStyle
	numbering docxNumbering
	counters  map[string][]int // numId -> counter per level
	widths    map[int]int      // marker width of the latest list item per level
	blocks    []docxBlock
	depth     int // current recursion depth, see enter
	cells     int // table cells so far, see addCells
}

// docx_each calls fn for every child element of the element whose start tag was just read, up to its
// end tag. fn must consume the child completely (recurse into it or call d.Skip()).
func docxEach(d *xml.Decoder, fn func(xml.StartElement) error) error {
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := fn(t); err != nil {
				return err
			}
		case xml.EndElement:
			return nil
		}
	}
}

func (p *docxParser) parseDocument(d *xml.Decoder) error {
	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local != "document" {
			return errors.New("not a wordprocessing document")
		}
		return docxEach(d, func(c xml.StartElement) error {
			if c.Name.Local == "body" {
				return p.parseBlocks(d)
			}
			return d.Skip()
		})
	}
}

// parseBlocks reads block-level content (body, content controls, tracked insertions).
func (p *docxParser) parseBlocks(d *xml.Decoder) error {
	leave, err := p.enter()
	if err != nil {
		return err
	}
	defer leave()
	return docxEach(d, func(c xml.StartElement) error {
		switch c.Name.Local {
		case "p":
			para, err := p.parseParagraph(d)
			if err != nil {
				return err
			}
			p.addParagraph(para)
			return nil
		case "tbl":
			rows, err := p.parseTable(d)
			if err != nil {
				return err
			}
			if len(rows) > 0 {
				p.blocks = append(p.blocks, docxBlock{kind: blockTable, rows: rows})
			}
			return nil
		case "sdt", "sdtContent", "customXml", "ins", "moveTo":
			return p.parseBlocks(d)
		default:
			return d.Skip()
		}
	})
}

func (p *docxParser) parseParagraph(d *xml.Decoder) (*docxPara, error) {
	para := &docxPara{ilvl: -1, outline: -1}
	err := p.parseInline(d, para)
	return para, err
}

// parseInline reads the children of a paragraph or of an inline wrapper such as a hyperlink.
func (p *docxParser) parseInline(d *xml.Decoder, para *docxPara) error {
	leave, err := p.enter()
	if err != nil {
		return err
	}
	defer leave()
	return docxEach(d, func(c xml.StartElement) error {
		switch c.Name.Local {
		case "pPr":
			return p.parsePPr(d, para)
		case "r":
			return p.parseRun(d, para)
		case "hyperlink", "ins", "moveTo", "smartTag", "fldSimple", "sdt", "sdtContent", "customXml", "bdo", "dir":
			return p.parseInline(d, para)
		default: // deleted text, bookmarks, comments, drawings ...
			return d.Skip()
		}
	})
}

func (p *docxParser) parsePPr(d *xml.Decoder, para *docxPara) error {
	return docxEach(d, func(c xml.StartElement) error {
		switch c.Name.Local {
		case "pStyle":
			para.styleID = docxAttr(c, "val")
		case "outlineLvl":
			if n, err := strconv.Atoi(docxAttr(c, "val")); err == nil {
				para.outline = n
			}
		case "numPr":
			para.hasNumPr = true
			return docxEach(d, func(n xml.StartElement) error {
				switch n.Name.Local {
				case "ilvl":
					if v, err := strconv.Atoi(docxAttr(n, "val")); err == nil {
						para.ilvl = v
					}
				case "numId":
					para.numID = docxAttr(n, "val")
				}
				return d.Skip()
			})
		}
		return d.Skip()
	})
}

func (p *docxParser) parseRun(d *xml.Decoder, para *docxPara) error {
	var bold, code, hidden bool
	var text strings.Builder
	err := docxEach(d, func(c xml.StartElement) error {
		switch c.Name.Local {
		case "rPr":
			return docxEach(d, func(r xml.StartElement) error {
				switch r.Name.Local {
				case "b":
					v := strings.ToLower(docxAttr(r, "val"))
					bold = v != "0" && v != "false" && v != "off"
				case "vanish":
					hidden = true
				case "rStyle":
					id := docxAttr(r, "val")
					for _, s := range docxChain(p.styles, id) {
						switch n := docxNormStyleName(s.name); {
						case n == "strong" || n == "bold":
							bold = true
						case n == "verbatimchar" || strings.Contains(n, "code") || n == "代码":
							code = true
						}
					}
				case "rFonts":
					if monoFonts[strings.ToLower(docxAttr(r, "ascii"))] {
						code = true
					}
				}
				return d.Skip()
			})
		case "t":
			var s string
			if err := d.DecodeElement(&s, &c); err != nil {
				return err
			}
			text.WriteString(s)
			return nil
		case "tab", "ptab":
			text.WriteByte('\t')
		case "br", "cr":
			if t := docxAttr(c, "type"); t == "" || t == "textWrapping" {
				text.WriteByte('\n')
			}
		case "noBreakHyphen":
			text.WriteByte('-')
		}
		return d.Skip()
	})
	if err != nil {
		return err
	}
	if !hidden && text.Len() > 0 {
		para.pieces = append(para.pieces, docxPiece{text: text.String(), bold: bold, code: code})
	}
	return nil
}

// parseTable returns the table as rows of single-line cell text; merged cells become empty cells.
func (p *docxParser) parseTable(d *xml.Decoder) ([][]string, error) {
	leave, err := p.enter()
	if err != nil {
		return nil, err
	}
	defer leave()
	var rows [][]string
	err = docxEach(d, func(c xml.StartElement) error {
		if c.Name.Local != "tr" {
			return d.Skip()
		}
		var row []string
		err := docxEach(d, func(tc xml.StartElement) error {
			switch tc.Name.Local {
			case "tc":
				text, span, cont, err := p.parseCell(d)
				if err != nil {
					return err
				}
				if cont {
					text = ""
				}
				if len(row)+span > maxDocxColumns {
					return errDocxTooManyCells
				}
				if err := p.addCells(span); err != nil {
					return err
				}
				row = append(row, text)
				for i := 1; i < span; i++ {
					row = append(row, "")
				}
				return nil
			default:
				return d.Skip()
			}
		})
		if err != nil {
			return err
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	width, have := 0, 0
	for _, r := range rows {
		width = max(width, len(r))
		have += len(r)
	}
	if err := p.addCells(len(rows)*width - have); err != nil { // the padding below
		return nil, err
	}
	for i, r := range rows {
		for len(r) < width {
			r = append(r, "")
		}
		rows[i] = r
	}
	return rows, nil
}

func (p *docxParser) parseCell(d *xml.Decoder) (text string, span int, vmergeContinue bool, err error) {
	span = 1
	var parts []string
	err = docxEach(d, func(c xml.StartElement) error {
		switch c.Name.Local {
		case "tcPr":
			return docxEach(d, func(r xml.StartElement) error {
				switch r.Name.Local {
				case "gridSpan":
					if n, err := strconv.Atoi(docxAttr(r, "val")); err == nil && n > 1 && n < 1000 {
						span = n
					}
				case "vMerge":
					vmergeContinue = docxAttr(r, "val") != "restart"
				}
				return d.Skip()
			})
		case "p":
			para, err := p.parseParagraph(d)
			if err != nil {
				return err
			}
			if s := renderInline(para.pieces, inlineCell); s != "" {
				parts = append(parts, s)
			}
			return nil
		case "tbl": // nested table: keep its text, flattened
			rows, err := p.parseTable(d)
			if err != nil {
				return err
			}
			for _, r := range rows {
				for _, cell := range r {
					if cell != "" {
						parts = append(parts, cell)
					}
				}
			}
			return nil
		}
		return d.Skip()
	})
	return strings.Join(parts, " "), span, vmergeContinue, err
}

// addParagraph classifies a parsed paragraph and appends the resulting block.
func (p *docxParser) addParagraph(para *docxPara) {
	if styleNameMatches(p.styles, para.styleID, nil, tocNameRE) {
		return
	}

	level := 0
	if para.outline >= 0 && para.outline <= 5 {
		level = para.outline + 1
	} else if para.outline < 0 {
		level = headingLevelOf(p.styles, para.styleID)
	}
	if level > 0 {
		if text := renderInline(para.pieces, inlineHeading); text != "" {
			p.blocks = append(p.blocks, docxBlock{kind: blockHeading, level: level, text: text})
		}
		return
	}

	numID, ilvl := para.numID, para.ilvl
	sNum, sLvl := styleNum(p.styles, para.styleID)
	if numID == "" {
		numID = sNum
	}
	if ilvl < 0 {
		ilvl = sLvl
	}
	isList := numID != "" && numID != "0"

	if styleNameMatches(p.styles, para.styleID, codeStyleName, nil) || docxAllCode(para.pieces) && !isList {
		raw := docxRawText(para.pieces)
		if strings.TrimSpace(raw) == "" {
			return
		}
		if n := len(p.blocks); n > 0 && p.blocks[n-1].kind == blockCode {
			p.blocks[n-1].lines = append(p.blocks[n-1].lines, raw) // joined when rendering
		} else {
			p.blocks = append(p.blocks, docxBlock{kind: blockCode, lines: []string{raw}})
		}
		return
	}

	text := renderInline(para.pieces, inlineBody)
	if text == "" {
		return
	}

	if isList {
		if ilvl < 0 {
			ilvl = 0
		}
		p.blocks = append(p.blocks, p.listItem(numID, ilvl, text))
		return
	}

	if styleNameMatches(p.styles, para.styleID, quoteStyleName, nil) {
		p.blocks = append(p.blocks, docxBlock{kind: blockQuote, text: text})
		return
	}
	p.blocks = append(p.blocks, docxBlock{kind: blockPara, text: text})
}

// allCode reports whether a paragraph consists only of monospaced runs (a pasted command).
func docxAllCode(pieces []docxPiece) bool {
	if len(pieces) == 0 {
		return false
	}
	for _, pc := range pieces {
		if !pc.code && strings.TrimSpace(pc.text) != "" {
			return false
		}
	}
	return true
}

func docxRawText(pieces []docxPiece) string {
	var sb strings.Builder
	for _, pc := range pieces {
		sb.WriteString(pc.text)
	}
	return strings.TrimRight(strings.ReplaceAll(sb.String(), " ", " "), " \t\n")
}

func (p *docxParser) listItem(numID string, ilvl int, text string) docxBlock {
	if p.widths == nil {
		p.widths = map[int]int{}
	}
	ilvl = min(ilvl, 8)
	ordered := p.numbering.ordered(numID, ilvl)

	cs := p.counters[numID]
	for len(cs) <= ilvl {
		cs = append(cs, 0)
	}
	cs[ilvl]++
	for i := ilvl + 1; i < len(cs); i++ {
		cs[i] = 0
	}
	p.counters[numID] = cs

	marker := "- "
	if ordered {
		marker = strconv.Itoa(cs[ilvl]) + ". "
	}
	indent := 0
	for l := 0; l < ilvl; l++ {
		w, ok := p.widths[l]
		if !ok {
			w = 2
		}
		indent += w
	}
	p.widths[ilvl] = len(marker)
	for l := range p.widths {
		if l > ilvl {
			delete(p.widths, l)
		}
	}
	return docxBlock{kind: blockList, level: ilvl, ordered: ordered, number: cs[ilvl], text: text, indent: indent, marker: marker}
}

// ---- Markdown rendering ----

type docxInlineMode int

const (
	inlineBody    docxInlineMode = iota // may contain hard line breaks
	inlineHeading                       // single line, no emphasis
	inlineCell                          // single line, pipes escaped
)

// renderInline turns runs into Markdown inline text.
func renderInline(pieces []docxPiece, mode docxInlineMode) string {
	// Merge neighbours with the same formatting (collected first, then joined once: appending
	// to a string run by run is quadratic in a paragraph of many runs).
	var segs []docxPiece
	var texts [][]string
	for _, pc := range pieces {
		pc.text = strings.ReplaceAll(pc.text, " ", " ")
		if mode != inlineBody {
			pc.text = strings.ReplaceAll(pc.text, "\n", " ")
		}
		if mode == inlineHeading {
			pc.bold = false
		}
		if n := len(segs); n > 0 && segs[n-1].bold == pc.bold && segs[n-1].code == pc.code {
			texts[n-1] = append(texts[n-1], pc.text)
		} else {
			segs = append(segs, pc)
			texts = append(texts, []string{pc.text})
		}
	}
	for i := range segs {
		segs[i].text = strings.Join(texts[i], "")
	}

	var out strings.Builder
	var prev rune
	lineStart := mode == inlineBody
	for i, s := range segs {
		var next rune
		if i+1 < len(segs) {
			next, _ = docxFirstRune(segs[i+1].text)
		}
		var piece string
		switch {
		case s.code:
			piece = docxCodeSpan(s.text, mode == inlineCell)
		default:
			text := strings.ReplaceAll(s.text, "\t", " ")
			if s.bold {
				lead, core, trail := docxSplitSpaces(text)
				if core == "" {
					piece = text
				} else {
					piece = lead + "**" + docxEscapeMarkdown(core, 0, 0, false) + "**" + trail
				}
			} else {
				piece = docxEscapeMarkdown(text, prev, next, lineStart)
			}
		}
		out.WriteString(piece)
		if r, ok := docxLastRune(s.text); ok {
			prev = r
			lineStart = r == '\n'
		}
	}

	s := out.String()
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	// Drop blank lines at both ends (leading/trailing line breaks in Word).
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if mode == inlineBody {
		return strings.Join(lines, "\\\n")
	}
	return strings.Join(lines, " ")
}

func docxFirstRune(s string) (rune, bool) {
	for _, r := range s {
		return r, true
	}
	return 0, false
}

func docxLastRune(s string) (rune, bool) {
	rs := []rune(s)
	if len(rs) == 0 {
		return 0, false
	}
	return rs[len(rs)-1], true
}

func docxSplitSpaces(s string) (lead, core, trail string) {
	core = strings.TrimLeft(s, " \t\n")
	lead = s[:len(s)-len(core)]
	t := strings.TrimRight(core, " \t\n")
	trail = core[len(t):]
	return lead, t, trail
}

// docx_codeSpan renders an inline code span, choosing a backtick fence that the content cannot close.
func docxCodeSpan(s string, inTable bool) string {
	s = strings.TrimSpace(strings.NewReplacer("\n", " ", "\t", " ").Replace(s))
	if s == "" {
		return ""
	}
	if inTable {
		s = strings.ReplaceAll(s, "|", `\|`)
	}
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + s + fence
}

func mdWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

var docxEntityRE = regexp.MustCompile(`^&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)

// docx_escapeMarkdown escapes characters that Markdown would otherwise interpret. prev and next are
// the neighbouring characters outside s (0 when none); lineStart says s begins a line.
// Underscores between two letters or digits stay as they are: CommonMark does not treat them as
// emphasis there, and identifiers such as max_connections must stay searchable.
func docxEscapeMarkdown(s string, prev, next rune, lineStart bool) string {
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		p, n := prev, next
		if i > 0 {
			p = rs[i-1]
		}
		if i+1 < len(rs) {
			n = rs[i+1]
		}
		atStart := (i == 0 && lineStart) || (i > 0 && rs[i-1] == '\n')
		eol := func(c rune) bool { return c == 0 || c == '\n' || c == ' ' || c == '\t' }

		switch r {
		case '\\', '*', '`', '[', ']', '<', '>', '|', '#', '~':
			b.WriteByte('\\')
		case '_':
			if !(mdWordRune(p) && mdWordRune(n)) {
				b.WriteByte('\\')
			}
		case '-', '+':
			if atStart && (eol(n) || n == '-') {
				b.WriteByte('\\')
			}
		case '=':
			if atStart {
				b.WriteByte('\\')
			}
		case '.', ')':
			if eol(n) && i > 0 {
				j := i - 1
				for j >= 0 && rs[j] >= '0' && rs[j] <= '9' {
					j--
				}
				digits := i - 1 - j
				if digits >= 1 && digits <= 9 && (j >= 0 && rs[j] == '\n' || j < 0 && lineStart) {
					b.WriteByte('\\')
				}
			}
		case '&':
			// An entity is at most 34 characters; matching the whole rest of the text at every
			// '&' would be quadratic.
			if docxEntityRE.MatchString(string(rs[i:min(i+40, len(rs))])) {
				b.WriteByte('\\')
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

func renderDocx(blocks []docxBlock) string {
	var out strings.Builder
	for i, blk := range blocks {
		if i > 0 {
			prev := blocks[i-1]
			switch {
			case prev.kind == blockList && blk.kind == blockList:
				out.WriteString("\n")
			case prev.kind == blockQuote && blk.kind == blockQuote:
				out.WriteString("\n>\n")
			default:
				out.WriteString("\n\n")
			}
		}
		switch blk.kind {
		case blockHeading:
			out.WriteString(strings.Repeat("#", blk.level) + " " + blk.text)
		case blockList:
			pad := strings.Repeat(" ", blk.indent)
			cont := pad + strings.Repeat(" ", len(blk.marker))
			out.WriteString(pad + blk.marker + strings.ReplaceAll(blk.text, "\n", "\n"+cont))
		case blockCode:
			text := strings.Join(blk.lines, "\n")
			// A fence longer than any backtick run in the text (computed in one pass; growing
			// the fence until it no longer occurs is quadratic for a long run).
			longest, run := 0, 0
			for i := 0; i < len(text); i++ {
				if text[i] == '`' {
					run++
					longest = max(longest, run)
				} else {
					run = 0
				}
			}
			fence := strings.Repeat("`", max(3, longest+1))
			out.WriteString(fence + "\n" + text + "\n" + fence)
		case blockQuote:
			out.WriteString("> " + strings.ReplaceAll(blk.text, "\n", "\n> "))
		case blockTable:
			docxWriteTable(&out, blk.rows)
		default:
			out.WriteString(blk.text)
		}
	}
	if out.Len() == 0 {
		return ""
	}
	out.WriteString("\n")
	return out.String()
}

func docxWriteTable(out *strings.Builder, rows [][]string) {
	var tb strings.Builder
	writeRow := func(r []string) {
		tb.WriteString("|")
		for _, c := range r {
			tb.WriteString(" " + c + " |")
		}
		tb.WriteString("\n")
	}
	writeRow(rows[0])
	tb.WriteString("|" + strings.Repeat(" --- |", len(rows[0])) + "\n")
	for _, r := range rows[1:] {
		writeRow(r)
	}
	// The caller adds the separator before the next block.
	out.WriteString(strings.TrimSuffix(tb.String(), "\n"))
}
