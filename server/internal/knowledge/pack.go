package knowledge

import (
	"math"
	"strings"
	"unicode"
)

const (
	chunkSoftTokens = 300
	chunkHardTokens = 450
	chunkMinTokens  = 60
	// chunkFitTokens is the estimate a chunk may reach. chunkTokens is an estimate: on the
	// development corpus it reads 0.86 to 1.21 times the real count (1st percentile 0.89), so a text
	// estimated at chunkFitTokens has at most chunkHardTokens real tokens in all but the rarest
	// case. The hard cap comes first: a unit whose real count is just under the cap may be cut
	// although it would have fitted (切片.md 3.4).
	chunkFitTokens = chunkHardTokens * 88 / 100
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
	if budget <= 0 {
		// An exhausted title budget cannot be repaired by destroying otherwise valid source text.
		var raw []string
		p := packedPiece{}
		for _, b := range blocks {
			if s := blockContent(b); strings.TrimSpace(s) != "" {
				raw = append(raw, s)
				if p.startLine == 0 {
					p.startLine = b.startLine
				}
				p.endLine = b.endLine
				if b.kind == packCode {
					for _, line := range strings.Split(s, "\n") {
						if strings.TrimSpace(line) != "" && chunkTokens(line) > budget {
							p.longLines++
						}
					}
				}
			}
		}
		p.text = strings.TrimSpace(strings.Join(raw, blockSep))
		if p.text != "" {
			pieces = append(pieces, p.piece)
		}
		return pieces, 0
	}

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
	if chunkTokens(whole) <= budget {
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
	if chunkTokens(whole) <= budget || len(b.units) == 0 {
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
		if !hasContent && oversize && level < 2 {
			var smaller []string
			nextLevel := 2
			if b.kind == packCode && level == 0 {
				smaller = strings.SplitAfter(unit, "\n")
				nextLevel = 1
			} else if b.kind != packCode && b.kind != packTable && !b.codeLines[strings.TrimSpace(unit)] {
				remaining := budget - chunkTokens(prefix)
				if prefix != "" {
					remaining-- // Independent rounding must not make a prefixed fragment exceed the cap.
				}
				if remaining > 0 {
					if b.kind == packList && level == 0 {
						smaller = nestedUnits(unit, b.codeLines, b.code)
						nextLevel = 1
					}
					if len(smaller) <= 1 {
						var n int
						smaller, n = splitSentenceProtected(unit, remaining, b.code)
						forced += n
						nextLevel = 2
					}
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
		if b.kind == packCode && oversize && chunkTokens(unit) > budget && (level > 0 || !strings.Contains(unit, "\n")) {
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
