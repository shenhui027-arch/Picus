package knowledge

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
)

// Search runs on lexemes cut by the application, not by PostgreSQL's parser: Latin words and
// identifiers are kept whole (plus their parts), and CJK text is indexed as single characters
// plus overlapping pairs, so any CJK query behaves like a substring match.

const (
	maxLexemeBytes    = 64
	maxLexemePos      = 255   // positions kept per lexeme
	maxPosition       = 16383 // the largest position a tsvector stores
	segmentGap        = 50    // positions left between title, heading and body
	maxKeywords       = 8
	maxKeywordRunes   = 64
	phraseAfterCJKRun = " <2> "
	// fuzzyMinRunes is the CJK run length from which a keyword that matches nowhere as a phrase
	// falls back to its character pairs (see fuzzyForm).
	fuzzyMinRunes = 4
	maxFuzzyAtoms = 32
)

// narrowRune maps a full-width form to its half-width one. Search compares text after this and
// unicode.ToLower, both rune for rune, so offsets in folded text are offsets in the original.
func narrowRune(r rune) rune {
	if r < utf8.RuneSelf {
		return r
	}
	p := width.LookupRune(r)
	if p.Kind() == width.EastAsianFullwidth {
		if n := p.Narrow(); n != 0 {
			return n
		}
	}
	return r
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

func isWordRune(r rune) bool {
	return (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') && !isCJK(r)
}

// unit is one searchable run of text: a Latin word or identifier, or a run of CJK characters.
type unit struct {
	cjk     bool
	text    string   // folded text of the whole unit
	runes   []rune   // folded runes, for CJK runs
	parts   []string // Latin only: the sub-words when the unit has _ . - or camel case
	offsets []int    // offset in the text of each CJK rune, or of the Latin unit's start
}

// splitUnits cuts text into units. Everything that is neither a word rune nor CJK separates units.
// A '.' or '-' stays inside a Latin unit when word runes stand on both sides (10.0.0.1, cert-manager).
func splitUnits(s string) []unit {
	rs := []rune(s)
	for i, r := range rs {
		rs[i] = narrowRune(r)
	}
	var out []unit
	for i := 0; i < len(rs); {
		switch r := rs[i]; {
		case isCJK(r):
			// A single line break between two CJK characters is a wrapped line (PDF text, hard-wrapped
			// files), not a word boundary, so the run goes on across it. A blank line still ends it.
			var folded []rune
			var offsets []int
			j := i
			for j < len(rs) {
				if isCJK(rs[j]) {
					folded = append(folded, unicode.ToLower(rs[j]))
					offsets = append(offsets, j)
					j++
				} else if rs[j] == '\n' && j+1 < len(rs) && isCJK(rs[j+1]) {
					j++
				} else {
					break
				}
			}
			out = append(out, unit{cjk: true, runes: folded, text: string(folded), offsets: offsets})
			i = j
		case isWordRune(r):
			j := i + 1
			for j < len(rs) {
				if isWordRune(rs[j]) {
					j++
				} else if (rs[j] == '.' || rs[j] == '-') && j+1 < len(rs) && isWordRune(rs[j+1]) {
					j += 2
				} else {
					break
				}
			}
			u := latinUnit(rs[i:j])
			u.offsets = []int{i}
			out = append(out, u)
			i = j
		default:
			i++
		}
	}
	return out
}

func isSeparator(r rune) bool { return r == '_' || r == '.' || r == '-' }

// latinUnit indexes an identifier whole, by its parts, and by every suffix that starts after a
// separator, so a prefix query from any separator matches: buffer_pool finds innodb_buffer_pool_size.
func latinUnit(rs []rune) unit {
	whole := strings.ToLower(string(rs))
	var parts []string
	seen := map[string]bool{whole: true}
	add := func(part string) {
		if part = strings.ToLower(part); part != "" && !seen[part] {
			seen[part] = true
			parts = append(parts, part)
		}
	}
	for _, segment := range strings.FieldsFunc(string(rs), isSeparator) {
		for _, part := range camelParts([]rune(segment)) {
			add(part)
		}
	}
	// A suffix longer than maxLexemeBytes never reaches the index (tsvector.put drops it), so it is
	// not built: only the tail that fits is scanned, which keeps the work linear in the input.
	// The size is that of the folded text, the form put measures.
	from, size := len(rs), 0
	for from > 0 {
		size += utf8.RuneLen(unicode.ToLower(rs[from-1]))
		if size > maxLexemeBytes {
			break
		}
		from--
	}
	for i := max(from-1, 0); i < len(rs); i++ {
		if isSeparator(rs[i]) {
			add(string(rs[i+1:]))
		}
	}
	return unit{text: whole, parts: parts}
}

// camelParts splits NotReady into Not, Ready and HTTPServer into HTTP, Server.
func camelParts(rs []rune) []string {
	var parts []string
	start := 0
	for i := 1; i < len(rs); i++ {
		prev, cur := rs[i-1], rs[i]
		lowerToUpper := unicode.IsLower(prev) && unicode.IsUpper(cur)
		acronymEnd := unicode.IsUpper(prev) && unicode.IsUpper(cur) && i+1 < len(rs) && unicode.IsLower(rs[i+1])
		if lowerToUpper || acronymEnd {
			parts = append(parts, string(rs[start:i]))
			start = i
		}
	}
	return append(parts, string(rs[start:]))
}

type tsPosition struct {
	pos    int
	weight byte // 'A', 'B' or 0 for the default weight D
}

// tsvector collects lexemes and positions and renders them as a tsvector literal, so that
// PostgreSQL stores exactly the lexemes cut here.
type tsvector map[string][]tsPosition

func (v tsvector) put(lexeme string, pos int, weight byte) {
	if len(lexeme) > maxLexemeBytes || lexeme == "" {
		return
	}
	pos = min(pos, maxPosition)
	entries := v[lexeme]
	if len(entries) >= maxLexemePos || (len(entries) > 0 && entries[len(entries)-1].pos == pos) {
		return
	}
	v[lexeme] = append(entries, tsPosition{pos: pos, weight: weight})
}

// add indexes text from position start with one weight and returns the last position used
// (start-1 when none).
func (v tsvector) add(text string, start int, weight byte) int {
	return v.addWeighted(text, start, func(int) byte { return weight })
}

// addWeighted is add with the weight chosen by each lexeme's rune offset in the text; a pair of
// CJK characters takes the weight of its first.
func (v tsvector) addWeighted(text string, start int, weightAt func(offset int) byte) int {
	pos := start
	for _, u := range splitUnits(text) {
		if u.cjk {
			for i := range u.runes {
				weight := weightAt(u.offsets[i])
				v.put(string(u.runes[i]), pos+i, weight)
				if i+1 < len(u.runes) {
					v.put(string(u.runes[i:i+2]), pos+i, weight)
				}
			}
			pos += len(u.runes)
			continue
		}
		weight := weightAt(u.offsets[0])
		v.put(u.text, pos, weight)
		for _, part := range u.parts {
			v.put(part, pos, weight)
		}
		pos++
	}
	return pos - 1
}

func (v tsvector) String() string {
	lexemes := make([]string, 0, len(v))
	for lexeme := range v {
		lexemes = append(lexemes, lexeme)
	}
	sort.Strings(lexemes)
	var b strings.Builder
	for i, lexeme := range lexemes {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(quoteLexeme(lexeme))
		b.WriteByte(':')
		for k, p := range v[lexeme] {
			if k > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.Itoa(p.pos))
			if p.weight != 0 {
				b.WriteByte(p.weight)
			}
		}
	}
	return b.String()
}

// Isolate heading weighting from chunking during offline evaluation.
var keywordHeadingPath = true

// chunkVector builds the tsvector literal of one chunk: the document title (weight A), the
// full heading path (weight B) and the body (weight D), with gaps so a phrase cannot span two parts.
// next is the start of the following chunk when the text runs on into it (see continuation). It is
// indexed right after the body, so a word or phrase cut by the chunk boundary still matches, with
// weight C, which the choice of a document's best chunk and its count of other hits leave out:
// the words there are the next chunk's hits. A word across the cut counts here, by its start.
func chunkVector(title, headingPath, content, next string) string {
	v := tsvector{}
	last := v.add(title, 1, 'A')
	last = v.add(headingPath, last+segmentGap, 'B')
	bodyRunes := utf8.RuneCountInString(content)
	v.addWeighted(content+next, last+segmentGap, func(offset int) byte {
		if offset >= bodyRunes {
			return 'C'
		}
		return 0
	})
	return v.String()
}

// quoteLexeme quotes a lexeme for a tsvector or tsquery literal; quotes and backslashes are doubled.
func quoteLexeme(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `'`, `''`) + "'"
}

