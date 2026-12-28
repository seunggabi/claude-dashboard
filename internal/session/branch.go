package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
// The repository is not trusted to choose programs: fsmonitor, external diff,
// textconv and every filter driver are turned off for these calls.
func GitChanges(dir string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("no working directory for session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	base := []string{"-C", dir, "--no-pager", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "color.ui=false"}

	// status and diff run the filter drivers git config names (git-lfs is
	// one). Each is given empty commands here, so none starts.
	keys, truncated, err := gitOutput(ctx, nil, append(base, "config", "--includes", "--name-only", "-z", "--get-regexp", `^filter\.`)...)
	// Exit status 1 means no filter at all. After any other failure, or with
	// a list that is not complete, nothing is run.
	if exit, ok := err.(*exec.ExitError); truncated || (err != nil && (!ok || exit.ExitCode() != 1)) {
		return "", fmt.Errorf("git config: could not list the filter drivers (%v)", err)
	}
	drivers := filterDrivers(keys)
	if len(drivers) > 0 {
		// GIT_CONFIG_COUNT below is ignored by git before 2.31.
		version, _, _ := gitOutput(ctx, nil, "version")
		if !gitAtLeast(version, 2, 31) {
			return "", fmt.Errorf("not shown: this needs git 2.31 or newer to keep git filters from running (found %q)", strings.TrimSpace(version))
		}
	}
	// Passed in the environment, which keeps a key apart from its value
	// whatever characters the repository put in the driver's name.
	var off []string
	for _, d := range drivers {
		for _, kv := range [][2]string{{"clean", ""}, {"smudge", ""}, {"process", ""}, {"required", "false"}} {
			n := len(off) / 2
			off = append(off,
				fmt.Sprintf("GIT_CONFIG_KEY_%d=filter.%s.%s", n, d, kv[0]),
				fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, kv[1]))
		}
	}
	off = append(off, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(off)/2))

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
	if len(drivers) > 0 {
		fmt.Fprintf(&b, "note: git filters are not run here (%s); files they convert can show as changed.\n", printable(strings.Join(drivers, ", ")))
	}
	return b.String(), nil
}

// filterDrivers returns the driver names in NUL-separated filter.NAME.VAR keys.
func filterDrivers(keys string) []string {
	var names []string
	for _, key := range strings.Split(keys, "\x00") {
		name, ok := strings.CutPrefix(key, "filter.")
		// i == 0 is the driver with an empty name, [filter ""].
		if i := strings.LastIndex(name, "."); ok && i >= 0 && !slices.Contains(names, name[:i]) {
			names = append(names, name[:i])
		}
	}
	return names
}

// maxGitOutput caps what one git call may put in the viewer.
const maxGitOutput = 2 << 20

// gitAtLeast reports whether "git version X.Y..." is at least major.minor.
func gitAtLeast(version string, major, minor int) bool {
	var x, y int
	if _, err := fmt.Sscanf(version, "git version %d.%d", &x, &y); err != nil {
		return false
	}
	return x > major || (x == major && y >= minor)
}

// gitOutput runs git and returns its output, stdout and stderr together. Past
// maxGitOutput the output is cut, git is stopped and truncated is true.
func gitOutput(ctx context.Context, env []string, args ...string) (out string, truncated bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	// No lock files, and no fetch of missing objects from a remote the repository names.
	cmd.Env = append(append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none"), env...)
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
