package logpattern

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

func parse(raw string) []Token {
	return parseLimit(raw, MaxTokens)
}

func parseLimit(raw string, limit int) []Token {
	text := strings.TrimSpace(raw)
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}
	if message, ok := jsonMessage(text); ok {
		text = message
	} else {
		text = stripLogfmt(text)
	}
	start, verb := sqlStart(text)
	c := collapsed{tokens: make([]Token, 0, min(limit, MaxTokens)+1), limit: limit}
	if start >= 0 {
		end := sqlEnd(text, start)
		tokenize(text[:start]+verb, false, c.add)
		c.add(Token{Text: Wildcard, Wild: true})
		first := true
		tokenize(text[end:], false, func(token Token) bool {
			if first {
				// The separator belongs to the suffix, including its original attachment to SQL.
				token.Glue = end > 0 && !spaceAt(text, end)
				first = false
			}
			return c.add(token)
		})
	} else {
		tokenize(text, false, c.add)
	}
	tokens := c.tokens
	if len(tokens) > limit {
		tokens = tokens[:limit]
	}
	if len(tokens) == 0 {
		return []Token{{Text: "<empty>"}}
	}
	return tokens
}

func jsonMessage(text string) (string, bool) {
	if len(text) < 2 || text[0] != '{' || text[len(text)-1] != '}' {
		return "", false
	}
	var object map[string]any
	if json.Unmarshal([]byte(text), &object) != nil {
		return "", false
	}
	message := jsonString(object, "msg", "message", "@m", "@mt", "short_message", "log", "body", "event")
	problem := ""
	for _, key := range [...]string{"error", "err", "exception", "error.message"} {
		value := jsonValue(object, key)
		if text, ok := value.(string); ok {
			problem = text
		} else if nested, ok := value.(map[string]any); ok && key != "error.message" {
			problem = jsonString(nested, "message", "msg")
		}
		if problem != "" {
			break
		}
	}
	if problem != "" {
		message += " error=" + problem
	}
	return message, message != ""
}

func jsonString(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := jsonValue(object, key).(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func jsonValue(object map[string]any, key string) any {
	if value, ok := object[key]; ok {
		return value
	}
	// Prefer the exact spelling, then the lexically first spelling, so conflicting case
	// variants cannot make a template depend on Go's map iteration order.
	var matches []string
	for name := range object {
		if strings.EqualFold(name, key) {
			matches = append(matches, name)
		}
	}
	sort.Strings(matches)
	if len(matches) > 0 {
		return object[matches[0]]
	}
	return nil
}

func stripLogfmt(text string) string {
	type pair struct{ start, end int }
	var removed []pair
	pairs := 0
	for i := 0; i < len(text); {
		i = skipSpace(text, i)
		if i == len(text) {
			break
		}
		start := i
		for i < len(text) && logfmtKeyByte(text[i]) {
			i++
		}
		if i == start || i == len(text) || text[i] != '=' {
			i = skipWord(text, i)
			continue
		}
		key := text[start:i]
		i++
		valid := true
		if i < len(text) && text[i] == '"' {
			i++
			closed := false
			for i < len(text) {
				if text[i] == '\\' && i+1 < len(text) {
					i += 2
				} else if text[i] == '"' {
					i++
					closed = true
					break
				} else {
					i++
				}
			}
			valid = closed && (i == len(text) || spaceAt(text, i))
		} else {
			i = skipWord(text, i)
		}
		if !valid {
			i = skipWord(text, i)
			continue
		}
		pairs++
		switch key {
		case "ts", "time", "timestamp", "t", "level", "lvl", "severity",
			"trace_id", "traceid", "traceID", "span_id", "spanid", "spanID":
			removed = append(removed, pair{start, i})
		}
	}
	if pairs < 3 || len(removed) == 0 {
		return text
	}
	var result strings.Builder
	last := 0
	for _, span := range removed {
		result.WriteString(text[last:span.start])
		last = span.end
	}
	result.WriteString(text[last:])
	return result.String()
}

func logfmtKeyByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' ||
		b >= '0' && b <= '9' || b == '_' || b == '.' || b == '-'
}

func spaceAt(text string, i int) bool {
	r, _ := utf8.DecodeRuneInString(text[i:])
	return unicode.IsSpace(r)
}

func skipSpace(text string, i int) int {
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += size
	}
	return i
}

