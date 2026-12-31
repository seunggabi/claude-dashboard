package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/ui"
)

const testServer = "1-1"

// office is a project with a real mailbox and made-up sessions.
type office struct {
	t        *testing.T
	root     string
	dir      string
	store    *handoff.Store
	sessions []session.Session
	live     ui.HandoffLive
	loader   *handoffLoader
}

func newOffice(t *testing.T) *office {
	t.Helper()
	home := t.TempDir()
	o := &office{t: t, root: filepath.Join(home, ".claude-dashboard", "handoff"), dir: filepath.Join(home, "app"),
		live: ui.HandoffLive{Server: testServer, Sessions: map[string]string{}}}
	if err := os.Mkdir(o.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	if o.store, err = handoff.Open(o.root, o.dir); err != nil {
		t.Fatal(err)
	}
	check(t, o.store.Enable())
	o.loader = &handoffLoader{root: o.root, wait: 5 * time.Second,
		live: func(context.Context) (ui.HandoffLive, error) { return o.live, nil }}
	return o
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// hire adds a session to the list, with an instance ID as if it was linked.
func (o *office) hire(name string, role handoff.Role) handoff.Party {
	agent := "claude"
	if role == handoff.RoleDesigner {
		agent = "codex"
	}
	p := handoff.Party{ID: handoff.NewID(), Name: name, Role: role}
	o.sessions = append(o.sessions, session.Session{Name: name, Project: "app", Agent: agent, Status: session.StatusIdle, Path: o.dir, Branch: "main", Managed: true})
	o.live.Sessions[p.ID] = name
	return p
}

func (o *office) link(designer, implementer handoff.Party) handoff.Link {
	o.t.Helper()
	l, _, err := o.store.CreateLink(handoff.Party{Role: handoff.RoleUser}, handoff.LinkEnds{Server: testServer, Designer: designer, Implementer: implementer})
	check(o.t, err)
	return l
}

// model returns the dashboard after one look at the mailbox.
func (o *office) model(width, height int) tea.Model {
	var m tea.Model = Model{cfg: config.DefaultConfig(), filterText: newFilterInput()}
	m, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	m, _ = m.Update(SessionsMsg{Sessions: o.sessions})
	return o.look(m)
}

// look does what one refresh does.
func (o *office) look(m tea.Model) tea.Model {
	m, _ = m.Update(o.loader.load(context.Background(), m.(Model).sessions))
	return m
}

func press(m tea.Model, keys ...string) tea.Model {
	for _, k := range keys {
		msg := key(k)
		switch k {
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "home":
			msg = tea.KeyMsg{Type: tea.KeyHome}
		case "end":
			msg = tea.KeyMsg{Type: tea.KeyEnd}
		}
		var cmd tea.Cmd
		m, cmd = m.Update(msg)
		if cmd != nil {
			if out := cmd(); out != nil {
				m, _ = m.Update(out)
			}
		}
	}
	return m
}

// screen is what the terminal shows: at most as wide and high as it is, and
// without styles. Bubble Tea drops the lines at the top that do not fit.
func screen(m tea.Model) string {
	got := m.(Model)
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	if n := len(lines) - got.height; n > 0 {
		lines = lines[n:]
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], got.width, "")
	}
	return strings.Join(lines, "\n")
}

// row returns the line of the list with the session.
func row(t *testing.T, m tea.Model, name string) string {
	t.Helper()
	for _, line := range strings.Split(screen(m), "\n") {
		if f := strings.Fields(line); strings.HasPrefix(line, "▌") && len(f) > 2 && f[2] == name {
			return line
		}
	}
	t.Fatalf("no row for %s in\n%s", name, screen(m))
	return ""
}

func contains(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("missing %q in\n%s", w, text)
		}
	}
}

func lacks(t *testing.T, text string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(text, w) {
			t.Errorf("unwanted %q in\n%s", w, text)
		}
	}
}

// safe fails when the view holds anything but text and the colors of lipgloss.
func safe(t *testing.T, m tea.Model) {
	t.Helper()
	for _, bad := range []string{"\x1b]", "\x1bP", "\x07", "\r", "\t", "\u009b", "\u009d", "\u202e", "\u200b"} {
		if strings.Contains(m.View(), bad) {
			t.Errorf("the view holds %q:\n%q", bad, m.View())
		}
	}
}

