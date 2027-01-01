package handoffcli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/seunggabi/agent9s/internal/handoff"
)

// A call of tmux that hangs until its limit is no answer either, whichever call of a
// command it is. The commands run at the same time, since each waits for the limit.
func TestEveryTmuxCallHangsOnce(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	must[recoverReply](t, "task", "cancel", task)
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// Every process that calls tmux counts for itself.
	shadow(t, "tmux", `if [ -n "$HANG" ]; then
	n=$(($(cat '`+dir+`'/$PPID 2>/dev/null || echo 0) + 1)); echo $n >'`+dir+`'/$PPID
	[ $n = $HANG ] && exec sleep 60
fi
exec '`+real+`' "$@"
`)
	type run struct {
		*background
		n string
	}
	var runs []run
	for _, tc := range []struct {
		session string
		args    []string
	}{
		{"impl", []string{"whoami"}},
		{"", []string{"sessions"}},
		{"impl", []string{"inbox", "list"}},
		{"", []string{"task", "show", task}},
		{"", []string{"task", "cancel", task, "--without-implementer"}},
		{"", []string{"task", "cancel", task, "--implementer-ended"}},
		{"", []string{"link", "status", l.ID}},
	} {
		for _, n := range []string{"1", "2", "3", "4", "5", "6", "7", "8"} {
			b := s.prepare(tc.args...)
			s.as(tc.session, func() {
				b.cmd.Env = append(os.Environ(), runEnv+"="+strconv.Itoa(ownPID()), "HANG="+n)
				if err := b.cmd.Start(); err != nil {
					t.Fatal(err)
				}
			})
			runs = append(runs, run{b, n})
		}
	}
	hung := 0
	for _, r := range runs {
		_ = r.cmd.Wait()
		text := r.out.String() + r.err.String()
		if strings.Contains(text, "tmux does not answer: try again") || strings.Contains(text, "no tmux server answered") {
			hung++
		}
		for _, bad := range []string{"signal", "killed", "(gone)", "has ended,", "has ended:", "has ended."} {
			if strings.Contains(text, bad) {
				t.Errorf("%v, call %s says %q: %s", r.cmd.Args[1:], r.n, bad, text)
			}
		}
	}
	if hung < 7 {
		t.Errorf("only %d runs met a call that hangs", hung)
	}
	showsImplementer(t, task, sessionRunning)
}

type warnedReply struct {
	Records []recordInfo `json:"records"`
	Warning string       `json:"warning"`
}

// A session that lost its ID and was linked again had two. Only the last one of an open
// link is given back.
func TestSessionThatLostItsIDTwice(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	lose := func() (link, id string) {
		link = must[linkReply](t, "link", "create", "design", "impl").Link.ID
		id = s.instanceOption("impl")
		s.tmux("set-option", "-u", "-t", "=impl:", "@cd_instance")
		return
	}
	first, old := lose()
	second, last := lose()
	text := plain(t, "link", "status")
	if strings.Count(text, "set-option") != 1 || !strings.Contains(text, "@cd_instance "+last) || !strings.Contains(text, "close this link") {
		t.Errorf("got %s", text)
	}
	must[linkReply](t, "link", "close", second)
	s.as("impl", func() { refuse(t, 4, "@cd_instance "+old, "inbox", "wait") })
	must[linkReply](t, "link", "close", first)
	s.as("impl", func() {
		refuse(t, 4, "no open link", "inbox", "wait")
		if got := must[warnedReply](t, "inbox", "list"); got.Warning != "" {
			t.Errorf("got %+v", got)
		}
	})
}

func TestSessionWithoutItsID(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	id := s.instanceOption("impl")
	s.tmux("set-option", "-u", "-t", "=impl:", "@cd_instance")
	help := "tmux set-option -t '" + s.tmux("display-message", "-p", "-t", "=impl:", "#{session_id}") + "' @cd_instance " + id
	s.as("impl", func() {
		refuse(t, 4, help, "task", "wait")
		refuse(t, 4, "the implementer of link "+l.ID, "task", "wait", task)
		refuseText(t, 4, help, "task", "progress", task)
		refuse(t, 4, help, "task", "interrupt", task)
		refuse(t, 4, help, "inbox", "wait")
		if text := plain(t, "inbox", "list"); !strings.Contains(text, help) || strings.Contains(text, "No unread") {
			t.Errorf("got %s", text)
		}
		for _, args := range [][]string{{"whoami"}, {"task", "reviews"}} {
			if got := must[warnedReply](t, args...); !strings.Contains(got.Warning, help) || !strings.Contains(plain(t, args...), help) {
				t.Errorf("%v: got %+v", args, got)
			}
		}
		refuse(t, 5, help, "design", "send", handoff.NewID())
		refuse(t, 4, help, "link", "pause", l.ID)
		if got := must[warnedReply](t, "inbox", "list"); got.Records == nil || len(got.Records) != 0 || !strings.Contains(got.Warning, help) {
			t.Errorf("got %+v", got)
		}
	})
	if text := plain(t, "link", "status"); !strings.Contains(text, "impl (no ID)") || !strings.Contains(text, help) {
		t.Errorf("got %s", text)
	}
	s.tmux("set-option", "-t", "=impl:", "@cd_instance", "0123456789abcdef")
	if text := plain(t, "link", "status"); !strings.Contains(text, "impl (no ID)") || strings.Contains(text, "delivers") {
		t.Errorf("got %s", text)
	}
	s.tmux("set-option", "-t", "=impl:", "@cd_instance", id) // as the text says
	if text := plain(t, "link", "status"); strings.Contains(text, "ID)") {
		t.Errorf("got %s", text)
	}
	s.as("impl", func() { mustSay(t, "a\nb", "task", "progress", task) })
}

// After a restart a link can only be confirmed when both names are there again.
func TestStatusAfterARestart(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	s.tmux("kill-server")
	s.session("other", "claude", repo)
	status := func(want, not string) {
		t.Helper()
		if text := plain(t, "link", "status"); !strings.Contains(text, want) || strings.Contains(text, not) {
			t.Errorf("want %q, not %q: %s", want, not, text)
		}
	}
	status("sessions design and impl have ended: close it and make a new link", "confirms")
	s.session("design", "codex", repo)
	status("session impl has ended: close it and make a new link", "confirms")
	s.session("impl", "claude", repo)
	status("until the user confirms it", "make a new link")
	if got := must[statusReply](t, "link", "status").Links[0]; got.State != handoff.LinkSuspended {
		t.Errorf("got %+v", got)
	}
}

// A refused command asks tmux only once which session it is in.
func TestRefusalLooksUpTheSessionOnce(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(designText)
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "log")
	shadow(t, "tmux", `echo "$*" >>'`+log+`'; exec '`+real+`' "$@"`)
	once := func(exit int, text string, args ...string) {
		t.Helper()
		s.as("impl", func() {
			if err := os.WriteFile(log, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			refuse(t, exit, text, args...)
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(data), "#{pane_id}|#{session_id}"); n != 1 {
				t.Errorf("%v: %d lookups:\n%s", args, n, data)
			}
		})
	}
	once(4, "only its designer", "task", "cancel", task)
	once(5, "", "task", "interrupt", handoff.NewID())
	s.tmux("set-option", "-u", "-t", "=impl:", "@cd_instance")
	once(4, "@cd_instance", "task", "interrupt", task)
	once(5, "@cd_instance", "task", "interrupt", handoff.NewID())
}
