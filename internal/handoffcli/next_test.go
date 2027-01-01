package handoffcli

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/handoff"
)

func TestDesignWait(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	v := mustSave(t, designText)
	s.as("design", func() { refuse(t, 4, "not the designer of an open link", "design", "wait", v.ID) })
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	refuse(t, 4, "only a designer session", "design", "wait", v.ID)
	s.as("impl", func() { refuse(t, 4, "not the designer", "design", "wait", v.ID) })
	s.as("design", func() {
		refuse(t, 3, v.ID+" is not approved yet", "design", "wait", v.ID, "--timeout", "0s")
		refuse(t, 5, "", "design", "wait", handoff.NewID())
		for _, args := range [][]string{{}, {""}, {v.ID, "x"}, {v.ID, "--timeout", "soon"}} {
			refuse(t, 2, "", append([]string{"design", "wait"}, args...)...)
		}
	})
	waits := func(id string) *background {
		t.Helper()
		b := s.start("design", "design", "wait", id, "--timeout", "60s", "--json")
		time.Sleep(time.Second)
		b.running()
		return b
	}

	size := logSize(t)
	wait := waits(v.ID)
	if logSize(t) != size {
		t.Error("waiting wrote a record")
	}
	v2 := mustSave(t, other("next"), v.ID)
	if code, r := wait.end(); code != 6 || !strings.Contains(r.Error.Message, "design wait "+v2.ID) {
		t.Errorf("a newer version: exit %d, %+v", code, r.Error)
	}
	wait = waits(v2.ID)
	must[versionReply](t, "design", "approve", v2.ID)
	if code, r := wait.end(); code != 0 || !strings.Contains(string(r.Data), v2.ID) {
		t.Errorf("approved: exit %d, %s, %+v", code, r.Data, r.Error)
	}
	// An approval holds when there is a newer draft.
	v3 := mustSave(t, other("third"), v2.ID)
	s.as("design", func() { must[versionReply](t, "design", "wait", v2.ID) })

	wait = waits(v3.ID)
	must[linkReply](t, "link", "close", l.ID)
	if code, r := wait.end(); code != 4 || !strings.Contains(r.Error.Message, "open link") {
		t.Errorf("closed: exit %d, %+v", code, r.Error)
	}
}

var nextCommand = regexp.MustCompile(`(?m)^(?:  |.*: )agent9s handoff (.*)$`)

// Each reader gets a next step that works as it is printed, and only its own.
func TestNextSteps(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	// next runs a command and the one that it names last, which has to be want.
	next := func(session, want string, args ...string) {
		t.Helper()
		s.as(session, func() {
			t.Helper()
			text := plain(t, args...)
			all := nextCommand.FindAllStringSubmatch(text, -1)
			if len(all) == 0 || all[len(all)-1][1] != want {
				t.Fatalf("%q %v: want the next step %q:\n%s", session, args, want, text)
			}
			if session == "" && (strings.Contains(text, "design send") || strings.Contains(text, "design wait") || strings.Contains(text, "design preview")) {
				t.Errorf("%v: the user cannot run this:\n%s", args, text)
			}
			if !strings.HasPrefix(want, "design approve") && !strings.HasPrefix(want, "design wait") && want != "design review" {
				plain(t, strings.Fields(want)...)
			}
		})
	}
	old := mustSave(t, designText)
	v := mustSave(t, other("new"), old.ID).ID
	next("", "design review", "design", "show")
	next("design", "design show "+v, "design", "show")
	next("", "design show "+v, "design", "show", old.ID)
	next("", "design approve "+v, "design", "show", v)
	next("design", "design wait "+v, "design", "show", v)
	s.as("impl", func() {
		if text := plain(t, "design", "show", v); strings.Contains(text, "agent9s handoff") {
			t.Errorf("the implementer has no next step here:\n%s", text)
		}
	})
	next("", "next", "design", "approve", v)
	next("design", "design preview "+v, "design", "show", v)
	next("design", "design preview "+v, "design", "wait", v)

	// A session with the ID of another one is refused everywhere, so it gets no step.
	s.session("fake", "codex", repo)
	s.tmux("set-option", "-t", "=fake:", "@cd_instance", l.Designer.Instance)
	s.as("fake", func() {
		refuse(t, 4, "instance ID of another session", "design", "wait", v)
		if text := plain(t, "design", "show", v); strings.Contains(text, "agent9s handoff") {
			t.Errorf("a session that cannot act got a next step:\n%s", text)
		}
	})
	s.tmux("kill-session", "-t", "=fake")

	// Only what the links allow is named.
	must[linkReply](t, "link", "pause", l.ID)
	s.as("design", func() {
		if text := plain(t, "design", "show", v); strings.Contains(text, "agent9s handoff") || !strings.Contains(text, "paused by the user") {
			t.Errorf("over a paused link:\n%s", text)
		}
	})
	s.session("two", "claude", repo)
	l2 := must[linkReply](t, "link", "create", "design", "two").Link
	next("design", "design preview "+v+" "+l2.ID, "design", "show", v) // the other link is paused
	must[linkReply](t, "link", "resume", l.ID)
	s.as("design", func() {
		text := plain(t, "design", "show", v)
		for _, link := range []string{l.ID, l2.ID} {
			if command := "design preview " + v + " " + link; !strings.Contains(text, command) {
				t.Errorf("lacks %q:\n%s", command, text)
			} else {
				plain(t, strings.Fields(command)...)
			}
		}
	})
	must[linkReply](t, "link", "close", l2.ID)
	next("design", "design preview "+v, "design", "show", v)

	var first string
	s.as("design", func() { first = must[taskReply](t, "design", "send", v).Task.ID })
	next("", "task show "+first, "design", "show", v)
	next("", "task show "+first, "task", "list")
	second := s.started(other("blocked"))
	s.as("impl", func() { mustSay(t, "step\nneeded", "task", "block", second) })
	next("", "task show "+second, "task", "list") // it may need the user, the other one not
	if text := plain(t, "task", "list"); !strings.Contains(text, "Claude accepts it") || !strings.Contains(text, "look at what Claude needs") {
		t.Errorf("got %s", text)
	}
	damage(t, first)
	next("", "task history "+first, "task", "list")
}
