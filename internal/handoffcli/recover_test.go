package handoffcli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/session"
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

// A server can have any name, so only a pid that nobody has is one that ended.
func TestServerRuns(t *testing.T) {
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	self := strconv.Itoa(os.Getpid())
	for on, want := range map[string]bool{self + "-1": true, strconv.Itoa(gone.Process.Pid) + "-1": false, "7-1": false, "x-1": true, "0-1": true, "": true} {
		if got := serverRuns(on, "7-2"); got != want {
			t.Errorf("%q: %v", on, got)
		}
		if got := serverRuns(on, ""); got != want && on != "7-1" { // whoever has pid 7 may be it
			t.Errorf("%q, and no server answers: %v", on, got)
		}
	}
}

type unknownReply struct {
	Task    sentInfo                  `json:"task"`
	Unknown map[handoff.Role]sighting `json:"unknown_sessions"`
	Cancel  *handoff.Cancellation     `json:"cancellation"`
}

// A session that lost its ID is not gone, and the user can say that it is.
func TestUnknownIsNoDeadEnd(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(designText)
	must[recoverReply](t, "task", "cancel", task)
	id := s.instanceOption("impl")
	stated := []string{"task", "cancel", task, "--implementer-ended"}
	unknown := func(name string) {
		t.Helper()
		showsImplementer(t, task, sessionUnknown)
		got := must[unknownReply](t, "task", "show", task).Unknown[handoff.RoleImplementer]
		if !slices.ContainsFunc(got.MaybeIt, func(m maybeInfo) bool { return m.Name == name }) || got.Why == "" {
			t.Errorf("got %+v", got)
		}
		if text := plain(t, "task", "show", task); !strings.Contains(text, name+" ($") || !strings.Contains(text, "--implementer-ended") {
			t.Errorf("got %s", text)
		}
		refuse(t, 4, name+" ($", "task", "cancel", task, "--without-implementer")
	}
	refuse(t, 4, "is still there", stated...)
	refuse(t, 2, "", append(stated, "--without-implementer")...)
	s.tmux("set-option", "-u", "-t", "=impl:", "@cd_instance")
	unknown("impl")
	s.tmux("set-option", "-t", "=impl:", "@cd_instance", "0123456789abcdef")
	unknown("impl")
	s.tmux("set-option", "-t", "=impl:", "@cd_instance", id)
	s.session("later", "claude", repo)
	s.tmux("new-session", "-d", "-s", "view", "-t", "=impl")
	showsImplementer(t, task, sessionRunning)
	s.tmux("kill-session", "-t", "=impl")
	unknown("view")
	if got := must[unknownReply](t, "task", "show", task).Unknown[handoff.RoleImplementer].MaybeIt; len(got) != 1 {
		t.Errorf("got %+v", got)
	}
	s.as("design", func() { refuse(t, 4, "only the user", stated...) })

	if got := must[unknownReply](t, stated...); got.Task.State != handoff.StateCancelled || got.Cancel == nil || !got.Cancel.SaysEnded || got.Cancel.Left != nil || !got.Cancel.Started {
		t.Errorf("got %+v", got)
	}
	if text := plain(t, "task", "show", task); !strings.Contains(text, "is what the user said") || !strings.Contains(text, "What is left of the work is not known") {
		t.Errorf("got %s", text)
	}
	if text := plain(t, "task", "history", task); strings.Count(text, "the user says that the implementer had ended") != 1 {
		t.Errorf("got %s", text)
	}
	s.tmux("set-option", "-t", "=view:", "@cd_instance", id) // it was there after all
	s.as("view", func() { refuseText(t, 4, "carries the instance ID of another session", "task", "stop", task) })
}

// After a restart the record that names the sessions is damaged.
func TestUnknownWithoutARecordOfTheServer(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	restart := func() {
		s.tmux("kill-server")
		s.session("design", "codex", repo)
		s.session("impl", "claude", repo)
	}
	restart()
	must[linkReply](t, "link", "confirm", l.ID)
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	confirm := st.Records[len(st.Records)-1]
	if confirm.Kind != handoff.KindLinkConfirm {
		t.Fatalf("got %+v", confirm)
	}
	task := s.started(designText)
	must[recoverReply](t, "task", "cancel", task)
	restart()
	damage(t, confirm.ID)
	refuse(t, 4, "no readable record", "task", "cancel", task, "--without-implementer")
	if got := must[recoverReply](t, "task", "cancel", task, "--implementer-ended"); got.Task.State != handoff.StateCancelled {
		t.Errorf("got %+v", got)
	}
}

