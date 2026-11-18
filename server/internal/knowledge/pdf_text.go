package knowledge

import (
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

// Text is decoded here rather than by the library's GetPlainText / GetTextByRow, for two
// reasons.
//
// Correctness: the library decodes a font through its ToUnicode CMap only when the font has
// no /Encoding or uses Identity-H. Any other /Encoding wins over ToUnicode, which is the wrong
// way round (ISO 32000-1, 9.10.2: ToUnicode comes first). Chromium prints many fonts as Type3
// fonts whose /Encoding is a /Differences dictionary of glyph names like /g3BF9, with the real
// text only in ToUnicode; the library then emits the raw glyph codes ("Rebalance" comes out
// as "6(SFCBMBODF").
//
// Bounded work: the library's CMap decoder scans every bfchar and bfrange entry for every
// character code, and its /Differences decoder the whole array for every byte, so a large
// CMap or array makes decoding quadratic. Here CMaps are looked up by map and binary search,
// and single-byte library decoders are called once per byte value.

// maxPDFShows caps the text pieces collected for the row reconstruction of one page; past it
// the page keeps its stream-order text only.
const maxPDFShows = 200_000

// pageFontDecoders returns a decoder for every font of the page.
func pageFontDecoders(page pdf.Page, budget *pdfBudget) map[string]pdf.TextEncoding {
	decoders := map[string]pdf.TextEncoding{}
	names := page.Fonts()
	if len(names) > maxPDFFontsPerPage {
		pdfLimit(errPDFTooComplex)
	}
	for _, name := range names {
		if _, ok := decoders[name]; ok {
			continue
		}
		decoders[name] = fontDecoder(page.Font(name), budget)
	}
	return decoders
}

func fontDecoder(font pdf.Font, budget *pdfBudget) pdf.TextEncoding {
	v := font.V
	composite := v.Key("Subtype").Name() == "Type0"
	enc := v.Key("Encoding")
	if enc.Kind() == pdf.Dict && enc.Key("Differences").Len() > maxPDFDifferences {
		pdfLimit(errPDFTooComplex)
	}
	if tu := v.Key("ToUnicode"); tu.Kind() == pdf.Stream {
		checkStreamParams(tu)
		cm := parseToUnicode(tu, budget)
		if cm == nil {
			cm = &toUnicodeCMap{chars: map[string]string{}}
		}
		d := &cmapDecoder{cmap: cm, composite: composite}
		// Codes missing from the CMap fall back to the /Encoding, unless the library would
		// itself decode through the CMap (and so never be called here).
		if !composite && libraryIgnoresToUnicode(v) {
			d.fallback = &byteCachedDecoder{enc: font.Encoder()}
		}
		return d
	}
	lib := font.Encoder() // no ToUnicode: byte tables, /Differences, UCS-2 or raw bytes
	if composite && enc.Kind() == pdf.Name && enc.Name() == "UniGB-UCS2-H" {
		return lib // two bytes per code, linear
	}
	return &byteCachedDecoder{enc: lib}
}

// byteCachedDecoder calls a single-byte decoder once per byte value.
type byteCachedDecoder struct {
	enc   pdf.TextEncoding
	table [256]string
	done  [256]bool
}

func (d *byteCachedDecoder) Decode(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !d.done[c] {
			d.table[c], d.done[c] = d.enc.Decode(string([]byte{c})), true
		}
		b.WriteString(d.table[c])
	}
	return b.String()
}

// libraryIgnoresToUnicode reports whether the library would decode the font by its /Encoding
// even though it has a ToUnicode stream.
func libraryIgnoresToUnicode(font pdf.Value) bool {
	if font.Key("ToUnicode").Kind() != pdf.Stream {
		return false
	}
	enc := font.Key("Encoding")
	switch enc.Kind() {
	case pdf.Null:
		return false
	case pdf.Name:
		return enc.Name() != "Identity-H"
	}
	return true
}

// ownPageText walks the content stream and groups text by its line position,
// decoding with the given decoders.
// The content must have passed prescanContent (its size, not its operands, is checked).
func ownPageText(page pdf.Page, decoders map[string]pdf.TextEncoding, budget *pdfBudget) (plain string, rows pdf.Rows) {
	if page.V.IsNull() || page.V.Key("Contents").Kind() == pdf.Null {
		return "", nil
	}
	var sb strings.Builder
	var enc pdf.TextEncoding
	var x, y, leading float64
	a, b, c, d := 1.0, 0.0, 0.0, 1.0
	byY := map[int64]*pdf.Row{}
	shows := 0
	shown := false
	newline := func() {
		if sb.Len() >= maxPDFPageText {
			pdfLimit(errPDFTooComplex)
		}
		sb.WriteByte('\n')
	}
	moveLine := func(tx, ty float64, nextLine bool) {
		x, y = x+tx*a+ty*c, y+tx*b+ty*d
		if shown && (ty != 0 || nextLine) {
			newline()
			if byY[int64(y)] != nil {
				// Row reconstruction would merge this line with text already shown there.
				byY, rows = nil, nil
			}
		}
	}
	show := func(raw string) {
		var s string
		if enc != nil {
			s = enc.Decode(raw)
		} else {
			s = raw
		}
		if s == "" {
			return
		}
		if sb.Len()+len(s) > maxPDFPageText {
			pdfLimit(errPDFTooComplex)
		}
		budget.spendText(len(s))
		sb.WriteString(s)
		shown = true
		if shows++; shows > maxPDFShows {
			byY, rows = nil, nil
		}
		if byY == nil {
			return
		}
		row := byY[int64(y)]
		if row == nil {
			row = &pdf.Row{Position: int64(y)}
			byY[int64(y)] = row
			rows = append(rows, row)
		}
		row.Content = append(row.Content, pdf.Text{S: s, X: x, Y: y})
	}
	pdf.Interpret(page.V.Key("Contents"), func(stk *pdf.Stack, op string) {
		args := make([]pdf.Value, stk.Len())
		for i := len(args) - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		switch op {
		case "BT":
			x, y, a, b, c, d = 0, 0, 1, 0, 0, 1
			shown = false
			newline()
		case "TL":
			if len(args) == 1 {
				leading = args[0].Float64()
			}
		case "Td", "TD":
			if len(args) == 2 {
				tx, ty := args[0].Float64(), args[1].Float64()
				if op == "TD" {
					leading = -ty
				}
				if b == 0 && c == 0 {
					moveLine(tx, ty, false)
				}
			}
		case "T*":
			moveLine(0, -leading, true)
		case "Tf":
			enc = nil
			if len(args) == 2 {
				enc = decoders[args[0].Name()]
			}
		case "Tm":
			if len(args) == 6 {
				a, b, c, d = args[0].Float64(), args[1].Float64(), args[2].Float64(), args[3].Float64()
				x, y = args[4].Float64(), args[5].Float64()
			}
		case "'", "\"":
			moveLine(0, -leading, true)
			fallthrough
		case "Tj":
			if len(args) > 0 {
				show(args[len(args)-1].RawString())
			}
		case "TJ":
			if len(args) == 1 {
				for i := 0; i < args[0].Len(); i++ {
					if v := args[0].Index(i); v.Kind() == pdf.String {
						show(v.RawString())
					}
				}
			}
		}
	})
	for _, row := range rows {
		sort.Sort(row.Content)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Position > rows[j].Position })
	return sb.String(), rows
}
