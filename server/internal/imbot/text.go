package imbot

import (
	"strings"
	"unicode"

	"picus/internal/redact"
)

func cardValue(lang, prefix, value string) string {
	key := prefix + value
	if _, ok := messages[key]; !ok {
		return plain(value)
	}
	return text(lang, key)
}

func plain(s string) string {
	s, _ = redact.String(s)
	var out strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			continue
		}
		out.WriteRune(r)
		if r == '@' && (i+1 == len(runes) || runes[i+1] != '\u200b') {
			out.WriteRune('\u200b')
		}
	}
	return out.String()
}

func cut(s string, runes int) string {
	r := []rune(s)
	if len(r) <= max(runes, 0) {
		return s
	}
	return string(r[:max(runes, 0)]) + "…"
}

func chunks(s string, size, max int) (parts []string, truncated bool) {
	r := []rune(strings.TrimSpace(s))
	if size <= 0 || max <= 0 {
		return nil, len(r) > 0
	}
	for len(r) > 0 && len(parts) < max {
		n := len(r)
		if n > size {
			n = size
			paragraph, newline := 0, 0
			for i := 1; i < size; i++ {
				if r[i] == '\n' {
					newline = i
					if r[i-1] == '\n' {
						paragraph = i - 1
					}
				}
			}
			if paragraph > 0 {
				n = paragraph
			} else if newline > 0 {
				n = newline
			}
		}
		if part := strings.TrimSpace(string(r[:n])); part != "" {
			parts = append(parts, part)
		}
		r = r[n:]
		for len(r) > 0 && r[0] == '\n' {
			r = r[1:]
		}
	}
	return parts, len(strings.TrimSpace(string(r))) > 0
}
