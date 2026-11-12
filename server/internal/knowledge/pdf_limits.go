package knowledge

import (
	"io"
	"regexp"
	"strconv"

	"github.com/ledongthuc/pdf"
)

// Cheap up-front checks against small PDFs that would make the parser loop or allocate
// without bound. The PDF library trusts the file: it follows /Kids and /Parent without cycle
// checks, believes /Count, inflates streams without a size limit and allocates predictor
// buffers from /Columns. Those are checked here; the remaining cost of a stream within the
// size limits (such as a long run of operands, which the library keeps on its stack) is
// bounded by the parse worker's timeout and memory limit.

const (
	errPDFTooManyPages = "PDF 超过 2000 页，请拆分后再导入"
	errPDFTooComplex   = "这份 PDF 的页面内容过大或结构异常，无法解析，请拆分或重新导出后再导入"

	maxPDFPages = 2000
	// maxPDFTreeDepth bounds page tree depth; real trees are a handful of levels deep, and any
	// cycle in /Kids or /Parent runs into it.
	maxPDFTreeDepth = 64
	// maxPDFTreeNodes bounds the page tree nodes visited (pages, intermediate nodes and
	// skipped entries), so a DAG that repeats subtrees cannot multiply the work.
	maxPDFTreeNodes = maxPDFPages + 20000

	// maxPDFPageContent caps the decompressed content streams of one page, and
	// maxPDFDocDecoded everything decompressed for the document (content and ToUnicode).
	// Real pages have content streams of tens to hundreds of KiB.
	maxPDFPageContent = 16 << 20
	maxPDFDocDecoded  = 128 << 20
	// maxPDFPageText and maxPDFDocText cap the extracted text. A ToUnicode entry can map one
	// byte to a long string, so text can be larger than the content stream.
	maxPDFPageText = 5 << 20
	maxPDFDocText  = 64 << 20
	// maxPDFFontsPerPage and maxPDFDifferences bound per-font work; the library's
	// /Differences decoder scans the whole array for every byte.
	maxPDFFontsPerPage = 1000
	maxPDFDifferences  = 1024
	// maxPDFColumns caps the /Columns of a predictor: the library allocates two buffers of
	// that size per stream it decodes.
	maxPDFColumns = 1 << 20
)

// pdfLimitError is raised as a panic value when a limit is exceeded; pdfPages turns it into
// a userError with its message.
type pdfLimitError struct{ message string }

func (e *pdfLimitError) Error() string { return e.message }

func pdfLimit(message string) { panic(&pdfLimitError{message}) }

var pdfColumnsRE = regexp.MustCompile(`/Columns\s*(\d+)`)

// checkPDFColumns rejects files that ask for absurd predictor rows anywhere in their
// uncompressed bytes (xref and object stream dictionaries are read before any of our checks).
func checkPDFColumns(data []byte) bool {
	for _, m := range pdfColumnsRE.FindAllSubmatch(data, -1) {
		if n, err := strconv.ParseInt(string(m[1]), 10, 64); err != nil || n > maxPDFColumns {
			return false
		}
	}
	return true
}

// pdfPageList walks the page tree and returns the page objects in order. It panics with
// errPDFBroken for cycles and malformed trees, and with errPDFTooManyPages past the limit.
func pdfPageList(reader *pdf.Reader) []pdf.Page {
	root := reader.Trailer().Key("Root").Key("Pages")
	if root.Kind() != pdf.Dict {
		pdfLimit(errPDFBroken)
	}
	declared := int64(-1)
	if c := root.Key("Count"); c.Kind() == pdf.Integer && c.Int64() >= 0 {
		declared = c.Int64()
	}
	var pages []pdf.Page
	nodes := 0
	var walk func(node pdf.Value, depth int)
	walk = func(node pdf.Value, depth int) {
		if depth > maxPDFTreeDepth {
			pdfLimit(errPDFBroken)
		}
		kids := node.Key("Kids")
		for i := 0; i < kids.Len(); i++ {
			if nodes++; nodes > maxPDFTreeNodes {
				pdfLimit(errPDFBroken)
			}
			kid := kids.Index(i)
			if kid.Kind() != pdf.Dict {
				continue
			}
			typ := kid.Key("Type").Name()
			if typ == "Pages" || typ != "Page" && kid.Key("Kids").Kind() == pdf.Array {
				walk(kid, depth+1)
				continue
			}
			if typ != "Page" && kid.Key("Contents").Kind() == pdf.Null {
				continue
			}
			// The library looks up inherited attributes by following /Parent without a limit.
			p := kid.Key("Parent")
			for steps := 0; !p.IsNull(); steps++ {
				if steps > maxPDFTreeDepth {
					pdfLimit(errPDFBroken)
				}
				p = p.Key("Parent")
			}
			pages = append(pages, pdf.Page{V: kid})
			if len(pages) > maxPDFPages {
				if declared < 0 || declared > maxPDFPages {
					pdfLimit(errPDFTooManyPages)
				}
				return
			}
		}
	}
	walk(root, 0)
	if declared >= 0 && int64(len(pages)) > declared {
		pages = pages[:declared]
	}
	return pages
}

// pdfBudget tracks the bytes decompressed and the text extracted for one document.
type pdfBudget struct {
	decoded int64
	text    int64
}

func (b *pdfBudget) spendDecoded(n int64) {
	if b.decoded += n; b.decoded > maxPDFDocDecoded {
		pdfLimit(errPDFTooComplex)
	}
}

func (b *pdfBudget) spendText(n int) {
	if b.text += int64(n); b.text > maxPDFDocText {
		pdfLimit(errPDFTooComplex)
	}
}

// checkStreamParams rejects a stream whose predictor parameters the library would turn into a
// huge allocation (DecodeParms can be an indirect object the raw scan did not see).
func checkStreamParams(strm pdf.Value) {
	parms := strm.Key("DecodeParms")
	check := func(p pdf.Value) {
		if c := p.Key("Columns"); c.Kind() == pdf.Integer && c.Int64() > maxPDFColumns {
			pdfLimit(errPDFTooComplex)
		}
	}
	if parms.Kind() == pdf.Array {
		for i := 0; i < parms.Len() && i < 16; i++ {
			check(parms.Index(i))
		}
		return
	}
	check(parms)
}

// contentReader opens a content stream value (a stream or an array of streams) the way
// pdf.Interpret does.
func contentReader(strm pdf.Value) io.Reader {
	if strm.Kind() == pdf.Array {
		readers := make([]io.Reader, 0, min(strm.Len(), 1024))
		for i := 0; i < strm.Len(); i++ {
			if i >= 1024 {
				pdfLimit(errPDFTooComplex)
			}
			s := strm.Index(i)
			checkStreamParams(s)
			readers = append(readers, s.Reader())
		}
		return io.MultiReader(readers...)
	}
	checkStreamParams(strm)
	return strm.Reader()
}

// prescanContent decompresses a page's content once, before the library interprets it, and
// refuses it past maxPDFPageContent. The bytes are only counted: what an oversized operand
// run costs within that size is left to the parse worker's memory limit.
func prescanContent(strm pdf.Value, budget *pdfBudget) {
	if strm.Kind() == pdf.Null {
		return
	}
	n, err := io.Copy(io.Discard, io.LimitReader(contentReader(strm), maxPDFPageContent+1))
	if n > maxPDFPageContent {
		pdfLimit(errPDFTooComplex)
	}
	budget.spendDecoded(n)
	_ = err // a damaged stream is left to the library's own reading of it
}
