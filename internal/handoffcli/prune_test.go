package handoffcli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// newest returns the log file with the highest sequence.
func newest(t *testing.T) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", "*", "log", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("%v, %v", files, err)
	}
	return slices.Max(files)
}

type previewReply struct {
	Plan    string       `json:"plan"`
	Records []recordInfo `json:"records"`
	Unread  int          `json:"unread"`
}

type pruneReply struct {
	Removed []string `json:"removed"`
}

func TestPruneWhatWasShown(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	design := func(condition string) string { return strings.Replace(designText, "- B", "- "+condition, 1) }
	over, going, sent := s.newTask(design("over")).ID, s.started(design("going")), s.newTask(design("sent")).ID
	s.as("impl", func() { reject(t, "no", over) })
	read, unread := message(t, l.ID, handoff.RoleDesigner, "", "read"), message(t, l.ID, handoff.RoleDesigner, "", "unread")
	s.as("impl", func() { must[struct{}](t, "inbox", "ack", read.ID) })
	time.Sleep(5 * time.Millisecond)

	ids := func() (out []string) {
		st, err := projectStore(t).State()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range st.Records {
			out = append(out, r.ID)
		}
		return out
	}
	for _, session := range []string{"design", "impl"} {
		s.as(session, func() {
			refuse(t, 4, "only the user", "prune", "preview")
			refuse(t, 4, "only the user", "prune", "run", "1-0123456789abcdef")
		})
	}
	if got := must[previewReply](t, "prune", "preview"); len(got.Records) != 0 {
		t.Errorf("younger than 30 days: %+v", got)
	}
	plan := must[previewReply](t, "prune", "preview", "--older", "0d")
	shown := listIDs(plan.Records)
	if len(shown) != 4 || !slices.Contains(shown, over) || !slices.Contains(shown, read.ID) { // the task, its rejection, the message and its mark
		t.Fatalf("got %+v", plan)
	}

	// What is finished only after the preview stays.
	s.as("design", func() { must[taskReply](t, "task", "cancel", sent) })
	s.as("impl", func() { must[struct{}](t, "inbox", "ack", unread.ID) })
	before := ids()
	if done := must[pruneReply](t, "prune", "run", plan.Plan); !slices.Equal(done.Removed, shown) {
		t.Fatalf("removed %v, shown %v", done.Removed, shown)
	}
	if want := slices.DeleteFunc(before, func(id string) bool { return slices.Contains(shown, id) }); !slices.Equal(ids(), want) {
		t.Errorf("left are %v, want %v", ids(), want)
	}
	refuse(t, 6, "nothing was removed", "prune", "run", plan.Plan)
	if got := must[historyReply](t, "task", "history", going); got.Task.State != handoff.StateAccepted {
		t.Errorf("got %+v", got)
	}
	refuse(t, 5, over, "task", "history", over)

	// One record of the plan is needed again: nothing is removed.
	time.Sleep(5 * time.Millisecond)
	plan = must[previewReply](t, "prune", "preview", "--older", "0d")
	if len(plan.Records) != 4 {
		t.Fatalf("got %+v", plan)
	}
	message(t, l.ID, handoff.RoleImplementer, unread.ID, "a reply")
	size := logSize(t)
	refuse(t, 6, "nothing was removed", "prune", "run", plan.Plan)

	plan = must[previewReply](t, "prune", "preview", "--older", "0d")
	message(t, l.ID, handoff.RoleDesigner, "", "x")
	if err := os.WriteFile(newest(t), []byte(`{"v":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	must[previewReply](t, "prune", "preview", "--older", "0d")
	refuse(t, 7, "unsupported version 2", "prune", "run", plan.Plan)
	if n := logSize(t); n != size {
		t.Errorf("%d records are left of %d", n, size)
	}
}

// What is left of a task that is done says that the rest was removed, and its
// version stays used.
func TestPruneATaskThatIsDone(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.newTask(checkedDesign)
	s.as("impl", func() { must[acceptReply](t, "task", "accept", task.ID) })
	given := s.submitted(task.ID)
	s.as("design", func() { must[acceptReply](t, "task", "approve", given.ID) })
	time.Sleep(5 * time.Millisecond)
	if text := plain(t, "prune", "preview", "--older", "0d"); !strings.Contains(text, "1 of them, of tasks that are over, were never marked as read") {
		t.Errorf("got %s", text)
	}
	plan := must[previewReply](t, "prune", "preview", "--older", "0d")
	if len(plan.Records) != 2 || plan.Unread != 1 {
		t.Fatalf("got %+v", plan)
	}
	must[pruneReply](t, "prune", "run", plan.Plan)
	if text := plain(t, "task", "show", task.ID); !strings.Contains(text, "approved result "+given.ID+" for design version "+task.Version) {
		t.Errorf("got %s", text)
	}
	for _, args := range [][]string{{"task", "history", task.ID}, {"task", "show", task.ID}, {"thread", task.ID}} {
		if text := plain(t, args...); !strings.Contains(text, "were removed by") {
			t.Errorf("%v: %s", args, text)
		}
	}
	s.as("design", func() {
		if again := must[taskReply](t, "design", "send", task.Version); again.Created || again.Task.ID != task.ID || again.Task.State != handoff.StateDone {
			t.Errorf("sent again: %+v", again)
		}
	})
}

// The results of a pruned task are gone, but the approval still names the one it was for.
func TestPrunedTaskNamesTheApprovedResult(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(checkedDesign)
	approved := s.submitted(task).ID
	s.as("design", func() { must[recoverReply](t, "task", "approve", approved) })
	must[struct{}](t, "prune", "run", must[previewReply](t, "prune", "preview", "--older", "0d").Plan)

	got := must[struct {
		Results  []handoff.Result
		Approved *handoff.ResultApproval
	}](t, "task", "show", task)
	if len(got.Results) != 0 || got.Approved == nil || got.Approved.Result != approved {
		t.Errorf("got %+v", got)
	}
	if text := plain(t, "task", "show", task); !strings.Contains(text, prunedNote) || !strings.Contains(text, "approved result "+approved) {
		t.Errorf("got %s", text)
	}
	if text := plain(t, "task", "history", task); !strings.Contains(text, prunedNote) {
		t.Errorf("got %s", text)
	}
}
