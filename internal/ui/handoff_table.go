package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/agent9s/internal/session"
	"github.com/seunggabi/agent9s/internal/styles"
)

// column is one column of the session list with collaboration.
type column struct {
	title string
	width int // with the gap to the next one
	extra int // the columns with the highest number go first when the list is narrow; 0 stays
	value func(session.Session, HandoffRow) string
}

// handoffColumns returns the columns that fit into the width. The name, the state
// and what belongs to the collaboration stay. The name gets the room it needs
// before the partner does.
func handoffColumns(sessions []session.Session, h Handoff, filter TaskFilter, width int) []column {
	name, partner := len("NAME"), len("PARTNER")
	for _, s := range sessions {
		name = max(name, lipgloss.Width(oneLine(s.Name)))
		partner = max(partner, lipgloss.Width(h.Rows[s.Name].partner(filter)))
	}
	columns := []column{
		{"NAME", min(name, 40) + 2, 0, func(s session.Session, _ HandoffRow) string { return s.Name }},
		{"PROJECT", 20, 1, func(s session.Session, _ HandoffRow) string { return s.Project }},
		{"CLI", 8, 2, func(s session.Session, _ HandoffRow) string { return s.Agent }},
		{"BRANCH", 20, 3, func(s session.Session, _ HandoffRow) string { return s.Branch }},
		{"STATUS", 12, 0, func(s session.Session, _ HandoffRow) string { return s.StatusString() }},
		{"ROLE", 8, 0, func(_ session.Session, r HandoffRow) string { return r.Role }},
		{"PARTNER", min(partner, 40) + 2, 0, func(_ session.Session, r HandoffRow) string { return r.partner(filter) }},
		{"TASK", 12, 0, func(_ session.Session, r HandoffRow) string { return r.task(filter) }},
		{"NEW", 5, 0, func(_ session.Session, r HandoffRow) string { return r.unread() }},
		{"UPTIME", 10, 4, func(s session.Session, _ HandoffRow) string { return s.Uptime() }},
		{"CPU", 8, 5, func(s session.Session, _ HandoffRow) string { return percent(s, s.CPU) }},
		{"MEM", 8, 6, func(s session.Session, _ HandoffRow) string { return percent(s, s.Memory) }},
		{"PATH", 12, 7, func(s session.Session, _ HandoffRow) string { return s.Path }},
	}
	// The marker and the number take 6, and the last column needs no gap.
	room := width - 6 + 2
	for _, c := range columns {
		room -= c.width
	}
	for n := 7; n > 0 && room < 0; n-- {
		columns = slices.DeleteFunc(columns, func(c column) bool {
			if c.extra == n {
				room += c.width
			}
			return c.extra == n
		})
	}
	resize := func(title string, by, least int) {
		for i := range columns {
			if c := &columns[i]; c.title == title {
				before := c.width
				c.width = max(c.width+by, min(least, c.width))
				room -= c.width - before
			}
		}
	}
	if room > 0 {
		resize("PATH", room, 0)
	}
	if room < 0 {
		resize("PARTNER", room, 10)
	}
	if room < 0 {
		resize("NAME", room, 26)
	}
	return columns
}

// partner is the session that the row names; the detail view lists the others.
func (r HandoffRow) partner(filter TaskFilter) string {
	others := map[string]bool{}
	for _, i := range r.Items {
		others[i.Link] = true
	}
	switch len(others) {
	case 0:
		return ""
	case 1:
		return r.Items[0].Partner
	}
	return fmt.Sprintf("%s +%d", r.First(filter).Partner, len(others)-1)
}

// task is the state of the most urgent task, or of the one that the list is
// filtered by. Tasks that are over are only in the detail view, but damage to one
// of them is named here too.
func (r HandoffRow) task(filter TaskFilter) string {
	if len(r.Items) == 0 {
		return ""
	}
	first := r.First(filter)
	if first.Task != "" && !first.State.Final() && first.word() != "" {
		return first.word()
	}
	// Damage goes before the trouble of a link without a task: the detail view
	// still says that trouble.
	if slices.ContainsFunc(r.Items, func(i HandoffItem) bool { return i.Damaged }) {
		return "damaged"
	}
	if first.Task == "" {
		return first.Trouble
	}
	return ""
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
func RenderHandoffDashboard(sessions []session.Session, h Handoff, filter TaskFilter, cursor, width, scrollOffset, visibleRows int) string {
	columns := handoffColumns(sessions, h, filter, width)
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
	if len(sessions) == 0 {
		b.WriteString("\n" + styles.Muted.Render(cut("  No session matches the filter.", width)) + "\n")
		return b.String()
	}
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
