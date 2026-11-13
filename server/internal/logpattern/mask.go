package logpattern

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

func parse(raw string) []Token {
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
	if start >= 0 {
		text = text[:start] + verb
	}
	tokens := tokenize(text, false)
	if start >= 0 {
		tokens = append(tokens, Token{Text: Wildcard, Wild: true})
	}
	tokens = collapseWildcards(tokens)
	if len(tokens) > MaxTokens {
		tokens = tokens[:MaxTokens]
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
	firstString := func(keys ...string) string {
		for _, key := range keys {
			if value, ok := object[key].(string); ok && value != "" {
				return value
			}
		}
		return ""
	}
	message := firstString("msg", "message", "log", "body", "event")
	if problem := firstString("error", "err", "exception"); problem != "" {
		message += " error=" + problem
	}
	if message == "" {
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		message = "{" + strings.Join(keys, ",") + "}"
	}
	return message, true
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

func sqlStart(text string) (int, string) {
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
		for j := end; j < len(text); j++ {
			if !spaceAt(text, j) {
				continue
			}
			j = skipSpace(text, j)
			if _, ok := sqlKeyword(text, j, next); ok {
				return i, strings.ToUpper(word)
			}
		}
	}
	return -1, ""
}

func sqlKeyword(text string, start int, word string) (int, bool) {
	end := start + len(word)
	return end, end < len(text) && strings.EqualFold(text[start:end], word) && spaceAt(text, end)
}

func tokenize(text string, template bool) []Token {
	tokens := make([]Token, 0, MaxTokens)
	spaced := true
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if unicode.IsSpace(r) {
			spaced = true
			i += size
			continue
		}
		glue := len(tokens) > 0 && !spaced
		spaced = false
		if template && strings.HasPrefix(text[i:], Wildcard) {
			tokens = append(tokens, Token{Text: Wildcard, Wild: true, Glue: glue})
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
		if wild {
			word = Wildcard
		}
		tokens = append(tokens, Token{Text: word, Wild: wild, Glue: glue})
	}
	return tokens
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

func collapseWildcards(tokens []Token) []Token {
	result := tokens[:0]
	for _, token := range tokens {
		if token.Wild && len(result) > 0 {
			last := result[len(result)-1]
			if last.Wild {
				continue
			}
			if token.Glue && last.Glue && len(result) > 1 && result[len(result)-2].Wild {
				switch last.Text {
				case ":", "/", ".", "-", ",":
					result = result[:len(result)-1]
					continue
				}
			}
		}
		result = append(result, token)
	}
	return result
}

func content(token Token) bool {
	if !token.Wild {
		for _, r := range token.Text {
			if unicode.IsLetter(r) || unicode.Is(unicode.Han, r) {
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

func parseTemplate(text string) []Token {
	// The empty-line sentinel is one token despite its delimiter-shaped spelling.
	if text == "<empty>" {
		return []Token{{Text: text}}
	}
	return tokenize(text, true)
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
	if len(raw) > 160 {
		raw = raw[:160]
	}
	if i := strings.IndexAny(raw, "\r\n"); i >= 0 {
		raw = raw[:i]
	}
	for i := 0; i < len(raw); i++ {
		if i > 0 {
			r, _ := utf8.DecodeLastRuneInString(raw[:i])
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
				continue
			}
		}
		for _, key := range [...]string{"level", "lvl", "severity"} {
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
