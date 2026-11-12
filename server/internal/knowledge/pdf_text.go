package knowledge

import (
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

// The PDF library decodes a font through its ToUnicode CMap only when the font has no
// /Encoding or uses Identity-H. Any other /Encoding wins over ToUnicode, which is the wrong
// way round (ISO 32000-1, 9.10.2: ToUnicode comes first). Chromium prints many fonts as Type3
// fonts whose /Encoding is a /Differences dictionary of glyph names like /g3BF9, with the real
// text only in ToUnicode; the library then emits the raw glyph codes ("Rebalance" comes out
// as "6(SFCBMBODF"). For such fonts the page is decoded here instead.

// pageFontDecoders returns a decoder for every font of the page and whether any of them
// replaces the library's own decoding.
func pageFontDecoders(page pdf.Page) (decoders map[string]pdf.TextEncoding, own bool) {
	decoders = map[string]pdf.TextEncoding{}
	for _, name := range page.Fonts() {
		if _, ok := decoders[name]; ok {
			continue
		}
		font := page.Font(name)
		lib := &font
		decoders[name] = lib.Encoder()
		if !libraryIgnoresToUnicode(font.V) {
			continue
		}
		if cm := parseToUnicode(font.V.Key("ToUnicode")); cm != nil {
			decoders[name] = &cmapDecoder{cmap: cm, composite: font.V.Key("Subtype").Name() == "Type0", fallback: decoders[name]}
			own = true
		}
	}
	return decoders, own
}

// libraryIgnoresToUnicode reports whether the font has a ToUnicode stream the library skips.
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

// ownPageText walks the content stream like the library's GetPlainText and GetTextByRow do
// (same operators, same row grouping by the Tm position), decoding with the given decoders.
func ownPageText(page pdf.Page, decoders map[string]pdf.TextEncoding) (plain string, rows pdf.Rows) {
	if page.V.IsNull() || page.V.Key("Contents").Kind() == pdf.Null {
		return "", nil
	}
	var sb strings.Builder
	var enc pdf.TextEncoding
	var x, y float64
	byY := map[int64]*pdf.Row{}
	show := func(raw string) {
		var s string
		if enc != nil {
			s = enc.Decode(raw)
		} else {
			s = raw
		}
		sb.WriteString(s)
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
		case "BT", "T*":
			sb.WriteString("\n")
		case "Tf":
			enc = nil
			if len(args) == 2 {
				enc = decoders[args[0].Name()]
			}
		case "Tm":
			if len(args) == 6 {
				x, y = args[4].Float64(), args[5].Float64()
			}
		case "Tj", "'", "\"":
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