func TestRoleIsShownForLinkedSessionsOnly(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	o.hire("cd-alone", handoff.RoleImplementer)
	l := o.link(d, i)
	m := o.model(160, 24)

	contains(t, screen(m), "ROLE", "PARTNER")
	contains(t, row(t, m, "cd-d"), "design", "cd-i")
	contains(t, row(t, m, "cd-i"), "impl", "cd-d")
	alone := row(t, m, "cd-alone")
	lacks(t, alone, "design", "impl")
	contains(t, alone, "app", "claude", "main", "○ idle", "0.0%")

	// The name comes from tmux, the link goes by the instance ID.
	o.live.Sessions[i.ID] = "cd-new"
	o.sessions[1].Name = "cd-new"
	m, _ = m.Update(SessionsMsg{Sessions: o.sessions})
	contains(t, row(t, o.look(m), "cd-d"), "cd-new")

	if _, err := o.store.CloseLink(l.ID, testServer, handoff.Party{Role: handoff.RoleUser}); err != nil {
		t.Fatal(err)
	}
	lacks(t, screen(o.look(m)), "ROLE", "PARTNER")
}

// Turned on but without a link, turned off with a link, and no mailbox at all
// look exactly like the version before.
func TestScreensWithoutLinkAreUnchanged(t *testing.T) {
	withColors(t)
	o := newOffice(t)
	d, i := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	same := func(what string) {
		t.Helper()
		seen := o.loader.load(context.Background(), o.sessions).Handoff
		for _, width := range []int{80, 120, 160} {
			got := screens(t, width, func(m Model) Model { m.handoff = seen; return m })
			if got != golden(t, width) {
				t.Errorf("%s, width %d: the screens differ from before", what, width)
			}
		}
	}
	same("no link")
	o.link(d, i)
	check(t, o.store.Disable())
	o.loader.live = func(context.Context) (ui.HandoffLive, error) {
		t.Error("tmux was asked although no project has collaboration turned on")
		return o.live, nil
	}
	same("turned off")
	o.loader.root = filepath.Join(o.root, "missing")
	same("no mailbox")
}

func TestUnreadableLogLeavesTheListWorking(t *testing.T) {
	o := newOffice(t)
	o.link(o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer))
	m := o.model(160, 24)
	project := filepath.Join(o.root, o.store.ProjectID())

	// Locked: the look ends soon, and what was known stays on the screen.
	lock, err := os.OpenFile(filepath.Join(project, "lock"), os.O_RDWR, 0)
	check(t, err)
	check(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	o.loader.wait = 50 * time.Millisecond
	started := time.Now()
	m = o.look(m)
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("a locked mailbox held the look for %v", took)
	}
	contains(t, screen(m), "Handoff in app: the log is locked", "impl")
	if m = press(m, "j"); m.(Model).cursor != 1 {
		t.Error("the list does not work while the mailbox is locked")
	}
	m = o.look(m) // goes on with the same read
	if len(o.loader.running) != 1 {
		t.Errorf("%d reads are waiting, want 1", len(o.loader.running))
	}
	lock.Close()
	o.loader.wait = 5 * time.Second
	m = o.look(m)
	lacks(t, screen(m), "Handoff in")

	// Damaged and from a newer version.
	check(t, os.WriteFile(filepath.Join(project, "log", "evil\x1b]52;c;eA==\x07"), []byte("x"), 0o600))
	m = o.look(m)
	contains(t, screen(m), "1 damaged file(s)", "design")
	safe(t, m)
	name := "000000000099-" + handoff.NewID() + "--.json"
	check(t, os.WriteFile(filepath.Join(project, "log", name), []byte(`{"v":99}`), 0o600))
	contains(t, screen(o.look(m)), "newer version", "design")
	check(t, os.WriteFile(filepath.Join(project, "project.json"), []byte(`{"v":99}`), 0o600))
	m = o.look(m)
	contains(t, screen(m), "written by a newer version", "cd-d", "cd-i")
	check(t, os.WriteFile(filepath.Join(project, "project.json"), []byte(`{`), 0o600))
	m = o.look(m)
	contains(t, screen(m), "the log is damaged", "cd-d")
	if n := strings.Count(m.View(), "\n") + 1; n > 24 {
		t.Errorf("the view has %d lines on a screen of 24", n)
	}
}

