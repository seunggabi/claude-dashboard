package handoffcli

import (
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

type recoverReply struct {
	Task         sentInfo                  `json:"task"`
	Sessions     map[handoff.Role]presence `json:"sessions"`
	Cancellation *handoff.Cancellation     `json:"cancellation"`
	Assigned     bool                      `json:"assigned"`
	Open         []string                  `json:"open_questions"`
	Unassigned   string                    `json:"unassigned"`
}

func other(name string) string { return strings.Replace(designText, "- B", "- "+name, 1) }

func showsImplementer(t *testing.T, task string, want presence) {
	t.Helper()
	if got := must[recoverReply](t, "task", "show", task); got.Sessions[handoff.RoleImplementer] != want {
		t.Errorf("got %+v, want %s", got.Sessions, want)
	}
}

func TestImplementerIsGone(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	s.as("impl", func() { mustSay(t, "parser\ntests", "task", "progress", task) })
	showsImplementer(t, task, sessionRunning)

	s.session("again", "claude", repo)
	s.tmux("kill-session", "-t", "=impl")
	size := logSize(t)
	for _, session := range []string{"", "design"} {
		s.as(session, func() {
			showsImplementer(t, task, sessionEnded)
			if text := plain(t, "task", "show", task); !strings.Contains(text, "has ended: the work is interrupted") || !strings.Contains(text, "| tests\n") {
				t.Errorf("got %s", text)
			}
		})
	}
	if n := logSize(t); n != size {
		t.Errorf("looking wrote %d records", n-size)
	}
	s.as("again", func() { refuse(t, 4, "not part of task", "task", "interrupt", task) })
	must[linkReply](t, "link", "pause", l.ID)
	s.as("design", func() { refuse(t, 4, "paused by the user", "task", "interrupt", task) })
	must[linkReply](t, "link", "resume", l.ID)
	s.as("design", func() {
		for range 2 {
			if got := must[recoverReply](t, "task", "interrupt", task); got.Task.State != handoff.StateInterrupted {
				t.Errorf("got %+v", got)
			}
		}
	})
	got := must[showReply](t, "task", "show", task).Task
	if n := logSize(t); n != size+3 || len(got.Progress) != 1 || got.Progress[0].Left != "tests" {
		t.Errorf("%d records, %+v", n-size, got)
	}
}
