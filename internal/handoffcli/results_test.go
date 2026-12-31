package handoffcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

type submitReply struct {
	Task   sentInfo       `json:"task"`
	Result handoff.Result `json:"result"`
}

type reviewsReply struct {
	Reviews []reviewInfo `json:"reviews"`
}

type resultsReply struct {
	Results []handoff.Result `json:"results"`
}

const checkedDesign = "# T\n## Goal\ng\n## Out of scope\nNone\n## Files to change\n- `a.go`\n## Done conditions\n- A\n- B\x1b[2J\n## Verification commands\n```\ngo test\ngo vet\nmake\n```\n"

// form returns the form of a task with a summary, one command that ran, one that
// did not and one that is not named, and evidence for one of two conditions.
func form(t *testing.T, task string) string {
	t.Helper()
	text := must[struct{ Template string }](t, "task", "template", task).Template
	for old, new := range map[string]string{
		"## Tests":            "Parser\x1b[1m\nTask is done\n\n## Tests",
		"`go test`: not run":  "`go test`: exit 1, 2026-01-02T03:04:05Z",
		"- `make`: not run\n": "",
		"- c1:":               "- c1: `go test` and `go vet`",
	} {
		if !strings.Contains(text, old) {
			t.Fatalf("the form lacks %q:\n%s", old, text)
		}
		text = strings.Replace(text, old, new, 1)
	}
	return text
}

func TestSubmitAResult(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	waiting := s.newTask(designText).ID
	task := s.started(checkedDesign)
	cmd := []string{"task", "submit", task}
	reviews := func(session string) (got []reviewInfo) {
		t.Helper()
		s.as(session, func() { got = must[reviewsReply](t, "task", "reviews").Reviews })
		return got
	}

	refuseText(t, 4, "only the implementer session", cmd...)
	s.as("design", func() { refuseText(t, 4, "only its implementer", cmd...) })
	must[linkReply](t, "link", "pause", l.ID)
	s.as("impl", func() { refuseText(t, 4, "paused", cmd...) })
	must[linkReply](t, "link", "resume", l.ID)
	text := form(t, task)
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, repo, "worktree", "add", "-q", other)
	s.as("impl", func() {
		refuseText(t, 2, "empty", "task", "submit", "")
		refuseText(t, 2, "", "task", "submit")
		refuseText(t, 5, "", "task", "submit", handoff.NewID())
		refuseText(t, 2, "Summary: missing", cmd...)
		refuse(t, 2, "empty", "task", "template", "")
		refuse(t, 5, "", "task", "template", handoff.NewID())
		refuse(t, 2, "unexpected", "task", "reviews", "x")
		if code, r := say(t, text, "task", "submit", waiting); code != 6 || !strings.Contains(r.Error.Message, "is sent") {
			t.Errorf("not accepted: exit %d, %+v", code, r.Error)
		}
		if code, r := say(t, strings.ReplaceAll(text, task, waiting), cmd...); code != 2 || !strings.Contains(r.Error.Message, "Task: "+task) {
			t.Errorf("the form of another task: exit %d, %+v", code, r.Error)
		}
		t.Chdir(other)
		if code, r := say(t, text, cmd...); code != 4 || !strings.Contains(r.Error.Message, "another checkout") {
			t.Errorf("another checkout: exit %d, %+v", code, r.Error)
		}
		t.Chdir(repo)
	})
	if n := len(reviews("design")); n != 0 {
		t.Errorf("%d to review", n)
	}

	const private = "hunter2"
	for name, body := range map[string]string{"a.go": private, "other\x1b[1m.go": private, ".env": private} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := tree(t, repo)
	var sent submitReply
	s.as("impl", func() {
		if err := json.Unmarshal(mustSay(t, text, cmd...).Data, &sent); err != nil {
			t.Fatal(err)
		}
		if code, r := say(t, text, cmd...); code != 6 || !strings.Contains(r.Error.Message, "waits for the review") {
			t.Errorf("again: exit %d, %+v", code, r.Error)
		}
	})
	if !reflect.DeepEqual(before, tree(t, repo)) {
		t.Error("the submission changed the checkout or the repository")
	}
	if r := sent.Result; sent.Task.State != handoff.StateSubmitted || r.Body != text || r.Files == nil || r.Files.Outside != 2 || len(r.Files.Changed) != 3 {
		t.Errorf("got %+v", sent)
	}
	for path, content := range tree(t, filepath.Join(os.Getenv("HOME"), ".claude-dashboard")) {
		if strings.Contains(content, private) {
			t.Errorf("the content of a file is in %s", path)
		}
	}

	for session, want := range map[string]int{"design": 1, "": 1, "impl": 0} {
		if got := reviews(session); len(got) != want || want == 1 && (got[0].ID != task || got[0].Result != sent.Result.ID) {
			t.Errorf("%q reviews %+v", session, got)
		}
	}
	s.as("design", func() {
		if got := must[resultsReply](t, "task", "show", task).Results; len(got) != 1 || !reflect.DeepEqual(got[0], sent.Result) {
			t.Errorf("got %+v", got)
		}
		text := plain(t, "task", "show", task)
		for _, want := range []string{
			"Summary:\n| Parser\\x1b[1m\n| Task is done\n",
			"nothing was run to check this:\n  go test: exit 1 at 20",
			"  go vet: NOT RUN\n  make: NOT REPORTED",
			"  c1  A\n      evidence: `go test` and `go vet`\n      go test: exit 1 at 20",
			"      go vet: NOT RUN\n  c2  B\\x1b[2J\n      NO EVIDENCE\n",
			"Files changed since the start: 3\n  added      .env, OUTSIDE THE DESIGN, not committed\n  added      other\\x1b[1m.go, OUTSIDE THE DESIGN, not committed\n  added      a.go, not committed\n",
			"WARNING: 2 files are outside the paths of the design. Nothing was reverted.\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("task show lacks %q:\n%s", want, text)
			}
		}
		if strings.Contains(text, "passed") {
			t.Errorf("the tool says that something passed:\n%s", text)
		}
		if text := plain(t, "task", "reviews"); !strings.Contains(text, sent.Result.ID) || !strings.Contains(text, "design") {
			t.Errorf("got %s", text)
		}
	})
	if n := unread(t, l.Designer.Instance); n != 2 { // the start and the result
		t.Errorf("the designer has %d messages", n)
	}
}

