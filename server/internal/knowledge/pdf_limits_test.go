package knowledge

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Regression tests for small PDFs that made the parser hang, loop or exhaust memory. All
// inputs are built here; every test has its own deadline (extWithin).

func extPDFResult(t *testing.T, d time.Duration, data []byte) (pages []string, err error) {
	t.Helper()
	extWithin(t, d, func() { pages, err = pdfPages(data) })
	return pages, err
}

// extStream is a stream object body; with flate the data is zlib-compressed.
func extStream(data string, flate bool, extra string) string {
	if flate {
		var z bytes.Buffer
		zw, _ := zlib.NewWriterLevel(&z, zlib.BestSpeed)
		_, _ = zw.Write([]byte(data))
		_ = zw.Close()
		data = z.String()
		extra += " /Filter /FlateDecode"
	}
	return fmt.Sprintf("<< /Length %d %s >>\nstream\n%s\nendstream", len(data), extra, data)
}

// extOnePagePDF builds a one-page PDF whose content stream is object 4; extra objects are
// numbered from 5, and with fonts the page's font F1 is object 5.
func extOnePagePDF(content string, fonts bool, extra ...string) []byte {
	res := "<< >>"
	if fonts {
		res = "<< /Font << /F1 5 0 R >> >>"
	}
	return extBuildPDF(append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources " + res + " /Contents 4 0 R >>",
		content,
	}, extra...), "")
}

const (
	extBroken   = "文件损坏，或者不是有效的 PDF"
	extTooLarge = "页面内容过大或结构异常"
)

func TestPDFPageTreeLimits(t *testing.T) {
	const catalog = "<< /Type /Catalog /Pages 2 0 R >>"
	page := "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>"
	kids := func(ref string, n int) string { return strings.TrimSpace(strings.Repeat(ref+" ", n)) }
	chain := []string{catalog}
	for i := 2; i < 102; i++ { // 100 nested page tree nodes
		chain = append(chain, fmt.Sprintf("<< /Type /Pages /Kids [%d 0 R] /Count 1 >>", i+1))
	}
	chain = append(chain, "<< /Type /Page /MediaBox [0 0 200 200] >>")
	cases := map[string]struct {
		objects []string
		pages   int
		err     string
	}{
		// The review's file: /Kids points back at its own node.
		"kids cycle": {objects: []string{catalog, "<< /Type /Pages /Kids [2 0 R] /Count 5 >>"}, err: extBroken},
		"kids cycle through a sibling": {objects: []string{catalog,
			"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 5 >>", page, "<< /Type /Pages /Kids [2 0 R] /Count 4 >>"}, err: extBroken},
		"parent cycle": {objects: []string{catalog,
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "<< /Type /Page /Parent 4 0 R >>", "<< /Parent 4 0 R >>"}, err: extBroken},
		"too deep": {objects: chain, err: extBroken},
		// The review's file: /Count 2000000000 with one page.
		"huge count": {objects: []string{catalog, "<< /Type /Pages /Kids [3 0 R] /Count 2000000000 >>", page}, pages: 1},
		"too many pages": {objects: []string{catalog,
			"<< /Type /Pages /Kids [" + kids("3 0 R", 2001) + "] /Count 2001 >>", page}, err: "PDF 超过 2000 页"},
		"count below kids": {objects: []string{catalog,
			"<< /Type /Pages /Kids [" + kids("3 0 R", 5000) + "] /Count 3 >>", page}, err: "PDF 超过 2000 页"},
		// A /Count that understates the pages does not drop the ones it leaves out.
		"count below a few kids": {objects: []string{catalog, "<< /Type /Pages /Kids [3 0 R 3 0 R 3 0 R] /Count 1 >>", page}, pages: 3},
		"repeated subtrees": {objects: []string{catalog,
			"<< /Type /Pages /Kids [" + kids("3 0 R", 1000) + "] /Count 1 >>",
			"<< /Type /Pages /Kids [" + kids("4 0 R", 1000) + "] /Count 1 >>",
			"<< /Type /Pages /Kids [5 0 R] /Count 0 >>", "<< /Type /Pages /Count 0 >>"}, err: extBroken},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// The deadline is there to catch a walk that never ends, not to measure speed: the
			// cases with thousands of /Kids resolve as many objects and take seconds on a
			// machine that is busy with other work.
			pages, err := extPDFResult(t, 30*time.Second, extBuildPDF(c.objects, ""))
			if c.err != "" {
				extUserError(t, err, c.err)
				return
			}
			if err != nil || len(pages) != c.pages {
				t.Fatalf("got %d pages, err %v; want %d", len(pages), err, c.pages)
			}
		})
	}
}

