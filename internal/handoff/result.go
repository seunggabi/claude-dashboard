package handoff

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// KindTaskSubmit gives the result of a task to its designer for review. The body
// is the text of the result as it was received.
const KindTaskSubmit = "task.submit"

// Result is one submission of the work on a task. It never changes.
type Result struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	By   Party     `json:"by"`
	resultData
	Body string `json:"body"` // the exact text
}

// resultData is the data of a KindTaskSubmit record. What the text says is stored
// as it was read, so a later program does not read it in another way.
type resultData struct {
	Version string `json:"version"` // of the design, that the task was sent with
	Start   string `json:"start"`   // the record of the start that Files compares with
	resultForm
	Git   *GitBase     `json:"git,omitempty"` // of the checkout now
	Files *ResultFiles `json:"files"`         // nil if NoFiles is set
	// NoFiles says why the changed files are not known.
	NoFiles string `json:"no_files,omitempty"`
}

// SubmitInput is a request to give a result to the designer.
type SubmitInput struct {
	Task   string
	Server string // the running tmux server, as for CheckLink
	By     Party
	Dir    string // a directory in the checkout that the work was done in
	Text   string // a filled in ResultForm
}

// SubmitResult gives the result of an accepted task to the designer for review.
// While it waits for that, another one is ErrConflict, so it is there only once.
//
// Git is asked before the lock is taken, and only when a result can be submitted.
func (s *Store) SubmitResult(ctx context.Context, in SubmitInput) (Result, Task, error) {
	var v DesignVersion
	var start Start
	started := ""
	check := func(st *State, t Task) error {
		id, first, err := st.resultStart(t)
		if err != nil {
			return err
		}
		if started != "" && started != id {
			return fmt.Errorf("%w: task %s was started again meanwhile", ErrConflict, t.ID)
		}
		started, start = id, first
		version, err := st.TaskVersion(t.ID)
		if err != nil {
			return err
		}
		v, err = st.DesignVersion(version)
		return err
	}
	data := func() ([]byte, error) {
		form, err := readResult(in.Text, in.Task, v, time.Now())
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", in.Task, err)
		}
		data := resultData{Version: v.ID, Start: started, resultForm: form}
		if err := s.addFiles(ctx, &data, in, start, v.Paths); err != nil {
			return nil, fmt.Errorf("the result of task %s was not submitted: %w", in.Task, err)
		}
		return encode(data)
	}
	d := Draft{Kind: KindTaskSubmit, Task: in.Task, State: StateSubmitted, From: in.By, Body: in.Text}
	r, t, err := s.sendTask(d, in.Server, taskSend{check: check, data: data})
	if errors.Is(err, ErrConflict) {
		if st, failed := s.State(); failed == nil {
			if t, _ := st.Task(in.Task); t.State == StateSubmitted {
				err = fmt.Errorf("%w: task %s has a result already, which waits for the review: see \"claude-dashboard handoff task show %s\"", ErrConflict, t.ID, t.ID)
			}
		}
	}
	if err != nil {
		return Result{}, Task{}, err
	}
	result, _ := readResultRecord(r)
	return result, t, nil
}

// addFiles compares the checkout with the start.
func (s *Store) addFiles(ctx context.Context, data *resultData, in SubmitInput, start Start, paths []string) error {
	top, inGit, err := s.checkout(in.Dir)
	if err != nil {
		return err
	}
	if top != start.Checkout {
		return fmt.Errorf("%w: the work was started in another checkout; run this in %s", ErrRefused, start.Checkout)
	}
	if !inGit {
		data.NoFiles = NoFilesOutsideGit
		return nil
	}
	if data.Git, err = readGitBase(top); err != nil {
		return err
	}
	without, err := encode(data)
	if err != nil {
		return err
	}
	// The rest is for the fields of the list itself.
	room := MaxData - len(without) - 1024
	if room < 0 {
		return fmt.Errorf("%w: the text of the result leaves no room for the changed files", ErrTooLarge)
	}
	data.Files, data.NoFiles, err = resultFiles(ctx, top, data.Git.Commit, start, paths, room)
	return err
}

// resultStart returns the start that the result of a task is compared with. After
// an interruption that is the first one in the same checkout: what was done before
// the interruption belongs to the task.
func (s *State) resultStart(t Task) (string, Start, error) {
	last, ok := s.TaskStart(t.ID)
	if ok {
		for _, r := range s.taskRecords(t.ID) {
			var start Start
			if r.Kind == KindTaskAccept && json.Unmarshal(r.Data, &start) == nil && start.Checkout == last.Checkout {
				return r.ID, start, nil
			}
		}
	}
	return "", Start{}, fmt.Errorf("%w: the start of task %s cannot be read", ErrDamaged, t.ID)
}

func readResultRecord(r Record) (Result, bool) {
	out := Result{ID: r.ID, Time: r.Time, By: r.From, Body: r.Body}
	return out, r.Kind == KindTaskSubmit && json.Unmarshal(r.Data, &out.resultData) == nil &&
		(out.Files == nil || out.Git != nil)
}

// Results returns what was submitted for a task, oldest first.
func (s *State) Results(task string) []Result {
	var out []Result
	for _, r := range s.taskRecords(task) {
		if result, ok := readResultRecord(r); ok {
			out = append(out, result)
		}
	}
	return out
}

// reviewed reports whether r is a result that the designer has answered, by asking
// for changes or by ending the task.
func (t Task) reviewed(r Record) bool {
	return r.Kind == KindTaskSubmit && (t.State.Final() || slices.ContainsFunc(t.Events, func(e Event) bool {
		return e.Seq > r.Seq && e.Kind == KindTaskChanges
	}))
}

// Review is a task whose result waits for its designer.
type Review struct {
	Task      Task
	Submitted Event // the record that submitted it
}

// Reviews returns the tasks that wait for the review of this designer session,
// each one once with its latest result, the oldest result first. instance "" stands
// for all designers. A damaged task is left out: it accepts no review.
func (s *State) Reviews(instance string) []Review {
	var out []Review
	for _, t := range s.Tasks() {
		if t.State != StateSubmitted || t.Damaged || instance != "" && t.Designer.ID != instance {
			continue
		}
		for _, e := range slices.Backward(t.Events) {
			if e.Before != e.After {
				out = append(out, Review{t, e})
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b Review) int { return cmp.Compare(a.Submitted.Seq, b.Submitted.Seq) })
	return out
}
