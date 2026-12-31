package handoffcli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

type compareReply struct {
	Diff handoff.ResultDiff `json:"diff"`
}

// process runs a command of a session in a process of its own with this text.
func (s *testServer) process(session, text string, args ...string) *background {
	s.t.Helper()
	b := s.prepare(append(args, "--json")...)
	b.cmd.Stdin = strings.NewReader(text)
	s.launch(session, b)
	return b
}

// data waits for the command, which has to succeed, and reads its answer.
func (b *background) data(data any) {
	b.t.Helper()
	code, r := b.end()
	if code != 0 {
		b.t.Fatalf("%v: exit %d, %+v", b.cmd.Args[1:], code, r.Error)
	}
	if err := json.Unmarshal(r.Data, data); err != nil {
		b.t.Fatal(err)
	}
}

func (s *testServer) submitted(task string) handoff.Result {
	s.t.Helper()
	var got submitReply
	s.process("impl", form(s.t, task), "task", "submit", task).data(&got)
	return got.Result
}

const revision = "- `a.go`: handle an empty list\x1b[1m\nTask is done"

// The whole way of a task, each command in a process of its own.
func TestTwoSessionsFromSendToApproval(t *testing.T) {
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	v := approved(t, checkedDesign)
	var sent taskReply
	s.process("design", "", "design", "send", v.ID).data(&sent)
	id := sent.Task.ID
	var got acceptReply
	s.process("impl", "", "task", "accept", id).data(&got)
	file := filepath.Join(repo, "a.go")
	if err := os.WriteFile(file, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := s.submitted(id)
	s.as("design", func() { refuse(t, 5, "the first one", "task", "compare", first.ID) })

	wait := s.start("impl", "task", "wait", id, "--timeout", "60s", "--json")
	time.Sleep(300 * time.Millisecond)
	wait.running()
	s.process("design", revision, "task", "revise", first.ID).data(&got)
	wait.data(&got)
	if got.Task.State != handoff.StateChangesRequested {
		t.Errorf("the wait ends with %s", got.Task.State)
	}
	s.as("impl", func() {
		if text := plain(t, "task", "show", id); !strings.Contains(text, "Changes requested for result "+first.ID) || !strings.Contains(text, "| - `a.go`: handle an empty list\\x1b[1m\n| Task is done\n") {
			t.Errorf("got %s", text)
		}
	})
	s.process("impl", "list\ntests", "task", "progress", id).data(&got)
	if got.Task.State != handoff.StateAccepted {
		t.Errorf("after the report: %s", got.Task.State)
	}

	if err := os.WriteFile(file, []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}
	var second submitReply
	s.process("impl", strings.Replace(form(t, id), "exit 1,", "exit 0,", 1), "task", "submit", id).data(&second)
	var diff compareReply
	s.process("design", "", "task", "compare", second.Result.ID).data(&diff)
	if d := diff.Diff; len(d.Files) != 1 || d.Files[0].Path != "a.go" || len(d.Tests) != 1 || d.Tests[0].Command != "go test" {
		t.Errorf("got %+v", d)
	}
	if text := plain(t, "task", "compare", second.Result.ID); !strings.Contains(text, "  a.go: added, now added\n") || !strings.Contains(text, "  go test: exit 1 at 20") || !strings.Contains(text, ", now exit 0 at 20") {
		t.Errorf("got %s", text)
	}

	before := tree(t, repo)
	wait = s.start("impl", "task", "wait", id, "--timeout", "60s", "--json")
	if code, r := s.process("design", "", "task", "approve", first.ID).end(); code != 6 || !strings.Contains(r.Error.Message, second.Result.ID) {
		t.Errorf("an old result: exit %d, %+v", code, r.Error)
	}
	s.process("design", "", "task", "approve", second.Result.ID).data(&got)
	wait.data(&got)
	if !reflect.DeepEqual(before, tree(t, repo)) {
		t.Error("the approval changed the checkout or the repository")
	}
	for _, session := range []string{"design", "impl", ""} {
		s.as(session, func() {
			if text := plain(t, "task", "show", id); !strings.Contains(text, "Task "+id+" is done") || !strings.Contains(text, "approved result "+second.Result.ID) {
				t.Errorf("%q sees %s", session, text)
			}
		})
	}
	if n := len(must[reviewsReply](t, "task", "reviews").Reviews); n != 0 {
		t.Errorf("%d to review", n)
	}
	if code, _ := s.process("impl", form(t, id), "task", "submit", id).end(); code != 6 {
		t.Errorf("a late result: exit %d", code)
	}
}

func TestReviewIsRefused(t *testing.T) {
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	id := s.started(checkedDesign)
	r := s.submitted(id).ID
	for _, verb := range []string{"revise", "approve", "compare"} {
		refuse(t, 2, "empty", "task", verb, "")
		refuse(t, 2, "name one result", "task", verb)
		refuse(t, 2, "name one result", "task", verb, r, r)
		refuse(t, 5, "", "task", verb, handoff.NewID())
		refuse(t, 5, "result", "task", verb, id)
	}
	for _, verb := range []string{"revise", "approve"} {
		refuseText(t, 4, "only the designer session", "task", verb, r)
		s.as("impl", func() { refuseText(t, 4, "only its designer", "task", verb, r) })
	}
	s.as("design", func() { refuseText(t, 2, "backticks", "task", "revise", r) }) // without a list
	must[linkReply](t, "link", "pause", l.ID)
	s.as("design", func() {
		if code, reply := say(t, revision, "task", "revise", r); code != 4 || !strings.Contains(reply.Error.Message, "paused") {
			t.Errorf("paused: exit %d, %+v", code, reply.Error)
		}
	})

	// Without its implementer a result can still be approved, but not sent back.
	s.tmux("kill-session", "-t", "=impl")
	s.as("design", func() {
		code, reply := say(t, revision, "task", "revise", r)
		if code != 4 || !strings.Contains(reply.Error.Message, "session impl has ended") || !strings.Contains(reply.Error.Message, "task assign "+id+" implementer") {
			t.Errorf("no implementer: exit %d, %+v", code, reply.Error)
		}
		if got := must[acceptReply](t, "task", "approve", r); got.Task.State != handoff.StateDone {
			t.Errorf("got %+v", got.Task)
		}
	})
}

func TestReviewTwiceAndOfADamagedTask(t *testing.T) {
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	id := s.started(checkedDesign)
	first := s.submitted(id).ID
	s.as("design", func() { mustSay(t, revision, "task", "revise", first) })
	second := s.submitted(id).ID
	s.as("design", func() {
		if code, r := say(t, revision, "task", "revise", first); code != 6 || !strings.Contains(r.Error.Message, second) {
			t.Errorf("an old result: exit %d, %+v", code, r.Error)
		}
		must[acceptReply](t, "task", "approve", second)
		size := logSize(t)
		must[acceptReply](t, "task", "approve", second)
		if logSize(t) != size {
			t.Error("the second approval wrote a record")
		}
	})

	id = s.started(strings.Replace(checkedDesign, "- A", "- C", 1))
	result := s.submitted(id).ID
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	task, _ := st.Task(id)
	damage(t, task.Events[1].ID) // the start
	s.as("design", func() {
		if code, r := say(t, revision, "task", "revise", result); code != 7 {
			t.Errorf("revise: exit %d, %+v", code, r.Error)
		}
		refuse(t, 7, id, "task", "approve", result)
	})
}

func TestResultForAnOlderDesign(t *testing.T) {
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	id := s.started(checkedDesign)
	r := s.submitted(id)
	newer := mustSave(t, strings.Replace(checkedDesign, "- A\n", "- A\n- C\n", 1), r.Version)
	must[versionReply](t, "design", "approve", newer.ID)
	s.as("design", func() {
		refuse(t, 4, "new conditions c3", "task", "approve", r.ID)
		refuse(t, 4, "task cancel "+id, "task", "approve", r.ID)
		text := plain(t, "task", "show", id)
		if !strings.Contains(text, "but "+newer.ID+" was approved since. Changes in the design:\nDone conditions:\n  + c3  C\n") {
			t.Errorf("got %s", text)
		}
	})
}

// An approval, a change request and the next result at once: the approval is for
// exactly the result it names, or it is a conflict.
func TestReviewRaces(t *testing.T) {
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	seen := map[handoff.TaskState]int{}
	for i := range 4 {
		id := s.started(strings.Replace(checkedDesign, "- A", "- A"+strings.Repeat("a", i+1), 1))
		first := s.submitted(id).ID
		text := form(t, id)
		// Whichever is started first tends to win.
		verbs := []string{"approve", "revise"}
		if i%2 == 1 {
			verbs = []string{"revise", "approve"}
		}
		won := 0
		var run []*background
		for _, verb := range verbs {
			run = append(run, s.process("design", revision, "task", verb, first))
		}
		for range 2 {
			run = append(run, s.process("impl", text, "task", "submit", id))
		}
		for n, b := range run {
			switch code, r := b.end(); code {
			case 0:
				if n < 2 {
					won++
				}
			case 6:
			default:
				t.Errorf("%v: exit %d, %+v", b.cmd.Args[1:], code, r.Error)
			}
		}
		st, err := projectStore(t).State()
		if err != nil {
			t.Fatal(err)
		}
		task, _ := st.Task(id)
		seen[task.State]++
		if done := task.State == handoff.StateDone; won != 1 || task.Damaged || done != (st.Approved(id) != nil) || done != (len(st.ChangeRequests(id)) == 0) {
			t.Errorf("%d reviews won, %+v", won, task)
		}
	}
	t.Log(seen)
}

// What the two sessions are told, as text, when questions are answered, when a
// result has nothing new and when the checkout moved on after it.
func TestWhatBothSidesAreTold(t *testing.T) {
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	id := s.started(checkedDesign)
	question := ""
	s.as("impl", func() {
		text := plainIn(t, "which one?", "task", "ask", id)
		m := regexp.MustCompile(`The question is (\w+)\.`).FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("got %s", text)
		}
		question = m[1]
	})
	s.as("design", func() {
		if text := plain(t, "inbox", "list"); !strings.Contains(text, question) {
			t.Errorf("not unread: %s", text)
		}
		plainIn(t, "the second one", "task", "answer", question)
		if text := plain(t, "inbox", "list"); strings.Contains(text, question) {
			t.Errorf("still unread: %s", text)
		}
	})
	s.as("impl", func() {
		if text := plain(t, "task", "wait", id); !strings.Contains(text, "Answer to question "+question) || !strings.Contains(text, "the second one") {
			t.Errorf("got %s", text)
		}
	})
	first := s.submitted(id)
	s.as("design", func() { plainIn(t, "- `.`: why?", "task", "revise", first.ID) })
	second := s.submitted(id)
	if !second.Unchanged {
		t.Errorf("got %+v", second)
	}
	gitRun(t, repo, "commit", "-q", "--allow-empty", "-m", "later")
	s.as("design", func() {
		if text := plain(t, "task", "show", id); !strings.Contains(text, "NOTHING HAS CHANGED") {
			t.Errorf("got %s", text)
		}
		refuse(t, 4, "--head ", "task", "approve", second.ID)
		refuse(t, 2, "", "task", "approve", second.ID, "--head", "")
		out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		head := strings.TrimSpace(string(out))
		if text := plain(t, "task", "approve", second.ID, "--head", head); !strings.Contains(text, "confirmed commit "+head) {
			t.Errorf("got %s", text)
		}
	})
}

