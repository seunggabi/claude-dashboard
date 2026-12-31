package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

// column is one column of the session list with collaboration.
type column struct {
	title string
	width int // with the gap to the next one
	value func(session.Session, HandoffRow) string
}

// handoffColumns returns the columns of the list. The name and the partner are as
// wide as they need to be, up to a limit.
func handoffColumns(sessions []session.Session, h Handoff) []column {
	name, partner := len("NAME"), len("PARTNER")
	for _, s := range sessions {
		name = max(name, lipgloss.Width(oneLine(s.Name)))
		partner = max(partner, lipgloss.Width(h.Rows[s.Name].partner()))
	}
	return []column{
		{"NAME", min(name, 40) + 2, func(s session.Session, _ HandoffRow) string { return s.Name }},
		{"PROJECT", 20, func(s session.Session, _ HandoffRow) string { return s.Project }},
		{"CLI", 8, func(s session.Session, _ HandoffRow) string { return s.Agent }},
		{"BRANCH", 20, func(s session.Session, _ HandoffRow) string { return s.Branch }},
		{"STATUS", 12, func(s session.Session, _ HandoffRow) string { return s.StatusString() }},
		{"ROLE", 8, func(_ session.Session, r HandoffRow) string { return r.Role }},
		{"PARTNER", min(partner, 40) + 2, func(_ session.Session, r HandoffRow) string { return r.partner() }},
		{"NEW", 5, func(_ session.Session, r HandoffRow) string { return r.unread() }},
		{"UPTIME", 10, func(s session.Session, _ HandoffRow) string { return s.Uptime() }},
		{"CPU", 8, func(s session.Session, _ HandoffRow) string { return fmt.Sprintf("%.1f%%", s.CPU) }},
		{"MEM", 8, func(s session.Session, _ HandoffRow) string { return fmt.Sprintf("%.1f%%", s.Memory) }},
		{"PATH", 40, func(s session.Session, _ HandoffRow) string { return s.Path }},
	}
}

// partner is the session that the row names; the detail view lists the others.
func (r HandoffRow) partner() string {
	switch len(r.Items) {
	case 0:
		return ""
	case 1:
		return r.Items[0].Partner
	}
	return fmt.Sprintf("%s +%d", r.Items[0].Partner, len(r.Items)-1)
}

func (r HandoffRow) unread() string {
	switch {
	case r.Unread == 0:
		return ""
	case r.Unread > 99:
		return "99+"
	}
	return fmt.Sprint(r.Unread)
}

// RenderHandoffDashboard is RenderDashboard for a list with linked sessions.
// Every session takes exactly one line.
func RenderHandoffDashboard(sessions []session.Session, h Handoff, cursor, width, scrollOffset, visibleRows int) string {
	columns := handoffColumns(sessions, h)
	line := func(idx string, value func(column) string) string {
		var b strings.Builder
		b.WriteString(" " + cell(idx, 4))
		for _, c := range columns {
			b.WriteString(cell(oneLine(value(c)), c.width-2) + "  ")
		}
		return cut(strings.TrimRight(b.String(), " "), width-1)
	}

	var b strings.Builder
	b.WriteString(styles.Header.Render(" "+line("#", func(c column) string { return c.title })) + "\n")
	end := min(scrollOffset+visibleRows, len(sessions))
	if scrollOffset > 0 {
		b.WriteString(styles.Muted.Render(fmt.Sprintf("  ▲ %d more above", scrollOffset)) + "\n")
	}
	for i := scrollOffset; i < end; i++ {
		s := sessions[i]
		row := line(fmt.Sprint(i+1), func(c column) string { return c.value(s, h.Rows[s.Name]) })
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color(styles.SessionColor(s.Name))).Render("▌"))
		switch {
		case i == cursor:
			b.WriteString(styles.Selected.Render(cell(row, width-1)))
		case s.Status == session.StatusActive:
			b.WriteString(styles.Active.Render(row))
		case s.Status == session.StatusWaiting:
			b.WriteString(styles.Waiting.Render(row))
		default:
			b.WriteString(row)
		}
		b.WriteString("\n")
	}
	if end < len(sessions) {
		b.WriteString(styles.Muted.Render(fmt.Sprintf("  ▼ %d more below", len(sessions)-end)) + "\n")
	}
	return b.String()
}

// HandoffNotice is the line that says what is wrong with the mailboxes.
func HandoffNotice(h Handoff, width int) string {
	text := "  " + h.Notices[0]
	if n := len(h.Notices) - 1; n > 0 {
		text += fmt.Sprintf(" (and %d more)", n)
	}
	return styles.Waiting.Render(cut(text, width))
}
