package handoff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// GitBase is where a checkout stood when a design was written.
type GitBase struct {
	Commit   string `json:"commit,omitempty"` // empty before the first commit
	Branch   string `json:"branch,omitempty"` // empty when HEAD is detached
	Detached bool   `json:"detached,omitempty"`
}

// checkoutTop returns the resolved top directory of the checkout that contains
// dir, or dir itself and false outside git. It is not the project path, which
// all worktrees share.
func checkoutTop(dir string) (string, bool, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", false, err
	}
	if dir, err = realPath(dir); err != nil {
		return "", false, err
	}
	for at := dir; ; at = filepath.Dir(at) {
		dotGit := filepath.Join(at, ".git")
		if info, err := os.Lstat(dotGit); err == nil && (!info.IsDir() || isGitDir(dotGit)) {
			return at, true, nil
		}
		if at == filepath.Dir(at) {
			return dir, false, nil
		}
	}
}

// readGitBase reads the commit and branch of the checkout at top.
func readGitBase(top string) (*GitBase, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ref, onBranch, err := gitQuery(ctx, top, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return nil, err
	}
	commit, hasCommit, err := gitQuery(ctx, top, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return nil, err
	}
	if !onBranch && !hasCommit {
		return nil, errors.New("git: HEAD names neither a branch nor a commit")
	}
	return &GitBase{Commit: commit, Branch: strings.TrimPrefix(ref, "refs/heads/"), Detached: !onBranch}, nil
}

// gitQuery runs a git command that reads neither the index nor a file of the
// checkout, and so starts no filter.
func gitQuery(ctx context.Context, top string, args ...string) (string, bool, error) {
	return gitRun(ctx, top, nil, args...)
}

// gitRun runs a git command with env added to its environment and returns its
// output without the last line end, or false for exit status 1, which means "no".
// It starts no hook and no monitor, takes no lock that it can do without and so
// never refreshes the index. A command that reads files of the checkout needs the
// env of gitfilter.Off. GIT_* variables are dropped: inside a git hook they name
// another repository.
func gitRun(ctx context.Context, top string, env []string, args ...string) (string, bool, error) {
	return gitRunInput(ctx, top, env, "", args...)
}

// gitRunInput is gitRun with input for the command.
func gitRunInput(ctx context.Context, top string, env []string, input string, args ...string) (string, bool, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", top, "--no-pager",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_ALLOW_PROTOCOL=none")
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		return "", false, fmt.Errorf("git did not answer in time: %w", ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if exit.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", false, fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSuffix(string(out), "\n"), true, nil
}
