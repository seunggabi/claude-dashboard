package mcpserver

import (
	"strings"
	"unicode"
)

// Limits in characters: the text comes from other sessions, and may be long to push
// everything else out of sight.
const (
	maxName  = 200
	maxPath  = 1000
	maxText  = 200
	maxTodos = 20
)

// clean removes what is not shown (control and format characters, such as escape
// sequences, text direction and invisible tags) and cuts s to limit characters.
func clean(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp), r >= 0xe0100 && r <= 0xe01ef:
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return s
}

// oneLine turns every run of white space into one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
