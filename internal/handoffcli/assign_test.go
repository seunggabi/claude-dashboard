package handoffcli

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

func TestReassignRefusesTheOldImplementer(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	first := must[linkReply](t, "link", "create", "design", "impl").Link
	s.session("next", "claude", repo)
	second := must[linkReply](t, "link", "create", "design", "next").Link
	task := s.started(designText)
	question := s.ask(task, "Which port?")
	assign := []string{"task", "assign", task, "implementer", second.ID}

	for _, session := range []string{"design", "impl", "next"} {
		s.as(session, func() { refuse(t, 4, "only the user", assign...) })
	}
	for _, args := range [][]string{{}, {task}, {task, "implementer"}, {task, "user", second.ID}, {task, "implementer", ""}, {task, "implementer", "x"}, {"", "implementer", second.ID}} {
		refuse(t, 2, "", append([]string{"task", "assign"}, args...)...)
	}
	refuse(t, 5, "", "task", "assign", handoff.NewID(), "implementer", second.ID)
	refuse(t, 5, "", "task", "assign", task, "implementer", handoff.NewID())
	refuse(t, 6, "only an interrupted task", assign...)
	must[recoverReply](t, "task", "interrupt", task)
	if got := must[recoverReply](t, assign...); !got.Assigned || got.Task.State != handoff.StateInterrupted || got.Task.Assignee.ID != second.Implementer.Instance ||
		got.Task.Link != second.ID || !slices.Equal(got.Open, []string{question}) || got.Unassigned != "" {
		t.Errorf("got %+v", got)
	}
	size := logSize(t)
	if got := must[recoverReply](t, assign...); got.Assigned || logSize(t) != size {
		t.Errorf("assigned twice: %+v", got)
	}

	s.as("impl", func() {
		for _, verb := range []string{"progress", "ask", "block", "stop", "reject"} {
			refuseText(t, 4, "", "task", verb, task)
		}
		refuse(t, 4, "", "task", "accept", task)
		refuse(t, 4, "not part of", "task", "interrupt", task)
	})
	if n := logSize(t); n != size {
		t.Errorf("%d late records were stored", n-size)
	}
	s.as("next", func() {
		if got := must[inboxReply](t, "inbox", "list").Records; len(got) != 1 || got[0].Kind != handoff.KindAssign {
			t.Errorf("got %+v", got)
		}
		if got := must[waitReply](t, "task", "wait").Tasks; len(got) != 1 || got[0].ID != task {
			t.Errorf("got %+v", got)
		}
		must[acceptReply](t, "task", "accept", task)
		mustSay(t, "server\ntests", "task", "progress", task)
	})
	s.as("design", func() { mustSay(t, "8080", "task", "answer", question) })
	if text := plain(t, "task", "history", task); !strings.Contains(text, "assign to implementer next") {
		t.Errorf("got %s", text)
	}

	// A link whose designer is another live session does not fit.
	s.session("design2", "codex", repo)
	third := must[linkReply](t, "link", "create", "design2", "impl").Link
	must[recoverReply](t, "task", "interrupt", task)
	refuse(t, 4, "does not join the designer", "task", "assign", task, "implementer", third.ID)
	must[linkReply](t, "link", "close", first.ID)
	refuse(t, 4, "is closed", "task", "assign", task, "implementer", first.ID)
	s.tmux("kill-session", "-t", "=impl")
	refuse(t, 4, "has ended", "task", "assign", task, "implementer", third.ID)
	must[linkReply](t, "link", "pause", third.ID)
	refuse(t, 4, "session impl has ended", "task", "assign", task, "implementer", third.ID)
}

// An interrupted task given to the session that has it waits for that one again.
func TestAssignTheSameImplementer(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	must[recoverReply](t, "task", "interrupt", task)
	size := logSize(t)
	for i := range 2 {
		if got := must[recoverReply](t, "task", "assign", task, "implementer", l.ID); got.Assigned != (i == 0) || logSize(t) != size+1 {
			t.Errorf("%d: got %+v", i, got)
		}
	}
	s.as("impl", func() { must[acceptReply](t, "task", "accept", task) })
}

