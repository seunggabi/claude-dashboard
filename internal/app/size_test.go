package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// Bubble Tea leaves out the first lines of a screen that is higher than the terminal.
func TestEveryViewFitsTheTerminal(t *testing.T) {
	long := strings.Repeat("\tcode "+strings.Repeat("long ", 60)+"\n", 200) + "\tthe end"
	logs := func(content string, top bool) func(tea.Model) tea.Model {
		return func(m tea.Model) tea.Model {
			m, _ = m.Update(LogsMsg{Content: content, Top: top, Seq: m.(Model).logSeq})
			return m
		}
	}
	same := func(m tea.Model) tea.Model { return m }
	views := []struct {
		name   string
		keys   []string
		then   func(tea.Model) tea.Model
		title  string // in the second line
		status string // at the end of the status bar
		shows  string
		linked bool // only there with a link
	}{
		{"dashboard", nil, same, "NAME", "dashboard", "", false},
		{"the last session", strings.Split(strings.Repeat("j", 40), ""), same, "NAME", "dashboard", "cd-last", false},
		{"kill the last session", append(strings.Split(strings.Repeat("j", 40), ""), "K"), same, "NAME", "dashboard", "cd-last", false},
		{"filter", []string{"/", "c"}, same, "NAME", "dashboard", "", false},
		{"loading logs", []string{"l"}, same, "Logs: cd-", "logs", "", false},
		{"short logs", []string{"l"}, logs("one line", false), "Logs: cd-", "logs", "one line", false},
		{"long logs", []string{"l"}, logs(long, false), "Logs: cd-", "logs", "the end", false},
		{"short changes", []string{"g"}, logs("one line", true), "(git changes)", "git", "one line", false},
		{"long changes", []string{"g"}, logs(long, true), "(git changes)", "git", "code", false},
		{"overview", []string{"o"}, same, "cd-", "overview", "", false},
		{"detail", []string{"d"}, same, "Session Detail", "detail", "", false},
		{"help", []string{"?"}, same, "Help - Keybindings", "help", "", false},
		{"create", []string{"n"}, same, "New Session", "create", "", false},
		{"create, error", []string{"n"}, func(m tea.Model) tea.Model {
			m, _ = m.Update(CreateMsg{Err: errors.New("broken")})
			return m
		}, "New Session", "create", "", false},
		{"design", []string{"d", "v"}, same, "Design", "design", "", true},
		{"questions", []string{"d", "a"}, same, "Questions", "questions", "", true},
		{"error", nil, func(m tea.Model) tea.Model {
			m, _ = m.Update(KillMsg{Err: errors.New("broken")})
			return m
		}, "NAME", "dashboard", "Error: broken", false},
	}
	sizes := [][2]int{{80, 24}, {40, 24}, {30, 16}, {120, 12}, {200, 50}}

	o := newOffice(t)
	designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	o.ask(o.task(o.link(designer, implementer), designText+strings.Repeat("\nmore", 200)), "?")
	for i := range 30 {
		o.hire(fmt.Sprintf("cd-%d", i), handoff.RoleDesigner)
	}
	o.hire("cd-last", handoff.RoleDesigner)

	for _, linked := range []bool{false, true} {
		for _, view := range views {
			if view.linked && !linked {
				continue
			}
			// look opens the view at the first size and changes it to the second.
			look := func(from, to [2]int) {
				t.Helper()
				m := o.model(from[0], from[1])
				if !linked {
					var alone tea.Model = Model{cfg: config.DefaultConfig(), filterText: newFilterInput()}
					alone, _ = alone.Update(tea.WindowSizeMsg{Width: from[0], Height: from[1]})
					m, _ = alone.Update(SessionsMsg{Sessions: o.sessions})
				}
				for _, k := range view.keys {
					m, _ = m.Update(key(k)) // what it would load comes from then
				}
				m = view.then(m)
				m = resize(m, to[0], to[1])
				lines := strings.Split(ansi.Strip(m.View()), "\n")
				where := fmt.Sprintf("%s, linked %v, %v after %v", view.name, linked, to, from)
				if len(lines) > to[1] {
					t.Errorf("%s: %d lines", where, len(lines))
					return
				}
				if !strings.Contains(lines[0], "claude-dashboard") || !strings.Contains(lines[1], view.title) {
					t.Errorf("%s: it starts with\n%s\n%s", where, lines[0], lines[1])
				}
				all := strings.Join(lines, "\n")
				if to[0] >= 40 && !strings.Contains(all, "View: "+view.status) {
					t.Errorf("%s: no %q in\n%s", where, view.status, all)
				}
				if !strings.Contains(all, view.shows) {
					t.Errorf("%s: no %q in\n%s", where, view.shows, all)
				}
			}
			for i, size := range sizes {
				look(size, size)
				if view.name != "long logs" { // these stay where they were
					look(sizes[(i+1)%len(sizes)], size)
				}
			}
		}
	}
}
