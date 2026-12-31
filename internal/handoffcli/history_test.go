package handoffcli

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

type historyReply struct {
	Task struct {
		State   handoff.TaskState `json:"state"`
		Damaged bool              `json:"damaged"`
	} `json:"task"`
	Events []historyEvent `json:"events"`
}

func TestHistoryAfterARestart(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(designText)
	question := s.ask(task, "Which port?")
	s.as("design", func() {
		mustSay(t, "8080", "task", "answer", question)
		must[struct{}](t, "inbox", "ack", question) // not part of the history
	})
	s.as("impl", func() { mustSay(t, "npm install\nopen the proxy", "task", "block", task) })

	before := must[historyReply](t, "task", "history", task)
	type step struct {
		role      handoff.Role
		from, now handoff.TaskState
	}
	var got []step
	for i, e := range before.Events {
		got = append(got, step{e.From.Role, e.Before, e.After})
		if e.Time.IsZero() || i > 0 && e.Time.Before(before.Events[i-1].Time) {
			t.Errorf("the time of %+v", e)
		}
	}
	if want := []step{
		{handoff.RoleDesigner, "", handoff.StateSent},
		{handoff.RoleImplementer, handoff.StateSent, handoff.StateAccepted},
		{handoff.RoleImplementer, handoff.StateAccepted, handoff.StateWaitingAnswer},
		{handoff.RoleDesigner, handoff.StateWaitingAnswer, handoff.StateAccepted},
		{handoff.RoleImplementer, handoff.StateAccepted, handoff.StateBlocked},
	}; !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	if text := plain(t, "task", "history", task); !strings.Contains(text, "designer design") || !strings.Contains(text, "waiting_answer -> accepted") {
		t.Errorf("got %s", text)
	}

	s.tmux("kill-server")
	code, r := s.start("", "task", "history", task, "--json").end()
	var after historyReply
	if code != 0 || json.Unmarshal(r.Data, &after) != nil || !reflect.DeepEqual(before, after) {
		t.Errorf("exit %d, %+v, %+v", code, r.Error, after)
	}

	// The last valid state, with the damaged record by its ID.
	last := before.Events[4].ID
	damage(t, last)
	after = must[historyReply](t, "task", "history", task)
	if e := after.Events[4]; after.Task.State != handoff.StateAccepted || !after.Task.Damaged || !e.Damaged || e.ID != last || e.Reason == "" {
		t.Errorf("got %+v", after)
	}
	damage(t, task)
	if after = must[historyReply](t, "task", "history", task); len(after.Events) != 5 || !after.Events[0].Damaged || after.Events[1].After != handoff.StateAccepted {
		t.Errorf("got %+v", after)
	}
	if text := plain(t, "task", "history", task); !strings.Contains(text, "cannot be used: not a complete record") {
		t.Errorf("got %s", text)
	}
}