// TestPDFContentLimits: content that would make the library's interpreter allocate without
// bound, or make the extracted text explode.
func TestPDFContentLimits(t *testing.T) {
	t.Run("flate bomb", func(t *testing.T) {
		// The review's file: 815 KB that inflates to 800 MiB of operands. The page content
		// limit stops the inflation long before the library sees it.
		var z bytes.Buffer
		zw, _ := zlib.NewWriterLevel(&z, zlib.BestCompression)
		chunk := []byte(strings.Repeat("0 ", 1<<20))
		for i := 0; i < 400; i++ {
			_, _ = zw.Write(chunk)
		}
		_, _ = zw.Write([]byte("BT ET\n"))
		_ = zw.Close()
		content := fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n%s\nendstream", z.Len(), z.String())
		data := extOnePagePDF(content, false)
		if len(data) > 1<<20 {
			t.Fatalf("test input unexpectedly large: %d bytes", len(data))
		}
		start := time.Now()
		_, err := extPDFResult(t, 10*time.Second, data)
		extUserError(t, err, extTooLarge)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("took %v to refuse", d)
		}
	})
	t.Run("decompressed size", func(t *testing.T) {
		// Operators only, 20 MiB once inflated.
		data := extOnePagePDF(extStream(strings.Repeat("BT ET\n", 20<<20/6), true, ""), false)
		_, err := extPDFResult(t, 10*time.Second, data)
		extUserError(t, err, extTooLarge)
	})
	t.Run("document budget", func(t *testing.T) {
		// Ten pages sharing one 14 MiB content stream (a comment, cheap to interpret).
		objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", ""}
		var refs []string
		for i := 0; i < 10; i++ {
			refs = append(refs, fmt.Sprintf("%d 0 R", i+4))
		}
		objs[1] = "<< /Type /Pages /Kids [" + strings.Join(refs, " ") + "] /Count 10 >>"
		objs = append(objs, extStream("%"+strings.Repeat("x", 14<<20)+"\n", true, ""))
		for range refs {
			objs = append(objs, "<< /Type /Page /Parent 2 0 R /Contents 3 0 R >>")
		}
		_, err := extPDFResult(t, 30*time.Second, extBuildPDF(objs, ""))
		extUserError(t, err, extTooLarge)
	})
	// Many operands within the size limit are not refused here (the parse worker's memory
	// limit bounds them); the parser must still return in time, with text or an error.
	for name, content := range map[string]string{
		"operand run":          strings.Repeat("0 ", 4<<20) + "BT ET",
		"strings and arrays":   "BT [" + strings.Repeat("( a ) <00> /n ", 200_000) + "] TJ ET",
		"inline image (BI ID)": "q BI /W 4 /H 4 /BPC 8 /CS /G ID " + strings.Repeat("\x00\xff0 (", 100_000) + " EI Q BT (after) Tj ET",
	} {
		t.Run(name, func(t *testing.T) {
			_, _ = extPDFResult(t, 30*time.Second, extOnePagePDF(extStream(content, true, ""), false))
		})
	}
	t.Run("text amplification", func(t *testing.T) {
		// One code maps to 1000 characters; 6000 codes make 6 MB of text on one page.
		cmap := "1 begincodespacerange <00> <FF> endcodespacerange 1 beginbfchar <01> <" +
			strings.Repeat("0041", 1000) + "> endbfchar"
		data := extOnePagePDF(extStream("BT /F1 12 Tf <"+strings.Repeat("01", 6000)+"> Tj ET", false, ""), true,
			"<< /Type /Font /Subtype /Type1 /BaseFont /X /ToUnicode 6 0 R >>", extStream(cmap, false, ""))
		_, err := extPDFResult(t, 10*time.Second, data)
		extUserError(t, err, extTooLarge)
	})
	t.Run("predictor columns", func(t *testing.T) {
		data := extOnePagePDF(extStream("BT ET", true, "/DecodeParms << /Predictor 12 /Columns 4294967296 >>"), false)
		_, err := extPDFResult(t, 5*time.Second, data)
		extUserError(t, err, extBroken)
	})
	t.Run("huge differences", func(t *testing.T) {
		data := extOnePagePDF(extStream("BT /F1 12 Tf (abc) Tj ET", false, ""), true,
			"<< /Type /Font /Subtype /Type1 /BaseFont /X /Encoding << /Differences [0 "+strings.Repeat("/a ", 200_000)+"] >> >>")
		_, err := extPDFResult(t, 5*time.Second, data)
		extUserError(t, err, extTooLarge)
	})
	t.Run("too many fonts", func(t *testing.T) {
		var fonts strings.Builder
		for i := 0; i < 1500; i++ {
			fmt.Fprintf(&fonts, "/F%d 5 0 R ", i)
		}
		data := extBuildPDF([]string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Page /Parent 2 0 R /Resources << /Font << " + fonts.String() + ">> >> /Contents 4 0 R >>",
			extStream("BT /F1 12 Tf (abc) Tj ET", false, ""),
			"<< /Type /Font /Subtype /Type1 /BaseFont /X >>",
		}, "")
		_, err := extPDFResult(t, 5*time.Second, data)
		extUserError(t, err, extTooLarge)
	})
}

