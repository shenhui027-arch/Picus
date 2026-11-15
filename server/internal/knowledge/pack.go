package knowledge

import (
	"math"
	"regexp"
	"strings"
	"unicode"
)

const (
	chunkSoftTokens   = 300
	chunkTargetTokens = 450
	chunkMinTokens    = 60
	// chunkWholeTokens is the estimate up to which one unit that cannot be divided without loss (a
	// whole section, a table, a list, a code block) stays in one piece. chunkTokens is an estimate
	// that reads up to 1.31 times the real count on the development corpus: a unit estimated under
	// 450 x 1.31 may well have 450 real tokens, and whole units come before length (切片.md 3.6).
	// Several units packed into one chunk stop at chunkTargetTokens.
	chunkWholeTokens = chunkTargetTokens * 131 / 100
	// headingPathTokens bounds the title and heading path a chunk carries, so that a long path
	// (a FAQ's question as its heading) cannot take the room of the text.
	headingPathTokens = chunkTargetTokens / 3
	// denseRun: an unbroken run of ASCII letters and digits this long is no word (a hash, base64,
	// an id) and costs far more tokens per character.
	denseRun = 16
)

type blockKind uint8

const (
	packParagraph blockKind = iota
	packList
	packTable
	packCode
	packQuote
)

type block struct {
	kind               blockKind
	units              []string
	sep                string
	header             string
	intro              bool
	startLine, endLine int
	code               []string
	// codeLines are the lines of code blocks inside a list or a quote: each stays one unit, so
	// that nested code, like a code block of its own, is only ever cut between lines.
	codeLines map[string]bool
}

// chunkTokens estimates the tokens of the embedding model's tokenizer (bge-m3: XLM-RoBERTa's
// SentencePiece). The weights are calibrated on the development corpus against the real tokenizer
// (tools/chunkcalib.mjs, which must carry the same weights; results in 切片.md 3.4):
//
//	a CJK character 0.7 (common words are one piece); any other character outside ASCII letters
//	and digits 1; a run of ASCII letters 0.6 + 0.15 per letter; of digits 0.5 per digit; letters
//	and digits mixed 0.6 per character; a run of denseRun and more 0.9 per character (hex nearly 1, base64 0.8); and 0.9 for
//	a space not followed by an ASCII letter or digit: SentencePiece gives that space a piece of
//	its own (every cell of a table, every CJK word after a space).
func chunkTokens(s string) int {
	n := 0.0
	run, letters, digits := 0, true, true
	spaced := true // the start of a text counts as after a space
	end := func() {
		switch {
		case run == 0:
		case run >= denseRun:
			n += 0.9 * float64(run)
		case digits:
			n += 0.5 * float64(run)
		case letters:
			n += 0.6 + 0.15*float64(run)
		default:
			n += 0.6 * float64(run)
		}
		run, letters, digits = 0, true, true
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			run, letters, spaced = run+1, false, false
			continue
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			run, digits, spaced = run+1, false, false
			continue
		}
		end()
		if unicode.IsSpace(r) {
			spaced = true
			continue
		}
		if spaced {
			n += 0.9
		}
		spaced = false
		if isCJK(r) {
			n += 0.7
		} else {
			n++
		}
	}
	end()
	return int(math.Ceil(n))
}

// splitAfter cuts s after each match of seam, keeping the seam with what precedes it.
func splitAfter(s string, seam *regexp.Regexp) []string {
	var parts []string
	start := 0
	for _, at := range seam.FindAllStringIndex(s, -1) {
		parts = append(parts, s[start:at[1]])
		start = at[1]
	}
	if start < len(s) {
		parts = append(parts, s[start:])
	}
	return parts
}

