// Package textutil holds small string helpers shared across packages.
package textutil

import "strings"

// DSMLStart locates a DeepSeek marker or a possible prefix at the end of streamed text.
// A partial prefix must be held back until another chunk disambiguates it.
func DSMLStart(s string) (index int, complete bool) {
	const marker = "DSML"
	for offset := 0; offset < len(s); {
		i := strings.IndexByte(s[offset:], '<')
		if i < 0 {
			break
		}
		index = offset + i
		offset = index + 1
		tail := strings.TrimLeft(s[offset:], " \t\r\n")
		tail = strings.TrimLeft(strings.TrimPrefix(tail, "/"), " \t\r\n|｜")
		n := min(len(tail), len(marker))
		if strings.EqualFold(tail[:n], marker[:n]) {
			return index, n == len(marker)
		}
	}
	return -1, false
}

// CutRunes returns s cut to at most n runes.
func CutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ClipRunes returns s cut to at most n runes, with "…" appended when anything was cut.
func ClipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
