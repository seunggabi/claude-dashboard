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
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	s.session("other", "claude", repo)
	must[linkReply](t, "link", "create", "design", "other")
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
