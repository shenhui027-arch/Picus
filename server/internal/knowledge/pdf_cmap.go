package knowledge

import (
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

// toUnicodeCMap is a parsed ToUnicode CMap (ISO 32000-1, 9.10.3): it maps character codes of
// a font to Unicode text. Only what a ToUnicode CMap uses is supported: codespace ranges,
// bfchar and both forms of bfrange. usecmap and CID mappings are not.
type toUnicodeCMap struct {
	spaces []codespaceRange // shortest first
	chars  map[string]string
	ranges []cmapRange
}

type codespaceRange struct{ lo, hi string } // equal length, compared byte by byte

type cmapRange struct {
	lo, hi string   // codes of equal length
	dst    []uint16 // UTF-16 of lo; each later code adds one to the last unit
	array  []string // the array form: one text per code, in order
}

const (
	// maxCMapBytes bounds how much of a ToUnicode stream is read; real ones are well under
	// 1 MiB. A longer stream is cut there and keeps the mappings read so far.
	maxCMapBytes = 8 << 20
	// maxCMapSpaces bounds the codespace ranges, which are scanned for every code; real CMaps
	// have one to four.
	maxCMapSpaces = 64
	// maxCMapStack bounds the operands kept between two operators.
	maxCMapStack = 1 << 20
)

// parseToUnicode reads a ToUnicode stream. It returns nil when the stream holds no mapping.
// The bytes read are charged to budget.
func parseToUnicode(strm pdf.Value, budget *pdfBudget) *toUnicodeCMap {
	data := readToUnicode(strm)
	budget.spendDecoded(int64(len(data)))
	return parseCMapBytes(data)
}

func readToUnicode(strm pdf.Value) (data string) {
	defer func() {
		if recover() != nil {
			data = ""
		}
	}()
	rc := strm.Reader()
	defer rc.Close()
	b, _ := io.ReadAll(io.LimitReader(rc, maxCMapBytes))
	return string(b)
}

// cmapOperand is a string or an array of strings; other operands are kept as kind 0.
type cmapOperand struct {
	kind  byte // 's' string, 'a' array, 0 anything else
	s     string
	array []string
}

func parseCMapBytes(data string) *toUnicodeCMap {
	m := &toUnicodeCMap{chars: map[string]string{}}
	lx := cmapLexer{data: data}
	var stack []cmapOperand
	var array []string
	inArray := false
	for {
		tok, kind, ok := lx.next()
		if !ok {
			break
		}
		if len(stack) >= maxCMapStack || len(array) >= maxCMapStack {
			stack, array = stack[:0], nil
		}
		switch {
		case kind == 's':
			if inArray {
				array = append(array, tok)
			} else {
				stack = append(stack, cmapOperand{kind: 's', s: tok})
			}
		case tok == "[":
			inArray, array = true, nil
		case tok == "]":
			if inArray {
				stack = append(stack, cmapOperand{kind: 'a', array: array})
			}
			inArray, array = false, nil
		case kind == 'k':
			switch tok {
			case "begincodespacerange", "beginbfchar", "beginbfrange":
				stack = stack[:0]
			case "endcodespacerange":
				for i := 0; i+1 < len(stack); i += 2 {
					lo, hi := stack[i].s, stack[i+1].s
					if lo != "" && len(lo) == len(hi) && len(lo) <= 4 && len(m.spaces) < maxCMapSpaces {
						m.spaces = append(m.spaces, codespaceRange{lo, hi})
					}
				}
				stack = stack[:0]
			case "endbfchar":
				for i := 0; i+1 < len(stack); i += 2 {
					if code := stack[i].s; code != "" && stack[i+1].kind == 's' {
						m.chars[code] = utf16BEText(stack[i+1].s)
					}
				}
				stack = stack[:0]
			case "endbfrange":
				for i := 0; i+2 < len(stack); i += 3 {
					lo, hi, dst := stack[i].s, stack[i+1].s, stack[i+2]
					if lo == "" || len(lo) != len(hi) || len(lo) > 4 || lo > hi {
						continue
					}
					r := cmapRange{lo: lo, hi: hi}
					switch dst.kind {
					case 'a':
						for _, s := range dst.array {
							r.array = append(r.array, utf16BEText(s))
						}
						if r.array == nil {
							r.array = []string{}
						}
					case 's':
						if r.dst = utf16BEUnits(dst.s); len(r.dst) == 0 {
							continue
						}
					default:
						continue
					}
					m.ranges = append(m.ranges, r)
				}
				stack = stack[:0]
			default:
				// Any other operator (def, begincmap, usecmap…) consumes its operands.
				stack = stack[:0]
			}
		default: // names, numbers, dictionary brackets
			if !inArray {
				stack = append(stack, cmapOperand{})
			}
		}
	}
	if len(m.chars) == 0 && len(m.ranges) == 0 {
		return nil
	}
	sort.SliceStable(m.spaces, func(i, j int) bool { return len(m.spaces[i].lo) < len(m.spaces[j].lo) })
	// Ranges are looked up by binary search: by code length, then by first code.
	sort.SliceStable(m.ranges, func(i, j int) bool { return cmapRangeLess(m.ranges[i].lo, m.ranges[j].lo) })
	return m
}

func cmapRangeLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// cmapLexer splits PostScript CMap source into tokens.
type cmapLexer struct {
	data string
	pos  int
}

// next returns the next token and its kind: 's' a string (hex or literal, decoded to bytes),
// 'n' a name, number or dictionary bracket, 'k' an operator, '[' / ']' for arrays.
func (lx *cmapLexer) next() (tok string, kind byte, ok bool) {
	d := lx.data
	for lx.pos < len(d) {
		c := d[lx.pos]
		switch {
		case isPSSpace(c):
			lx.pos++
		case c == '%':
			for lx.pos < len(d) && d[lx.pos] != '\n' && d[lx.pos] != '\r' {
				lx.pos++
			}
		case c == '[' || c == ']':
			lx.pos++
			return string(c), c, true
		case c == '<' && lx.pos+1 < len(d) && d[lx.pos+1] == '<', c == '>' && lx.pos+1 < len(d) && d[lx.pos+1] == '>':
			lx.pos += 2
			return d[lx.pos-2 : lx.pos], 'n', true
		case c == '<':
			return lx.hexString(), 's', true
		case c == '(':
			return lx.literalString(), 's', true
		case c == '/':
			start := lx.pos
			lx.pos++
			lx.regular()
			return d[start:lx.pos], 'n', true
		default:
			start := lx.pos
			lx.regular()
			if lx.pos == start { // a stray delimiter such as '>' or ')'
				lx.pos++
				continue
			}
			word := d[start:lx.pos]
			if _, err := strconv.ParseFloat(word, 64); err == nil {
				return word, 'n', true
			}
			return word, 'k', true
		}
	}
	return "", 0, false
}

func (lx *cmapLexer) regular() {
	for lx.pos < len(lx.data) && !isPSSpace(lx.data[lx.pos]) && !strings.ContainsRune("()<>[]{}/%", rune(lx.data[lx.pos])) {
		lx.pos++
	}
}

func (lx *cmapLexer) hexString() string {
	lx.pos++ // '<'
	var b []byte
	var hi byte
	half := false
	for lx.pos < len(lx.data) {
		c := lx.data[lx.pos]
		lx.pos++
		if c == '>' {
			break
		}
		v, ok := hexDigit(c)
		if !ok {
			continue
		}
		if half {
			b = append(b, hi<<4|v)
		} else {
			hi = v
		}
		half = !half
	}
	if half {
		b = append(b, hi<<4)
	}
	return string(b)
}

func (lx *cmapLexer) literalString() string {
	lx.pos++ // '('
	var b []byte
	depth := 1
	for lx.pos < len(lx.data) {
		c := lx.data[lx.pos]
		lx.pos++
		switch c {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return string(b)
			}
		case '\\':
			if lx.pos >= len(lx.data) {
				return string(b)
			}
			e := lx.data[lx.pos]
			lx.pos++
			switch e {
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case '\r', '\n':
				if e == '\r' && lx.pos < len(lx.data) && lx.data[lx.pos] == '\n' {
					lx.pos++
				}
				continue
			default:
				if e >= '0' && e <= '7' {
					v := e - '0'
					for k := 0; k < 2 && lx.pos < len(lx.data) && lx.data[lx.pos] >= '0' && lx.data[lx.pos] <= '7'; k++ {
						v = v<<3 | (lx.data[lx.pos] - '0')
						lx.pos++
					}
					c = v
				} else {
					c = e
				}
			}
		}
		b = append(b, c)
	}
	return string(b)
}

func isPSSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == 0
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// codeLen returns how many bytes the next character code in raw takes (9.7.6.2): the shortest
// codespace range that matches byte by byte. Without a match it falls back to the shortest
// codespace length, or defaultLen when the CMap declares none.
func (m *toUnicodeCMap) codeLen(raw string, defaultLen int) int {
	for _, s := range m.spaces {
		n := len(s.lo)
		if n > len(raw) {
			continue
		}
		match := true
		for i := 0; i < n; i++ {
			if raw[i] < s.lo[i] || raw[i] > s.hi[i] {
				match = false
				break
			}
		}
		if match {
			return n
		}
	}
	n := defaultLen
	if len(m.spaces) > 0 {
		n = len(m.spaces[0].lo)
	}
	return max(1, min(n, len(raw)))
}

// lookup returns the text for one character code.
func (m *toUnicodeCMap) lookup(code string) (string, bool) {
	if s, ok := m.chars[code]; ok {
		return s, true
	}
	// The range starting at or just below code; overlapping ranges are rare, so only a few
	// earlier ones are also tried.
	i := sort.Search(len(m.ranges), func(i int) bool { return cmapRangeLess(code, m.ranges[i].lo) })
	for k := i - 1; k >= 0 && k >= i-8; k-- {
		r := m.ranges[k]
		if len(code) != len(r.lo) || code < r.lo || code > r.hi {
			continue
		}
		off := cmapCodeValue(code) - cmapCodeValue(r.lo)
		if r.array != nil {
			if int(off) < len(r.array) {
				return r.array[off], true
			}
			return "", false
		}
		units := append([]uint16(nil), r.dst...)
		units[len(units)-1] += uint16(off)
		return string(utf16.Decode(units)), true
	}
	return "", false
}

