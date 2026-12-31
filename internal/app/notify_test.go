package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/ui"
)

func TestNotifyCommand(t *testing.T) {
	got := NotifyCommand("darwin", `a"b\c is waiting for you`)
	want := `display notification "a\"b\\c is waiting for you" with title "claude-dashboard"`
	if len(got) != 3 || got[0] != "osascript" || got[2] != want {
		t.Errorf("darwin: got %q, want script %q", got, want)
	}
	if got := NotifyCommand("linux", "s is waiting for you"); len(got) != 4 || got[1] != "--" || got[3] != "s is waiting for you" {
		t.Errorf("linux: got %q", got)
	}
	if got := NotifyCommand("windows", "s"); got != nil {
		t.Errorf("windows: got %q, want nil", got)
	}
}

func TestAnnounceQuestionsAndReviews(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	l := o.link(d, i)
	task, other := o.task(l, designText), o.task(l, strings.Replace(designText, "결제", "다른", 1))
	o.ask(task, "an old question")

	dir := t.TempDir()
	var got []string
	step := func(questions, reviews bool, want ...string) {
		t.Helper()
		got = nil
		cfg := &config.Config{Notify: true, NotifyQuestions: questions, NotifyReviews: reviews}
		o.loader.tell = func(h ui.Handoff) { announce(h, cfg, dir, func(s string) { got = append(got, s) }) }
		o.look(Model{sessions: o.sessions})
		if !slices.Equal(got, want) {
			t.Errorf("sent %q, want %q", got, want)
		}
	}
	const question, review = "cd-i has a question for cd-d", "cd-i asks cd-d for a review"

	step(true, true) // what was there before is not new
	o.ask(task, "secret text")
	o.ask(task, "one more")
	step(true, true, question)
	step(true, true) // once only
	o.submit(other)
	o.ask(task, "third")
	step(false, true, review)
	step(true, true) // turning it on again does not bring back old ones
	o.ask(task, "fourth")
	o.message(l, i, d, "not a question")
	step(true, false, question)

	// Two that look at the same time send one.
	third := o.task(l, strings.Replace(designText, "결제", "셋째", 1))
	o.submit(third)
	step(true, false)
	step(true, true)

	// A question that was answered before anyone looked needs nobody.
	o.answer(task, o.ask(task, "fifth"), "answer")
	step(true, true)

	// A session that has ended is not called by the name in a record.
	delete(o.live.Sessions, i.ID)
	o.ask(task, "sixth")
	step(true, true, "a session that has ended has a question for cd-d")
	if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(files) != 2 {
		t.Errorf("files: %v", files)
	}
}

func TestAnnouncerIsOffUnlessAskedFor(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", filepath.Join(os.Getenv("HOME"), "cache"))
	for _, tt := range []struct{ notify, questions, reviews, want bool }{
		{false, true, true, false}, {true, false, false, false}, {true, true, false, true}, {true, false, true, true},
	} {
		if got := announcer(&config.Config{Notify: tt.notify, NotifyQuestions: tt.questions, NotifyReviews: tt.reviews}) != nil; got != tt.want {
			t.Errorf("%+v: got %v", tt, got)
		}
	}
}
