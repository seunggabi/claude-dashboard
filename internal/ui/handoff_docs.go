package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

const timeFormat = "2006-01-02 15:04"

// HasDesign reports whether there is a task and its design can be read.
func (i HandoffItem) HasDesign() bool { return i.design != nil }

// DesignDoc is the design that the task was sent with, with its attachments.
func (i HandoffItem) DesignDoc() Doc {
	v := i.design
	d := Doc{Name: "design", Title: "Design: " + i.Title}
	plain := lipgloss.NewStyle()
	about := fmt.Sprintf("Version %d by %s, %s", v.Version, who(v.Author), v.Time.Local().Format(timeFormat))
	if a := v.Approval; a != nil {
		about += "\nApproved by " + who(a.By)
		if a.Told {
			about += ", as told by the user"
		}
		about += ", " + a.Time.Local().Format(timeFormat)
	}
	if v.Git != nil && v.Git.Commit != "" {
		about += fmt.Sprintf("\nWritten on commit %.12s", v.Git.Commit)
		if v.Git.Branch != "" {
			about += " of " + oneLine(v.Git.Branch)
		}
	}
	if i.newer {
		about += "\nThere is a newer version, which is not part of this task."
	}
	d.add("", about, styles.Muted, false)
	d.add("", "", plain, false)
	d.addMarkdown("", v.Body)
	for _, a := range v.Attachments {
		d.add("", "\nAttached file: "+oneLine(a.Path), styles.Header.Underline(false), false)
		d.add("", "| "+strings.ReplaceAll(strings.TrimSuffix(a.Content, "\n"), "\n", "\n| "), styles.StatusVal, true)
	}
	for _, path := range v.Excluded {
		d.add("", "\nNot attached, since it may hold a secret: "+oneLine(path), styles.Muted, false)
	}
	return d
}

func who(p handoff.Party) string {
	if p.Role == handoff.RoleUser {
		return "the user"
	}
	return oneLine(p.Name)
}