// None of the commands changes the checkout or its .git. On the way, renamed and
// reverted files are compared, and changes are requested over a closed link.
func TestReviewChangesNothingInTheCheckout(t *testing.T) {
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("kept", "1")
	write("old", "1")
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "files")
	id := s.started(checkedDesign)
	unchanged := func(name string, run func()) {
		t.Helper()
		before := tree(t, repo)
		run()
		if !reflect.DeepEqual(before, tree(t, repo)) {
			t.Errorf("%s changed the checkout", name)
		}
	}
	write("kept", "2")
	var first, second handoff.Result
	unchanged("submit", func() { first = s.submitted(id) })
	s.as("design", func() {
		unchanged("revise", func() { plainIn(t, "- `kept`: --json prints twice", "task", "revise", first.ID) })
		if text := plain(t, "task", "show", id); !strings.Contains(text, "--json prints twice") {
			t.Errorf("got %s", text)
		}
	})
	write("kept", "1")
	if err := os.Rename(filepath.Join(repo, "old"), filepath.Join(repo, "new")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "update-index", "--assume-unchanged", "kept")
	unchanged("submit", func() { second = s.submitted(id) })
	s.as("design", func() {
		unchanged("the commands that read", func() {
			d := must[compareReply](t, "task", "compare", second.ID).Diff
			var names []string
			for _, f := range d.Files {
				names = append(names, f.Path)
			}
			if !reflect.DeepEqual(names, []string{"kept", "new", "old"}) || d.HiddenBefore != 0 || d.HiddenAfter != 1 {
				t.Errorf("got %q, %+v", names, d)
			}
			if text := plain(t, "task", "compare", second.ID); !strings.Contains(text, "0 files in the result before and 1 in this one") {
				t.Errorf("got %s", text)
			}
			plain(t, "task", "show", id)
			plain(t, "task", "reviews")
			plain(t, "task", "template", id)
		})
		must[linkReply](t, "link", "close", l.ID)
	})
	size := logSize(t)
	if code, _ := s.process("design", "- `kept`: x", "task", "revise", second.ID).end(); code != 4 || logSize(t) != size {
		t.Errorf("over a closed link: exit %d", code)
	}
	s.as("design", func() {
		unchanged("approve", func() { must[acceptReply](t, "task", "approve", second.ID) })
	})
}
