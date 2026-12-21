package knowledge

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strings"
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
