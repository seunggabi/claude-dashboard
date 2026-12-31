package handoff

import (
	"fmt"
	"strings"
	"time"
)

// KindTaskProgress says where the work on an accepted task stands. It changes no
// state. The first line of the body is the current step, the rest what is left.
const KindTaskProgress = "task.progress"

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
	_, t, err := s.sendTask(Draft{Kind: KindTaskProgress, Task: task, From: by, Body: body}, server, taskSend{})
	return t, err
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
