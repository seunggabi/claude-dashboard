package handoff

import (
	"cmp"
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

// ApproveResult ends a task with its latest result. by has to be the current
// designer of the task. The implementer may be gone and the link may deliver
// nothing, since there is nothing left to do for it. Approving the same result
// again changes nothing.
func (s *Store) ApproveResult(result string, by Party) (Task, error) {
	st, err := s.State()
	if err != nil {
		return Task{}, err
	}
	task, err := st.ResultTask(result)
	if err != nil {
		return Task{}, err
	}
	for again := 3; ; again-- {
		t, _ := st.Task(task)
		if by.Role != RoleDesigner || by.ID == "" || by.ID != t.Designer.ID {
			return Task{}, fmt.Errorf("%w: only its designer can approve a result of task %s", ErrRefused, task)
		}
		if st.Approved(task) == result {
			return t, nil
		}
		d := Draft{Kind: KindTaskApprove, Link: t.Link, Task: task, State: StateDone, From: by, To: t.Assignee, ReplyTo: result}
		_, failed := s.Append(d, func(st *State) error { return st.approvable(result) })
		if st, err = s.State(); err != nil {
			return Task{}, cmp.Or(failed, err)
		}
		now, _ := st.Task(task)
		switch {
		case failed == nil || st.Approved(task) == result:
			return now, nil
		case again > 0 && now.Link != t.Link: // it was assigned meanwhile
			continue
		}
		return Task{}, failed
	}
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
	return fmt.Errorf("%w: task %s was not finished: its result is for design version %s, but %s was approved since (%s); see \"claude-dashboard handoff design diff %s %s\". The newer version is a task of its own: send it, and cancel this one",
		ErrRefused, r.Task, diff.From, diff.To, diff.counts(), diff.From, diff.To)
}

// Approved returns the ID of the result that a task ended with, or "".
func (s *State) Approved(task string) string {
	if t, _ := s.Task(task); t.State == StateDone {
		for _, r := range s.taskRecords(task) {
			if r.Kind == KindTaskApprove {
				return r.ReplyTo
			}
		}
	}
	return ""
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
			return nil, fmt.Errorf("%w: the file %s in the log may be the approval of a newer version of the design; the user has to look at it", ErrDamaged, bad.File)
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
