package knowledge

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/ledongthuc/pdf"
)

const (
	errPDFBroken    = "文件损坏，或者不是有效的 PDF"
	errPDFEncrypted = "这份 PDF 设了密码，请先去掉密码再导入"
)

var pdfBlankLines = regexp.MustCompile(`\n{3,}`)

// pdfPages returns the text of each page, in order. A page without text is an empty string.
func pdfPages(data []byte) (pages []string, err error) {
	// The parser panics on malformed input in places; turn that into an error.
	defer func() {
		if r := recover(); r != nil {
			msg := errPDFBroken
			if le, ok := r.(*pdfLimitError); ok {
				msg = le.message
			}
			pages, err = nil, userErrorf("%s", msg)
		}
	}()

	if len(data) == 0 || !checkPDFColumns(data) {
		return nil, userErrorf(errPDFBroken)
	}
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, classifyPDFError(err)
	}
	// The page tree is walked here, with cycle and size limits, instead of through the
	// library's NumPage / Page, which trust /Count and loop forever on a cyclic /Kids.
	list := pdfPageList(reader)
	budget := &pdfBudget{}
	pages = make([]string, 0, len(list))
	for i, page := range list {
		pageText, err := pdfPageText(page, budget, i+1)
		if err != nil {
			return nil, err
		}
		pages = append(pages, cleanPDFText(pageText))
	}
	if pdfTextGarbled(strings.Join(pages, "\n")) {
		return nil, userErrorf(errPDFGarbled)
	}
	return pages, nil
}

func classifyPDFError(err error) error {
	if errors.Is(err, pdf.ErrInvalidPassword) || strings.Contains(strings.ToLower(err.Error()), "encrypt") {
		return userErrorf(errPDFEncrypted)
	}
	return userErrorf(errPDFBroken)
}

// cleanPDFText makes the text valid UTF-8 (fonts without a Unicode mapping pass raw bytes
// through; invalid sequences become U+FFFD, which the garble check counts), drops NUL
// characters, maps CJK radicals to ideographs, normalizes line endings and collapses runs of
// blank lines.
func cleanPDFText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = normalizeCJKRadicals(s)
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	s = pdfBlankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
	return strings.TrimSpace(s)
}

// pdfPageText extracts one page. The content stream order is always faithful but producers
// like Word emit one text object per run, which fragments visual lines. When the row-based
// reconstruction (group by Y, order by X) yields exactly the same characters as the stream, in
// the same order, it is used because it gives one line per visual line. Otherwise (Chromium
// PDFs report bogus coordinates and come out reversed) the page falls back to the stream text.
func pdfPageText(page pdf.Page, budget *pdfBudget, number int) (text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			msg := errPDFBroken
			if le, ok := r.(*pdfLimitError); ok {
				msg = le.message
			}
			text, err = "", userErrorf("PDF 第 %d 页：%s", number, msg)
		}
	}()
	prescanContent(page.V.Key("Contents"), budget)
	plain, rows := ownPageText(page, pageFontDecoders(page, budget), budget)
	if len(rows) == 0 {
		return plain, nil
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		var sb strings.Builder
		for _, t := range row.Content {
			sb.WriteString(t.S)
		}
		if line := strings.TrimSpace(strings.ReplaceAll(sb.String(), "\x00", "")); line != "" {
			lines = append(lines, line)
		}
	}
	rebuilt := strings.Join(lines, "\n")
	if stripSpaces(rebuilt) != stripSpaces(plain) {
		return plain, nil
	}
	return rebuilt, nil
}

// stripSpaces removes whitespace and NULs so two renderings of the same text can be compared.
func stripSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0 || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