func skipWord(text string, i int) int {
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			break
		}
		i += size
	}
	return i
}

// sqlStart finds the first statement verb that its companion keyword follows. Where select and
// update look for theirs anywhere later in the line, the last place each companion starts a word
// is found once, so a line full of verbs stays one pass.
func sqlStart(text string) (int, string) {
	last := map[string]int{}
	for i := 0; i < len(text); i++ {
		if i > 0 {
			r, _ := utf8.DecodeLastRuneInString(text[:i])
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
				continue
			}
		}
		var word, next string
		switch text[i] {
		case 's', 'S':
			word, next = "select", "from"
		case 'i', 'I':
			word, next = "insert", "into"
		case 'u', 'U':
			word, next = "update", "set"
		case 'd', 'D':
			word, next = "delete", "from"
		default:
			continue
		}
		end, ok := sqlKeyword(text, i, word)
		if !ok {
			continue
		}
		if word == "insert" || word == "delete" {
			if _, ok := sqlKeyword(text, skipSpace(text, end), next); ok {
				return i, strings.ToUpper(word)
			}
			continue
		}
		at, seen := last[next]
		if !seen {
			at = lastSQLKeyword(text, next)
			last[next] = at
		}
		if at > end {
			return i, strings.ToUpper(word)
		}
	}
	return -1, ""
}

// lastSQLKeyword is where word last appears after whitespace as a keyword, or -1.
func lastSQLKeyword(text, word string) int {
	at := -1
	for i := 1; i < len(text); i++ {
		if r, _ := utf8.DecodeLastRuneInString(text[:i]); unicode.IsSpace(r) {
			if _, ok := sqlKeyword(text, i, word); ok {
				at = i
			}
		}
	}
	return at
}

func sqlKeyword(text string, start int, word string) (int, bool) {
	end := start + len(word)
	return end, end < len(text) && strings.EqualFold(text[start:end], word) && spaceAt(text, end)
}

var sqlTailWords = regexp.MustCompile(`(?i)\b(select|from|where|set|values|into|join|and|or|order|group|limit|in)\b`)

// sqlEnd is the first separator after start whose tail holds no "=" and no SQL word. Every
// separator ends in a space, so a tail is clean exactly when it begins after the line's last "="
// and after the start of its last SQL word; both are found once.
func sqlEnd(text string, start int) int {
	dirty := strings.LastIndex(text, "=")
	if words := sqlTailWords.FindAllStringIndex(text, -1); len(words) > 0 {
		dirty = max(dirty, words[len(words)-1][0])
	}
	for i := start + 1; i < len(text); i++ {
		for _, separator := range [...]string{": ", "; ", " - ", " | ", "] ", ") "} {
			if strings.HasPrefix(text[i:], separator) && i+len(separator) > dirty {
				return i
			}
		}
	}
	return len(text)
}

func tokenize(text string, template bool, emit func(Token) bool) {
	produced := false
	spaced := true
	httpSeen, httpStatusSeen := false, false
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			spaced = true
			i += size
			continue
		}
		glue := produced && !spaced
		spaced = false
		if template && strings.HasPrefix(text[i:], Wildcard) {
			if !emit(Token{Text: Wildcard, Wild: true, Glue: glue}) {
				return
			}
			produced = true
			i += len(Wildcard)
			continue
		}
		start := i
		switch {
		case delimiter(r):
			i += size
		case unicode.Is(unicode.Han, r):
			for n := 0; n < HanPiece && i < len(text); n++ {
				r, size = utf8.DecodeRuneInString(text[i:])
				if !unicode.Is(unicode.Han, r) {
					break
				}
				i += size
			}
		default:
			for i < len(text) {
				r, size = utf8.DecodeRuneInString(text[i:])
				if unicode.IsSpace(r) || delimiter(r) || unicode.Is(unicode.Han, r) ||
					template && strings.HasPrefix(text[i:], Wildcard) {
					break
				}
				i += size
			}
		}
		word := text[start:i]
		wild := !template && variableWord(word)
		if !template {
			switch word {
			case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
				httpSeen = true
				httpStatusSeen = false
			case "HTTP":
				if strings.HasPrefix(text[start:], "HTTP/") {
					httpSeen = true
					httpStatusSeen = false
				}
			}
			if len(word) <= 3 && decimalWord(word) {
				httpStatus := len(word) == 3 && word[0] >= '1' && word[0] <= '5'
				switch {
				// An exit code is not an HTTP status even when it falls in its range: 137 must stay 137.
				case numericKey(text[:start], "exit_code", "exitcode", "errno", "rc", "signal",
					"exit code", "exited with code", "exit status", "with code"):
					wild = false
				// The status of an access line stands alone after the request; a number glued into
				// the path (/items/204) is an id, not a status.
				case httpStatus && (httpSeen && !httpStatusSeen && !glue || numericKey(text[:start],
					"status", "status_code", "statuscode", "http_status", "code", "返回", "状态码")):
					word, wild = word[:1]+"xx", false
					if httpSeen {
						httpStatusSeen = true
					}
				case numericKey(text[:start], "code"):
					wild = false
				}
			}
		}
		if wild {
			word = Wildcard
		}
		if !emit(Token{Text: word, Wild: wild, Glue: glue}) {
			return
		}
		produced = true
	}
}

