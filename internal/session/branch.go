package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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
// diff and textconv are turned off, and nothing is run when it defines a
// filter of its own.
func GitChanges(dir string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("no working directory for session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	base := []string{"-C", dir, "--no-pager", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "color.ui=false"}
	// status and diff run the filters git config names. The user's own
	// (global, system) are theirs; one the repository defines is not shown.
	// git-lfs, a filter users have globally, takes more programs from lfs.* keys.
	scopes, err := gitCommand(ctx, append(base, "config", "--includes", "--show-scope", "--name-only", "-z", "--get-regexp", `^(filter|lfs\.extension|lfs\.customtransfer)\.`)...).Output()
	// Exit status 1 means no filter at all. Any other failure (an older git
	// without --show-scope) leaves the question open, so nothing is run.
	if exit, ok := err.(*exec.ExitError); err != nil && (!ok || exit.ExitCode() != 1) {
		return "", fmt.Errorf("git config: %v", err)
	}
	// Output is SCOPE NUL NAME NUL ...
	fields := strings.Split(string(scopes), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i] != "global" && fields[i] != "system" {
			return "", fmt.Errorf("not shown: this repository's git config defines its own filter (%s)", printable(fields[i+1]))
		}
	}

	var b strings.Builder
	for _, args := range [][]string{
		{"status", "--short", "--branch", "--ignore-submodules=all"},
		{"diff", "HEAD", "--stat", "--patch", "--no-color", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"},
	} {
		out, err := gitCommand(ctx, append(base, args...)...).CombinedOutput()
		if len(out) > maxGitOutput {
			out = append(out[:maxGitOutput], "\n... truncated: the output is larger than 2 MB\n"...)
		}
		text := printable(string(out))
		// Only status decides: diff HEAD also fails in a repository with no commit.
		if err != nil && args[0] == "status" {
			return "", fmt.Errorf("git status: %s", strings.TrimSpace(text))
		}
		fmt.Fprintf(&b, "$ git %s\n%s\n", strings.Join(args[:2], " "), text)
	}
	return b.String(), nil
}

// maxGitOutput caps what one git call may put in the viewer.
const maxGitOutput = 2 << 20

func gitCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	// No lock files, and no fetch of missing objects from a remote the repository names.
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none")
	return cmd
}

// printable replaces control characters, which a terminal would act on, in
// text that comes from files the agent wrote.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' {
			return -1 // CRLF files: drop, do not mark every line
		}
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return '\uFFFD'
		}
		return r
	}, s)
}
