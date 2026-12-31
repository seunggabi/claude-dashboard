package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

// DashboardColumns defines the table column widths.
// Width 0 means flexible (calculated dynamically).
var DashboardColumns = []struct {
	Title string
	Width int
}{
	{"#", 4},
	{"NAME", 0},    // flexible width
	{"PROJECT", 20},
	{"CLI", 8},
	{"BRANCH", 20},
	{"STATUS", 12},
	{"UPTIME", 10},
	{"CPU", 8},
	{"MEM", 8},
	{"PATH", 0}, // flexible width
}

// RenderDashboard renders the session table with scroll support.
func RenderDashboard(sessions []session.Session, cursor int, width int, scrollOffset int, visibleRows int) string {
	var b strings.Builder

	// Calculate flexible column widths
	fixedWidth := 2 // left margin
	for _, col := range DashboardColumns {
		if col.Width > 0 {
			fixedWidth += col.Width + 2
		}
	}
	// The CLI column is the first to go when the row does not fit.
	cliWidth := DashboardColumns[3].Width
	cliTitle := DashboardColumns[3].Title
	if width < minWidthWithCLI {
		fixedWidth -= cliWidth + 2
		cliWidth, cliTitle = 0, ""
	}
	flexWidth := width - fixedWidth
	if flexWidth < 30 {
		flexWidth = 30
	}
	nameWidth := flexWidth / 3
	pathWidth := flexWidth - nameWidth

	// Header
	header := renderRow(
		DashboardColumns[0].Title,
		DashboardColumns[1].Title,
		DashboardColumns[2].Title,
		cliTitle,
		DashboardColumns[4].Title,
		DashboardColumns[5].Title,
		DashboardColumns[6].Title,
		DashboardColumns[7].Title,
		DashboardColumns[8].Title,
		DashboardColumns[9].Title,
		nameWidth, cliWidth, pathWidth,
	)
	b.WriteString(styles.Header.Render(header))
	b.WriteString("\n")

	if len(sessions) == 0 {
		b.WriteString("\n")
		b.WriteString(styles.Muted.Render("  No sessions found. Press 'n' to create a new session."))
		b.WriteString("\n")
		return b.String()
	}

	// Determine visible range
	end := scrollOffset + visibleRows
	if end > len(sessions) {
		end = len(sessions)
	}

	// Scroll indicator (top)
	if scrollOffset > 0 {
		indicator := styles.Muted.Render(fmt.Sprintf("  ▲ %d more above", scrollOffset))
		b.WriteString(indicator)
		b.WriteString("\n")
	}

	// Rows (only visible range)
	for i := scrollOffset; i < end; i++ {
		s := sessions[i]
		row := renderRow(
			fmt.Sprintf("%d", i+1),
			truncate(s.Name, nameWidth),
			truncate(s.Project, DashboardColumns[2].Width-2),
			truncate(s.Agent, cliWidth),
			truncate(s.Branch, DashboardColumns[4].Width-2),
			s.StatusString(),
			s.Uptime(),
			percent(s, s.CPU),
			percent(s, s.Memory),
			truncatePath(s.Path, pathWidth),
			nameWidth, cliWidth, pathWidth,
		)

		// The session's color marker takes the first margin column.
		marker := lipgloss.NewStyle().Foreground(lipgloss.Color(styles.SessionColor(s.Name))).Render("▌")
		b.WriteString(marker)
		row = row[1:]

		if i == cursor {
			b.WriteString(styles.Selected.Width(width - 1).Render(row))
		} else {
			switch s.Status {
			case session.StatusActive:
				b.WriteString(styles.Active.Render(row))
			case session.StatusWaiting:
				b.WriteString(styles.Waiting.Render(row))
			default:
				b.WriteString(row)
			}
		}
		b.WriteString("\n")
	}

	// Scroll indicator (bottom)
	if end < len(sessions) {
		indicator := styles.Muted.Render(fmt.Sprintf("  ▼ %d more below", len(sessions)-end))
		b.WriteString(indicator)
		b.WriteString("\n")
	}

	return b.String()
}

// minWidthWithCLI is the terminal width below which the CLI column is hidden:
// the row without it, at its smallest, plus the column.
const minWidthWithCLI = 124

func renderRow(idx, name, project, cli, branch, status, uptime, cpu, mem, path string, nameWidth, cliWidth, pathWidth int) string {
	return fmt.Sprintf("  %-4s%-*s  %-20s%-*s%-20s%-12s%-10s%-8s%-8s%-*s",
		idx, nameWidth, name, project, cliWidth, cli, branch, status, uptime, cpu, mem, pathWidth, path)
}

func truncate(s string, maxLen int) string {
	if lipgloss.Width(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		runes := []rune(s)
		if maxLen > len(runes) {
			maxLen = len(runes)
		}
		return string(runes[:maxLen])
	}
	runes := []rune(s)
	if maxLen-3 > len(runes) {
		return s
	}
	return string(runes[:maxLen-3]) + "..."
}

func truncatePath(s string, maxLen int) string {
	if maxLen <= 0 || lipgloss.Width(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return "..."
	}
	if len(s) > maxLen {
		return "..." + s[len(s)-(maxLen-3):]
	}
	return s
}

// percent shows a value from ps, if there is one.
func percent(s session.Session, value float64) string {
	if s.NoProcess {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", value)
}
