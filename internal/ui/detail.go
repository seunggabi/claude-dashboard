package ui

import (
	"fmt"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

type detailRow struct{ label, value string }

func detailRows(s *session.Session) []detailRow {
	return []detailRow{
		{"Name", s.Name},
		{"Project", s.Project},
		{"Agent", s.Agent},
		{"Status", s.StatusString()},
		{"Uptime", s.Uptime()},
		{"PID", s.PID},
		{"CPU", percent(*s, s.CPU)},
		{"Memory", percent(*s, s.Memory)},
		{"Path", s.Path},
		{"Branch", s.Branch},
		{"Attached", fmt.Sprintf("%v", s.Attached)},
		{"Started", s.StartedAt.Format("2006-01-02 15:04:05")},
	}
}

// DetailFields is the number of fields that a session has in the detail view.
const DetailFields = 12

// VisibleFields is how many of them fit on a screen with height lines for the view of
// a session with this many tasks and links, 0 for one that is not linked.
func VisibleFields(items, height int) int {
	if items == 0 {
		const around = 6 // title, two empty lines, two rules, keys
		return min(DetailFields, max(1, height-around))
	}
	room := detailRoom(height)
	return min(DetailFields, room-visibleItems(items, room))
}

// detailHint is the line with the keys. It names the ones that scroll when not all
// fields are on the screen.
func detailHint(visible int) string {
	hint := "  Press 'l' for logs, 'K' to kill, 'esc' to go back"
	if visible < DetailFields {
		hint += ", PgUp/PgDn for more"
	}
	return hint
}

// RenderDetail renders the session detail view in height lines, with the fields from
// first on.
func RenderDetail(s *session.Session, width, height, first int) string {
	if s == nil {
		return styles.Error.Render("  No session selected")
	}

	var b strings.Builder

	title := styles.Title.Render(fmt.Sprintf(" Session Detail: %s ", s.Name))
	b.WriteString(title)
	b.WriteString("\n")
	b.WriteString(strings.Repeat("─", width))
	b.WriteString("\n\n")

	visible := VisibleFields(0, height)
	for _, row := range detailRows(s)[first : first+visible] {
		label := styles.DetailLabel.Render(row.label + ":")
		value := styles.DetailValue.Render(row.value)
		b.WriteString(fmt.Sprintf("  %s %s\n", label, value))
	}

	b.WriteString("\n")
	b.WriteString(strings.Repeat("─", width))
	b.WriteString("\n")
	b.WriteString(styles.Help.Render(detailHint(visible)))
	b.WriteString("\n")

	return b.String()
}
