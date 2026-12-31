package ui

import (
	"fmt"

	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

// StatusBar renders the bottom status bar.
func StatusBar(width int, sessionCount int, view string, filter string) string {
	left := styles.StatusKey.Render("Sessions: ") +
		styles.StatusVal.Render(fmt.Sprintf("%d", sessionCount))

	if filter != "" {
		left += "  " + styles.StatusKey.Render("Filter: ") +
			styles.StatusVal.Render(filter)
	}

	right := styles.StatusKey.Render("View: ") +
		styles.StatusVal.Render(view)

	// styles.StatusBar pads one column on each side, inside the given width.
	gap := width - 2 - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 0 {
		gap = 0
	}

	bar := left + lipgloss.NewStyle().Width(gap).Render("") + right

	return styles.StatusBar.Width(width).Render(bar)
}

// FitFilter cuts the text about the filters so that StatusBar takes one line.
func FitFilter(width, sessionCount int, view, filter string) string {
	rest := lipgloss.Width(fmt.Sprintf(" Sessions: %d  Filter:  View: %s ", sessionCount, view))
	return cut(filter, width-rest)
}

// Key is a key that works right now, for the hints and the help.
type Key struct {
	Name  string
	Short string // for the line of hints
	Desc  string // for the help
}

// HandoffHelpBar is HelpBar with the keys for linked sessions. It takes one line:
// what does not fit is left out, and the help has it.
func HandoffHelpBar(width int, context string, keys []Key) string {
	var own string
	for _, k := range keys {
		own += k.Name + ":" + k.Short + "  "
	}
	full, short := "", ""
	switch context {
	case "dashboard":
		full = "↑/↓:nav  enter:attach  d:detail  " + own + "l:logs  g:git  o:overview  n:new  K:kill  /:filter  ?:help  q:quit"
		short = "↑/↓:nav  enter:attach  d:detail  " + own + "?:help  q:quit"
	case "detail":
		full = "esc:back  " + own + "l:logs  K:kill  q:quit"
		short = "esc:back  " + own + "q:quit"
	default:
		full = own + hints(context)
		short = full
	}
	if lipgloss.Width(full) > width {
		full = cut(short, width)
	}
	return styles.Help.Width(width).Render(full)
}

// HelpBar renders the key hints at the bottom.
func HelpBar(width int, context string) string {
	return styles.Help.Width(width).Render(hints(context))
}

func hints(context string) string {
	switch context {
	case "dashboard":
		return "↑/↓:nav  enter:attach  l:logs  g:git  d:detail  o:overview  n:new  K:kill  ^k:kill-idle  ^s:save(attached)  /:filter  ?:help  q:quit"
	case "logs":
		return "↑/↓/j/k:scroll  pgup/pgdn:page  esc:back  q:quit"
	case "overview":
		return "↑/↓:nav  enter:attach  r:refresh  esc/o:back  q:quit"
	case "detail":
		return "esc:back  l:logs  K:kill  q:quit"
	case "create":
		return "tab:next  enter:create  esc:cancel"
	case "confirm":
		return "y:confirm  n:cancel"
	case "help":
		return "esc:close  q:quit"
	case "long help":
		return "↑/↓/j/k:scroll  pgup/pgdn:page  esc:close"
	case "filter":
		return "enter:apply  esc:clear"
	default:
		return "?:help  q:quit"
	}
}