// Only one look runs at a time, and the refresh of the sessions starts it.
func TestLooksDoNotOverlap(t *testing.T) {
	o := newOffice(t)
	var m tea.Model = Model{loader: o.loader}
	m, first := m.Update(SessionsMsg{Sessions: o.sessions})
	m, second := m.Update(SessionsMsg{Sessions: o.sessions})
	if first == nil || second != nil {
		t.Fatalf("started: %v, then %v; want one look", first != nil, second != nil)
	}
	m, _ = m.Update(first())
	if _, third := m.Update(SessionsMsg{Sessions: o.sessions}); third == nil {
		t.Error("no look after the first one ended")
	}
}

// message sends a plain message over the link.
func (o *office) message(l handoff.Link, from, to handoff.Party, body string) handoff.Record {
	o.t.Helper()
	r, err := o.store.Append(handoff.Draft{Kind: handoff.KindMessage, Link: l.ID, From: from, To: to, Body: body}, nil)
	check(o.t, err)
	return r
}

func TestUnreadCountFollowsTheReadMarkOfOneSession(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	l := o.link(d, i)
	unread := func(m tea.Model, name string) int { return m.(Model).handoff.Rows[name].Unread }

	m := o.model(160, 24)
	contains(t, screen(m), "NEW")
	for range 3 {
		o.message(l, d, i, "to the implementer")
	}
	last := o.message(l, i, d, "to the designer")
	m = o.look(m)
	if unread(m, "cd-i") != 3 || unread(m, "cd-d") != 1 {
		t.Fatalf("unread: %d and %d, want 3 and 1", unread(m, "cd-i"), unread(m, "cd-d"))
	}
	if f := strings.Fields(row(t, m, "cd-i")); !strings.Contains(strings.Join(f, " "), "impl cd-d 3 ") {
		t.Errorf("the count is not in the row: %q", f)
	}

	// Looking marks nothing as read; the read mark of one session changes its row.
	m = o.look(m)
	check(t, o.store.Ack(last.ID, d.ID))
	m = o.look(m)
	if unread(m, "cd-i") != 3 || unread(m, "cd-d") != 0 {
		t.Errorf("after the read mark: %d and %d, want 3 and 0", unread(m, "cd-i"), unread(m, "cd-d"))
	}
}

func selectedName(m tea.Model) string {
	s, _ := m.(Model).selected()
	return s.Name
}

func TestJumpToThePartnerAndBack(t *testing.T) {
	o := newOffice(t)
	d := o.hire("cd-d", handoff.RoleDesigner)
	for _, n := range []string{"x1", "x2", "x3", "x4", "x5", "x6"} {
		o.hire(n, handoff.RoleImplementer)
	}
	i, j := o.hire("cd-i", handoff.RoleImplementer), o.hire("cd-j", handoff.RoleImplementer)
	o.link(d, i)
	second := o.link(d, j)

	// The partner is below the visible part of this low screen.
	m := press(o.model(160, 12), "d", "p")
	if selectedName(m) != "cd-i" || m.(Model).view != ViewDetail {
		t.Fatalf("on %q in view %d, want the detail of cd-i", selectedName(m), m.(Model).view)
	}
	contains(t, screen(m), "Session Detail: cd-i", "b:return")
	contains(t, row(t, press(m, "esc"), "cd-i"), "cd-d")

	// The list changes before the way back.
	o.sessions = append([]session.Session{{Name: "new", Managed: true}}, o.sessions...)
	m, _ = m.Update(SessionsMsg{Sessions: o.sessions})
	m = press(m, "b")
	if selectedName(m) != "cd-d" || m.(Model).view != ViewDetail {
		t.Fatalf("back on %q, want cd-d", selectedName(m))
	}
	lacks(t, screen(m), "b:return")

	// The chosen link decides where the jump goes.
	m = press(m, "j", "p")
	if selectedName(m) != "cd-j" {
		t.Errorf("second link leads to %q", selectedName(m))
	}
	if m = press(m, "p"); selectedName(m) != "cd-d" || m.(Model).canJumpBack() {
		t.Errorf("there and back again: on %q, way back %v", selectedName(m), m.(Model).canJumpBack())
	}

	// A filter that hides the partner comes back with the selection.
	m = press(m, "esc", "/", "c", "d", "-", "d")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m = press(m, "p"); selectedName(m) != "cd-i" || m.(Model).filterQuery != "" {
		t.Errorf("filtered: on %q with filter %q", selectedName(m), m.(Model).filterQuery)
	}
	if m = press(m, "b"); selectedName(m) != "cd-d" || m.(Model).filterQuery != "cd-d" {
		t.Errorf("back: on %q with filter %q", selectedName(m), m.(Model).filterQuery)
	}

	// A partner that has ended is no target, and the key is not offered.
	delete(o.live.Sessions, i.ID)
	delete(o.live.Sessions, j.ID)
	m = o.look(m)
	lacks(t, screen(m), "p:partner")
	if m = press(m, "p"); selectedName(m) != "cd-d" || m.(Model).err == nil {
		t.Errorf("jumped to %q, err %v", selectedName(m), m.(Model).err)
	}
	contains(t, screen(press(m, "d")), "gone", "the session has ended")

	if _, err := o.store.PauseLink(second.ID, handoff.Party{Role: handoff.RoleUser}); err != nil {
		t.Fatal(err)
	}
	contains(t, screen(press(o.look(m), "d", "j")), "paused by the user")
}

