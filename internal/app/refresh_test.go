package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/monitor"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
	"github.com/seunggabi/claude-dashboard/internal/ui"
)

// slowModel is a dashboard with one tmux session and a ps that runs the script
// first. Neither a real tmux nor a real ps is used.
func slowModel(t *testing.T, script string) (m Model, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("PS_LOG", log)
	for name, text := range map[string]string{
		"ps": script + "\necho 'PID PPID TTY %CPU %MEM ARGS'\n",
		"tmux": `case "$*" in
*list-sessions*) printf 'N|$0|cd-a\nS|$0|1700000000|0|1|1700000000||/\n' ;;
*list-panes*) echo '1 999999' ;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	client, err := tmux.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.RefreshInterval = 50 * time.Millisecond
	return Model{manager: session.NewManager(client), cfg: cfg, width: 120, height: 24}, log
}

// Queries that take longer than the interval must not pile up: that makes each of
// them slower still, and the list stayed empty.
func TestSlowQueriesDoNotPileUp(t *testing.T) {
	m, log := slowModel(t, `echo start >> "$PS_LOG"; sleep 0.4; echo end >> "$PS_LOG"`)
	p := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	time.AfterFunc(3*time.Second, p.Quit)
	result, err := p.Run()
	if err != nil {
		t.Fatal(err)
	}
	if got := result.(Model).sessions; len(got) != 1 || got[0].Name != "cd-a" {
		t.Errorf("sessions: %+v", got)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	running, most, ended := 0, 0, 0
	for _, line := range strings.Fields(string(data)) {
		if line == "start" {
			running++
		} else {
			running--
			ended++
		}
		most = max(most, running)
	}
	if most != 1 || ended < 2 {
		t.Errorf("up to %d at once and %d ended; want 1 at once, again and again", most, ended)
	}
}

func TestHangingQueryEnds(t *testing.T) {
	real := refreshTimeout
	refreshTimeout = 2 * time.Second
	defer func() { refreshTimeout = real }()
	m, log := slowModel(t, "")
	// The first tmux is a wrapper whose child outlives it and holds the pipe.
	script := filepath.Join(filepath.Dir(log), "tmux")
	text, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	text = []byte(strings.Replace(string(text), "\n", "\n[ -e \"$PS_LOG\" ] || { touch \"$PS_LOG\"; sleep 30; }\n", 1))
	if err := os.WriteFile(script, text, 0o755); err != nil {
		t.Fatal(err)
	}
	m.sessions, m.listedAt = managed("cd-old"), time.Now().Add(-time.Minute)

	started := time.Now()
	var tm tea.Model = m
	query := m.startRefresh(false)
	tm = m
	tm, _ = tm.Update(query())
	if took := time.Since(started); took > 10*time.Second {
		t.Fatalf("the query took %v", took)
	}
	if _, err := os.Stat(log); err != nil {
		t.Fatal("tmux did not run")
	}
	if got := tm.(Model); got.sessions[0].Name != "cd-old" || got.err != nil || !strings.Contains(got.View(), "list is 1m") {
		t.Errorf("after it: %+v, %v\n%s", got.sessions, got.err, got.View())
	}

	refreshTimeout = real
	tm, query = tm.Update(refreshMsg{})
	if query == nil {
		t.Fatal("no query after the one that hung")
	}
	tm, _ = tm.Update(query())
	if got := tm.(Model); got.sessions[0].Name != "cd-a" || strings.Contains(got.View(), "list is") {
		t.Errorf("after the next one: %+v\n%s", got.sessions, got.View())
	}
}

// Without ps the list has what tmux knows, and does not pretend to know more.
func TestPsThatHangsFromTheStart(t *testing.T) {
	real := refreshTimeout
	refreshTimeout = 4 * time.Second
	defer func() { refreshTimeout = real }()
	m, log := slowModel(t, `[ -e "$PS_LOG" ] || exec sleep 30`)
	look := func() string {
		query := m.startRefresh(false)
		tm, _ := m.Update(query())
		m = tm.(Model)
		if len(m.sessions) != 1 || m.sessions[0].Name != "cd-a" || m.err != nil {
			t.Fatalf("sessions %+v, error %v", m.sessions, m.err)
		}
		return m.View()
	}
	if got := look(); !strings.Contains(got, "no process data (ps failed): sessions may be missing") || strings.Contains(got, "0.0%") || strings.Contains(got, "claude  ") {
		t.Errorf("without ps:\n%s", got)
	}
	m.width = 45
	if got := m.View(); !strings.Contains(got, "no process data") || strings.Contains(got, "missing") {
		t.Errorf("narrow:\n%s", got)
	}
	m.width = 120
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := look(); strings.Contains(got, "no process") || !strings.Contains(got, "0.0%") {
		t.Errorf("with ps again:\n%s", got)
	}
}

func TestOneQueryAtATime(t *testing.T) {
	var m tea.Model = Model{cfg: config.DefaultConfig(), width: 120, height: 24}
	seq := func() int { return m.(Model).refreshSeq }
	send := func(msg tea.Msg) { t.Helper(); m, _ = m.Update(msg) }

	send(refreshMsg{})
	stopped := false
	running := m.(Model)
	running.stopRefresh = func() { stopped = true }
	m = running
	send(monitor.TickMsg(time.Now()))
	send(key("r"))
	if seq() != 1 || stopped {
		t.Fatalf("%d queries, stopped %v; want the first one only", seq(), stopped)
	}

	// After a change a new one starts at once, and the old result does not count.
	send(KillMsg{})
	if seq() != 2 || !stopped {
		t.Fatalf("after a kill: %d queries, old one stopped %v", seq(), stopped)
	}
	send(SessionsMsg{Sessions: managed("cd-old", "cd-killed"), Seq: 1})
	if got := m.(Model); len(got.sessions) != 0 || got.stopRefresh == nil {
		t.Errorf("the old result was taken: %+v", got.sessions)
	}
	send(CreateMsg{})
	send(SessionsMsg{Err: context.Canceled, Seq: 2})
	send(SessionsMsg{Sessions: managed("cd-new"), Seq: 3})
	if got := m.(Model); seq() != 3 || len(got.sessions) != 1 || got.sessions[0].Name != "cd-new" || got.err != nil {
		t.Errorf("%d queries, %+v, %v", seq(), got.sessions, got.err)
	}

	send(monitor.TickMsg(time.Now()))
	if seq() != 4 {
		t.Error("no query at the tick after the end")
	}
	send(SessionsMsg{Err: errors.New("tmux failed"), Seq: 4})
	if got := m.(Model); len(got.sessions) != 1 || strings.Contains(got.View(), "list is") {
		t.Errorf("one failure: %+v\n%s", got.sessions, got.View())
	}
}

// Without any list so far, a failure is shown, and gone with the first list.
func TestFailureBeforeTheFirstList(t *testing.T) {
	var m tea.Model = Model{cfg: config.DefaultConfig(), width: 120, height: 24}
	m, _ = m.Update(SessionsMsg{Sessions: managed("terminal/1"), Err: errors.New("tmux failed")})
	if got := m.(Model); len(got.sessions) != 1 || !strings.Contains(got.View(), "tmux failed") {
		t.Errorf("%+v\n%s", got.sessions, got.View())
	}
	m, _ = m.Update(SessionsMsg{Sessions: managed("cd-a")})
	if got := m.(Model); got.err != nil {
		t.Errorf("still shown: %v", got.err)
	}
}

// The list and the mailboxes are read one after the other, each by one reader.
func TestSlowQueryWithLinkedSessions(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	l := o.link(d, i)
	base := Model{cfg: config.DefaultConfig(), filterText: newFilterInput(), loader: o.loader, width: 160, height: 24}
	looks := 0
	live := o.loader.live
	o.loader.live = func(ctx context.Context) (ui.HandoffLive, error) { looks++; return live(ctx) }
	var m tea.Model = base
	send := func(msg tea.Msg) tea.Cmd {
		var cmd tea.Cmd
		m, cmd = m.Update(msg)
		return cmd
	}
	list := func(seq int) SessionsMsg { return SessionsMsg{Sessions: slices.Clone(o.sessions), Seq: seq} }

	send(refreshMsg{})
	send(send(list(1))())
	m = press(m, "j")
	contains(t, row(t, m, "cd-i"), "impl", "cd-d")

	// A query is slow, and a session is created meanwhile, further up in the list.
	send(monitor.TickMsg(time.Now()))
	old := list(2)
	o.sessions = append([]session.Session{{Name: "cd-new", Path: o.dir, Managed: true}}, o.sessions...)
	send(CreateMsg{})
	for range 3 {
		send(monitor.TickMsg(time.Now()))
	}
	if n := m.(Model).refreshSeq; n != 3 {
		t.Errorf("%d queries, want 3", n)
	}
	if send(old) != nil {
		t.Error("the old result started a look at the mailboxes")
	}
	look := send(list(3))
	if look == nil || selectedName(m) != "cd-i" || len(m.(Model).sessions) != 3 {
		t.Fatalf("on %q, look %v, sessions %v", selectedName(m), look != nil, names(m))
	}

	// This look is slow as well: lists that come meanwhile start no other one.
	for seq := 4; seq < 7; seq++ {
		send(monitor.TickMsg(time.Now()))
		if send(list(seq)) != nil {
			t.Error("a second look at the mailboxes")
		}
	}
	o.message(l, d, i, "hello")
	send(look())
	if got := m.(Model).handoff.Rows["cd-i"].Unread; got != 1 || selectedName(m) != "cd-i" {
		t.Errorf("%d unread, on %q", got, selectedName(m))
	}
	o.message(l, d, i, "again")
	send(monitor.TickMsg(time.Now()))
	look = send(list(7))
	if look == nil {
		t.Fatal("no look after the slow one ended")
	}
	send(look())
	if got := m.(Model).handoff.Rows["cd-i"].Unread; got != 2 || looks != 3 {
		t.Errorf("%d unread after %d looks, want 2 after 3", got, looks)
	}
	contains(t, row(t, m, "cd-i"), "impl", "cd-d", " 2 ")
}

// An error is on the screen at every width, also where the key hints need two lines.
func TestAnErrorIsVisible(t *testing.T) {
	for _, width := range []int{80, 120, 200} {
		for _, n := range []int{0, 30} {
			m := Model{cfg: config.DefaultConfig(), sessions: managed(make([]string, n)...), width: width, height: 24, err: errors.New("broken")}
			contains(t, screen(m), "Error: broken")
		}
	}
}
