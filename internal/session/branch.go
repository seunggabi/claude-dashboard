package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/seunggabi/claude-dashboard/internal/gitfilter"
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
// The repository is not trusted to choose programs: fsmonitor, external diff,
// textconv and every filter driver are turned off for these calls.
func GitChanges(dir string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("no working directory for session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	base := []string{"-C", dir, "--no-pager", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "color.ui=false"}

	// status and diff run the filter drivers git config names (git-lfs is one).
	off, drivers, err := gitfilter.Off(func(args ...string) (string, bool, error) {
		out, truncated, err := gitOutput(ctx, nil, append(base, args...)...)
		if exit, ok := err.(*exec.ExitError); ok && !truncated && exit.ExitCode() == 1 {
			return "", false, nil
		}
		if truncated {
			err = errors.New("the list is too long")
		}
		return out, true, err
	})
	if errors.Is(err, gitfilter.ErrVersion) {
		err = fmt.Errorf("not shown: %w", err)
	}
	if err != nil {
		return "", err
	}

	var b strings.Builder
	for _, args := range [][]string{
		{"status", "--short", "--branch", "--ignore-submodules=all"},
		{"diff", "HEAD", "--stat", "--patch", "--no-color", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"},
	} {
		out, truncated, err := gitOutput(ctx, off, append(base, args...)...)
		if truncated {
			out, err = out+"\n... truncated: the output is larger than 2 MB\n", nil
		}
		text := printable(out)
		// Only status decides: diff HEAD also fails in a repository with no commit.
		if err != nil && args[0] == "status" {
			return "", fmt.Errorf("git status: %s", strings.TrimSpace(text))
		}
		fmt.Fprintf(&b, "$ git %s\n%s\n", strings.Join(args[:2], " "), text)
	}
	if drivers = usedFilters(ctx, base, off, drivers); len(drivers) > 0 {
		fmt.Fprintf(&b, "note: git filters are not run here (%s); files they convert can show as changed.\n", printable(strings.Join(drivers, ", ")))
	}
	return b.String(), nil
}

// usedFilters returns those of the filter drivers that the attributes of a changed
// file name. The drivers alone say little: git-lfs sets one for all repositories of
// a user. When git cannot tell, it returns all of them.
func usedFilters(ctx context.Context, base, env, drivers []string) []string {
	if len(drivers) == 0 {
		return nil
	}
	// A filter only matters where the file differs from the index.
	names, truncated, err := gitOutput(ctx, env, append(base, "ls-files", "--modified", "-z", ":/")...)
	if err == nil && !truncated && names == "" {
		return nil
	}
	var out string
	if err == nil && !truncated {
		out, truncated, err = gitInput(ctx, names, env, append(base, "check-attr", "-z", "--stdin", "filter")...)
	}
	if err != nil || truncated {
		return drivers
	}
	// Each file has three fields: its name, "filter" and the value.
	fields := strings.Split(out, "\x00")
	used := map[string]bool{}
	for i := 2; i < len(fields); i += 3 {
		used[fields[i]] = true
	}
	return slices.DeleteFunc(drivers, func(d string) bool { return !used[d] })
}

// maxGitOutput caps what one git call may put in the viewer.
const maxGitOutput = 2 << 20

// gitOutput runs git and returns its output, stdout and stderr together. Past
// maxGitOutput the output is cut, git is stopped and truncated is true.
func gitOutput(ctx context.Context, env []string, args ...string) (out string, truncated bool, err error) {
	return gitInput(ctx, "", env, args...)
}

// gitInput is gitOutput with input for the command.
func gitInput(ctx context.Context, input string, env []string, args ...string) (out string, truncated bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	// No lock files, and no fetch of missing objects from a remote the repository names.
	cmd.Env = append(append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none"), env...)
	cmd.Stdin = strings.NewReader(input)
	// A child of git that outlives it would keep the pipe open.
	cmd.WaitDelay = time.Second
	w := &capWriter{stop: cancel}
	cmd.Stdout, cmd.Stderr = w, w
	err = cmd.Run()
	return string(w.buf), w.full, err
}

// capWriter keeps the first maxGitOutput bytes and then calls stop.
type capWriter struct {
	buf  []byte
	full bool
	stop func()
}

func (w *capWriter) Write(p []byte) (int, error) {
	if room := maxGitOutput - len(w.buf); len(p) > room {
		w.buf = append(w.buf, p[:room]...)
		w.full = true
		w.stop()
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	return len(p), nil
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
