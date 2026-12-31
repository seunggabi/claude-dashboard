package handoff

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// KindTaskChanges asks the implementer to change the result in ReplyTo. The
	// body says what and why.
	KindTaskChanges = "task.changes"
	// KindTaskApprove accepts the result in ReplyTo, which ends the task. Nothing
	// is merged or committed.
	KindTaskApprove = "task.approve"
)

// ChangeRequest is the answer to a result that is not accepted.
type ChangeRequest struct {
	ID     string            `json:"id"`
	Time   time.Time         `json:"time"`
	Result string            `json:"result"` // the ID of the result
	Files  []RequestedChange `json:"files"`
	Body   string            `json:"body"` // the exact text
}

// RequestedChange is one file to change and the reason.
type RequestedChange struct {
	Path   string `json:"path"` // "." for the whole checkout
	Reason string `json:"reason"`
}

type changesData struct {
	Files []RequestedChange `json:"files"`
}

// readChangeRequest reads the list items of a change request. Text around them is
// allowed. All problems are reported at once, as a *DesignError.
func readChangeRequest(body string) ([]RequestedChange, error) {
	if len(body) > maxForm {
		return nil, fmt.Errorf("%w: the change request is larger than %d bytes", ErrTooLarge, maxForm)
	}
	if !utf8.ValidString(body) {
		return nil, fmt.Errorf("%w: the change request is not UTF-8", ErrInvalid)
	}
	lines, problems := scanLines(body)
	var out []RequestedChange
	items := listItems(lines)
	for _, it := range items {
		path, rest, err := it.quoted()
		if err == nil {
			path, err = cleanPath(path)
		}
		reason := strings.TrimSpace(strings.TrimLeft(rest, ":-–— "))
		if err == nil && reason == "" {
			err = errors.New("the reason is missing")
		}
		if err != nil {
			problems = append(problems, Problem{Line: it.line, Reason: err.Error()})
			continue
		}
		out = append(out, RequestedChange{cmp.Or(path, "."), reason})
	}
	if len(items) == 0 {
		problems = append(problems, Problem{Reason: "write a list item for each file: its path in backticks and the reason"})
	}
	if len(problems) > 0 {
		return nil, &DesignError{problems, "change request"}
	}
	return out, nil
}

// ResultTask returns the ID of the task that a result belongs to.
func (s *State) ResultTask(result string) (string, error) {
	r, err := s.lookup(result)
	if err == nil && r.Kind != KindTaskSubmit {
		err = fmt.Errorf("%w: result %s", ErrNotFound, result)
	}
	return r.Task, err
}

// RequestChanges answers the latest result of a task with what has to change. It
// goes to the current implementer of the task.
func (s *Store) RequestChanges(result, server string, by Party, body string) (Task, error) {
	st, err := s.State()
	if err != nil {
		return Task{}, err
	}
	task, err := st.ResultTask(result)
	if err != nil {
		return Task{}, err
	}
	d := Draft{Kind: KindTaskChanges, Task: task, State: StateChangesRequested, From: by, ReplyTo: result, Body: body}
	_, t, err := s.sendTask(d, server, taskSend{data: func() ([]byte, error) {
		files, err := readChangeRequest(body)
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", task, err)
		}
		return encode(changesData{files})
	}})
	return t, err
}

// ChangeRequests returns what the designer asked to change, oldest first.
func (s *State) ChangeRequests(task string) []ChangeRequest {
	var out []ChangeRequest
	for _, r := range s.taskRecords(task) {
		var data changesData
		if r.Kind == KindTaskChanges && json.Unmarshal(r.Data, &data) == nil {
			out = append(out, ChangeRequest{r.ID, r.Time, r.ReplyTo, data.Files, r.Body})
		}
	}
	return out
}

// ApproveInput is a request to accept a result.
type ApproveInput struct {
	Result string
	By     Party
	// Head confirms the approval although the checkout has moved on to this commit
	// since the result was given.
	Head string
}

// ResultApproval says which result a task ended with. It is the data of the record
// that ended it, so it can be read without the others.
type ResultApproval struct {
	Result  string `json:"result"`
	Version string `json:"version"`          // of the design
	Commit  string `json:"commit,omitempty"` // that was checked out then
	// Confirmed is set when that is another commit than the one of the result.
	Confirmed bool `json:"confirmed,omitempty"`
	// Unknown says why it is not known that the checkout is still as submitted.
	Unknown string `json:"unknown,omitempty"`
}