// The detail of a linked session keeps to the screen.
func TestLinkedDetailFitsTheScreen(t *testing.T) {
	o := newOffice(t)
	d := o.hire("cd-d", handoff.RoleDesigner)
	for _, n := range "abcdefgh" {
		o.link(d, o.hire("cd-"+string(n)+strings.Repeat("설계", 30), handoff.RoleImplementer))
	}
	for _, size := range [][2]int{{80, 24}, {120, 40}, {80, 14}, {40, 14}} {
		m := press(o.model(size[0], size[1]), "d", "j", "j", "j", "j", "j", "j", "j")
		lines := strings.Split(ansi.Strip(m.View()), "\n")
		if len(lines) > size[1] {
			t.Errorf("%v: %d lines", size, len(lines))
		}
		for _, line := range lines {
			if ansi.StringWidth(line) > size[0] {
				t.Errorf("%v: too wide: %q", size, line)
			}
		}
		contains(t, screen(m), "Session Detail: cd-d", "> cd-h설")
	}
}

const designText = "# 결제 화면\n## Goal\n목표\n## Out of scope\nNone\n## Files to change\n- `a.go`\n## Done conditions\n- A\n## Verification commands\ngo test\n"

// task sends an approved design to the implementer, who accepts it.
func (o *office) task(l handoff.Link, body string) handoff.Task {
	o.t.Helper()
	v, err := o.store.SaveDesign(handoff.DesignInput{From: l.Designer, Dir: o.dir, Body: body})
	check(o.t, err)
	_, err = o.store.ApproveDesign(v.ID, handoff.Party{Role: handoff.RoleUser}, false)
	check(o.t, err)
	sent, _, err := o.store.SendDesign(v.ID, l.ID, testServer, l.Designer, l.Implementer)
	check(o.t, err)
	got, err := o.store.AcceptTask(context.Background(), handoff.AcceptInput{Task: sent.ID, Server: testServer, By: l.Implementer, Dir: o.dir})
	check(o.t, err)
	return got
}

func (o *office) ask(t handoff.Task, text string) string {
	o.t.Helper()
	id, _, err := o.store.AskQuestion(t.ID, testServer, t.Assignee, text)
	check(o.t, err)
	return id
}

func (o *office) answer(t handoff.Task, question, text string) {
	o.t.Helper()
	_, err := o.store.AnswerQuestion(question, testServer, t.Designer, text)
	check(o.t, err)
}

// submit hands in a task with a bare record: only the state counts here.
func (o *office) submit(t handoff.Task) {
	o.t.Helper()
	_, err := o.store.Append(handoff.Draft{Kind: "task.submit", Link: t.Link, Task: t.ID, State: handoff.StateSubmitted, From: t.Assignee, To: t.Designer, Body: "secret text"}, nil)
	check(o.t, err)
}

func names(m tea.Model) string {
	var out []string
	for _, s := range m.(Model).filteredSessions() {
		out = append(out, s.Name)
	}
	return strings.Join(out, " ")
}

