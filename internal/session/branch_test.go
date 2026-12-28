package session

import (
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

func TestGitChanges(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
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
	git("add", "a.txt")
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

	// A filter of the repository's own, also through an included file: refused.
	run := "sh -c 'touch " + marker + "; cat'"
	_ = os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=evil\n"), 0o644)
	included := filepath.Join(t.TempDir(), "inc")
	_ = os.WriteFile(included, []byte("[filter \"evil\"]\n\tclean = "+run+"\n"), 0o644)
	git("config", "include.path", included)
	if _, err := GitChanges(dir); err == nil || !strings.Contains(err.Error(), "filter") {
		t.Errorf("included filter: expected a refusal, got %v", err)
	}
	git("config", "--unset", "include.path")
	git("config", "filter.evil.clean", run)
	if _, err := GitChanges(dir); err == nil || !strings.Contains(err.Error(), "filter") {
		t.Errorf("local filter: expected a refusal, got %v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Error("a program named in the repository's config was run")
	}
	git("config", "--unset", "filter.evil.clean")
	git("config", "lfs.extension.evil.clean", run)
	if _, err := GitChanges(dir); err == nil {
		t.Error("local lfs extension: expected a refusal")
	}
	git("config", "--unset", "lfs.extension.evil.clean")
	out, _ = GitChanges(dir)
	for _, want := range []string{" M a.txt", "-one", "+two"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}