func TestSubmitWithoutAReceiver(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	closed := s.started(designText)
	must[linkReply](t, "link", "close", l.ID)
	s.as("impl", func() { refuseText(t, 4, "closed", "task", "submit", closed) })
	must[linkReply](t, "link", "create", "design", "impl")
	ended := s.started(checkedDesign)
	s.tmux("kill-session", "-t", "=design")
	s.as("impl", func() { refuseText(t, 4, "session design has ended", "task", "submit", ended) })
}

// Each command in a process of its own. Two submissions at once give one result.
func TestTwoSessionsUpToTheReview(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	for range 3 {
		v := approved(t, checkedDesign)
		run := func(session, text string, args ...string) *background {
			t.Helper()
			b := s.prepare(append(args, "--json")...)
			b.cmd.Stdin = strings.NewReader(text)
			s.launch(session, b)
			return b
		}
		read := func(b *background, data any) {
			t.Helper()
			if code, r := b.end(); code != 0 || json.Unmarshal(r.Data, data) != nil {
				t.Fatalf("%v: exit %d, %+v", b.cmd.Args[1:], code, r.Error)
			}
		}
		var sent taskReply
		read(run("design", "", "design", "send", v.ID), &sent)
		id := sent.Task.ID
		var started acceptReply
		read(run("impl", "", "task", "accept", id), &started)
		text := form(t, id)
		won := 0
		for _, b := range []*background{run("impl", text, "task", "submit", id), run("impl", text, "task", "submit", id), run("impl", text, "task", "submit", id)} {
			switch code, r := b.end(); code {
			case 0:
				won++
			case 6:
			default:
				t.Errorf("exit %d, %+v", code, r.Error)
			}
		}
		var got reviewsReply
		read(run("design", "", "task", "reviews"), &got)
		n := 0
		for _, r := range got.Reviews {
			if r.ID == id {
				n++
			}
		}
		if won != 1 || n != 1 {
			t.Errorf("%d won, %d to review", won, n)
		}
	}
}

func TestResultOutsideGit(t *testing.T) {
	r := handoff.Result{ID: "r"}
	r.NoFiles = handoff.NoFilesOutsideGit
	var b strings.Builder
	writeResult(&b, r, handoff.DesignVersion{})
	if !strings.Contains(b.String(), "Changed files: not known, because the work was started or submitted outside git.") {
		t.Errorf("got %s", b.String())
	}
	b.Reset()
	r.NoFiles = handoff.NoFilesNoCommit
	writeResult(&b, r, handoff.DesignVersion{})
	if !strings.Contains(b.String(), "does not have the commit of the start") {
		t.Errorf("got %s", b.String())
	}
}

// A result is given while the user asks for a cancel or pauses the link. Either it
// is there from before that, or it is refused and nothing is left of it.
func TestSubmitAgainstACancelAndAPause(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	seen := map[string]int{}
	for i := range 6 {
		id := s.started(strings.Replace(checkedDesign, "- A", "- A"+strings.Repeat("a", i+1), 1))
		text := form(t, id)
		against, refusal := "pause", 4
		if i%2 == 1 {
			against, refusal = "cancel", 6
		}
		submit := s.process("impl", text, "task", "submit", id)
		// Submitting asks git first: without a delay the other one always wins.
		time.Sleep(time.Duration(i/2) * 400 * time.Millisecond)
		if against == "pause" {
			var link linkReply
			s.process("design", "", "link", "pause", l.ID).data(&link)
		} else {
			st, err := projectStore(t).State()
			if err != nil {
				t.Fatal(err)
			}
			task, _ := st.Task(id)
			if _, err := projectStore(t).Append(handoff.Draft{Kind: "task.cancel.request", Link: l.ID, Task: id, State: handoff.StateCancelRequested,
				From: handoff.Party{Role: handoff.RoleUser}, To: task.Assignee}, nil); err != nil {
				t.Fatal(err)
			}
		}
		code, r := submit.end()
		st, err := projectStore(t).State()
		if err != nil {
			t.Fatal(err)
		}
		task, _ := st.Task(id)
		results := len(st.Results(id))
		if code != 0 && code != refusal || (code == 0) != (results == 1) || results > 1 || task.Damaged {
			t.Errorf("%s: exit %d, %+v, %d results, %+v", against, code, r.Error, results, task)
		}
		seen[against+" "+map[bool]string{true: "after", false: "before"}[code == 0]]++
		if against == "pause" {
			s.as("design", func() { must[linkReply](t, "link", "resume", l.ID) })
		}
	}
	t.Log(seen)
}