func TestFilterByTaskState(t *testing.T) {
	o := newOffice(t)
	o.hire("alone", handoff.RoleImplementer)
	pair := func(n string) handoff.Task {
		return o.task(o.link(o.hire("d"+n, handoff.RoleDesigner), o.hire("i"+n, handoff.RoleImplementer)), designText)
	}
	asked, handedIn := pair("1"), pair("2")
	pair("3")
	question := o.ask(asked, "?")
	o.submit(handedIn)
	const all = "alone d1 i1 d2 i2 d3 i3"

	m := o.model(200, 24)
	contains(t, row(t, m, "i1"), "question")
	contains(t, row(t, m, "d2"), "review")
	contains(t, row(t, m, "i3"), "working")
	m = press(m, "j", "j", "j") // on d2
	for _, step := range []struct{ rows, label string }{
		{"d1 i1", "waiting for an answer"}, {"d2 i2", "waiting for review"}, {all, ""},
	} {
		if m = press(m, "f"); names(m) != step.rows || m.(Model).filterLabel() != step.label {
			t.Errorf("rows %q, label %q; want %+v", names(m), m.(Model).filterLabel(), step)
		}
		contains(t, screen(m), step.label)
	}

	// Together with the text filter, and off again.
	m = press(m, "/", "i", "1")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m = press(m, "f"); names(m) != "i1" {
		t.Errorf("both filters show %q", names(m))
	}
	m = press(m, "/", "esc")
	if names(m) != "d1 i1" || selectedName(m) != "d1" {
		t.Errorf("without the text: %q, on %q", names(m), selectedName(m))
	}

	// The answer comes while the detail is open: it stays with its session, and
	// the list is empty afterwards.
	m = press(m, "j", "d")
	o.answer(asked, question, "!")
	m = o.look(m)
	contains(t, screen(m), "Session Detail: i1", "working", "결제 화면")
	m = press(m, "esc")
	if names(m) != "" {
		t.Errorf("still in the list: %q", names(m))
	}
	contains(t, screen(m), "No session matches the filter")
	if m = press(m, "f", "f"); names(m) != all {
		t.Errorf("without a filter: %q", names(m))
	}

	// Without a link there is no filter that could hide the list.
	m = press(m, "f")
	check(t, o.store.Disable())
	if m = o.look(m); names(m) != all || m.(Model).taskFilter != ui.AllTasks {
		t.Errorf("turned off: %q", names(m))
	}
}

// body returns the part of a text view that scrolls, line by line.
func body(m tea.Model) []string {
	lines := strings.Split(screen(m), "\n")
	return lines[3 : len(lines)-3]
}

