package app

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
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
	// notify-send replaces escapes in the text, and the desktop reads it as markup.
	if got := NotifyCommand("linux", `<b>a</b> & c\nd`); got[3] != `&lt;b&gt;a&lt;/b&gt; &amp; c\\nd` {
		t.Errorf("linux: got %q", got[3])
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

// Several processes look at the same log, each at another time. Each question is
// told once, also when an older look comes last.
func TestAnnounceBetweenProcesses(t *testing.T) {
	const last = 60
	cfg := &config.Config{Notify: true, NotifyQuestions: true}
	look := func(dir string, seq int, send func(string)) {
		news := ui.HandoffNews{Project: "p", Last: uint64(seq), Print: fmt.Sprint("print", seq)}
		for n := 1; n <= seq; n++ {
			news.Events = append(news.Events, ui.HandoffEvent{Seq: uint64(n), From: fmt.Sprint("s", n), To: "d"})
		}
		announce(ui.Handoff{News: []ui.HandoffNews{news}}, cfg, dir, send)
	}
	if dir := os.Getenv("CD_ANNOUNCE"); dir != "" {
		order := rand.Perm(last)
		for _, n := range order {
			look(dir, n+1, func(text string) { fmt.Println("SENT", text) })
		}
		return
	}

	dir := t.TempDir()
	look(dir, 0, func(string) {})
	var children []*exec.Cmd
	var outs []*strings.Builder
	for range 6 {
		cmd, out := exec.Command(os.Args[0], "-test.run=^TestAnnounceBetweenProcesses$"), &strings.Builder{}
		cmd.Env, cmd.Stdout, cmd.Stderr = append(os.Environ(), "CD_ANNOUNCE="+dir), out, out
		check(t, cmd.Start())
		children, outs = append(children, cmd), append(outs, out)
	}
	sent := map[string]int{}
	for n, cmd := range children {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("%v: %s", err, outs[n])
		}
		for _, line := range strings.Split(outs[n].String(), "\n") {
			if text, ok := strings.CutPrefix(line, "SENT "); ok {
				sent[text]++
			}
		}
	}
	for text, n := range sent {
		if n != 1 {
			t.Errorf("%q was sent %d times", text, n)
		}
	}
	if seen, _, err := announced(filepath.Join(dir, "handoff-p")); len(sent) != last || seen != last || err != nil {
		t.Errorf("%d sent, noted %d, %v; want %d", len(sent), seen, err, last)
	}
}
