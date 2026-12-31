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

// reviewLimit is how long a look at the checkout may take.
const reviewLimit = 30 * time.Second

const laterCommits = 20 // how many are shown

// reviewMsg carries the result of a task for the screen.
type reviewMsg struct {
	seq int
	doc ui.Doc
}

// loadReview reads the last result of a task and compares its checkout with it. That
// happens when the view is opened, on a key, and when the log has something new for
// the task, not with every refresh. It ends the one before.
func (m *Model) loadReview(item ui.HandoffItem) tea.Cmd {
	if m.stopReview != nil {
		m.stopReview()
	}
	ctx, cancel := context.WithTimeout(context.Background(), reviewLimit)
	m.stopReview = cancel
	m.reviewSeq++
	m.reviewPrint = item.ReviewPrint()
	seq := m.reviewSeq
	return func() tea.Msg {
		defer cancel()
		now, checkout := item.Compare(ctx)
		if now != nil && now.Err == nil && checkout != "" && now.Commit != now.Submitted {
			now.Later, now.More, now.LaterErr = commitsSince(ctx, checkout, now.Submitted, now.Commit)
		}
		return reviewMsg{seq, item.ReviewDoc(now)}
	}
}

// endReview keeps the result on the screen without the commands when its task is no
// longer listed. No other task may take its place. If it comes back it is read again.
func (m *Model) endReview() {
	if m.doc.Doc.Name != ui.ReviewDocName || m.reviewPrint == "" {
		return
	}
	if m.stopReview != nil {
		m.stopReview()
		m.stopReview = nil
	}
	m.reviewSeq++ // an answer that comes now is late
	m.reviewPrint = ""
	m.doc.SetDoc(m.doc.Doc.Ended())
}

// showReview shows what loadReview read, if that is still on the screen.
func (m *Model) showReview(msg reviewMsg) {
	if msg.seq == m.reviewSeq {
		m.stopReview = nil
	}
	if msg.seq == m.reviewSeq && m.view == ViewDoc && m.doc.Doc.Name == ui.ReviewDocName {
		m.doc.SetDoc(msg.doc)
	}
}

var commitID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// commitsSince lists the first commits that head has and since, which may be empty,
// does not have.
func commitsSince(ctx context.Context, dir, since, head string) (list []string, more bool, err error) {
	if head == "" {
		return nil, false, nil
	}
	if !commitID.MatchString(head) || since != "" && !commitID.MatchString(since) {
		return nil, false, errors.New("a commit has no valid name")
	}
	commits := head
	if since != "" {
		commits = since + ".." + head
	}
	out, err := gitQuery(ctx, dir, "log", "--no-show-signature", "--no-mailmap", "--no-color", "--no-decorate", "--format=%h %s",
		"--max-count="+strconv.Itoa(laterCommits+1), commits, "--")
	if err != nil || out == "" {
		return nil, false, err
	}
	list = strings.Split(out, "\n")
	if len(list) > laterCommits {
		return list[:laterCommits], true, nil
	}
	return list, false, nil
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