// ApproveResult ends a task with its latest result. The sender has to be the
// current designer of the task. The implementer may be gone and the link may
// deliver nothing, since there is nothing left to do for it. Approving the same
// result again changes nothing.
//
// An approval is for what was submitted. When the checkout has something else by
// now it is ErrRefused. Git is asked before the lock is taken.
func (s *Store) ApproveResult(ctx context.Context, in ApproveInput) (Task, ResultApproval, error) {
	none := ResultApproval{}
	st, err := s.State()
	if err != nil {
		return Task{}, none, err
	}
	task, err := st.ResultTask(in.Result)
	if err != nil {
		return Task{}, none, err
	}
	t, _ := st.Task(task)
	if in.By.Role != RoleDesigner || in.By.ID == "" || in.By.ID != t.Designer.ID {
		return Task{}, none, fmt.Errorf("%w: only its designer can approve a result of task %s", ErrRefused, task)
	}
	d := Draft{Kind: KindTaskApprove, Link: t.Link, Task: task, State: StateDone, From: in.By, To: t.Assignee, ReplyTo: in.Result}
	check := func(st *State) error { return st.approvable(in.Result) }
	if done := st.Approved(task); done != nil && done.Result == in.Result {
		return t, *done, nil
	}
	if err := st.admit(d); err != nil {
		return Task{}, none, err
	}
	if err := check(st); err != nil {
		return Task{}, none, err
	}
	approval, err := s.asSubmitted(ctx, st, in)
	if err != nil {
		return Task{}, none, fmt.Errorf("task %s was not finished: %w", task, err)
	}
	if d.Data, err = encode(approval); err != nil {
		return Task{}, none, err
	}
	_, failed := s.Append(d, check)
	if st, err = s.State(); err != nil {
		return Task{}, none, cmp.Or(failed, err)
	}
	done := st.Approved(task)
	if done == nil || done.Result != in.Result {
		return Task{}, none, cmp.Or(failed, fmt.Errorf("%w: the approval of task %s cannot be read", ErrDamaged, task))
	}
	t, _ = st.Task(task)
	return t, *done, nil
}

// asSubmitted compares the checkout with the result that is approved. Another
// commit can be confirmed, and with it what it holds. What is in no commit has to
// be as it was submitted.
func (s *Store) asSubmitted(ctx context.Context, st *State, in ApproveInput) (ResultApproval, error) {
	r, _ := st.Record(in.Result)
	result, _ := readResultRecord(r) // approvable has read it
	out := ResultApproval{Result: in.Result, Version: result.Version}
	if result.Files == nil || result.Git == nil {
		if out.Unknown = result.NoFiles; in.Head != "" {
			return out, fmt.Errorf("%w: the result names no commit to compare with", ErrInvalid)
		}
		return out, nil
	}
	var start Start
	if r, ok := st.Record(result.Start); !ok || json.Unmarshal(r.Data, &start) != nil {
		return out, fmt.Errorf("%w: the start of the work cannot be read", ErrDamaged)
	}
	top, inGit, err := s.checkout(start.Checkout)
	if err != nil || !inGit || top != start.Checkout {
		// Nothing can have been added there.
		if out.Commit = result.Git.Commit; in.Head != "" && in.Head == out.Commit {
			out.Confirmed, out.Unknown = true, "no_checkout"
			return out, nil
		}
		return out, fmt.Errorf("%w: the checkout %s is not there any more; to approve what was submitted on %s, repeat the command with --head %[3]s", ErrRefused, start.Checkout, out.Commit)
	}
	base, err := readGitBase(top)
	if err != nil {
		return out, err
	}
	out.Commit, out.Confirmed = base.Commit, base.Commit != result.Git.Commit
	if in.Head != "" && in.Head != base.Commit {
		return out, fmt.Errorf("%w: the checkout is on %s, not on the confirmed commit", ErrConflict, commitName(base.Commit))
	}
	v, err := st.DesignVersion(result.Version)
	if err != nil {
		return out, err
	}
	now, why, err := resultFiles(ctx, top, base.Commit, start, v.Paths, MaxData)
	if err != nil {
		return out, err
	}
	if now == nil {
		out.Unknown = why
		return out, nil
	}
	if now.Hidden > 0 {
		out.Unknown = "hidden_files"
	}
	var loose, committed []string
	same := now.Digest == result.Files.Digest
	for _, f := range diffFiles(result.Files, now) {
		switch {
		case f.Unknown:
			out.Unknown = "no_hash"
		case same || f.Before == nil && result.Files.NotListed > 0 || f.After == nil && now.NotListed > 0:
			// There may have been no room for it in one of the lists.
		case !out.Confirmed || f.After != nil && (f.After.Uncommitted || !f.After.Committed):
			loose = append(loose, f.Path)
		default:
			committed = append(committed, f.Path)
		}
	}
	if !same && (len(loose)+len(committed) == 0 || result.Files.NotListed+now.NotListed > 0) {
		loose = append(loose, "a file that is not listed")
	}
	if len(loose) > 0 {
		return out, fmt.Errorf("%w: files are not as they were submitted, and no new commit has them so: %s; ask for changes, so that they are submitted", ErrRefused, someNames(loose))
	}
	if out.Confirmed && in.Head == "" {
		text := "with the same files"
		if len(committed) > 0 {
			text = "where these files are different: " + someNames(committed)
		}
		return out, fmt.Errorf("%w: the result was given on %s, but the checkout is on %s, %s; if that is what you have reviewed, repeat the command with --head %s",
			ErrRefused, commitName(result.Git.Commit), commitName(base.Commit), text, base.Commit)
	}
	return out, nil
}