// The window is strictly larger than the longest key ("exited with code", 16 bytes)
// plus one rune, so a truncated suffix cannot match a key at its start.
const numericKeyWindow = 32

func numericKey(prefix string, keys ...string) bool {
	prefix = strings.TrimRightFunc(prefix, func(r rune) bool {
		return unicode.IsSpace(r) || r == '=' || r == ':' || r == '"' || r == '\''
	})
	// Whitespace within a phrase is immaterial, but punctuation inside it is not.
	var suffix [numericKeyWindow + utf8.UTFMax]byte
	n := len(suffix)
	for i := len(prefix); i > 0 && len(suffix)-n < numericKeyWindow; {
		r, size := utf8.DecodeLastRuneInString(prefix[:i])
		i -= size
		if unicode.IsSpace(r) {
			for i > 0 {
				r, size = utf8.DecodeLastRuneInString(prefix[:i])
				if !unicode.IsSpace(r) {
					break
				}
				i -= size
			}
			if i == 0 {
				break
			}
			n--
			suffix[n] = ' '
			continue
		}
		n -= size
		copy(suffix[n:], prefix[i:i+size])
	}
	tail := suffix[n:]
	for _, key := range keys {
		start := len(tail) - len(key)
		if start < 0 || !strings.EqualFold(string(tail[start:]), key) {
			continue
		}
		first, _ := utf8.DecodeRuneInString(key)
		if start == 0 || unicode.Is(unicode.Han, first) {
			return true
		}
		before, _ := utf8.DecodeLastRune(tail[:start])
		if !unicode.IsLetter(before) && !unicode.IsDigit(before) && before != '_' {
			return true
		}
	}
	return false
}

func delimiter(r rune) bool {
	switch r {
	case '=', ',', ';', '(', ')', '[', ']', '{', '}', '"', '\'', '<', '>', '|', ':', '/',
		'，', '。', '：', '；', '（', '）', '【', '】', '「', '」', '、', '！', '？', '“', '”', '‘', '’':
		return true
	}
	return false
}

func variableWord(word string) bool {
	hex := len(word) >= 16
	for i := 0; i < len(word); i++ {
		b := word[i]
		if b >= '0' && b <= '9' {
			return true
		}
		if !(b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
			hex = false
		}
	}
	return hex
}

type collapsed struct {
	tokens []Token
	limit  int
}

func (c *collapsed) add(token Token) bool {
	// Only the last token can be removed, so one extra token fixes the prefix.
	if len(c.tokens) > c.limit {
		return false
	}
	if token.Wild && len(c.tokens) > 0 {
		last := c.tokens[len(c.tokens)-1]
		if last.Wild {
			return true
		}
		if token.Glue && last.Glue && len(c.tokens) > 1 && c.tokens[len(c.tokens)-2].Wild {
			switch last.Text {
			case ":", "/", ".", "-", ",":
				c.tokens = c.tokens[:len(c.tokens)-1]
				return true
			}
		}
	}
	c.tokens = append(c.tokens, token)
	return len(c.tokens) <= c.limit
}

func content(token Token) bool {
	if !token.Wild {
		for _, r := range token.Text {
			if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Han, r) {
				return true
			}
		}
	}
	return false
}

