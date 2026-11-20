// Package textutil holds small string helpers shared across packages.
package textutil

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