func resize(m tea.Model, width, height int) tea.Model {
	m, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

func TestDesignIsReadInFullAndKeepsItsPlace(t *testing.T) {
	const code = "    if err := 실행(ctx); err != nil { return fmt.Errorf(\"a long line of code that does not fit: %w\", err) }"
	var text strings.Builder
	for n := range 20 {
		text.WriteString("문단 " + string(rune('A'+n%26)) + strings.Repeat(" 긴 한글 문장이 여러 줄로 이어집니다 🙂", 6) + "\n\n```go\n" + code + "\n```\n")
	}
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	o.task(o.link(d, i), strings.Replace(designText, "목표", text.String(), 1))
	start := press(o.model(80, 24), "d", "v")
	contains(t, screen(start), "Design: 결제 화면", "Version 1 by cd-d", "Approved by the user", "View: design")

	// Scrolled through, every word is there and nothing is too wide.
	var seen []string
	m := start
	for m.(Model).doc.Doc.Name != "" {
		seen = append(seen, body(m)[0])
		next := press(m, "j")
		if next.View() == m.View() {
			seen = append(seen, body(m)[1:]...)
			break
		}
		m = next
	}
	squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
	if !strings.Contains(squeeze(strings.Join(seen, "")), squeeze(text.String())) {
		t.Error("a part of the design cannot be reached")
	}
	contains(t, strings.Join(seen, "\n"), "     if err := 실행(ctx);") // with its indentation

	// Whatever the size, the text at the top stays at the top.
	for _, down := range []int{0, 7, 60, 150} {
		m := start
		for range down {
			m = press(m, "j")
		}
		first := strings.TrimSpace(body(m)[0])
		for _, size := range [][2]int{{120, 40}, {60, 15}, {200, 50}, {33, 24}} {
			m = resize(m, size[0], size[1])
			lines := strings.Split(ansi.Strip(m.View()), "\n")
			if len(lines) != size[1] {
				t.Errorf("%v: %d lines", size, len(lines))
			}
			for _, line := range lines {
				if ansi.StringWidth(line) > size[0] {
					t.Errorf("%v: too wide: %q", size, line)
				}
			}
			if f := strings.Fields(first); len(f) > 0 && !strings.Contains(squeeze(body(m)[0]+body(m)[1]), squeeze(f[0])) {
				t.Errorf("after %d lines, %v: the top is %q, was %q", down, size, body(m)[0], first)
			}
		}
		if m = resize(m, 80, 24); strings.TrimSpace(body(m)[0]) != first {
			t.Errorf("after %d lines and back at 80: the top is %q, was %q", down, body(m)[0], first)
		}
	}
	if m = press(m, "esc"); m.(Model).view != ViewDetail || selectedName(m) != "cd-d" {
		t.Error("esc does not lead back to the detail view")
	}
}

// Nothing in a record reaches the terminal as a command.
func TestHostileTextsAreShownNotObeyed(t *testing.T) {
	const evil = "\x1b]52;c;ZXZpbA==\x07\x1b[2J\r\u009b31m\u202e\u200b"
	o := newOffice(t)
	d := o.hire("cd-d", handoff.RoleDesigner)
	i := handoff.Party{ID: handoff.NewID(), Name: "x" + evil, Role: handoff.RoleImplementer} // has ended
	o.task(o.link(d, i), strings.NewReplacer("결제", "결제"+evil, "목표", "목표"+evil+"\n\ttab").Replace(designText))
	m := o.model(200, 30)
	contains(t, screen(m), `x\x1b]52;c;`)
	safe(t, m)
	m = press(m, "d")
	contains(t, screen(m), `결제\x1b]52;c;ZXZpbA==\x07\x1b[2J`)
	safe(t, m)
	m = press(m, "v")
	contains(t, screen(m), `목표\x1b]52;c;ZXZpbA==\x07\x1b[2J\x0d\u009b31m\u202e\u200b`, "    tab")
	safe(t, m)
}

func TestQuestionsWithTheirAnswersOpenOnesFirst(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	l := o.link(d, i)
	task := o.task(l, designText)
	m := press(o.model(80, 40), "d")
	lacks(t, screen(m), "a:questions")
	if press(m, "a").(Model).view != ViewDetail {
		t.Error("the questions of a task without any were opened")
	}

	first, second := o.ask(task, "첫째 질문?"), o.ask(task, "둘째 질문?")
	third := o.ask(task, "셋째 질문?")
	o.answer(task, first, "첫째 답")
	o.answer(task, third, "셋째 답")
	m = o.look(m)
	contains(t, screen(m), "a:questions")
	order := func(m tea.Model, want ...string) {
		t.Helper()
		text, at := screen(m), 0
		for _, w := range want {
			n := strings.Index(text[at:], w)
			if n < 0 {
				t.Fatalf("no %q at its place in\n%s", w, text)
			}
			at += n
		}
	}
	m = press(m, "a")
	order(m, "Questions: 결제 화면", "1 open, 2 answered", "Open question", "둘째 질문?", "Answered question", "첫째 질문?", "Answer,", "첫째 답", "Answered question", "셋째 질문?", "셋째 답")

	// Answered while the view is open; the other session reads the same.
	o.answer(task, second, "둘째 답")
	m = o.look(m)
	order(m, "0 open, 3 answered", "첫째 질문?", "첫째 답", "둘째 질문?", "둘째 답", "셋째 질문?", "셋째 답")
	order(press(m, "esc", "p", "a"), "0 open, 3 answered", "둘째 답")

	// On a low screen the text that is read stays, wherever its question moves.
	fourth := o.ask(task, strings.Repeat("넷째 질문의 긴 설명\n", 30))
	m = resize(o.look(m), 80, 16)
	for range 12 {
		m = press(m, "j")
	}
	before := body(m)[0]
	contains(t, before, "넷째")
	o.answer(task, fourth, "넷째 답")
	m = o.look(m)
	if body(m)[0] != before || m.(Model).doc.Doc.Name != "questions" {
		t.Errorf("the top was %q and is %q", before, body(m)[0])
	}
	order(press(m, "end"), "넷째 답")

	// Reading wrote nothing.
	st, err := o.store.State()
	check(t, err)
	for _, r := range st.Records {
		if r.Kind == handoff.KindRead {
			t.Error("the dashboard marked a message as read")
		}
	}
}

// moved reports whether the screen shows something else, apart from an error that
// says why a key did nothing.
func moved(a, b tea.Model) bool {
	x, y := a.(Model), b.(Model)
	return x.view != y.view || x.cursor != y.cursor || x.taskFilter != y.taskFilter
}

// The help and the line of hints name exactly the keys that do something.
func TestHelpShowsOnlyKeysThatWork(t *testing.T) {
	o := newOffice(t)
	o.hire("alone", handoff.RoleImplementer)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	l := o.link(d, i)
	m := o.model(200, 60)

	verify := func(m tea.Model, want string) {
		t.Helper()
		var got []string
		for _, k := range m.(Model).helpKeys() {
			got = append(got, k.Name)
			if k.Name == "↑/↓" {
				continue
			}
			from := m
			if strings.Contains(k.Desc, "detail view") {
				from = press(m, "d")
			}
			if press(from, k.Name).View() == from.View() {
				t.Errorf("%q is offered but does nothing", k.Name)
			}
			contains(t, screen(press(m, "?")), k.Name+" ", k.Desc)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("keys %q, want %q", got, want)
		}
		for _, k := range []string{"f", "p", "b"} {
			if !strings.Contains(" "+want+" ", " "+k+" ") && moved(m, press(m, k)) {
				t.Errorf("%q does something but is not offered", k)
			}
		}
		for _, k := range []string{"b", "v", "a"} {
			detail := press(m, "d")
			if !strings.Contains(" "+want+" ", " "+k+" ") && moved(detail, press(detail, k)) {
				t.Errorf("%q does something in the detail view but is not offered", k)
			}
		}
	}
	verify(m, "f")
	contains(t, screen(press(m, "?")), "the selected session has no link", "Show only sessions waiting for an answer")
	m = press(m, "j")
	verify(m, "f p")
	contains(t, screen(press(m, "?")), "is a designer", "Go to the partner, cd-i")
	verify(press(m, "p"), "f p b")

	first := o.task(l, designText)
	m = o.look(m)
	verify(m, "f p v")
	o.ask(first, "?")
	m = o.look(m)
	verify(m, "f p v a")
	contains(t, screen(press(m, "?")), "Read the questions and answers of the task (in the detail view, d)")
	o.task(l, strings.Replace(designText, "결제", "다른", 1))
	delete(o.live.Sessions, i.ID)
	verify(o.look(m), "f ↑/↓ v a")

	// It is still there on a low screen.
	low, _ := press(resize(m, 80, 24), "?").Update(tea.KeyMsg{Type: tea.KeyEnd})
	contains(t, screen(low), "Handoff: the selected session is a designer", "Press esc")
}

func TestNarrowListKeepsNameAndState(t *testing.T) {
	const long = "cd-아주긴이름의구현세션-with-a-long-tail"
	o := newOffice(t)
	d, i := o.hire("cd-설계-🙂-project", handoff.RoleDesigner), o.hire(long, handoff.RoleImplementer)
	for n := range 30 {
		o.hire("cd-other-"+string(rune('a'+n%26)), handoff.RoleImplementer)
	}
	l := o.link(d, i)
	o.ask(o.task(l, designText), "?")
	o.message(l, i, d, "hello")

	for _, width := range []int{60, 80, 100, 120, 160, 240} {
		m := o.model(width, 24)
		lines := strings.Split(ansi.Strip(m.View()), "\n")
		if len(lines) != 24 {
			t.Errorf("width %d: %d lines, want 24", width, len(lines))
		}
		for _, line := range lines {
			if w := ansi.StringWidth(line); w > width {
				t.Errorf("width %d: a line takes %d columns: %q", width, w, line)
			}
		}
		designer := row(t, m, "cd-설계-🙂-project")
		contains(t, designer, "○ idle", "design")
		if width == 60 {
			continue // the partner is beyond the edge
		}
		contains(t, designer, "cd-", "question", " 3") // the start, the question and the message
		contains(t, screen(m), "f:tasks", "p:partner", "?:help", "q:quit", "▼ ")
		// Every column starts at the same place, also after wide characters.
		at := func(text, part string) int { return ansi.StringWidth(text[:strings.Index(text, part)]) }
		header := strings.Split(screen(m), "\n")[1]
		if at(designer, "○") != at(header, "STATUS") || at(designer, "design") != at(header, "ROLE") || at(designer, "question") != at(header, "TASK") {
			t.Errorf("width %d: the columns are not in line:\n%s\n%s", width, header, designer)
		}
		if width == 80 {
			contains(t, designer, "...")
			lacks(t, designer, long)
			lacks(t, header, "PROJECT", "PATH")
		}
		if width == 240 {
			contains(t, designer, long)
			contains(t, header, "PROJECT", "CLI", "BRANCH", "UPTIME", "CPU", "MEM", "PATH")
		}
	}

	// The cursor is always on the screen, also after the screen gets lower.
	m := o.model(80, 40)
	for range 31 {
		m = press(m, "j")
	}
	for _, height := range []int{40, 24, 12, 30} {
		m = resize(m, 80, height)
		if n := len(strings.Split(m.View(), "\n")); n != height {
			t.Errorf("height %d: %d lines", height, n)
		}
		contains(t, screen(m), "▌ 32 ")
	}
}

// The cursor stays with its session when the list changes above it, in every view.
func TestSelectionStaysWithItsSession(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	task := o.task(o.link(d, i), designText)
	first := o.ask(task, "first?")
	above := func(m tea.Model, name string) tea.Model {
		o.sessions = append([]session.Session{{Name: name, Managed: true}}, o.sessions...)
		m, _ = m.Update(SessionsMsg{Sessions: o.sessions})
		return o.look(m)
	}

	m := above(press(o.model(120, 40), "d", "a"), "new1")
	o.answer(task, first, "the answer")
	m = o.look(m)
	contains(t, screen(m), "0 open, 1 answered", "the answer")
	contains(t, screen(press(m, "esc")), "Session Detail: cd-d")
	m = above(press(m, "esc", "esc", "p"), "new2")
	if selectedName(m) != "cd-i" {
		t.Errorf("after p the cursor went to %q", selectedName(m))
	}

	// Without a link it stays in its row, as it always did.
	check(t, o.store.Disable())
	m = o.look(m)
	row := m.(Model).cursor
	if m = above(m, "new3"); m.(Model).cursor != row || selectedName(m) != "cd-d" {
		t.Errorf("row %d, on %q; want row %d", m.(Model).cursor, selectedName(m), row)
	}
}

func TestNothingOfHandoffStaysWhenItIsTurnedOff(t *testing.T) {
	o := newOffice(t)
	o.link(o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer))
	m := press(o.model(120, 60), "p")
	contains(t, screen(press(m, "?")), "Handoff:", "Return to where you came from")
	check(t, o.store.Disable())
	m = o.look(m)
	lacks(t, screen(press(m, "?")), "Handoff:", "Return to where")
	if after := press(m, "b"); moved(m, after) {
		t.Error("b still goes back")
	}
	check(t, o.store.Enable())
	lacks(t, screen(o.look(m)), "b:return")
}

