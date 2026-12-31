package app

import (
	"context"
	"os"
	"path/filepath"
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
		if k == "esc" {
			msg = tea.KeyMsg{Type: tea.KeyEsc}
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