// TestPDFLargeCMapIsFast: a ToUnicode CMap with 60 000 bfrange entries and a page of 200 000
// codes. Scanning every range for every code (the library's way) is 10^10 comparisons.
func TestPDFLargeCMapIsFast(t *testing.T) {
	var cm strings.Builder
	cm.WriteString("1 begincodespacerange <0000> <FFFF> endcodespacerange\n")
	for i := 0; i < 60_000; i += 100 {
		cm.WriteString("100 beginbfrange\n")
		for j := i; j < i+100; j++ {
			fmt.Fprintf(&cm, "<%04X> <%04X> <%04X>\n", j, j, 0x4E00+j%0x5000)
		}
		cm.WriteString("endbfrange\n")
	}
	cm.WriteString("1 beginbfrange <F000> <FFFF> <0041> endbfrange\n")
	var codes strings.Builder
	for i := 0; i < 200_000; i++ {
		fmt.Fprintf(&codes, "%04X", (i*7919)%60_000)
	}
	data := extOnePagePDF(extStream("BT /F1 12 Tf <"+codes.String()+"F005> Tj ET", true, ""), true,
		"<< /Type /Font /Subtype /Type0 /BaseFont /X /Encoding /Identity-H /ToUnicode 6 0 R >>",
		extStream(cm.String(), true, ""))
	pages, err := extPDFResult(t, 10*time.Second, data)
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(pages[0])); n != 200_001 || !strings.HasSuffix(pages[0], "F") {
		t.Fatalf("got %d runes", n)
	}
}

// TestPDFCMapLexerTerminates feeds the CMap parser malformed input.
func TestPDFCMapLexerTerminates(t *testing.T) {
	inputs := []string{
		"<", "(", "(\\", "((((((", "<<<<", ">>>>", ")))", "[[[[", "]]]", "/", "%", "\\",
		"1 beginbfchar <01> (unterminated", "1 beginbfrange <00> <FF> [<0041> <0042>",
		strings.Repeat("{}<>[]()/%\n", 100_000),
		strings.Repeat("<0", 500_000), strings.Repeat("(", 500_000),
		"1 begincodespacerange " + strings.Repeat("<00> <FF> ", 10_000) + "endcodespacerange 1 beginbfchar <41> <0041> endbfchar",
	}
	for i, in := range inputs {
		extWithin(t, 5*time.Second, func() {
			if m := parseCMapBytes(in); m != nil && len(m.spaces) > maxCMapSpaces {
				t.Errorf("input %d: %d codespace ranges kept", i, len(m.spaces))
			}
		})
	}
}
