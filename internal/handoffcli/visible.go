package handoffcli

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// isHidden reports whether a terminal would act on r, or reorder text around
// it, instead of showing it, or shows nothing: control characters (Cc), format
// characters (Cf, with the bidirectional controls, zero width characters and
// tags), and the line and paragraph separators (Zl, Zp). The joiner inside an emoji
// sequence is one of them, without an exception: its parts are then shown apart.
//
// blanks are other characters that show nothing. That list cannot be complete.
func isHidden(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, blanks)
}

// blanks leaves out U+FE00 to U+FE0F, which ordinary emoji need.
var blanks = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x115f, Hi: 0x1160, Stride: 1}, // Hangul fillers
		{Lo: 0x2800, Hi: 0x2800, Stride: 1}, // braille blank
		{Lo: 0x3164, Hi: 0x3164, Stride: 1}, // Hangul filler
		{Lo: 0xffa0, Hi: 0xffa0, Stride: 1}, // half width Hangul filler
	},
	R32: []unicode.Range32{{Lo: 0xe0100, Hi: 0xe01ef, Stride: 1}}, // variation selectors
}

// Visible rewrites control characters in text bound for a terminal as \xNN,
// \uNNNN or \UNNNNNNNN. Newline and tab stay. Bytes that are not UTF-8 are shown as \xNN.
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
		case r > 0xffff:
			fmt.Fprintf(&b, `\U%08x`, r)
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
