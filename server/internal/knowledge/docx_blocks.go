package knowledge

import (
	"encoding/xml"
	"errors"
	"strconv"
	"strings"
)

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
