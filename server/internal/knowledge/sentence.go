package knowledge

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	sentenceLinks         = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|www\.|mailto:)[^\s<>"“”‘’。！？；，、：…]+|(?:[a-z]:[\\/]|\\\\|\.{0,2}/|~/|[a-z0-9_~@%.-]+[\\/])[^\s<>"“”‘’。！？；，、：…]+`)
	sentenceNumbers       = regexp.MustCompile(`\b[vV]?[0-9]+(?:(?:\.[0-9]+)+|(?:,[0-9]{3})+(?:\.[0-9]+)?)(?:[-+][a-zA-Z0-9]+(?:[.-][a-zA-Z0-9]+)*)?\b`)
	sentenceIPv6          = regexp.MustCompile(`(?i)(?:[0-9a-f]{0,4}:){2,}[0-9a-f:.]*(?:%[a-z0-9_.-]+)?`)
	sentenceAbbreviations = regexp.MustCompile(`(?i)\b(?:e\.g\.|i\.e\.|etc\.|vs\.)`)
	sentenceListNumbers   = regexp.MustCompile(`(?m)^[ \t]*(?:[0-9]+[.)](?:[ \t]+|\r?$)|[0-9一二三四五六七八九十百零〇]+[、．])`)
)

const maxProtectedBracket = 120 // runes between a pair of brackets kept as one

func sentencesProtected(paragraph string, code []string) []string {
	runes, protected := sentenceProtection(paragraph, code)
	var units []string
	start := 0
	for i := 0; i < len(runes); i++ {
		if protected[i] || !strings.ContainsRune("。！？；….!?", runes[i]) {
			continue
		}
		chinese := strings.ContainsRune("。！？；…", runes[i])
		end := i + 1
		for end < len(runes) && !protected[end] && strings.ContainsRune("。！？；….!?", runes[end]) {
			chinese = chinese || strings.ContainsRune("。！？；…", runes[end])
			end++
		}
		// Closing quotes belong to the sentence, rather than opening the next unit.
		for end < len(runes) && !protected[end] && strings.ContainsRune("\"'”’»」』", runes[end]) {
			end++
		}
		if !chinese && end < len(runes) && !unicode.IsSpace(runes[end]) {
			continue
		}
		for end < len(runes) && unicode.IsSpace(runes[end]) && !protected[end] {
			end++
		}
		units = append(units, string(runes[start:end]))
		start = end
		i = end - 1
	}
	if start < len(runes) {
		units = append(units, string(runes[start:]))
	}
	return units
}

func splitSentenceProtected(sentence string, budget int, code []string) (parts []string, forced int) {
	if sentence == "" {
		return nil, 0
	}
	if chunkTokens(sentence) <= budget {
		return []string{sentence}, 0
	}
	runes, protected := sentenceProtection(sentence, code)
	for start := 0; start < len(runes); {
		limit := sentencePrefix(runes, start, budget)
		if limit == len(runes) {
			parts = append(parts, string(runes[start:]))
			break
		}
		cut := 0
		for i := limit; i > start; i-- {
			if !protected[i-1] && strings.ContainsRune("，、：,:", runes[i-1]) {
				cut = i
				break
			}
		}
		if cut == 0 {
			for i := limit; i > start; i-- {
				if !protected[i-1] && unicode.IsSpace(runes[i-1]) {
					cut = i
					break
				}
			}
		}
		if cut == 0 {
			cut = limit
			// Moving a protected span to the next piece avoids cutting one that fits by itself.
			if protected[cut-1] && protected[cut] {
				for cut > start && protected[cut-1] {
					cut--
				}
				if cut == start {
					cut = limit // A protected span itself over the cap still needs the final fallback.
				}
			}
			forced++
		}
		parts = append(parts, string(runes[start:cut]))
		start = cut
	}
	return parts, forced
}

// sentencePrefix bounds its search locally so a pathological paragraph does not repeatedly scan
// its entire remaining tail. A nonpositive budget must still make progress by one rune.
func sentencePrefix(runes []rune, start, budget int) int {
	lo, hi := start, start+1
	for chunkTokens(string(runes[start:hi])) <= budget {
		lo = hi
		if hi == len(runes) {
			return hi
		}
		hi = start + min(len(runes)-start, 2*(hi-start))
	}
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if chunkTokens(string(runes[start:mid])) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return max(start+1, lo)
}

func sentenceProtection(s string, code []string) ([]rune, []bool) {
	runes := []rune(s)
	protected := make([]bool, len(runes))
	byteRunes := make([]int, len(s)+1)
	n := 0
	for i := range s {
		byteRunes[i] = n
		n++
	}
	byteRunes[len(s)] = len(runes)
	mark := func(start, end int) {
		for i := byteRunes[start]; i < byteRunes[end]; i++ {
			protected[i] = true
		}
	}
	for _, span := range sentenceLinks.FindAllStringIndex(s, -1) {
		end := span[1]
		// A URL or path may be followed immediately by sentence punctuation in prose.
		for end > span[0] {
			r, size := utf8.DecodeLastRuneInString(s[span[0]:end])
			if !strings.ContainsRune(".,!?;:)]}）】》〉」』", r) {
				break
			}
			end -= size
		}
		mark(span[0], end)
	}
	for _, span := range sentenceIPv6.FindAllStringIndex(s, -1) {
		end := span[0] + len(strings.TrimRight(s[span[0]:span[1]], "."))
		mark(span[0], end)
	}
	for _, pattern := range []*regexp.Regexp{sentenceNumbers, sentenceAbbreviations, sentenceListNumbers} {
		for _, span := range pattern.FindAllStringIndex(s, -1) {
			mark(span[0], span[1])
		}
	}
	// AST rendering removes delimiters, so its literal code values restore the lost protection.
	seenCode := make(map[string]bool)
	for _, value := range code {
		if value == "" || seenCode[value] {
			continue
		}
		seenCode[value] = true
		// Occurrences may overlap (a long run of one character): each is found once and only the
		// part past the last mark is marked, so the work stays linear in the text.
		marked := 0
		eachOccurrence(s, value, func(start int) {
			if !utf8.RuneStart(s[start]) {
				return
			}
			end := start + len(value)
			mark(max(start, marked), end)
			marked = end
		})
	}
	type backticks struct{ start, end int }
	var ticks []backticks
	for i := 0; i < len(runes); i++ {
		if runes[i] != '`' {
			continue
		}
		end := i + 1
		for end < len(runes) && runes[end] == '`' {
			end++
		}
		ticks = append(ticks, backticks{start: i, end: end})
		i = end - 1
	}
	nextTick := make([]int, len(ticks))
	byLength := make(map[int]int)
	for i := len(ticks) - 1; i >= 0; i-- {
		length := ticks[i].end - ticks[i].start
		nextTick[i] = -1
		if next, ok := byLength[length]; ok {
			nextTick[i] = next
		}
		byLength[length] = i
	}
	for i := 0; i < len(ticks); i++ {
		if next := nextTick[i]; next >= 0 {
			for k := ticks[i].start; k < ticks[next].end; k++ {
				protected[k] = true
			}
			i = next
		}
	}
	type bracket struct {
		at    int
		close rune
	}
	var stack []bracket
	for i, r := range runes {
		if protected[i] {
			continue
		}
		var closing rune
		switch r {
		case '(':
			closing = ')'
		case '（':
			closing = '）'
		case '[':
			closing = ']'
		case '【':
			closing = '】'
		case '{':
			closing = '}'
		case '《':
			closing = '》'
		case '〈':
			closing = '〉'
		}
		if closing != 0 {
			stack = append(stack, bracket{at: i, close: closing})
			continue
		}
		if len(stack) > 0 && r == stack[len(stack)-1].close {
			open := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			// A parenthetical is kept together; a long stretch between brackets is ordinary text.
			if len(stack) == 0 && i-open.at <= maxProtectedBracket {
				for k := open.at; k <= i; k++ {
					protected[k] = true
				}
			}
		}
	}
	// An unclosed bracket protects nothing: it would keep every later sentence end from being one.
	return runes, protected
}

// eachOccurrence calls found with the byte offset of every occurrence of value in s, overlapping
// ones included, in ascending order. It is the Knuth-Morris-Pratt search: searching again from
// one character after each match would compare the whole value again every time.
func eachOccurrence(s, value string, found func(start int)) {
	fail := make([]int, len(value))
	for i, k := 1, 0; i < len(value); i++ {
		for k > 0 && value[i] != value[k] {
			k = fail[k-1]
		}
		if value[i] == value[k] {
			k++
		}
		fail[i] = k
	}
	for i, k := 0, 0; i < len(s); i++ {
		for k > 0 && s[i] != value[k] {
			k = fail[k-1]
		}
		if s[i] == value[k] {
			k++
		}
		if k == len(value) {
			found(i + 1 - len(value))
			k = fail[k-1]
		}
	}
}