// searchQuery is a user query turned into tsquery literals.
type searchQuery struct {
	all     string      // every keyword must match
	any     string      // any keyword may match
	phrases []string    // one tsquery phrase per keyword that produced at least one unit
	fuzzy   []fuzzyForm // per keyword, its pair fallback; empty unless the keyword has a long CJK run
	terms   []string    // folded highlight terms
	ignored int         // keywords past the first maxKeywords, left out of the search
}

// parseQuery splits the input on white space into keywords and turns each keyword into a phrase.
// ok is false when no keyword yields a searchable unit.
func parseQuery(input string) (searchQuery, bool) {
	var q searchQuery
	var phrases []string
	seen := map[string]bool{}
	fields := strings.Fields(input)
	if len(fields) > maxKeywords {
		// Ignored keywords are only checked for searchable text, by a linear scan, never tokenized.
		for _, field := range fields[maxKeywords:] {
			if hasSearchable(field) {
				q.ignored++
			}
		}
		fields = fields[:maxKeywords]
	}
	for _, field := range fields {
		field = truncateRunes(field, maxKeywordRunes)
		units := splitUnits(field)
		if len(units) == 0 {
			continue
		}
		phrases = append(phrases, phrase(units))
		q.fuzzy = append(q.fuzzy, fuzzyOf(units))
		for _, u := range units {
			if !seen[u.text] {
				seen[u.text] = true
				q.terms = append(q.terms, u.text)
			}
		}
	}
	if len(phrases) == 0 {
		return q, false
	}
	q.phrases = phrases
	q.all = strings.Join(phrases, " & ")
	q.any = strings.Join(phrases, " | ")
	return q, true
}