// cmapDecoder decodes the strings of one font through its ToUnicode CMap. Codes the CMap does
// not map go to fallback (the library's own decoding) for simple fonts and become U+FFFD for
// composite fonts, whose raw codes are never text.
type cmapDecoder struct {
	cmap      *toUnicodeCMap
	composite bool
	fallback  pdf.TextEncoding
}

func (d *cmapDecoder) Decode(raw string) string {
	var b strings.Builder
	defaultLen := 1
	if d.composite {
		defaultLen = 2
	}
	for len(raw) > 0 {
		n := d.cmap.codeLen(raw, defaultLen)
		code := raw[:n]
		raw = raw[n:]
		if s, ok := d.cmap.lookup(code); ok {
			b.WriteString(s)
		} else if !d.composite && d.fallback != nil {
			b.WriteString(d.fallback.Decode(code))
		} else {
			b.WriteRune(utf8.RuneError)
		}
	}
	return b.String()
}

// cmapCodeValue reads a big-endian character code of up to 4 bytes.
func cmapCodeValue(s string) uint32 {
	var v uint32
	for i := 0; i < len(s) && i < 4; i++ {
		v = v<<8 | uint32(s[i])
	}
	return v
}

func utf16BEUnits(s string) []uint16 {
	u := make([]uint16, 0, len(s)/2)
	for i := 0; i+1 < len(s); i += 2 {
		u = append(u, uint16(s[i])<<8|uint16(s[i+1]))
	}
	return u
}

func utf16BEText(s string) string { return string(utf16.Decode(utf16BEUnits(s))) }