// Between a new list and the look that follows, no name may be known.
func TestTaskFilterOutlivesNewNames(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	o.hire("alone", handoff.RoleImplementer)
	o.ask(o.task(o.link(d, i), designText), "?")
	m := press(o.model(120, 24), "f")
	o.live.Sessions[d.ID], o.live.Sessions[i.ID] = "x-d", "x-i"
	m = o.look(m) // it knows the new names before the list does
	o.sessions = slices.Clone(o.sessions)
	o.sessions[0].Name, o.sessions[1].Name = "x-d", "x-i"
	m, _ = m.Update(SessionsMsg{Sessions: o.sessions})
	if m = o.look(m); names(m) != "x-d x-i" || m.(Model).filterLabel() != "waiting for an answer" {
		t.Errorf("after the new names: %q, filter %q", names(m), m.(Model).filterLabel())
	}
}

// Long questions take a while to lay out, and the screen waits for it.
func TestQuestionsAreLaidOutOnlyAfterAChange(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	l := o.link(d, i)
	task := o.task(l, designText)
	question := o.ask(task, strings.Repeat("a line of the question\n", 4000))
	m := press(o.model(120, 40), "d", "a")
	o.message(l, i, d, "the log is read again, and the question is the same")
	msg := o.loader.load(context.Background(), o.sessions)
	if n := testing.AllocsPerRun(3, func() { m.Update(msg) }); n > 2000 {
		t.Errorf("%.0f allocations for a look without news", n)
	}
	o.answer(task, question, "!")
	contains(t, screen(press(o.look(m), "home")), "0 open, 1 answered")
}

func TestStatusLineWithBothFiltersTakesOneLine(t *testing.T) {
	o := newOffice(t)
	o.ask(o.task(o.link(o.hire("cd-설계-session", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)), designText), "?")
	m := press(o.model(120, 24), "/", "c", "d", "-", "설", "계", "-", "s")
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = press(m, "f")
	contains(t, screen(m), "Filter: cd-설계-s, waiting for an answer")
	for width := 42; width <= 90; width++ {
		text := screen(resize(m, width, 24))
		if n := strings.Count(text, "\n") + 1; n != 24 {
			t.Errorf("width %d: %d lines, want 24", width, n)
		}
		contains(t, text, "Filter: c", "View: dashboard")
	}
}
