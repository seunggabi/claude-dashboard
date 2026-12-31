package handoffcli

import (
	"slices"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

type threadReply struct {
	Records []handoff.Record  `json:"records"`
	Damaged []handoff.Damaged `json:"damaged"`
}

func TestThreadOfAQuestion(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	s.session("other", "claude", repo)
	others := must[linkReply](t, "link", "create", "design", "other").Link
	task := s.started(designText)
	first, second := s.ask(task, "Which port?\x1b[1m"), s.ask(task, "And TLS?")
	s.as("design", func() {
		mustSay(t, "yes", "task", "answer", second)
		mustSay(t, "8080", "task", "answer", first)
	})
	for _, session := range []string{"", "design", "impl"} {
		s.as(session, func() {
			got := must[threadReply](t, "thread", first).Records
			if len(got) != 2 || got[0].ID != first || got[1].Body != "8080" || got[1].ReplyTo != first {
				t.Errorf("%q: got %+v", session, got)
			}
			// The start of the work, the questions and the answers, as they came.
			var kinds []string
			for _, r := range must[threadReply](t, "thread", task).Records {
				kinds = append(kinds, r.Kind)
			}
			if want := []string{"task", "task.accept", "task.question", "task.question", "task.answer", "task.answer"}; !slices.Equal(kinds, want) {
				t.Errorf("%q: got %v", session, kinds)
			}
		})
	}
	s.as("other", func() { refuse(t, 4, "no part", "thread", first) })

	// A task that was taken back, whose last record names no record it replies to.
	back := s.newTask(strings.Replace(designText, "- B", "- D", 1)).ID
	must[taskReply](t, "task", "cancel", back)
	if got := must[threadReply](t, "thread", back).Records; len(got) != 2 || got[1].Kind != handoff.KindTaskCancel {
		t.Errorf("got %+v", got)
	}

	// Whoever has the task now can read what was asked before.
	store := projectStore(t)
	user := handoff.Party{Role: handoff.RoleUser}
	for _, d := range []handoff.Draft{
		{Kind: "task.interrupt", Link: l.ID, Task: task, State: handoff.StateInterrupted, From: user},
		{Kind: handoff.KindAssign, Link: others.ID, Task: task, From: user, To: handoff.Party{ID: others.Implementer.Instance, Name: "other", Role: handoff.RoleImplementer}},
	} {
		if _, err := store.Append(d, nil); err != nil {
			t.Fatal(err)
		}
	}
	s.as("other", func() {
		if got := must[threadReply](t, "thread", first).Records; len(got) != 2 {
			t.Errorf("got %+v", got)
		}
	})
	if text := plain(t, "thread", first); !strings.Contains(text, "| Which port?\\x1b[1m\n") || !strings.Contains(text, "| 8080\n") {
		t.Errorf("got %s", text)
	}

	startedBy = func() (string, error) { return "codex", nil }
	refuse(t, 4, "started by codex", "thread", first)
	startedBy = func() (string, error) { return "", nil }

	answer := must[threadReply](t, "thread", first).Records[1].ID
	damage(t, answer)
	if got := must[threadReply](t, "thread", first); len(got.Records) != 1 || len(got.Damaged) != 1 || got.Damaged[0].ID != answer {
		t.Errorf("got %+v", got)
	}
	refuse(t, 7, answer, "thread", answer)
}