func numericConstant(token Token) bool {
	if !token.Wild {
		for _, r := range token.Text {
			if unicode.IsDigit(r) {
				return true
			}
		}
	}
	return false
}

func display(tokens []Token) string {
	var text strings.Builder
	for i, token := range tokens {
		if i > 0 && !token.Glue {
			text.WriteByte(' ')
		}
		text.WriteString(token.Text)
	}
	return text.String()
}

func shapePatternOf(tokens []Token, truncated bool) string {
	if len(tokens) == 1 && tokens[0].Text == "<empty>" && !tokens[0].Wild {
		return ""
	}
	var pattern strings.Builder
	pattern.WriteString(`^\s*`)
	for i, token := range tokens {
		if i > 0 && !token.Glue {
			pattern.WriteString(`\s+`)
		}
		text := token.Text
		switch {
		case token.Wild:
			pattern.WriteString(`(?:\S+(?:\s+\S*[0-9]\S*)*)`)
		case len(text) == 3 && text[0] >= '1' && text[0] <= '5' && text[1:] == "xx":
			pattern.WriteString("(?:" + text[:1] + "[0-9]{2}|" + text + ")")
		default:
			pattern.WriteString(regexp.QuoteMeta(text))
		}
	}
	if truncated {
		pattern.WriteString(`.*$`)
	} else {
		pattern.WriteString(`\s*$`)
	}
	return pattern.String()
}

func tailShapes(template []Token, raws []string) []string {
	if len(template) < MaxTokens {
		return nil
	}
	var groups []Template
	for _, raw := range raws {
		if end := strings.IndexAny(raw, "\r\n"); end >= 0 {
			raw = raw[:end]
		}
		full := parseLimit(raw, MaxLineTokens)
		if len(full) >= MaxLineTokens {
			continue
		}
		tail := full[min(len(full), MaxTokens):]
		lineContent := 0
		for _, token := range tail {
			if content(token) {
				lineContent++
			}
		}
		best, bestSimilarity := -1, -1.0
		for i := range groups {
			similarity := tailSimilarity(groups[i].Tokens, tail, lineContent)
			if similarity > bestSimilarity {
				best, bestSimilarity = i, similarity
			}
			if similarity == 1 {
				break
			}
		}
		if bestSimilarity >= SimilarityThreshold {
			joinTokens(&groups[best], tail)
		} else {
			groups = append(groups, Template{Tokens: tail})
		}
	}
	var patterns []string
	for _, group := range groups {
		tokens := slices.Concat(template[:MaxTokens], group.Tokens)
		patterns = append(patterns, shapePatternOf(tokens, false))
	}
	return patterns
}

func tailSimilarity(template, tokens []Token, lineContent int) float64 {
	if len(template) != len(tokens) {
		return -1
	}
	equal, templateContent := 0, 0
	for i, token := range template {
		if (numericConstant(token) || numericConstant(tokens[i])) &&
			(token.Wild != tokens[i].Wild || token.Text != tokens[i].Text) {
			return -1
		}
		if content(token) {
			templateContent++
			if content(tokens[i]) && token.Text == tokens[i].Text {
				equal++
			}
		}
	}
	denominator := max(lineContent, templateContent)
	if denominator == 0 {
		if slices.Equal(template, tokens) {
			return 1
		}
		return -1
	}
	return float64(equal) / float64(denominator)
}

func parseTemplate(text string) []Token {
	// The empty-line sentinel is one token despite its delimiter-shaped spelling.
	if text == "<empty>" {
		return []Token{{Text: text}}
	}
	tokens := make([]Token, 0, MaxTokens)
	tokenize(text, true, func(token Token) bool {
		tokens = append(tokens, token)
		return true
	})
	return tokens
}

func matches(template []Token, raw string) bool {
	tokens := parse(raw)
	if len(template) != len(tokens) {
		return false
	}
	for i, token := range template {
		if !token.Wild && (tokens[i].Wild || tokens[i].Text != token.Text) {
			return false
		}
	}
	return true
}

func normalizeLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "fatal", "critical", "crit", "emerg", "alert", "panic":
		return LevelFatal
	case "error", "err":
		return LevelError
	case "warn", "warning":
		return LevelWarn
	case "info", "information", "notice":
		return LevelInfo
	case "debug":
		return LevelDebug
	case "trace":
		return LevelTrace
	default:
		return LevelUnknown
	}
}

