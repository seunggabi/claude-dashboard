package handoffcli

import (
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
	refuse(t, 4, "", assign...)
	if n := logSize(t); n != size {
		t.Errorf("%d records", n-size)
	}
}
