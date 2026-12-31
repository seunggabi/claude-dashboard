package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

// detailOrder names the fields of a session, the ones to keep on a low screen
// first.
var detailOrder = []string{"Name", "Status", "Path", "Branch", "Agent", "Uptime", "Project", "Attached", "Started", "PID", "CPU", "Memory"}

// detailRoom is how many lines a linked session has for its fields and items.
func detailRoom(height int) int {
	const around = 7 // title, heading, note and keys, two rules, an empty line
	return max(2, height-around)
}

// visibleItems is how many of the items fit into room. They come first up to four of
// them, then the fields, then more items.
func visibleItems(items, room int) int { return min(items, max(4, room-DetailFields), room-1) }

// RenderHandoffDetail is RenderDetail for a linked session. The fields come in the
// order of detailOrder, and the items stay when they scroll. selected is the item that the keys act on, or -1 when the chosen one is gone.
func RenderHandoffDetail(s *session.Session, r HandoffRow, selected, width, height, first int) string {
	items := visibleItems(len(r.Items), detailRoom(height))
	visible := VisibleFields(len(r.Items), height)
	fields := detailOrder[first : first+visible]

	var b strings.Builder
	rule := strings.Repeat("─", width) + "\n"
	b.WriteString(styles.Title.Render(cut(fmt.Sprintf(" Session Detail: %s ", oneLine(s.Name)), width-1)) + "\n" + rule)
	for _, row := range detailRows(s) {
		if slices.Contains(fields, row.label) {
			b.WriteString("  " + styles.DetailLabel.Render(row.label+":") + " " + styles.DetailValue.Render(cut(oneLine(row.value), width-17)) + "\n")
		}
	}

	head := fmt.Sprintf("Handoff: %s, %d unread", r.Role, r.Unread)
	b.WriteString("\n" + styles.Header.Render("  "+head) + "\n")
	start := min(max(0, selected-items+1), len(r.Items)-items)
	partner := len("PARTNER")
	for _, item := range r.Items {
		partner = max(partner, lipgloss.Width(item.Partner))
	}
	partner = min(partner, max(10, width/3))
	for i := start; i < start+items; i++ {
		line := cut(r.Items[i].line(partner), width-4)
		if i == selected {
			b.WriteString("  " + styles.Selected.Render("> "+line) + "\n")
		} else {
			b.WriteString("    " + line + "\n")
		}
	}
	note := ""
	if selected < 0 {
		note = styles.Waiting.Render(cut("    the chosen task or link is gone, choose another one with ↑/↓", width))
	} else if reason := r.Items[selected].Reason; reason != "" {
		note = styles.Waiting.Render(cut("    the link delivers nothing: "+reason, width))
	}
	b.WriteString(note + "\n" + rule)
	b.WriteString(styles.Help.Render(cut(detailHint(visible), width)) + "\n")
	return b.String()
}

// line is the item in the list of the detail view.
func (i HandoffItem) line(partner int) string {
	title := i.Title
	if i.Task != "" && !i.HasDesign() {
		title = "(the design cannot be read)"
	}
	return cell(i.Partner, partner) + "  " + cell(i.word(), 12) + title
}