// The old implementer reports while the user takes the task away: what comes after
// the assignment is not stored.
func TestReassignWhileTheOldImplementerWrites(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	s.session("next", "claude", repo)
	second := must[linkReply](t, "link", "create", "design", "next").Link
	task := s.started(designText)
	var late []*background
	for range 4 {
		b := s.prepare("task", "progress", task, "--json")
		b.cmd.Stdin = strings.NewReader("a\nb")
		s.launch("impl", b)
		late = append(late, b)
	}
	must[recoverReply](t, "task", "interrupt", task)
	must[recoverReply](t, "task", "assign", task, "implementer", second.ID)
	for _, b := range late {
		if code, r := b.end(); code != 0 && code != 4 && code != 6 {
			t.Errorf("exit %d, %+v", code, r.Error)
		}
	}
	assigned := false
	for _, e := range must[historyReply](t, "task", "history", task).Events {
		if assigned {
			t.Errorf("stored after the assignment: %+v", e)
		}
		assigned = assigned || e.Kind == handoff.KindAssign
	}
	if !assigned {
		t.Error("it was not assigned")
	}
}

func TestDesignerReconnects(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	waiting, blocked := s.started(designText), s.started(other("C"))
	question := s.ask(waiting, "Which port?")
	s.as("impl", func() { mustSay(t, "npm\nproxy", "task", "block", blocked) })
	s.tmux("kill-server")
	s.session("design", "codex", repo)
	s.session("impl", "claude", repo)
	s.as("design", func() {
		refuse(t, 4, "only the user", "task", "assign", waiting, "designer", l.ID)
		refuseText(t, 4, "only its designer", "task", "answer", question)
	})
	refuse(t, 4, "suspended", "task", "assign", waiting, "designer", l.ID)
	must[linkReply](t, "link", "confirm", l.ID)
	s.as("design", func() { refuseText(t, 4, "only its designer", "task", "answer", question) })

	for task, state := range map[string]handoff.TaskState{waiting: handoff.StateWaitingAnswer, blocked: handoff.StateBlocked} {
		if got := must[recoverReply](t, "task", "assign", task, "designer", l.ID); !got.Assigned || got.Task.State != state || got.Unassigned != "implementer" {
			t.Errorf("got %+v", got)
		}
		must[recoverReply](t, "task", "interrupt", task)
		if got := must[recoverReply](t, "task", "assign", task, "implementer", l.ID); got.Unassigned != "" {
			t.Errorf("got %+v", got)
		}
	}
	if open := must[statusReply](t, "link", "status").Links[0].OpenTasks; len(open) != 2 || len(open[0].Unassigned)+len(open[1].Unassigned) != 0 {
		t.Errorf("got %+v", open)
	}
	s.as("design", func() {
		if got := must[showReply](t, "task", "show", waiting).Task; len(got.Questions) != 1 || got.Questions[0].Answer != nil {
			t.Errorf("got %+v", got)
		}
		mustSay(t, "8080", "task", "answer", question)
	})
	s.as("impl", func() { must[acceptReply](t, "task", "accept", waiting) })
}

// An accepted task on a closed link goes on over a new one.
func TestTaskOfAClosedLinkGoesOn(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	going, cancelled := s.started(designText), s.started(other("C"))
	must[recoverReply](t, "task", "cancel", cancelled)
	must[linkReply](t, "link", "close", l.ID)
	next := must[linkReply](t, "link", "create", "design", "impl").Link
	s.as("impl", func() {
		refuseText(t, 4, "closed", "task", "progress", going)
		refuseText(t, 4, "closed", "task", "stop", cancelled)
	})
	must[recoverReply](t, "task", "interrupt", going)
	must[recoverReply](t, "task", "assign", going, "implementer", next.ID)
	must[recoverReply](t, "task", "assign", cancelled, "designer", next.ID)
	s.as("impl", func() {
		must[acceptReply](t, "task", "accept", going)
		mustSay(t, "None", "task", "stop", cancelled)
	})
}

// Work that was handed in goes to a new implementer only when the old one is gone.
func TestSubmittedTaskGetsANewImplementer(t *testing.T) {
	if alone(t) {
		return
	}
	for _, how := range []string{"ended", "stated"} {
		t.Run(how, func(t *testing.T) { submittedTaskIsAssigned(t, how) })
	}
}

