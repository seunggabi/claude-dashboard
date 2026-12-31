package handoff

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	// KindTaskQuestion asks the designer. The first question on an accepted task
	// makes it wait for the answer; more can follow while it waits.
	KindTaskQuestion = "task.question"
	// KindTaskAnswer answers the question in ReplyTo. The answer to the last open
	// question of a waiting task lets the work go on.
	KindTaskAnswer = "task.answer"
)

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

// AnswerQuestion answers an open question. The task goes on with the answer to
// the last one.
func (s *Store) AnswerQuestion(question, server string, by Party, text string) (Task, error) {
	if strings.TrimSpace(text) == "" {
		return Task{}, fmt.Errorf("%w: question %s: the answer is empty", ErrInvalid, question)
	}
	st, err := s.State()
	if err != nil {
		return Task{}, err
	}
	task, err := st.QuestionTask(question)
	if err != nil {
		return Task{}, err
	}
	d := Draft{Kind: KindTaskAnswer, Task: task, From: by, ReplyTo: question, Body: text}
	_, t, err := s.sendTask(d, server, taskSend{state: func(t Task) TaskState { return t.afterAnswer(question) }})
	return t, err
}

// afterAnswer returns the state that an answer to this question leads to, "" for
// no change.
func (t Task) afterAnswer(question string) TaskState {
	if t.State == StateWaitingAnswer && slices.Equal(t.Open, []string{question}) {
		return StateAccepted
	}
	return ""
}

// QuestionTask returns the ID of the task that a question belongs to.
func (s *State) QuestionTask(question string) (string, error) {
	r, err := s.lookup(question)
	if err == nil && r.Kind != KindTaskQuestion {
		err = fmt.Errorf("%w: question %s", ErrNotFound, question)
	}
	return r.Task, err
}

// Questions returns the questions on a task, oldest first.
func (s *State) Questions(task string) []Question {
	var out []Question
	for _, r := range s.taskRecords(task) {
		switch r.Kind {
		case KindTaskQuestion:
			out = append(out, Question{ID: r.ID, Time: r.Time, Text: r.Body})
		case KindTaskAnswer:
			if i := slices.IndexFunc(out, func(q Question) bool { return q.ID == r.ReplyTo }); i >= 0 && out[i].Answer == nil {
				out[i].Answer = &Note{r.ID, r.Time, r.From.Role, r.Body}
			}
		}
	}
	return out
}

// track keeps the latest result and the list of open questions. A copy of the task may share the old
// list, so that one is not changed.
func (t *Task) track(r Record) {
	switch r.Kind {
	case KindTaskSubmit:
		t.Result = r.ID
	case KindTaskQuestion:
		t.Open = append(slices.Clone(t.Open), r.ID)
	case KindTaskAnswer:
		t.Open = slices.DeleteFunc(slices.Clone(t.Open), func(id string) bool { return id == r.ReplyTo })
	}
}
