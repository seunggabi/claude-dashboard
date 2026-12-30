package handoff

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartOnTheCommitOfTheDesign(t *testing.T) {
	s, l, in, task := sentDesign(t) // the design may change "a"
	base := headOf(t, in.Dir)
	start := func(dir, head string) (Task, error) {
		return s.AcceptTask(context.Background(), AcceptInput{Task: task.ID, Server: l.Server, By: l.Implementer, Dir: dir, Head: head})
	}
	refused := func(name, dir, head string, want error, texts ...string) {
		t.Helper()
		_, err := start(dir, head)
		if !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
			return
		}
		for _, text := range texts {
			if !strings.Contains(err.Error(), text) {
				t.Errorf("%s: %q is missing in %q", name, text, err)
			}
		}
	}

	write(t, "x", in.Dir, "a", "한글\n.go")
	write(t, "x", in.Dir, "b.go")
	git(t, in.Dir, "add", ".")
	git(t, in.Dir, "commit", "-q", "-m", "one")
	git(t, in.Dir, "commit", "-q", "--allow-empty", "-m", "two")
	head := headOf(t, in.Dir)
	refused("two commits later", in.Dir, "", ErrRefused, base, head, "2 commits more and lacks 0", "2 files differ, 1 of them files of the design", `"a/한글\n.go"`)
	refused("the wrong commit confirmed", in.Dir, base, ErrConflict, head)
	refused("a short commit confirmed", in.Dir, head[:7], ErrConflict, head)

	orphan := filepath.Join(t.TempDir(), "orphan")
	git(t, in.Dir, "worktree", "add", "-q", "--detach", orphan)
	git(t, orphan, "checkout", "-q", "--orphan", "empty")
	refused("no commit", orphan, "", ErrRefused, "no commit yet", "check out a commit first")
	refused("another project", repo(t, t.TempDir(), "other"), "", ErrInvalid)

	git(t, in.Dir, "checkout", "-q", "-b", "side", base)
	write(t, "x", in.Dir, "c.go")
	git(t, in.Dir, "add", ".")
	git(t, in.Dir, "commit", "-q", "-m", "side")
	refused("a side branch", in.Dir, "", ErrRefused, "1 commits more and lacks 0", "none of them a file of the design")
	if got, _ := mustState(t, s).Task(task.ID); got.State != StateSent || len(got.Events) != 1 {
		t.Fatalf("a refused start changed the task: %+v", got)
	}

	// Another worktree and a detached HEAD on the same commit are fine.
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, in.Dir, "worktree", "add", "-q", "--detach", wt, base)
	if _, err := start(mkdir(t, wt, "sub"), ""); err != nil {
		t.Fatal(err)
	}
	top, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := mustState(t, s).TaskStart(task.ID); !ok || got.Checkout != top || got.OtherBase || *got.Git != (GitBase{Commit: base, Detached: true}) {
		t.Errorf("got %+v", got)
	}

	// Started again on another commit, which has to be confirmed.
	mustAppend(t, s, Draft{Kind: "status", Link: l.ID, Task: task.ID, State: StateInterrupted, From: l.Implementer, To: l.Designer})
	side := headOf(t, in.Dir)
	refused("after an interruption", in.Dir, "", ErrRefused, side)
	if _, err := start(in.Dir, side); err != nil {
		t.Fatal(err)
	}
	if got, ok := mustState(t, s).TaskStart(task.ID); !ok || !got.OtherBase || got.Git.Commit != side || got.Git.Branch != "side" {
		t.Errorf("got %+v", got)
	}
}

func TestBaseThatIsNotThere(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	head := headOf(t, dir)
	for _, base := range []string{strings.Repeat("a", 40), "--output=x", "HEAD"} {
		if got, err := baseDiff(context.Background(), dir, base, head, nil); err != nil || !strings.Contains(got, "does not have the commit") {
			t.Errorf("%s: %q, %v", base, got, err)
		}
	}
	for name, tc := range map[string]struct {
		base *GitBase
		want error
	}{
		"no git then":     {nil, nil},
		"no commit then":  {&GitBase{Branch: "main"}, ErrRefused},
		"the same commit": {&GitBase{Commit: head, Branch: "other"}, nil},
	} {
		if _, err := readStart(context.Background(), "x", dir, true, DesignVersion{Git: tc.base}, ""); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := readStart(context.Background(), "x", dir, false, DesignVersion{}, ""); err != nil || got.Git != nil {
		t.Errorf("outside git: %+v, %v", got, err)
	}
}
