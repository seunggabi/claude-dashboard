package handoffcli

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// isHidden reports whether a terminal would act on r, or reorder text around
// it, instead of showing it: C0, DEL, C1 and the bidirectional controls.
func isHidden(r rune) bool {
	switch {
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r == 0x061c, r == 0x200e, r == 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// Visible rewrites control characters in text bound for a terminal as \xNN or
// \uNNNN. Newline and tab stay. Bytes that are not UTF-8 are shown as \xNN.
func Visible(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\n' || r == '\t' || !isHidden(r):
			b.WriteString(s[i : i+size])
		case r < 0x80:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
		i += size
	}
	return b.String()
}

// cell is Visible for one table field: newline and tab are shown too, so a
// value cannot forge another column or row.
func cell(s string) string {
	return strings.NewReplacer("\n", `\x0a`, "\t", `\x09`).Replace(Visible(s))
}
