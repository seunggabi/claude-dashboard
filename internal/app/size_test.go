package app

import (
	"errors"
	"fmt"
	"slices"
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
	var review tea.Msg // what the review view loads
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
		{"help", []string{"?"}, same, "Help - Keybindings", "help", "Navigation", false},
		{"end of the help", []string{"?"}, func(m tea.Model) tea.Model {
			m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnd})
			return m
		}, "Help - Keybindings", "help", "", false},
		{"create", []string{"n"}, same, "New Session", "create", "", false},
		{"create, error", []string{"n"}, func(m tea.Model) tea.Model {
			m, _ = m.Update(CreateMsg{Err: errors.New("broken")})
			return m
		}, "New Session", "create", "", false},
		{"design", []string{"d", "v"}, same, "Design", "design", "", true},
		{"questions", []string{"d", "a"}, same, "Questions", "questions", "", true},
		{"loading review", []string{"d", "w"}, same, "Result", "review", "", true},
		{"review", []string{"d", "w"}, func(m tea.Model) tea.Model {
			m, _ = m.Update(review)
			return m
		}, "Result", "review", "waits for the", true},
		{"error", nil, func(m tea.Model) tea.Model {
			m, _ = m.Update(KillMsg{Err: errors.New("broken")})
			return m
		}, "NAME", "dashboard", "Error: broken", false},
	}
	sizes := [][2]int{{80, 24}, {40, 24}, {30, 16}, {120, 12}, {200, 50}}

	o := repository(t)
	designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	task := o.task(o.link(designer, implementer), designText+strings.Repeat("\nmore", 200))
	o.answer(task, o.ask(task, "?"), "yes")
	for i := range 60 {
		o.write(fmt.Sprintf("many/%d.go", i), "1\n")
	}
	o.result(task, "done", "- `go test`: not run", "- c1: None")
	m, load := press(o.model(80, 24), "d").Update(key("w"))
	if load == nil {
		t.Fatalf("no review from\n%s", screen(m))
	}
	review = load()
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

// The help starts at the top and scrolls when it is longer than the screen.
func TestHelpScrolls(t *testing.T) {
	const hint = "↑/↓/j/k:scroll"
	send := func(m tea.Model, keys ...tea.KeyMsg) tea.Model {
		for _, k := range keys {
			m, _ = m.Update(k)
		}
		return m
	}
	open := send(resize(Model{cfg: config.DefaultConfig()}, 80, 24), key("?"))
	contains(t, screen(open), "Help - Keybindings", "Navigation", "Create new session", hint, "esc/q:close")
	lacks(t, screen(open), "Force quit")

	for name, keys := range map[string][]tea.KeyMsg{
		"end":       {{Type: tea.KeyEnd}},
		"page down": {{Type: tea.KeyPgDown}, {Type: tea.KeyPgDown}},
		"j":         {key(strings.Repeat("j", 40))},
		"down":      slices.Repeat([]tea.KeyMsg{{Type: tea.KeyDown}}, 40),
	} {
		end := send(open, keys...)
		contains(t, screen(end), "Help - Keybindings", "Force quit", "Press esc or ? to close")
		lacks(t, screen(end), "Navigation")
		if up := send(end, key("k")); up.View() == end.View() {
			t.Errorf("%s: k does nothing at the end", name)
		}
		for _, back := range []tea.KeyMsg{{Type: tea.KeyHome}, key(strings.Repeat("k", 40))} {
			if send(end, back).View() != open.View() {
				t.Errorf("%s: %s does not lead to the top", name, back)
			}
		}
		// All of it fits: nothing to scroll.
		tall := screen(resize(end, 80, 50))
		contains(t, tall, "Navigation", "Force quit", "esc/q:close")
		lacks(t, tall, hint, "q:quit")
		// It opens at the top again, and closes with the same keys as before.
		for _, k := range []tea.KeyMsg{key("?"), key("q"), {Type: tea.KeyEsc}} {
			closed := send(end, k)
			if closed.(Model).view != ViewDashboard {
				t.Errorf("%s does not close the help", k)
			}
			if send(closed, key("?")).View() != open.View() {
				t.Errorf("%s: the help does not open at the top", k)
			}
		}
	}
}

