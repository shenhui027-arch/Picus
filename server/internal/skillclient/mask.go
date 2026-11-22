package skillclient

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaskConfigValue masks secrets by the complete words in a configuration name.
func MaskConfigValue(name, value string) string {
	if sensitiveConfigName(name) {
		return "***"
	}
	return value
}

func sensitiveConfigName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "requirepass", "masterauth", "sasl.jaas.config", "lock_data", "key_info":
		return true
	}
	if strings.HasSuffix(name, ".sasl.jaas.config") {
		return true
	}
	words := strings.FieldsFunc(name, func(r rune) bool {
		return r == '.' || r == '-' || r == '_'
	})
	key := slices.Contains(words, "key")
	for _, word := range words {
		switch word {
		case "password", "passwd", "pwd", "secret", "token", "credential", "credentials", "private", "passphrase":
			return true
		case "auth":
			if !strings.Contains(name, "plugin") {
				return true
			}
		case "ssl", "tls", "api", "access":
			if key {
				return true
			}
		}
	}
	return strings.HasSuffix(name, "key")
}

var uriPassword = regexp.MustCompile(`(\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@'"<>]+:)[^\s/@'"<>]+(@)`)
var assignedPassword = regexp.MustCompile(`(?i)(\b(?:password|pwd)[ \t]*=[ \t]*)(?:"[^"\r\n]*(?:"|$)|'[^'\r\n]*(?:'|$)|[^\s;&"']+)`)

// MaskConnectionStrings masks credentials in URL userinfo and password/pwd assignments.
func MaskConnectionStrings(text string) string {
	text = uriPassword.ReplaceAllString(text, "${1}***${2}")
	return assignedPassword.ReplaceAllString(text, "${1}***")
}

func maskSQLRow(columns, row []string, shortenAll bool) {
	name, value := -1, -1
	for _, candidates := range [][]string{
		{"variable_name", "setting_name", "name", "key", "variable", "setting"},
		{"variable_value", "value", "setting"},
	} {
		for _, candidate := range candidates {
			i := slices.IndexFunc(columns, func(col string) bool { return strings.EqualFold(col, candidate) })
			if i < 0 || i == name {
				continue
			}
			if name < 0 {
				name = i
			} else {
				value = i
			}
			break
		}
		if name < 0 {
			break
		}
	}
	if value >= 0 {
		row[value] = MaskConfigValue(row[name], row[value])
	}
	for i, cell := range row {
		column := strings.ToLower(strings.TrimSpace(columns[i]))
		if i != name || value < 0 || column == "key" {
			cell = MaskConfigValue(column, cell)
		}
		cell = MaskConnectionStrings(cell)
		if shortenAll || strings.HasSuffix(column, "_query") ||
			slices.Contains([]string{"query", "info", "sql", "sql_text", "statement", "digest_text"}, column) {
			for n, offset := 0, 0; offset < len(cell); n++ {
				if n == 200 {
					cell = cell[:offset]
					break
				}
				_, width := utf8.DecodeRuneInString(cell[offset:])
				offset += width
			}
		}
		row[i] = cell
	}
}
