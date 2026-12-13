// Package text has the string helpers shared by the runner's packages:
// cutting text to a length without splitting a character.
package text

import "strings"

// Cut returns s cut to at most n bytes on a character boundary, and whether
// anything was cut.
func Cut(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	if n < 0 {
		n = 0
	}
	// step back to the start of a UTF-8 sequence
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n], true
}

// Clip cuts s to about n bytes and marks the cut.
func Clip(s string, n int) string {
	if c, cut := Cut(s, n); cut {
		return c + " …(cut)"
	}
	return s
}

// OneLine folds all whitespace to single spaces and cuts to about n bytes.
func OneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if c, cut := Cut(s, n); cut {
		return c + "…"
	}
	return s
}
