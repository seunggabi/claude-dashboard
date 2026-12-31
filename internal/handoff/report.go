package handoff

import (
	"fmt"
	"strings"
	"time"
)

const (
	// KindTaskProgress says where the work on a task stands. It changes no state,
	// except that the first one after a change request takes up the work again. The first line of the body is the current step, the rest what is
	// left.
	KindTaskProgress = "task.progress"
	// KindTaskBlock stops the work on a task that cannot go on. The first line of
	// the body is the step that failed, the rest what has to be done.
	KindTaskBlock = "task.block"
	// KindTaskResolve says that this was done and how. The work goes on.
	KindTaskResolve = "task.resolve"
)

// Progress is one such report.
type Progress struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	Step string    `json:"step"`
	Left string    `json:"left"`
}

// twoParts splits a report into its first line and the rest. Both are needed.
func twoParts(body string) (first, rest string, ok bool) {
	first, rest, _ = strings.Cut(strings.TrimSpace(body), "\n")
	first, rest = strings.TrimSpace(first), strings.TrimSpace(rest)
	return first, rest, first != "" && rest != ""
}

// ReportProgress tells the designer how far the implementer by is.
func (s *Store) ReportProgress(task, server string, by Party, body string) (Task, error) {
	if _, _, ok := twoParts(body); !ok {
		return Task{}, fmt.Errorf("%w: task %s: progress needs the current step on the first line and what is left on the lines after it", ErrInvalid, task)
	}
	_, t, err := s.sendTask(Draft{Kind: KindTaskProgress, Task: task, From: by, Body: body}, server, taskSend{state: Task.afterProgress})
	return t, err
}

// afterProgress returns the state that a progress report leads to, "" for no change.
func (t Task) afterProgress() TaskState {
	if t.State == StateChangesRequested {
		return StateAccepted
	}
	return ""
}

// Progress returns the reports on a task, oldest first.
func (s *State) Progress(task string) []Progress {
	var out []Progress
	for _, r := range s.taskRecords(task) {
		if r.Kind == KindTaskProgress {
			step, left, _ := twoParts(r.Body)
			out = append(out, Progress{r.ID, r.Time, step, left})
		}
	}
	return out
}

// Blocker is a reason why the work on a task could not go on.
type Blocker struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Step     string    `json:"step"`     // what failed
	Needed   string    `json:"needed"`   // what has to be done
	Resolved *Note     `json:"resolved"` // nil while nobody said that it was done
}

// ReportBlocker stops the work on the task until the blocker is resolved.
func (s *Store) ReportBlocker(task, server string, by Party, body string) (Task, error) {
	if _, _, ok := twoParts(body); !ok {
		return Task{}, fmt.Errorf("%w: task %s: a blocker needs the step that failed on the first line and what has to be done on the lines after it", ErrInvalid, task)
	}
	_, t, err := s.sendTask(Draft{Kind: KindTaskBlock, Task: task, State: StateBlocked, From: by, Body: body}, server, taskSend{})
	return t, err
}

// ResolveBlocker lets the work go on. Either session can say that what was needed
// is done; the body says how.
func (s *Store) ResolveBlocker(task, server string, by Party, body string) (Task, error) {
	if strings.TrimSpace(body) == "" {
		return Task{}, fmt.Errorf("%w: task %s: say how the blocker was resolved", ErrInvalid, task)
	}
	_, t, err := s.sendTask(Draft{Kind: KindTaskResolve, Task: task, State: StateAccepted, From: by, Body: body}, server, taskSend{})
	return t, err
}

// Blockers returns what stopped the work on a task, oldest first.
func (s *State) Blockers(task string) []Blocker {
	var out []Blocker
	for _, r := range s.taskRecords(task) {
		switch r.Kind {
		case KindTaskBlock:
			step, needed, _ := twoParts(r.Body)
			out = append(out, Blocker{ID: r.ID, Time: r.Time, Step: step, Needed: needed})
		case KindTaskResolve:
			if n := len(out); n > 0 && out[n-1].Resolved == nil {
				out[n-1].Resolved = &Note{r.ID, r.Time, r.From.Role, r.Body}
			}
		}
	}
	return out
}

// taskRecords returns the readable records of a task, oldest first.
func (s *State) taskRecords(task string) []Record {
	var out []Record
	t, _ := s.Task(task)
	for _, e := range t.Events {
		if r, ok := s.Record(e.ID); ok {
			out = append(out, r)
		}
	}
	return out
}
