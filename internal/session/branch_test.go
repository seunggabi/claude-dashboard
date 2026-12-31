package session

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitBranch(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	repo := filepath.Join(root, "repo")
	write(filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/feat/x\n")
	sub := filepath.Join(repo, "src", "pkg")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}

	detached := filepath.Join(root, "detached")
	write(filepath.Join(detached, ".git", "HEAD"), "0123456789abcdef0123456789abcdef01234567\n")

	worktree := filepath.Join(root, "wt")
	write(filepath.Join(worktree, ".git"), "gitdir: ../repo/.git/worktrees/wt\n")
	write(filepath.Join(repo, ".git", "worktrees", "wt", "HEAD"), "ref: refs/heads/wt-branch\n")

	cases := map[string]string{
		repo:                         "feat/x",
		sub:                          "feat/x",
		detached:                     "0123456",
		worktree:                     "wt-branch",
		filepath.Join(root, "plain"): "",
		"":                           "",
	}
	for dir, want := range cases {
		if got := gitBranch(dir); got != want {
			t.Errorf("gitBranch(%q) = %q, want %q", dir, got, want)
		}
	}
}

// ownGitConfig keeps the git configuration of whoever runs the tests away.
func ownGitConfig(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
}

func TestGitChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ownGitConfig(t)
	dir := t.TempDir()
	if _, err := GitChanges(dir); err == nil {
		t.Error("expected an error outside a repository")
	}

	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	if out, err := GitChanges(dir); err != nil || !strings.Contains(out, "$ git status") {
		t.Errorf("repository with no commit: out=%q err=%v", out, err)
	}

	file := filepath.Join(dir, "a.txt")
	_ = os.WriteFile(file, []byte("one\n"), 0o644)
	other := filepath.Join(dir, "b.md")
	_ = os.WriteFile(other, []byte("x\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "c.bin"), []byte("x\n"), 0o644)
	git("add", "a.txt", "b.md", "c.bin")
	git("commit", "-q", "-m", "init")
	_ = os.WriteFile(file, []byte("two\n"), 0o644)

	out, err := GitChanges(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The repository names programs to run; none of them may start.
	marker := filepath.Join(t.TempDir(), "ran")
	git("config", "core.fsmonitor", "touch "+marker)
	git("config", "diff.external", "touch "+marker)
	git("config", "color.ui", "always")
	_ = os.WriteFile(file, []byte("two\x1b[31m\r\n"), 0o644)

	out, err = GitChanges(dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out, "\x1b\r\uFFFD") && !strings.Contains(out, "+two\uFFFD[31m\n") {
		t.Errorf("escape or carriage return reached the output: %q", out)
	}
	if !strings.Contains(out, "## ") || strings.Count(out, "\uFFFD") != 1 {
		t.Errorf("git's own colours should be off, leaving only the file's escape marked: %q", out)
	}

	// Filters, the repository's own or through an included file, and with a
	// name made to break a key=value argument: none may start.
	run := "sh -c 'touch " + marker + "; cat'"
	_ = os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("a.txt filter=evil\n*.md filter=a=b\nc.bin filter=\n"), 0o644)
	_ = os.WriteFile(other, []byte("y\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "c.bin"), []byte("y\n"), 0o644)
	included := filepath.Join(t.TempDir(), "inc")
	_ = os.WriteFile(included, []byte("[filter \"evil\"]\n\tclean = "+run+"\n\trequired = true\n[filter \"\"]\n\tclean = "+run+"\n"), 0o644)
	git("config", "include.path", included)
	git("config", "filter.a=b.clean", run)
	git("config", "filter.a=b.process", run)

	out, err = GitChanges(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Error("a program named in the repository's config was run")
	}
	if !strings.Contains(out, "note: git filters are not run here") || !strings.Contains(out, "evil") {
		t.Errorf("output should say which filters were skipped:\n%s", out)
	}
	for _, want := range []string{" M a.txt", "-one", "+two"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// git-lfs sets its driver for every repository of a user. Only a changed file
	// that uses a driver is worth a note, also one outside the directory.
	git("config", "filter.lfs.clean", run)
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err = GitChanges(sub); err != nil || !strings.Contains(out, "evil") || strings.Contains(out, "lfs") {
		t.Errorf("want a note about evil and not lfs, got %v\n%s", err, out)
	}
	git("checkout", "-q", "--", "b.md", "c.bin")
	_ = os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("*.zip filter=lfs\n"), 0o644)
	if out, err = GitChanges(dir); err != nil || !strings.Contains(out, " M a.txt") || strings.Contains(out, "note:") {
		t.Errorf("want no note, got %v\n%s", err, out)
	}
}

func TestGitOutput_stopsAtTheCap(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ownGitConfig(t)
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "alias.flood", "!yes"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// "yes" never ends: only the cap can return here.
	out, truncated, _ := gitOutput(context.Background(), nil, "-C", dir, "flood")
	if !truncated || len(out) != maxGitOutput {
		t.Errorf("len=%d truncated=%v", len(out), truncated)
	}
}