func submittedTaskIsAssigned(t *testing.T, how string) {
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	s.session("next", "claude", repo)
	second := must[linkReply](t, "link", "create", "design", "next").Link
	id := s.started(designText)
	store := projectStore(t)
	task := func() handoff.Task {
		st, err := store.State()
		if err != nil {
			t.Fatal(err)
		}
		task, _ := st.Task(id)
		return task
	}
	move := func(link string, state handoff.TaskState, from, to handoff.Party) error {
		_, err := store.Append(handoff.Draft{Kind: "status", Link: link, Task: id, State: state, From: from, To: to}, nil)
		return err
	}
	old := task()
	if err := move(old.Link, handoff.StateSubmitted, old.Assignee, old.Designer); err != nil {
		t.Fatal(err)
	}
	assign := []string{"task", "assign", id, "implementer", second.ID}
	refuse(t, 6, "only when session impl has ended", assign...)
	refuse(t, 4, "is still there", append(assign, "--implementer-ended")...)
	s.session("design2", "codex", repo)
	third := must[linkReply](t, "link", "create", "design2", "impl").Link
	refuse(t, 4, "still joins session impl", "task", "assign", id, "designer", third.ID, "--implementer-ended")
	impl := s.instanceOption("impl")
	s.tmux("set-option", "-u", "-t", "=impl:", "@cd_instance")
	refuse(t, 6, "say so with --implementer-ended", assign...)
	if how == "stated" {
		assign = append(assign, "--implementer-ended")
	} else {
		s.tmux("kill-session", "-t", "=impl")
	}
	if got := must[recoverReply](t, assign...); !got.Assigned || got.Task.State != handoff.StateSubmitted || got.Unassigned != "" {
		t.Errorf("got %+v", got)
	}
	size := logSize(t)
	if how == "stated" { // repeated
		if got := must[recoverReply](t, assign[:5]...); got.Assigned {
			t.Errorf("got %+v", got)
		}
		s.tmux("set-option", "-t", "=impl:", "@cd_instance", impl)
		s.as("impl", func() { refuseText(t, 4, "", "task", "progress", id) })
	}
	if text := plain(t, "task", "history", id); strings.Contains(text, "the user says that the implementer had ended") != (how == "stated") {
		t.Errorf("got %s", text)
	}
	now := task()
	for _, late := range []handoff.Party{old.Assignee, now.Assignee} {
		if err := move(old.Link, handoff.StateChangesRequested, late, old.Designer); err == nil {
			t.Errorf("stored over the old link by %s", late.Name)
		}
	}
	if err := move(now.Link, handoff.StateChangesRequested, now.Designer, now.Assignee); err != nil {
		t.Fatal(err)
	}
	if err := move(old.Link, handoff.StateSubmitted, old.Assignee, old.Designer); !errors.Is(err, handoff.ErrRefused) {
		t.Errorf("late result of the old implementer: %v", err)
	}
	if logSize(t) != size+1 || task().State != handoff.StateChangesRequested || unread(t, now.Assignee.ID) != 2 {
		t.Errorf("got %+v", task())
	}
}

// The results that wait for a review go to the new designer with the task.
func TestNewDesignerTakesOverTheReviews(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(checkedDesign)
	r := s.submitted(task)
	s.session("next", "codex", repo)
	second := must[linkReply](t, "link", "create", "next", "impl").Link
	reviews := func(session, designer string) {
		t.Helper()
		s.as(session, func() {
			got := must[reviewsReply](t, "task", "reviews").Reviews
			if designer == "" {
				if len(got) != 0 {
					t.Errorf("%q still has %+v", session, got)
				}
			} else if len(got) != 1 || got[0].ID != task || got[0].Result != r.ID || got[0].Designer.Name != designer {
				t.Errorf("%q has %+v, want %s from %s", session, got, r.ID, designer)
			}
		})
	}
	reviews("design", "design")
	reviews("next", "")
	must[recoverReply](t, "task", "assign", task, "designer", second.ID)
	reviews("design", "")
	reviews("next", "next")
	reviews("", "next")
	s.as("design", func() { refuse(t, 4, "", "task", "approve", r.ID) })
	s.as("next", func() { must[acceptReply](t, "task", "approve", r.ID) })
	reviews("next", "")
}
