package handoffcli

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// A server that runs without a session answers: the sessions that were on it ended.
func TestServerWithoutSessions(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	s.tmux("set-option", "-g", "exit-empty", "off")
	s.tmux("kill-session", "-t", "=design")
	s.tmux("kill-session", "-t", "=impl")
	if got := must[linkReply](t, "link", "status", l.ID).Link; !got.Designer.Gone || !got.Implementer.Gone || got.State != handoff.LinkActive {
		t.Errorf("got %+v", got)
	}
	showsImplementer(t, task, sessionEnded)
	must[recoverReply](t, "task", "cancel", task)
	if got := must[recoverReply](t, "task", "cancel", task, "--without-implementer"); got.Task.State != handoff.StateCancelled {
		t.Errorf("got %+v", got)
	}
}

// The word of the user is no way around a tmux that does not answer: the new session
// has to be seen.
func TestAssignWithoutAnAnswer(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	s.session("next", "claude", repo)
	second := must[linkReply](t, "link", "create", "design", "next").Link
	task := s.started(designText)
	must[recoverReply](t, "task", "interrupt", task)
	assign := []string{"task", "assign", task, "implementer", second.ID, "--implementer-ended"}
	size := logSize(t)
	t.Run("broken", func(t *testing.T) {
		shadow(t, "tmux", "echo broken >&2; exit 1\n")
		refuse(t, 1, "broken", assign...)
	})
	s.tmux("kill-server")
	refuse(t, 1, "tmux does not answer", assign...)
	refuse(t, 1, "tmux does not answer", assign[:5]...)
	if got := must[statusReply](t, "link", "status").Links; len(got) != 2 || got[0].Designer.Gone || !got[0].Designer.Unknown || got[0].State != handoff.LinkSuspended {
		t.Errorf("got %+v", got)
	}
	if n := logSize(t); n != size {
		t.Errorf("%d records", n-size)
	}
}

// After "tmux kill-server" a task can be closed from a plain terminal, or handed over
// once a new server runs.
func TestNoServerAtAll(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	closed, kept := s.started(designText), s.started(other("C"))
	s.tmux("kill-server")

	showsImplementer(t, closed, sessionEnded)
	must[recoverReply](t, "task", "cancel", closed)
	refuse(t, 4, "it is known", "task", "cancel", closed, "--implementer-ended")
	if got := must[recoverReply](t, "task", "cancel", closed, "--without-implementer"); got.Task.State != handoff.StateCancelled {
		t.Errorf("got %+v", got)
	}
	must[recoverReply](t, "task", "interrupt", kept)

	s.session("d2", "codex", repo)
	s.session("i2", "claude", repo)
	l := must[linkReply](t, "link", "create", "d2", "i2").Link
	must[recoverReply](t, "task", "assign", kept, "implementer", l.ID)
	if got := must[recoverReply](t, "task", "assign", kept, "designer", l.ID); got.Unassigned != "" {
		t.Errorf("got %+v", got)
	}
	s.as("i2", func() { must[acceptReply](t, "task", "accept", kept) })
}

// After a reboot another process can have the pid of the server that is gone. Without
// a socket no server is busy, so the word of the user counts. With one, a new server
// has to be started first.
func TestNoServerButItsPidIsTaken(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	first, second := s.started(designText), s.started(other("C"))
	must[recoverReply](t, "task", "cancel", first)
	must[recoverReply](t, "task", "cancel", second)
	// The server of the link goes on elsewhere: its pid is taken.
	empty, err := os.MkdirTemp("/tmp", "cd-ho-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(empty) })
	t.Setenv("TMUX_TMPDIR", empty)
	t.Cleanup(func() { _ = exec.Command("tmux", "kill-server").Run() })

	refuse(t, 4, "say so with --implementer-ended", "task", "cancel", first, "--without-implementer")
	if text := plain(t, "task", "show", first); !strings.Contains(text, "no tmux server runs here") || !strings.Contains(text, "--implementer-ended") {
		t.Errorf("got %s", text)
	}
	must[recoverReply](t, "task", "cancel", first, "--implementer-ended")

	s.session("x", "claude", repo)
	s.tmux("kill-server") // leaves its socket
	refuse(t, 4, "start tmux if it is not running", "task", "cancel", second, "--without-implementer")
	refuse(t, 1, "start tmux if it is not running", "task", "cancel", second, "--implementer-ended")
	s.session("x", "claude", repo)
	if got := must[recoverReply](t, "task", "cancel", second, "--implementer-ended"); got.Task.State != handoff.StateCancelled {
		t.Errorf("got %+v", got)
	}
}

// tmux says "no server running" also when a busy server refuses a connection. One
// such answer among others does not end a living session.
func TestOneRefusedConnection(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(designText)
	must[recoverReply](t, "task", "cancel", task)
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range []string{"session_path", "session_group"} {
		t.Run(list, func(t *testing.T) {
			shadow(t, "tmux", `case "$*" in *list-sessions*'`+list+`'*) echo "no server running on x" >&2; exit 1 ;; esac`+"\nexec '"+real+`' "$@"`+"\n")
			showsImplementer(t, task, sessionUnknown)
			refuse(t, 1, "tmux does not answer", "task", "cancel", task, "--without-implementer")
			refuse(t, 1, "tmux does not answer", "link", "status")
		})
	}
	showsImplementer(t, task, sessionRunning)
}
