package handoffcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// Without an answer from the right tmux server a session is not taken for gone.
func TestGoneIsNotGuessed(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(designText)
	must[recoverReply](t, "task", "cancel", task)
	closeIt := []string{"task", "cancel", task, "--without-implementer"}
	refuse(t, 4, "is still there", closeIt...)
	unknown := func(why string) {
		t.Helper()
		t.Log(why)
		showsImplementer(t, task, sessionUnknown)
		refuse(t, 4, "cannot tell", closeIt...)
	}

	// The user is on another server, which does not have the session.
	home := os.Getenv("TMUX_TMPDIR")
	elsewhere, err := os.MkdirTemp("/tmp", "cd-ho-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(elsewhere) })
	os.Setenv("TMUX_TMPDIR", elsewhere)
	unknown("no server")
	s.session("x", "claude", repo)
	unknown("another server")
	s.tmux("kill-server")
	os.Setenv("TMUX_TMPDIR", home)

	s.tmux("set-option", "-t", "=design:", "@cd_instance", "bad")
	id := s.instanceOption("impl")
	s.tmux("set-option", "-t", "=impl:", "@cd_instance", "bad")
	unknown("the ID was overwritten")
	s.tmux("set-option", "-t", "=impl:", "@cd_instance", id)
	refuse(t, 4, "is still there", closeIt...)

	s.tmux("kill-server")
	unknown("the server has ended")
	s.session("x", "claude", repo)
	showsImplementer(t, task, sessionEnded)
	if got := must[recoverReply](t, closeIt...); got.Task.State != handoff.StateCancelled {
		t.Errorf("got %+v", got)
	}
}

func TestCancelAfterTheStart(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	if err := os.WriteFile(filepath.Join(repo, "half\x1b[1m.go"), []byte("hunter2"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, panes := tree(t, repo), s.tmux("list-panes", "-a", "-F", "#{session_name} #{pane_pid}")
	untouched := func() {
		t.Helper()
		if !reflect.DeepEqual(files, tree(t, repo)) || panes != s.tmux("list-panes", "-a", "-F", "#{session_name} #{pane_pid}") {
			t.Error("a file or a session changed")
		}
	}
	s.as("impl", func() {
		refuse(t, 4, "only its designer and the user", "task", "cancel", task)
		refuseText(t, 6, "cannot become cancelled", "task", "stop", task)
	})
	refuse(t, 6, "that was requested", "task", "cancel", task, "--without-implementer")
	for _, args := range [][]string{{"cancel"}, {"cancel", ""}, {"cancel", task, "--x"}, {"stop"}, {"stop", ""}, {"interrupt"}, {"interrupt", ""}} {
		refuse(t, 2, "", append([]string{"task"}, args...)...)
	}
	size := logSize(t)
	s.as("design", func() {
		for range 2 {
			if got := must[recoverReply](t, "task", "cancel", task); got.Task.State != handoff.StateCancelRequested || got.Cancellation != nil {
				t.Errorf("got %+v", got)
			}
		}
		refuse(t, 4, "only the user", "task", "cancel", task, "--without-implementer")
		refuseText(t, 4, "only the implementer", "task", "stop", task)
	})
	if n := logSize(t); n != size+1 {
		t.Errorf("%d records", n-size)
	}
	untouched()
	refuse(t, 4, "is still there", "task", "cancel", task, "--without-implementer")
	s.as("impl", func() {
		got := must[inboxReply](t, "inbox", "wait").Records
		if len(got) != 1 || got[0].Kind != handoff.KindTaskCancelRequest {
			t.Errorf("got %+v", got)
		}
		refuseText(t, 6, "cancel_requested", "task", "progress", task)
		if code, _ := say(t, " \n", "task", "stop", task); code != 2 {
			t.Errorf("exit %d", code)
		}
	})
	s.tmux("kill-session", "-t", "=design") // the end can still be recorded
	panes = s.tmux("list-panes", "-a", "-F", "#{session_name} #{pane_pid}")
	s.as("impl", func() { mustSay(t, "the tests\x1b[1m", "task", "stop", task) })
	untouched()
	c := must[recoverReply](t, "task", "show", task).Cancellation
	if c == nil || !c.Started || c.By != handoff.RoleImplementer || c.Left == nil || *c.Left != "the tests\x1b[1m" || c.Stop == nil || c.Stop.Unlisted || c.Stop.Changes == nil || len(c.Stop.Changes.Files) != 1 {
		t.Fatalf("got %+v", c)
	}
	text := plain(t, "task", "show", task)
	if !strings.Contains(text, "What is left:\n| the tests\\x1b[1m\n") || !strings.Contains(text, `half\x1b[1m.go`) || !strings.Contains(text, "committed before the stop are not listed") || strings.Contains(text, "hunter2") {
		t.Errorf("got %s", text)
	}
	refuse(t, 6, "", "task", "interrupt", task)
	must[linkReply](t, "link", "close", l.ID)
}

func TestCancelWithoutTheImplementer(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task, stopped := s.started(designText), s.started(other("C"))
	must[recoverReply](t, "task", "interrupt", stopped)
	defer func() { // a task that is cancelled already is no error, whoever is there
		size := logSize(t)
		for _, option := range []string{"--without-implementer", "--implementer-ended"} {
			if got := must[recoverReply](t, "task", "cancel", stopped, option); got.Task.State != handoff.StateCancelled {
				t.Errorf("got %+v", got)
			}
		}
		if logSize(t) != size {
			t.Error("cancelled twice")
		}
	}()
	if got := must[recoverReply](t, "task", "cancel", stopped); got.Task.State != handoff.StateCancelled || got.Cancellation == nil || got.Cancellation.Left != nil || !got.Cancellation.Started {
		t.Errorf("got %+v", got)
	}
	s.tmux("kill-session", "-t", "=impl")
	s.newSecond()
	s.session("impl", "claude", repo) // the same name is another session
	must[linkReply](t, "link", "close", l.ID)
	if text := plain(t, "task", "cancel", task); !strings.Contains(text, "--without-implementer") {
		t.Errorf("got %s", text)
	}
	refuse(t, 4, "it is known that session impl has ended", "task", "cancel", task, "--implementer-ended")
	if text := plain(t, "task", "cancel", task, "--without-implementer"); !strings.Contains(text, "not known") || strings.Contains(text, "user said") {
		t.Errorf("got %s", text)
	}
	c := must[recoverReply](t, "task", "show", task).Cancellation
	if c == nil || c.By != handoff.RoleUser || c.Left != nil || !c.Started {
		t.Errorf("got %+v", c)
	}
	must[linkReply](t, "link", "create", "design", "impl")
	sent := s.newTask(other("D")).ID
	if got := must[recoverReply](t, "task", "cancel", sent).Cancellation; got == nil || got.Started {
		t.Errorf("got %+v", got)
	}
}

// Git that fails must not keep a task from its end.
func TestStopWithoutGit(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(designText)
	must[recoverReply](t, "task", "cancel", task)
	if err := os.WriteFile(filepath.Join(repo, ".git", "index"), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if exec.Command("git", "-C", repo, "status").Run() == nil {
		t.Fatal("git still works")
	}
	s.as("impl", func() { mustSay(t, "None", "task", "stop", task) })
	if c := must[recoverReply](t, "task", "show", task).Cancellation; c == nil || c.Stop == nil || !c.Stop.Unlisted || c.Stop.Git == nil {
		t.Errorf("got %+v", c)
	}
}