// someNames quotes the first names of a list.
func someNames(names []string) string {
	var out []string
	for _, n := range names[:min(len(names), maxNamed)] {
		out = append(out, fmt.Sprintf("%q", n))
	}
	text := strings.Join(out, ", ")
	if more := len(names) - maxNamed; more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text
}

// approvable refuses a result that cannot be read or that was made for a design
// that has a newer approved version.
func (s *State) approvable(result string) error {
	r, err := s.lookup(result)
	if err != nil {
		return err
	}
	v, ok := readResultRecord(r)
	if !ok {
		return fmt.Errorf("%w: result %s cannot be read", ErrDamaged, result)
	}
	diff, err := s.Outdated(v.Version)
	if err != nil {
		return fmt.Errorf("task %s was not finished: %w", r.Task, err)
	}
	if diff == nil {
		return nil
	}
	return fmt.Errorf("%w: task %s was not finished: its result is for design version %s, but %s was approved since (%s); see \"claude-dashboard handoff design diff %s %s\". The user or the designer can end this task with \"claude-dashboard handoff task cancel %s\" and send the newer version",
		ErrRefused, r.Task, diff.From, diff.To, diff.counts(), diff.From, diff.To, r.Task)
}

// Approved returns what a task ended with, or nil.
func (s *State) Approved(task string) *ResultApproval {
	if t, _ := s.Task(task); t.State == StateDone {
		for _, r := range s.taskRecords(task) {
			var a ResultApproval
			if r.Kind == KindTaskApprove && json.Unmarshal(r.Data, &a) == nil {
				return &a
			}
		}
	}
	return nil
}

// Reply is what the designer sent to a task.
type Reply struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"`
	ReplyTo string    `json:"reply_to"`
	Text    string    `json:"text"`
}

// Replies returns what the designer sent since the task last had to wait for an
// answer, a blocker or a review, oldest first.
func (s *State) Replies(task string) []Reply {
	t, _ := s.Task(task)
	var since uint64
	for _, e := range t.Events {
		if e.After.Waits() && !e.Before.Waits() {
			since = e.Seq
		}
	}
	var out []Reply
	for _, r := range s.taskRecords(task) {
		if since > 0 && r.Seq > since && r.From.Role == RoleDesigner && r.Body != "" {
			out = append(out, Reply{r.ID, r.Time, r.Kind, r.ReplyTo, r.Body})
		}
	}
	return out
}

// Waits reports whether the implementer has to wait before the work can go on.
func (s TaskState) Waits() bool {
	return s == StateWaitingAnswer || s == StateBlocked || s == StateSubmitted
}

// Outdated returns what changed from this version to the newest approved one of
// its design, or nil if this is that one. It is ErrDamaged when a record that
// cannot be read may have approved a newer one.
func (s *State) Outdated(version string) (*DesignDiff, error) {
	v, err := s.DesignVersion(version)
	if err != nil {
		return nil, err
	}
	d, err := s.Design(version)
	if err != nil {
		return nil, err
	}
	for _, newer := range slices.Backward(d.Versions) {
		if newer.seq > v.seq && newer.Approval != nil {
			diff, err := DiffDesigns(v, newer)
			return &diff, err
		}
	}
	for _, r := range s.Records {
		if r.Kind == KindApproval && r.Seq > v.seq && slices.ContainsFunc(d.Unusable, func(u UnusableVersion) bool { return u.ID == r.ReplyTo && u.seq > v.seq }) {
			return nil, fmt.Errorf("%w: design version %s was approved since and cannot be used", ErrDamaged, r.ReplyTo)
		}
	}
	for _, bad := range s.Damaged {
		if bad.Link == "" && bad.Task == "" && leadingSeq(bad.File) > v.seq {
			return nil, fmt.Errorf("%w: the file %s in the log may be the approval of a newer version of the design; the user has to restore that file, or the text can be saved, approved and sent as a new design", ErrDamaged, bad.File)
		}
	}
	return nil, nil
}

// counts says what a difference holds without quoting the design.
func (d DesignDiff) counts() string {
	var out []string
	ids := func(what string, list []Condition) {
		if len(list) > 0 {
			var names []string
			for _, c := range list {
				names = append(names, c.ID)
			}
			out = append(out, what+" "+strings.Join(names, ", "))
		}
	}
	if d.Goal != nil {
		out = append(out, "another goal")
	}
	ids("new conditions", d.ConditionsAdded)
	ids("removed conditions", d.ConditionsRemoved)
	if n := len(d.PathsAdded) + len(d.PathsRemoved); n > 0 {
		out = append(out, fmt.Sprintf("%d paths added and %d removed", len(d.PathsAdded), len(d.PathsRemoved)))
	}
	if len(d.Other) > 0 {
		out = append(out, "changed: "+strings.Join(d.Other, ", "))
	}
	return cmp.Or(strings.Join(out, "; "), "the same text")
}
