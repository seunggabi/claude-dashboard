package handoff

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// KindTaskQuestion asks the designer. The first question on an accepted task
// makes it wait for the answer; more can follow while it waits.
const KindTaskQuestion = "task.question"

// Note is a text that answers another record.
type Note struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	By   Role      `json:"by"`
	Text string    `json:"text"`
}

// Question is a question on a task. Its ID is that of its record.
type Question struct {
	ID     string    `json:"id"`
	Time   time.Time `json:"time"`
	Text   string    `json:"text"`
	Answer *Note     `json:"answer"` // nil while it is open
}

// AskQuestion pauses the work on the task until the designer has answered. It
// returns the ID of the question.
func (s *Store) AskQuestion(task, server string, by Party, text string) (string, Task, error) {
	if strings.TrimSpace(text) == "" {
		return "", Task{}, fmt.Errorf("%w: task %s: the question is empty", ErrInvalid, task)
	}
	r, t, err := s.sendTask(Draft{Kind: KindTaskQuestion, Task: task, From: by, Body: text}, server, taskSend{state: func(t Task) TaskState {
		if t.State == StateWaitingAnswer {
			return "" // it waits already
		}
		return StateWaitingAnswer
	}})
	return r.ID, t, err
}

// Questions returns the questions on a task, oldest first.
func (s *State) Questions(task string) []Question {
	var out []Question
	for _, r := range s.taskRecords(task) {
		if r.Kind == KindTaskQuestion {
			out = append(out, Question{ID: r.ID, Time: r.Time, Text: r.Body})
		}
	}
	return out
}

// track keeps the list of open questions.
func (t *Task) track(r Record) {
	if r.Kind == KindTaskQuestion {
		// A copy of the task may share the old list.
		t.Open = append(slices.Clone(t.Open), r.ID)
	}
}
