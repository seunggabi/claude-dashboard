package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
)

// gitBranch returns the branch checked out in the repository that contains
// dir, a short commit hash when HEAD is detached, or "" outside a repository.
// It reads .git/HEAD directly so a refresh does not start a git process per
// session.
func gitBranch(dir string) string {
	if dir == "" {
		return ""
	}
	for {
		gitPath := filepath.Join(dir, ".git")
		if info, err := os.Stat(gitPath); err == nil {
			gitDir := gitPath
			if !info.IsDir() {
				// Worktrees and submodules: .git is a file "gitdir: <path>".
				data, err := os.ReadFile(gitPath)
				if err != nil {
					return ""
				}
				gitDir = strings.TrimSpace(strings.TrimPrefix(string(data), "gitdir:"))
				if !filepath.IsAbs(gitDir) {
					gitDir = filepath.Join(dir, gitDir)
				}
			}
			head, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
			if err != nil {
				return ""
			}
			ref := strings.TrimSpace(string(head))
			if branch, ok := strings.CutPrefix(ref, "ref: refs/heads/"); ok {
				return branch
			}
			if other, ok := strings.CutPrefix(ref, "ref: "); ok {
				return other
			}
			if len(ref) > 7 {
				return ref[:7]
			}
			return ref
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// GitChanges returns the uncommitted changes in the repository that contains
// dir: the short status, then the diff against HEAD.
//
// The repository is not trusted to choose programs: its fsmonitor, external
// diff, textconv and filter commands are all turned off for these calls.
func GitChanges(dir string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("no working directory for session")
	}
	base := []string{"-C", dir, "--no-pager", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}
	// A filter named in the repository's own config would run on status and
	// diff; an empty command turns it off. Filters from the user's global
	// config (git-lfs) are theirs and stay.
	names, _ := gitCommand(append(base, "config", "--local", "--name-only", "--get-regexp", `^filter\.`)...).Output()
	for _, name := range strings.Fields(string(names)) {
		base = append(base, "-c", name+"=")
	}

	var b strings.Builder
	for _, args := range [][]string{
		{"status", "--short", "--branch", "--ignore-submodules=all"},
		{"diff", "HEAD", "--stat", "--patch", "--no-color", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"},
	} {
		out, err := gitCommand(append(base, args...)...).CombinedOutput()
		text := printable(string(out))
		// Only status decides: diff HEAD also fails in a repository with no commit.
		if err != nil && args[0] == "status" {
			return "", fmt.Errorf("git status: %s", strings.TrimSpace(text))
		}
		fmt.Fprintf(&b, "$ git %s\n%s\n", strings.Join(args[:2], " "), text)
	}
	return b.String(), nil
}

func gitCommand(args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	return cmd
}

// printable replaces control characters, which a terminal would act on, in
// text that comes from files the agent wrote.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return '\uFFFD'
		}
		return r
	}, s)
}
