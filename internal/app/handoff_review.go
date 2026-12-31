package app

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/seunggabi/claude-dashboard/internal/ui"
)

const (
	reviewGitLimit = 5 * time.Second
	laterCommits   = 20 // how many are shown
)

// reviewMsg carries the result of a task for the screen.
type reviewMsg struct {
	seq int
	doc ui.Doc
}

// loadReview reads the last result of a task and asks git what was committed since.
// That happens when the view is opened and when the log has something new, not with
// every refresh.
func (m *Model) loadReview(item ui.HandoffItem) tea.Cmd {
	m.reviewSeq++
	m.reviewPrint = item.ReviewPrint()
	seq := m.reviewSeq
	return func() tea.Msg {
		var now *ui.Checkout
		if dir, commit, ok := item.ResultCheckout(); ok {
			ctx, cancel := context.WithTimeout(context.Background(), reviewGitLimit)
			defer cancel()
			now = readCheckout(ctx, dir, commit)
		}
		return reviewMsg{seq, item.ReviewDoc(now)}
	}
}

// showReview shows what loadReview read, if that is still on the screen.
func (m *Model) showReview(msg reviewMsg) {
	if msg.seq == m.reviewSeq && m.view == ViewDoc && m.doc.Doc.Name == ui.ReviewDocName {
		m.doc.SetDoc(msg.doc)
	}
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// readCheckout asks git which commits a checkout has since the given one.
func readCheckout(ctx context.Context, dir, since string) *ui.Checkout {
	out := &ui.Checkout{}
	if since != "" && !commitID.MatchString(since) {
		out.Err = errors.New("the commit of the result cannot be read")
		return out
	}
	top, err := gitQuery(ctx, dir, "rev-parse", "--show-toplevel")
	if err == nil && top != dir {
		err = errors.New("the checkout of the result is gone")
	}
	if err != nil {
		out.Err = err
		return out
	}
	if out.Commit, err = gitQuery(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			out.Err = err
		}
		return out // exit status 1: there is no commit yet
	}
	if out.Commit == since {
		return out
	}
	commits := out.Commit
	if since != "" {
		commits = since + ".." + out.Commit
	}
	log, err := gitQuery(ctx, dir, "log", "--no-show-signature", "--no-mailmap", "--no-color", "--no-decorate", "--format=%h %s",
		"--max-count="+strconv.Itoa(laterCommits+1), "--end-of-options", commits, "--")
	if err != nil {
		out.Err = err
		return out
	}
	if log != "" {
		out.Later = strings.Split(log, "\n")
	}
	if len(out.Later) > laterCommits {
		out.Later, out.More = out.Later[:laterCommits], true
	}
	return out
}

// gitQuery runs a git command that reads no file of the checkout. It starts no hook,
// takes no lock and fetches nothing.
func gitQuery(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "--no-pager",
		"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") { // they may name another repository
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_ALLOW_PROTOCOL=none")
	cmd.WaitDelay = time.Second // a child of git could keep the pipe open
	out, err := cmd.Output()
	if err != nil {
		return "", cmp.Or(ctx.Err(), err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}