// fitHeadingPath shortens a heading path that, with the title, would take more than
// headingPathTokens: the nearest two levels stay behind an ellipsis, then the nearest one, then
// that one cut short. The same path goes into the embedding input and the keyword index.
func fitHeadingPath(title, path string) string {
	fits := func(p string) bool { return chunkTokens(title+headingSeparator+p) <= headingPathTokens }
	if fits(path) {
		return path
	}
	parts := strings.Split(path, headingSeparator)
	for keep := min(2, len(parts)); keep >= 1; keep-- {
		short := strings.Join(parts[len(parts)-keep:], headingSeparator)
		if keep < len(parts) {
			short = "…" + headingSeparator + short
		}
		if path = short; fits(path) {
			return path
		}
	}
	runes := []rune(parts[len(parts)-1])
	for len(runes) > 8 && !fits(string(runes)+"…") {
		runes = runes[:len(runes)*3/4]
	}
	return string(runes) + "…"
}

// nestedUnits cuts the text of a list item or a quote into sentences, except the lines of the
// code blocks inside it: each of those is a unit of its own.
func nestedUnits(text string, codeLines map[string]bool, code []string) []string {
	if len(codeLines) == 0 {
		return sentencesProtected(text, code)
	}
	var units []string
	var prose strings.Builder
	flush := func() {
		if prose.Len() > 0 {
			units = append(units, sentencesProtected(prose.String(), code)...)
			prose.Reset()
		}
	}
	for _, line := range strings.SplitAfter(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case codeLines[trimmed]:
			flush()
			units = append(units, line)
		case trimmed == "" && prose.Len() == 0 && len(units) > 0:
			units[len(units)-1] += line // a blank line stays with the line before it
		default:
			prose.WriteString(line)
		}
	}
	flush()
	return units
}

// The extra state keeps source whitespace and synthetic context apart when short pieces merge.
type packedPiece struct {
	piece
	prefix string
	tail   string
}

func packSection(blocks []block, budget int) (pieces []piece, forced int) {
	// A section that fits the budget whole is one chunk. The soft target only spreads a section
	// that does not fit over pieces of similar size; it never cuts one that fits (切片.md 3.1).
	var parts []string
	for _, b := range blocks {
		if s := blockContent(b); strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
	}
	whole := strings.TrimSpace(strings.Join(parts, blockSep))
	if whole == "" {
		return nil, 0
	}
	if chunkTokens(whole) <= budget+chunkWholeTokens-chunkTargetTokens {
		return []piece{newPacked(whole, "", "", blocks[0].startLine, blocks[len(blocks)-1].endLine, 0).piece}, 0
	}

	var out []packedPiece
	var cur packedPiece
	flush := func() {
		if cur.text != "" {
			out = append(out, cur)
			cur = packedPiece{}
		}
	}
	appendParts := func(parts []packedPiece) {
		if len(parts) == 0 {
			return
		}
		if len(parts) > 1 {
			flush()
			out = append(out, parts[:len(parts)-1]...)
			cur = parts[len(parts)-1]
		} else {
			p := parts[0]
			if cur.text != "" && (chunkTokens(cur.text) >= chunkSoftTokens || chunkTokens(joinPacked(cur, p).text) > budget) {
				flush()
			}
			if cur.text == "" {
				cur = p
			} else {
				cur = joinPacked(cur, p)
			}
		}
		if chunkTokens(cur.text) > budget {
			flush()
		}
	}
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		intro, introStart, introEnd, firstGlue := "", b.startLine, b.endLine, blockSep
		var introCode []string
		for b.intro && i+1 < len(blocks) {
			if intro != "" {
				intro += blockSep
			}
			intro += blockContent(b)
			introEnd = b.endLine
			introCode = append(introCode, b.code...)
			i++
			b = blocks[i]
		}
		repeatIntro := intro
		// A table or a code block that fits is not cut to keep its lead-in beside it: the lead-in
		// goes ahead on its own. (A list is: its items read on from the lead-in.)
		if alone := blockContent(b); intro != "" && (b.kind == packTable || b.kind == packCode) &&
			chunkTokens(intro+blockSep+alone) > budget+chunkWholeTokens-chunkTargetTokens && chunkTokens(alone) <= budget+chunkWholeTokens-chunkTargetTokens {
			appendParts([]packedPiece{newPacked(intro, blockSep, "", introStart, introEnd, 0)})
			intro, repeatIntro = "", ""
		}
		if intro != "" && chunkTokens(intro) > budget {
			// Only the final part ends in the introducer; earlier sentences can stand on their own.
			lead := block{kind: packParagraph, units: sentencesProtected(intro, introCode), startLine: introStart, endLine: introEnd, code: introCode}
			parts, n := packBlock(lead, budget, "", "", introStart)
			forced += n
			if len(parts) > 0 {
				flush()
				out = append(out, parts[:len(parts)-1]...)
				last := parts[len(parts)-1]
				intro, firstGlue = last.text+last.tail, last.glue
			}
		}
		parts, n := packBlock(b, budget, intro, repeatIntro, introStart)
		forced += n
		if len(parts) > 0 {
			parts[0].glue = firstGlue + strings.TrimPrefix(parts[0].glue, blockSep)
		}
		appendParts(parts)
	}
	flush()

	for i := 0; i+1 < len(out); {
		joined := joinPacked(out[i], out[i+1])
		if chunkTokens(out[i].text) < chunkMinTokens && chunkTokens(joined.text) <= budget {
			out[i+1] = joined
			out = append(out[:i], out[i+1:]...)
		} else {
			i++
		}
	}
	if last := len(out) - 1; last > 0 && chunkTokens(out[last].text) < chunkMinTokens {
		if joined := joinPacked(out[last-1], out[last]); chunkTokens(joined.text) <= budget {
			out[last-1] = joined
			out = out[:last]
		}
	}
	for i, p := range out {
		if i == 0 {
			p.glue = ""
		} else {
			p.glue = out[i-1].tail + p.glue
		}
		pieces = append(pieces, p.piece)
	}
	return pieces, forced
}