// On a low terminal the fields of the detail view scroll. The title, the keys and the
// chosen task stay.
func TestDetailScrolls(t *testing.T) {
	const more = "PgUp/PgDn for more"
	down, up := tea.KeyMsg{Type: tea.KeyPgDown}, tea.KeyMsg{Type: tea.KeyPgUp}
	send := func(m tea.Model, k tea.KeyMsg, n int) tea.Model {
		for range n {
			m, _ = m.Update(k)
		}
		return m
	}
	fields := []string{"Name:", "Project:", "Agent:", "Status:", "Uptime:", "PID:", "CPU:", "Memory:", "Path:", "Branch:", "Attached:", "Started:"}
	// all goes through the pages and returns the last one.
	all := func(m tea.Model, stays ...string) tea.Model {
		t.Helper()
		seen := ""
		for range len(fields) {
			contains(t, screen(m), append(stays, "Session Detail: ", "'esc' to go back", more)...)
			seen += screen(m)
			m = send(m, down, 1)
		}
		contains(t, seen, fields...)
		return m
	}

	alone, _ := resize(Model{cfg: config.DefaultConfig()}, 80, 16).Update(SessionsMsg{Sessions: managed("cd-a", "cd-b")})
	open := send(alone, key("d"), 1)
	contains(t, screen(open), "Name:")
	lacks(t, screen(open), "Started:")
	end := all(open)
	contains(t, screen(end), "Attached:", "Started:")
	lacks(t, screen(end), "Name:")
	for _, k := range []tea.KeyMsg{key("j"), {Type: tea.KeyDown}} {
		if send(open, k, 1).View() == open.View() || send(open, k, 40).View() != end.View() {
			t.Errorf("%s does not scroll to the end", k)
		}
	}
	for _, k := range []tea.KeyMsg{up, key("k"), {Type: tea.KeyUp}} {
		if send(end, k, 1).View() == end.View() || send(end, k, 40).View() != open.View() {
			t.Errorf("%s does not scroll to the top", k)
		}
	}
	if send(send(end, tea.KeyMsg{Type: tea.KeyEsc}, 1), key("d"), 1).View() != open.View() {
		t.Error("it does not open at the top")
	}
	tall := resize(end, 80, 24)
	contains(t, screen(tall), fields...)
	lacks(t, screen(tall), more)
	if send(tall, up, 1).View() != tall.View() || send(tall, down, 1).View() != tall.View() {
		t.Error("it scrolls although all of it is on the screen")
	}

	// With tasks ↑ and ↓ choose one, and PgUp and PgDn leave it where it is.
	o := newOffice(t)
	designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	link := o.link(designer, implementer)
	for i := range 6 {
		o.task(link, strings.Replace(designText, "# ", fmt.Sprintf("# T%d ", i), 1))
	}
	first := send(o.model(80, 16), key("d"), 1)
	chosen := func(m tea.Model) string {
		t.Helper()
		for _, line := range strings.Split(screen(m), "\n") {
			if strings.HasPrefix(line, "  > ") {
				return strings.TrimSpace(line)
			}
		}
		t.Fatalf("nothing is chosen in\n%s", screen(m))
		return ""
	}
	last := send(first, tea.KeyMsg{Type: tea.KeyDown}, 5)
	if chosen(first) == chosen(last) {
		t.Errorf("↓ chooses nothing: %s", chosen(last))
	}
	for _, m := range []tea.Model{first, last} {
		if back := send(all(m, chosen(m)), up, 40); back.View() != m.View() {
			t.Errorf("PgUp does not lead to the top:\n%s", screen(back))
		}
	}
}
