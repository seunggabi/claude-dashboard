package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/monitor"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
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
	refreshTimeout = 300 * time.Millisecond
	defer func() { refreshTimeout = real }()
	m, log := slowModel(t, `[ -e "$PS_LOG" ] || { touch "$PS_LOG"; exec sleep 60; }`)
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
		t.Fatal("ps did not run")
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
