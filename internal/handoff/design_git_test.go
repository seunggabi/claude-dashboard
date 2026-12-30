package handoff

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func headOf(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestGitBase(t *testing.T) {
	base := t.TempDir()
	one, other := repo(t, base, "one"), repo(t, base, "other")
	git(t, other, "commit", "-q", "--allow-empty", "-m", "another")
	git(t, one, "checkout", "-q", "-b", "feat/한글")
	wt := filepath.Join(base, "wt")
	git(t, one, "worktree", "add", "-q", "-b", "side", wt)
	git(t, wt, "commit", "-q", "--allow-empty", "-m", "y")
	loose := filepath.Join(base, "detached")
	git(t, one, "worktree", "add", "-q", "--detach", loose)
	fresh := mkdir(t, base, "fresh")
	git(t, fresh, "init", "-q")
	git(t, fresh, "symbolic-ref", "HEAD", "refs/heads/first")

	// As inside a hook of another repository.
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	check := func(name, dir string, want GitBase) {
		t.Helper()
		top, inGit, err := checkoutTop(dir)
		if err != nil || !inGit {
			t.Fatalf("%s: %v, %v", name, inGit, err)
		}
		if got, err := readGitBase(top); err != nil || *got != want {
			t.Errorf("%s: %+v, %v, want %+v", name, got, err, want)
		}
	}
	os.Unsetenv("GIT_DIR") // for headOf; t.Setenv restores it
	os.Unsetenv("GIT_WORK_TREE")
	first, second := headOf(t, one), headOf(t, wt)
	os.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	os.Setenv("GIT_WORK_TREE", other)
	check("branch", one, GitBase{Commit: first, Branch: "feat/한글"})
	check("subdirectory", mkdir(t, one, "a", "b"), GitBase{Commit: first, Branch: "feat/한글"})
	check("worktree", wt, GitBase{Commit: second, Branch: "side"})
	check("detached", loose, GitBase{Commit: first, Detached: true})
	check("no commit", fresh, GitBase{Branch: "first"})

	if _, inGit, err := checkoutTop(mkdir(t, base, "plain")); inGit || err != nil {
		t.Errorf("outside git: %v, %v", inGit, err)
	}
	write(t, "garbage\n", fresh, ".git", "HEAD")
	if got, err := readGitBase(fresh); err == nil {
		t.Errorf("a broken repository gives %+v", got)
	}
}

func TestGitBaseStartsNoProgramOfTheRepository(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	mark := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(dir, "evil")
	write(t, "#!/bin/sh\ntouch '"+mark+"'\n", script)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, "* filter=evil diff=evil\n", dir, ".gitattributes")
	for _, key := range []string{"core.fsmonitor", "core.pager", "core.sshCommand", "filter.evil.clean", "filter.evil.process", "diff.external", "alias.rev-parse", "alias.symbolic-ref"} {
		git(t, dir, "config", key, script)
	}
	if _, err := readGitBase(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("a program from the repository's configuration ran")
	}
}
