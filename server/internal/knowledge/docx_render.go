package knowledge

import (
	"regexp"
	"strings"
	"unicode"
)

type docxInlineMode int

const (
	inlineBody    docxInlineMode = iota // may contain hard line breaks
	inlineHeading                       // single line, no emphasis
	inlineCell                          // single line, pipes escaped
)

// renderInline turns runs into Markdown inline text.
func renderInline(pieces []docxPiece, mode docxInlineMode) string {
	// Merge neighbours with the same formatting (collected first, then joined once: appending
	// to a string run by run is quadratic in a paragraph of many runs).
	var segs []docxPiece
	var texts [][]string
	for _, pc := range pieces {
		pc.text = strings.ReplaceAll(pc.text, " ", " ")
		if mode != inlineBody {
			pc.text = strings.ReplaceAll(pc.text, "\n", " ")
		}
		if mode == inlineHeading {
			pc.bold = false
		}
		if n := len(segs); n > 0 && segs[n-1].bold == pc.bold && segs[n-1].code == pc.code {
			texts[n-1] = append(texts[n-1], pc.text)
		} else {
			segs = append(segs, pc)
			texts = append(texts, []string{pc.text})
		}
	}
	for i := range segs {
		segs[i].text = strings.Join(texts[i], "")
	}

	var out strings.Builder
	var prev rune
	lineStart := mode == inlineBody
	for i, s := range segs {
		var next rune
		if i+1 < len(segs) {
			next, _ = docxFirstRune(segs[i+1].text)
		}
		var piece string
		switch {
		case s.code:
			piece = docxCodeSpan(s.text, mode == inlineCell)
		default:
			text := strings.ReplaceAll(s.text, "\t", " ")
			if s.bold {
				lead, core, trail := docxSplitSpaces(text)
				if core == "" {
					piece = text
				} else {
					piece = lead + "**" + docxEscapeMarkdown(core, 0, 0, false) + "**" + trail
				}
			} else {
				piece = docxEscapeMarkdown(text, prev, next, lineStart)
			}
		}
		out.WriteString(piece)
		if r, ok := docxLastRune(s.text); ok {
			prev = r
			lineStart = r == '\n'
		}
	}

	s := out.String()
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	// Drop blank lines at both ends (leading/trailing line breaks in Word).
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if mode == inlineBody {
		return strings.Join(lines, "\\\n")
	}
	return strings.Join(lines, " ")
}

func docxFirstRune(s string) (rune, bool) {
	for _, r := range s {
		return r, true
	}
	return 0, false
}

func docxLastRune(s string) (rune, bool) {
	rs := []rune(s)
	if len(rs) == 0 {
		return 0, false
	}
	return rs[len(rs)-1], true
}

func docxSplitSpaces(s string) (lead, core, trail string) {
	core = strings.TrimLeft(s, " \t\n")
	lead = s[:len(s)-len(core)]
	t := strings.TrimRight(core, " \t\n")
	trail = core[len(t):]
	return lead, t, trail
}

// docx_codeSpan renders an inline code span, choosing a backtick fence that the content cannot close.
func docxCodeSpan(s string, inTable bool) string {
	s = strings.TrimSpace(strings.NewReplacer("\n", " ", "\t", " ").Replace(s))
	if s == "" {
		return ""
	}
	if inTable {
		s = strings.ReplaceAll(s, "|", `\|`)
	}
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + s + fence
}

func mdWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

var docxEntityRE = regexp.MustCompile(`^&(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});`)

// docx_escapeMarkdown escapes characters that Markdown would otherwise interpret. prev and next are
// the neighbouring characters outside s (0 when none); lineStart says s begins a line.
// Underscores between two letters or digits stay as they are: CommonMark does not treat them as
// emphasis there, and identifiers such as max_connections must stay searchable.
func docxEscapeMarkdown(s string, prev, next rune, lineStart bool) string {
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		p, n := prev, next
		if i > 0 {
			p = rs[i-1]
		}
		if i+1 < len(rs) {
			n = rs[i+1]
		}
		atStart := (i == 0 && lineStart) || (i > 0 && rs[i-1] == '\n')
		eol := func(c rune) bool { return c == 0 || c == '\n' || c == ' ' || c == '\t' }

		switch r {
		case '\\', '*', '`', '[', ']', '<', '>', '|', '#', '~':
			b.WriteByte('\\')
		case '_':
			if !(mdWordRune(p) && mdWordRune(n)) {
				b.WriteByte('\\')
			}
		case '-', '+':
			if atStart && (eol(n) || n == '-') {
				b.WriteByte('\\')
			}
		case '=':
			if atStart {
				b.WriteByte('\\')
			}
		case '.', ')':
			if eol(n) && i > 0 {
				j := i - 1
				for j >= 0 && rs[j] >= '0' && rs[j] <= '9' {
					j--
				}
				digits := i - 1 - j
				if digits >= 1 && digits <= 9 && (j >= 0 && rs[j] == '\n' || j < 0 && lineStart) {
					b.WriteByte('\\')
				}
			}
		case '&':
			// An entity is at most 34 characters; matching the whole rest of the text at every
			// '&' would be quadratic.
			if docxEntityRE.MatchString(string(rs[i:min(i+40, len(rs))])) {
				b.WriteByte('\\')
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

func renderDocx(blocks []docxBlock) string {
	var out strings.Builder
	for i, blk := range blocks {
		if i > 0 {
			prev := blocks[i-1]
			switch {
			case prev.kind == blockList && blk.kind == blockList:
				out.WriteString("\n")
			case prev.kind == blockQuote && blk.kind == blockQuote:
				out.WriteString("\n>\n")
			default:
				out.WriteString("\n\n")
			}
		}
		switch blk.kind {
		case blockHeading:
			out.WriteString(strings.Repeat("#", blk.level) + " " + blk.text)
		case blockList:
			pad := strings.Repeat(" ", blk.indent)
			cont := pad + strings.Repeat(" ", len(blk.marker))
			out.WriteString(pad + blk.marker + strings.ReplaceAll(blk.text, "\n", "\n"+cont))
		case blockCode:
			text := strings.Join(blk.lines, "\n")
			// A fence longer than any backtick run in the text (computed in one pass; growing
			// the fence until it no longer occurs is quadratic for a long run).
			longest, run := 0, 0
			for i := 0; i < len(text); i++ {
				if text[i] == '`' {
					run++
					longest = max(longest, run)
				} else {
					run = 0
				}
			}
			fence := strings.Repeat("`", max(3, longest+1))
			out.WriteString(fence + "\n" + text + "\n" + fence)
		case blockQuote:
			out.WriteString("> " + strings.ReplaceAll(blk.text, "\n", "\n> "))
		case blockTable:
			docxWriteTable(&out, blk.rows)
		default:
			out.WriteString(blk.text)
		}
	}
	if out.Len() == 0 {
		return ""
	}
	out.WriteString("\n")
	return out.String()
}

func docxWriteTable(out *strings.Builder, rows [][]string) {
	var tb strings.Builder
	writeRow := func(r []string) {
		tb.WriteString("|")
		for _, c := range r {
			tb.WriteString(" " + c + " |")
		}
		tb.WriteString("\n")
	}
	writeRow(rows[0])
	tb.WriteString("|" + strings.Repeat(" --- |", len(rows[0])) + "\n")
	for _, r := range rows[1:] {
		writeRow(r)
	}
	// The caller adds the separator before the next block.
	out.WriteString(strings.TrimSuffix(tb.String(), "\n"))
}
