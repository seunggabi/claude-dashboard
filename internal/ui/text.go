package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/seunggabi/claude-dashboard/internal/handoffcli"
)

// oneLine makes a text from outside safe for one line of the screen: nothing in
// it can act on the terminal or start another line.
func oneLine(s string) string {
	return strings.NewReplacer("\n", `\x0a`, "\t", `\x09`).Replace(handoffcli.Visible(s))
}

// cut shortens s to a display width and shows that it did.
func cut(s string, width int) string {
	switch {
	case width <= 0:
		return ""
	case width <= 3:
		return ansi.Truncate(s, width, "")
	}
	return ansi.Truncate(s, width, "...")
}

// cell is cut, filled up with spaces to the width.
func cell(s string, width int) string {
	s = cut(s, width)
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}