// The instance ID is an option that any process can change. The tmux session ID is not.
func TestSessionWithTheIDOfAnother(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	s.session("unrelated", "claude", repo) // older than the link and without an ID
	s.session("first", "claude", repo)
	early := must[linkReply](t, "link", "create", "design", "first").Link
	must[linkReply](t, "link", "create", "design", "impl")
	s.tmux("kill-session", "-t", "=first")
	task := s.started(designText)
	must[recoverReply](t, "task", "cancel", task)
	own := s.instanceOption("impl")
	size := logSize(t)
	for _, id := range []string{s.instanceOption("design"), early.Implementer.Instance} {
		s.tmux("set-option", "-t", "=impl:", "@cd_instance", id)
		showsImplementer(t, task, sessionUnknown)
		refuse(t, 4, "impl ($", "task", "cancel", task, "--without-implementer")
		s.as("impl", func() {
			for _, args := range [][]string{{"whoami"}, {"inbox", "list"}, {"inbox", "wait", "--timeout", "0s"}, {"task", "wait", "--timeout", "0s"},
				{"task", "wait", task, "--timeout", "0s"}, {"task", "interrupt", task}, {"link", "status"}, {"link", "pause", early.ID}} {
				refuse(t, 4, "carries the instance ID of another session", args...)
			}
		})
		refuse(t, 4, "carries the instance ID of another session", "link", "create", "design", "impl")
		s.as("design", func() { must[callerInfo](t, "whoami") })
	}
	if n := logSize(t); n != size {
		t.Errorf("%d records", n-size)
	}
	s.tmux("set-option", "-t", "=impl:", "@cd_instance", own)
	s.tmux("rename-session", "-t", "=impl", "renamed")
	showsImplementer(t, task, sessionRunning)
	s.tmux("set-option", "-t", "=unrelated:", "@cd_instance", own) // the real one is still known
	showsImplementer(t, task, sessionRunning)
	s.tmux("kill-session", "-t", "=renamed")
	showsImplementer(t, task, sessionEnded)
}

// A link that does not say which tmux sessions it joined proves no end.
func TestLinkWithoutSessionIDs(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	file := newest(t)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	old := regexp.MustCompile(`,"(designer|implementer)_session":"[^"]*"`).ReplaceAll(data, nil)
	if len(old) == len(data) {
		t.Fatalf("no session ID in %s", data)
	}
	if err := os.WriteFile(file, old, 0o600); err != nil {
		t.Fatal(err)
	}
	task := s.started(designText)
	showsImplementer(t, task, sessionRunning)
	s.tmux("set-option", "-t", "=design:", "@cd_instance", l.Implementer.Instance)
	showsImplementer(t, task, sessionUnknown)
	s.as("impl", func() { refuse(t, 4, "carries the instance ID of another session", "task", "interrupt", task) })
	s.tmux("set-option", "-t", "=design:", "@cd_instance", l.Designer.Instance)
	s.tmux("kill-session", "-t", "=impl")
	showsImplementer(t, task, sessionUnknown)
}

// Two sessions carry one ID, and no record says whose it is.
func TestCopiedIDWithoutARecordedSession(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	const refusal = "carries the instance ID of another session"
	s.session("copy", "claude", repo)
	carry := func(session, id string) { s.tmux("set-option", "-t", "="+session+":", "@cd_instance", id) }

	// Not linked: a unique ID passes, a copied one does not.
	carry("impl", "0123456789abcdef")
	s.as("impl", func() { must[inboxReply](t, "inbox", "list") })
	carry("copy", "0123456789abcdef")
	for _, session := range []string{"impl", "copy"} {
		s.as(session, func() { refuse(t, 4, refusal, "inbox", "list") })
	}
	s.tmux("set-option", "-u", "-t", "=copy:", "@cd_instance")

	l := must[linkReply](t, "link", "create", "design", "impl").Link
	sent, started := s.newTask(designText).ID, s.started(other("C"))
	record := message(t, l.ID, handoff.RoleDesigner, "", "text")
	refused := func(session string) {
		t.Helper()
		size := logSize(t)
		s.as(session, func() {
			t.Helper()
			refuse(t, 4, refusal, "task", "accept", sent)
			refuseText(t, 4, refusal, "task", "ask", started)
			refuse(t, 4, refusal, "inbox", "show", record.ID)
		})
		if logSize(t) != size {
			t.Error("a record was stored")
		}
	}
	carry("copy", l.Implementer.Instance)
	refused("copy")
	s.as("impl", func() { must[struct{}](t, "inbox", "show", record.ID) }) // its tmux ID is recorded

	damage(t, l.ID)
	refused("copy")
	refused("impl")
	s.tmux("set-option", "-u", "-t", "=copy:", "@cd_instance")
	s.as("impl", func() { must[struct{}](t, "inbox", "show", record.ID) })

	// Without an answer of tmux nobody passes.
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	caller := session.Caller{Instance: "0123456789abcdef"}
	caller.ID = "$999"
	silent := func(what, want string) {
		t.Helper()
		err := genuine(context.Background(), st, caller)
		if err == nil || !strings.Contains(asError(err).Message, want) || strings.Contains(err.Error(), "take it away") || asError(err).Exit != exitFailure {
			t.Errorf("%s: %v, want exit %d with %q", what, err, exitFailure, want)
		}
	}
	silent("the session has ended", "does not list session")
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("ends after the first answer", func(t *testing.T) {
		ended := filepath.Join(t.TempDir(), "ended")
		shadow(t, "tmux", `case "$*" in *list-sessions*) touch '`+ended+`' ;; esac`+"\n[ -e '"+ended+`' ] && { echo "no server running" >&2; exit 1; }`+"\nexec '"+real+`' "$@"`+"\n")
		silent("no list", "tmux does not answer")
	})
	socket := s.tmux("display-message", "-p", "#{socket_path},#{pid},0")
	s.tmux("kill-server")
	silent("no server", "tmux does not answer")
	t.Setenv("TMUX", socket) // a session whose server has gone since it was asked who it is
	if _, err := look(context.Background()); !errors.Is(err, errNoAnswer) {
		t.Errorf("look from a session: %v", err)
	}
	shadow(t, "tmux", "echo broken >&2; exit 1\n")
	silent("broken", "broken")
}