func blockContent(b block) string {
	s := strings.Join(b.units, b.sep)
	if b.header != "" {
		if s == "" {
			return b.header
		}
		return b.header + blockSep + s
	}
	return s
}

func packBlock(b block, budget int, intro, repeatIntro string, introStart int) ([]packedPiece, int) {
	whole := blockContent(b)
	firstPrefix, repeatPrefix := "", ""
	if intro != "" {
		firstPrefix = intro + blockSep
		if b.kind == packList {
			rs := []rune(repeatIntro)
			repeatPrefix = string(rs[max(0, len(rs)-30):]) + blockSep
		}
	}
	whole = firstPrefix + whole
	start := b.startLine
	if intro != "" {
		start = introStart
	}
	if strings.TrimSpace(whole) == "" {
		return nil, 0
	}
	if chunkTokens(whole) <= budget+chunkWholeTokens-chunkTargetTokens || len(b.units) == 0 {
		return []packedPiece{newPacked(whole, blockSep, "", start, b.endLine, 0)}, 0
	}
	if b.header != "" {
		firstPrefix += b.header + blockSep
		repeatPrefix = b.header + blockSep
	}

	var out []packedPiece
	var raw strings.Builder
	raw.WriteString(firstPrefix)
	prefix, glue := firstPrefix, blockSep
	hasUnits, hasContent, longLines, forced := false, false, 0, 0
	flush := func() {
		if !hasContent {
			return
		}
		repeated := ""
		from := start
		if len(out) > 0 {
			repeated, from = repeatPrefix, b.startLine
		}
		out = append(out, newPacked(raw.String(), glue, repeated, from, b.endLine, longLines))
		raw.Reset()
		raw.WriteString(repeatPrefix)
		prefix = repeatPrefix
		hasUnits, hasContent, longLines = false, false, 0
	}
	var put func(string, string, int)
	put = func(unit, sep string, level int) {
		if hasContent && strings.TrimSpace(unit) != "" && (chunkTokens(strings.TrimSpace(raw.String())) >= chunkSoftTokens || chunkTokens(raw.String()+sep+unit) > budget) {
			flush()
		}
		if !hasUnits && len(out) > 0 {
			glue = sep
		}
		join := ""
		if hasUnits {
			join = sep
		}
		oversize := chunkTokens(raw.String()+join+unit) > budget
		// What does not fit is cut at the next finer seam: a code block between its lines; a list
		// item or a quote between its paragraphs, then its lines (sub-items), then its sentences;
		// a sentence at a clause, a space and, last, anywhere (counted). Rows and code lines stay.
		const finest = 4
		if !hasContent && oversize && level < finest {
			var smaller []string
			nextLevel := finest
			nested := b.kind == packList || b.kind == packQuote
			switch {
			case b.kind == packCode && level == 0:
				smaller = strings.SplitAfter(unit, "\n")
			case b.kind == packCode || b.kind == packTable || b.codeLines[strings.TrimSpace(unit)]:
			default:
				remaining := budget - chunkTokens(prefix)
				if prefix != "" {
					remaining-- // Independent rounding must not make a prefixed fragment exceed the cap.
				}
				if remaining <= 0 {
					break
				}
				if nested && level < 1 {
					smaller, nextLevel = splitAfter(unit, blankLines), 1
				}
				if len(smaller) <= 1 && nested && level < 2 {
					smaller, nextLevel = strings.SplitAfter(unit, "\n"), 2
				}
				if len(smaller) <= 1 && nested && level < 3 {
					smaller, nextLevel = nestedUnits(unit, b.codeLines, b.code), 3
				}
				if len(smaller) <= 1 {
					var n int
					smaller, n = splitSentenceProtected(unit, remaining, b.code)
					forced += n
					nextLevel = finest
				}
			}
			if len(smaller) > 1 {
				for i, part := range smaller {
					boundary := ""
					if i == 0 {
						boundary = sep
					}
					put(part, boundary, nextLevel)
				}
				return
			}
		}
		if hasUnits {
			raw.WriteString(sep)
		}
		raw.WriteString(unit)
		hasUnits = true
		hasContent = hasContent || strings.TrimSpace(unit) != ""
		if (b.kind == packCode || b.kind == packTable) && oversize && chunkTokens(unit) > budget && (level > 0 || !strings.Contains(unit, "\n")) {
			longLines++
		}
		if oversize && hasContent {
			// Rows and code lines retain their meaning when indivisible source or context exhausts the cap.
			flush()
		}
	}
	for i, unit := range b.units {
		sep := b.sep
		if i == 0 {
			sep = ""
		}
		put(unit, sep, 0)
	}
	flush()
	return out, forced
}

func newPacked(raw, glue, repeated string, start, end, longLines int) packedPiece {
	left := strings.TrimLeftFunc(raw, unicode.IsSpace)
	text := strings.TrimRightFunc(left, unicode.IsSpace)
	leading := raw[:len(raw)-len(left)]
	if repeated != "" {
		// Whitespace belonging to repeated context was never part of the source boundary.
		trimmed := strings.TrimLeftFunc(repeated, unicode.IsSpace)
		leading = strings.TrimPrefix(leading, repeated[:len(repeated)-len(trimmed)])
	}
	return packedPiece{
		piece:  piece{text: text, glue: glue + leading, startLine: start, endLine: end, longLines: longLines},
		prefix: strings.TrimLeftFunc(repeated, unicode.IsSpace),
		tail:   left[len(text):],
	}
}

func joinPacked(a, b packedPiece) packedPiece {
	a.text += a.tail + b.glue + strings.TrimPrefix(b.text, b.prefix)
	a.tail = b.tail
	a.endLine = b.endLine
	a.longLines += b.longLines
	return a
}