func inferLevel(raw string) string {
	if i := strings.IndexAny(raw, "\r\n"); i >= 0 {
		raw = raw[:i]
	}
	text := strings.TrimSpace(raw)
	if strings.HasPrefix(text, "{") {
		var object map[string]any
		if json.Unmarshal([]byte(text), &object) == nil {
			for _, key := range [...]string{"level", "lvl", "severity", "@l", "loglevel", "log.level"} {
				if level := normalizeLevel(jsonString(object, key)); level != LevelUnknown {
					return level
				}
			}
		}
	}
	if len(raw) > 160 {
		raw = raw[:160]
	}
	for i := 0; i < len(raw); i++ {
		if i > 0 {
			r, _ := utf8.DecodeLastRuneInString(raw[:i])
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
				continue
			}
		}
		for _, key := range [...]string{"level", "lvl", "severity", "@l", "loglevel", "log.level"} {
			j := i
			quoted := raw[j] == '"'
			if quoted {
				j++
			}
			if len(raw)-j < len(key) || !strings.EqualFold(raw[j:j+len(key)], key) {
				continue
			}
			j += len(key)
			if quoted {
				if j == len(raw) || raw[j] != '"' {
					continue
				}
				j++
			}
			j = skipSpace(raw, j)
			separator := byte('=')
			if quoted {
				separator = ':'
			}
			if j == len(raw) || raw[j] != separator {
				continue
			}
			j = skipSpace(raw, j+1)
			valueQuoted := j < len(raw) && raw[j] == '"'
			if quoted && !valueQuoted {
				continue
			}
			if valueQuoted {
				j++
			}
			start := j
			for j < len(raw) && logfmtKeyByte(raw[j]) {
				j++
			}
			if valueQuoted && (j == len(raw) || raw[j] != '"') {
				continue
			}
			if level := normalizeLevel(raw[start:j]); level != LevelUnknown {
				return level
			}
		}
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] == '[' {
			if end := strings.IndexByte(raw[i+1:], ']'); end >= 0 {
				if level := normalizeLevel(raw[i+1 : i+1+end]); level != LevelUnknown {
					return level
				}
			}
		}
	}
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRuneInString(raw[i:])
		if !unicode.IsLetter(r) {
			i += size
			continue
		}
		start := i
		for i < len(raw) {
			r, size = utf8.DecodeRuneInString(raw[i:])
			if !unicode.IsLetter(r) {
				break
			}
			i += size
		}
		switch raw[start:i] {
		case "FATAL", "PANIC", "CRITICAL", "ERROR", "WARN", "WARNING", "INFO", "DEBUG", "TRACE":
			return normalizeLevel(raw[start:i])
		}
	}
	return LevelUnknown
}

func continuation(raw string) bool {
	if raw == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(raw)
	text := strings.TrimSpace(raw)
	if unicode.IsSpace(first) {
		next, _ := utf8.DecodeRuneInString(text)
		return !unicode.IsDigit(next)
	}
	if javaThrowable(text) {
		return true
	}
	if strings.HasPrefix(text, "Caused by:") || text == "Traceback (most recent call last):" {
		return true
	}
	if strings.HasPrefix(text, "goroutine ") && strings.HasSuffix(text, "]:") {
		fields := strings.Fields(text)
		if len(fields) >= 3 && decimalWord(fields[1]) && strings.HasPrefix(fields[2], "[") {
			return true
		}
	}
	if strings.HasPrefix(text, "...") {
		fields := strings.Fields(text)
		return len(fields) == 3 && fields[0] == "..." && decimalWord(fields[1]) && fields[2] == "more"
	}
	return false
}

func decimalWord(word string) bool {
	if word == "" {
		return false
	}
	for _, r := range word {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// javaThrowable reports whether a line starts with a qualified exception class, the way a stack
// trace printed after a log line begins ("java.sql.SQLException: …"): it belongs to that line.
func javaThrowable(text string) bool {
	end := strings.IndexAny(text, ": 	")
	if end < 0 {
		end = len(text)
	}
	class := text[:end]
	if !strings.Contains(class, ".") || !(strings.HasSuffix(class, "Exception") || strings.HasSuffix(class, "Error")) {
		return false
	}
	for _, r := range class {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '_' && r != '$' {
			return false
		}
	}
	return true
}