// hasSearchable reports whether s holds any character splitUnits would turn into a unit.
func hasSearchable(s string) bool {
	for _, r := range s {
		if r = narrowRune(r); isCJK(r) || isWordRune(r) {
			return true
		}
	}
	return false
}

// phrase joins the units of one keyword with phrase operators. A CJK run of n >= 2 characters is
// matched by its n-1 pairs, which end one position before the run does, so the unit after it
// sits two positions after the last pair.
func phrase(units []unit) string {
	lexemes := 0
	var b strings.Builder
	for i, u := range units {
		if i > 0 {
			if prev := units[i-1]; prev.cjk && len(prev.runes) >= 2 {
				b.WriteString(phraseAfterCJKRun)
			} else {
				b.WriteString(" <-> ")
			}
		}
		switch {
		case !u.cjk:
			b.WriteString(quoteLexeme(u.text) + ":*")
			lexemes++
		case len(u.runes) == 1:
			b.WriteString(quoteLexeme(u.text))
			lexemes++
		default:
			for k := 0; k+1 < len(u.runes); k++ {
				if k > 0 {
					b.WriteString(" <-> ")
				}
				b.WriteString(quoteLexeme(string(u.runes[k : k+2])))
				lexemes++
			}
		}
	}
	if lexemes == 1 {
		return b.String()
	}
	return "(" + b.String() + ")"
}

// Fallback atoms omit single characters and bare numbers so incidental matches cannot lower
// the proportion needed to hold a keyword.
type fuzzyForm struct {
	atoms []string // tsquery of each atom
	terms []string // highlight term of each atom
}

// fuzzyOf builds the fallback of a keyword with a CJK run of at least fuzzyMinRunes characters;
// shorter keywords keep the phrase only, since a two- or three-character word is meant as written.
func fuzzyOf(units []unit) fuzzyForm {
	var f fuzzyForm
	if !slices.ContainsFunc(units, func(u unit) bool { return u.cjk && len(u.runes) >= fuzzyMinRunes }) {
		return f
	}
	add := func(term, atom string) {
		if !slices.Contains(f.atoms, atom) {
			f.atoms, f.terms = append(f.atoms, atom), append(f.terms, term)
		}
	}
	for _, u := range units {
		switch {
		case !u.cjk && utf8.RuneCountInString(u.text) > 1 && strings.IndexFunc(u.text, func(r rune) bool { return !unicode.IsDigit(r) }) >= 0:
			add(u.text, quoteLexeme(u.text)+":*")
		case u.cjk && len(u.runes) > 1:
			for k := 0; k+1 < len(u.runes); k++ {
				pair := string(u.runes[k : k+2])
				add(pair, quoteLexeme(pair))
			}
		}
	}
	if len(f.atoms) < 2 {
		return fuzzyForm{}
	}
	return f
}

// keywordMatch tells the store how to find the keywords in a chunk: atom i counts for keyword
// atomKeyword[i] (1-based), and a chunk holds keyword k when at least need[k-1] of its atoms
// match. A keyword searched as written is one atom needing one; a fuzzy one is its pairs.
type keywordMatch struct {
	atoms             []string
	atomKeyword, need []int32
	phrases           []string // one tsquery per keyword
	all, any          string
	terms             []string // highlight terms, the pairs of fuzzy keywords included
	fuzzy             bool     // some keyword fell back to its pairs
}

// match builds the keyword match with the keywords marked in fuzzy searched by their pairs.
func (q searchQuery) match(fuzzy []bool) keywordMatch {
	m := keywordMatch{terms: slices.Clone(q.terms)}
	used := 0
	for i, p := range q.phrases {
		k := int32(i + 1)
		f := q.fuzzy[i]
		n := min(len(f.atoms), maxFuzzyAtoms-used)
		if !fuzzy[i] || n < 2 {
			m.atoms, m.atomKeyword, m.need, m.phrases = append(m.atoms, p), append(m.atomKeyword, k), append(m.need, 1), append(m.phrases, p)
			continue
		}
		f.atoms, f.terms = f.atoms[:n], f.terms[:n]
		used += n
		for j, a := range f.atoms {
			m.atoms, m.atomKeyword = append(m.atoms, a), append(m.atomKeyword, k)
			if !slices.Contains(m.terms, f.terms[j]) {
				m.terms = append(m.terms, f.terms[j])
			}
		}
		m.need = append(m.need, int32((len(f.atoms)+1)/2))
		m.phrases = append(m.phrases, "("+strings.Join(f.atoms, " | ")+")")
		m.fuzzy = true
	}
	m.all, m.any = strings.Join(m.phrases, " & "), strings.Join(m.phrases, " | ")
	return m
}
