package knowledge

import (
	"sort"
	"strings"
	"unicode"
)

const (
	snippetRunes = 160
	snippetLead  = 30 // runes of context kept before the first hit
	ellipsis     = "……"

	wrappedLineRunes = 20 // a line at least this long that ends mid-text was wrapped, not broken
)

// span is a highlighted range [start, end) in Unicode code points, which is what the console
// slices with Array.from(text).
type span [2]int

type match struct {
	start, end, term int
}

// findMatches returns every occurrence of every term in the text, compared in folded form and
// ordered by start. It follows what the index can match: a CJK term anywhere, a Latin term only
// where an indexed lexeme starts (see wordStart), since queries match Latin lexemes by prefix.
func findMatches(text string, terms []string) []match {
	narrow := []rune(text)
	for i, r := range narrow {
		narrow[i] = narrowRune(r)
	}
	folded := make([]rune, len(narrow))
	for i, r := range narrow {
		folded[i] = unicode.ToLower(r)
	}
	var out []match
	for t, term := range terms {
		needle := []rune(term)
		if len(needle) == 0 {
			continue
		}
		latin := !isCJK(needle[0])
		for i := 0; i+len(needle) <= len(folded); i++ {
			if equalRunes(folded[i:i+len(needle)], needle) && (!latin || wordStart(narrow, i)) {
				out = append(out, match{start: i, end: i + len(needle), term: t})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].start < out[j].start })
	return out
}

// wordStart reports whether an indexed Latin lexeme can start at rs[i]: at the start of the text,
// after anything but a letter or digit (separators, punctuation, space and CJK all count), or at
// a camel case boundary as camelParts cuts them. rs is the text with full-width forms narrowed.
func wordStart(rs []rune, i int) bool {
	if i == 0 {
		return true
	}
	prev, cur := rs[i-1], rs[i]
	if !isWordRune(prev) || prev == '_' {
		return true
	}
	lowerToUpper := unicode.IsLower(prev) && unicode.IsUpper(cur)
	acronymEnd := unicode.IsUpper(prev) && unicode.IsUpper(cur) && i+1 < len(rs) && unicode.IsLower(rs[i+1])
	return lowerToUpper || acronymEnd
}

func equalRunes(a, b []rune) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// highlight returns the merged ranges where the terms occur in text, compared in folded form.
func highlight(text string, terms []string) []span {
	spans := []span{}
	for _, m := range findMatches(text, terms) {
		if n := len(spans); n > 0 && m.start <= spans[n-1][1] {
			spans[n-1][1] = max(spans[n-1][1], m.end)
			continue
		}
		spans = append(spans, span{m.start, m.end})
	}
	return spans
}

// snippet cuts a window of about snippetRunes from the content, starting a little before the hit
// that lets the window cover the most distinct terms, and highlights the terms inside it.
// Content without a hit (the chunk matched on its title or heading) yields its beginning.
func snippet(content string, terms []string) (string, []span) {
	rs := []rune(strings.Join(strings.Fields(joinWrappedCJK(content)), " "))
	start := 0
	if len(rs) > snippetRunes {
		start = bestWindow(findMatches(string(rs), terms))
		start = max(0, min(start, len(rs)-snippetRunes))
	}
	end := min(len(rs), start+snippetRunes)
	text := string(rs[start:end])
	if start > 0 && !strings.HasPrefix(text, "…") && !strings.HasPrefix(text, "...") {
		text = ellipsis + text
	}
	if end < len(rs) && !strings.HasSuffix(text, "…") && !strings.HasSuffix(text, "...") {
		text += ellipsis
	}
	return text, highlight(text, terms)
}

// joinWrappedCJK drops a single line break between two CJK characters when the line before it
// is long enough to have been wrapped, so a word wrapped across lines shows and highlights as one
// word. After a short line (a small heading, a list entry) the break stays and becomes a space.
// The index reads through every such break regardless, so recall does not depend on this guess.
func joinWrappedCJK(s string) string {
	if !strings.Contains(s, "\n") {
		return s
	}
	rs := []rune(s)
	out := make([]rune, 0, len(rs))
	lineStart := 0
	for i, r := range rs {
		if r != '\n' {
			out = append(out, r)
			continue
		}
		wrapped := i-lineStart >= wrappedLineRunes && i+1 < len(rs) && isCJK(rs[i+1]) && i > 0 && isCJK(rs[i-1])
		if !wrapped {
			out = append(out, r)
		}
		lineStart = i + 1
	}
	return string(out)
}

// bestWindow picks the window start that covers the most distinct terms, the earliest on a tie.
func bestWindow(matches []match) int {
	best, bestCount := 0, -1
	for i, m := range matches {
		if i > 0 && m.start == matches[i-1].start {
			continue
		}
		from := max(0, m.start-snippetLead)
		distinct := map[int]bool{}
		for _, other := range matches[i:] {
			if other.start >= from+snippetRunes {
				break
			}
			if other.end <= from+snippetRunes {
				distinct[other.term] = true
			}
		}
		if len(distinct) > bestCount {
			best, bestCount = from, len(distinct)
		}
	}
	return best
}
