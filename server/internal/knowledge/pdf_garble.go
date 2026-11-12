package knowledge

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const errPDFGarbled = "这份 PDF 的文字无法正确提取（字体缺少可用的 Unicode 映射），请导入原始的 Word 或 Markdown 文件，或换一种方式重新导出 PDF"

// garbleStats counts the non-space runes of extracted text by what they say about decoding.
type garbleStats struct {
	total   int // non-space runes
	bad     int // never in real text: C0/C1 controls, U+FFFD, noncharacters
	private int // private use area
	latin1  int // Latin-1 Supplement (U+00A0–U+00FF): where raw single-byte glyph codes land
	symbol  int // the rarer Latin-1 symbols among them (¡ … ¿ except « » ° © ® · §)
	cjk     int
	ascii   int // ASCII letters and digits
}

func countGarble(s string) garbleStats {
	var st garbleStats
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		st.total++
		switch {
		case r < 0x20, r >= 0x7f && r < 0xa0, r == unicode.ReplacementChar,
			r >= 0xfdd0 && r <= 0xfdef, r&0xfffe == 0xfffe:
			st.bad++
		case unicode.Is(unicode.Co, r):
			st.private++
		case r >= 0xa0 && r <= 0xff:
			st.latin1++
			if r <= 0xbf && !strings.ContainsRune("«»°©®·§", r) {
				st.symbol++
			}
		case isCJK(r):
			st.cjk++
		case r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			st.ascii++
		}
	}
	return st
}

// pdfTextGarbled reports whether text extracted from a whole PDF is evidently not text: fonts
// without a usable Unicode mapping give raw glyph codes, which show up as control characters,
// U+FFFD, private-use characters, or a flood of Latin-1 symbols.
//
// Thresholds, from real samples: Chromium PDFs whose Type3 fonts were decoded without their
// ToUnicode CMap (the library's behaviour) have 11–17% bad runes and 3–4% rarer Latin-1 symbols;
// clean Chinese, English and mixed PDFs from Edge and Word have none of either.
//   - bad over 2%: real text has no controls or U+FFFD at all, so 2% leaves room for a few
//     unmapped glyphs (a ligature, a stray bullet) in an otherwise good document.
//   - private use over 15%: symbol fonts (Wingdings, icon fonts) legitimately map bullets to
//     private use, so these only count when they dominate.
//   - rarer Latin-1 symbols over 3% while CJK is a minority of the Latin-1 runes. The ones
//     real text uses most (« » ° © ® · §) are not counted; French with guillemets and
//     degrees would otherwise reach 3%. Chinese text using "·" is protected anyway.
//     Latin-1 letters (é, ü, ß, ð) are not counted, so French, German or Icelandic text passes.
//
// Texts under 20 non-space runes are not judged.
func pdfTextGarbled(text string) bool {
	st := countGarble(text)
	if st.total < 20 {
		return false
	}
	switch {
	case st.bad*100 > st.total*2:
		return true
	case st.private*100 > st.total*15:
		return true
	case st.symbol*100 > st.total*3 && st.cjk < st.latin1:
		return true
	}
	return false
}

// cjkRadicalSupplement maps CJK Radicals Supplement code points that Chromium's ToUnicode
// CMaps use for simplified Chinese characters, when the font shares one glyph between the
// radical and the character. NFKC does not cover these.
var cjkRadicalSupplement = map[rune]rune{
	0x2EA0: '民', 0x2EC5: '见', 0x2EC8: '讠', 0x2EC9: '贝', 0x2ECB: '车', 0x2ED0: '钅',
	0x2ED3: '长', 0x2ED4: '门', 0x2EDA: '页', 0x2EDB: '风', 0x2EDC: '飞', 0x2EE2: '马',
	0x2EE5: '鱼', 0x2EE6: '鸟', 0x2EE7: '卤', 0x2EE8: '麦', 0x2EE9: '黄', 0x2EEA: '黾',
	0x2EEC: '齐', 0x2EEE: '齿', 0x2EF0: '龙', 0x2EF3: '龟',
}

// normalizeCJKRadicals turns Kangxi radicals (U+2F00–U+2FD5, by NFKC) and the simplified
// radicals above into the ordinary ideographs, so "适⽤" (U+2F64) is searchable as "适用".
func normalizeCJKRadicals(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= 0x2e80 && r <= 0x2fdf }) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 0x2f00 && r <= 0x2fdf:
			b.WriteString(norm.NFKC.String(string(r)))
		case cjkRadicalSupplement[r] != 0:
			b.WriteRune(cjkRadicalSupplement[r])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
