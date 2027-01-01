package cli

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/handoff"
)

const flowDesign = "# Greeting\n\n## Goal\n\nThe program prints a greeting.\n\n## Out of scope\n\nNone\n\n" +
	"## Files to change\n\n- `main.go`\n\n## Done conditions\n\n- It prints a greeting.\n\n" +
	"## Verification commands\n\n```sh\ngo run main.go\n```\n"

// flow is a pair that goes through one task with the commands of the guides.
type flow struct {
	*pair
	impl    string // the checkout of the implementer
	task    string
	tmuxLog string // before the first command
	screens string
}

// newFlow starts a pair in a repository, with a worktree of its own for the
// implementer if that is wanted.
func newFlow(t *testing.T, worktree bool) *flow {
	t.Helper()
	s := newSandbox(t)
	f := &flow{pair: &pair{sandbox: s}, impl: s.work}
	f.git(s.work, "init", "-q")
	f.edit(s.work, "package main\n")
	f.git(s.work, "add", ".")
	f.git(s.work, "commit", "-q", "-m", "first")
	var options []string
	if worktree {
		f.impl = filepath.Join(filepath.Dir(s.work), "app-impl")
		f.git(s.work, "worktree", "add", "-q", f.impl, "-b", "impl")
		options = []string{"--path", f.impl}
	}
	f.pair = s.pair(options...)
	f.tmuxLog, f.screens = f.log(), f.panes()
	return f
}

func (f *flow) git(dir string, args ...string) string {
	f.t.Helper()
	// Without maintenance: "commit" leaves it running in the background, where it
	// still changes .git, and do would blame that on this program.
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	trace := filepath.Join(f.t.TempDir(), "trace")
	cmd.Env = append(slices.Clone(f.env), "GIT_TRACE="+trace)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	if started, err := os.ReadFile(trace); err != nil || strings.Contains(string(started), "git maintenance") || strings.Contains(string(started), "git gc") {
		f.t.Fatalf("git %q left something running: %v\n%s", args, err, started)
	}
	return strings.TrimSpace(string(out))
}

// edit is work on the file of the design.
func (f *flow) edit(dir, text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *flow) log() string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.home, "tmux.log"))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f *flow) panes() string {
	f.t.Helper()
	var all string
	for _, name := range []string{"cd-design", "cd-impl"} {
		text, err := f.tmux("capture-pane", "-p", "-t", "="+name+":")
		if err != nil {
			f.t.Fatalf("%v: %s", err, text)
		}
		all += text + "\n"
	}
	return all
}

// files returns the mode, time and content of everything in both checkouts and in
// .git.
func (f *flow) files() map[string]string {
	f.t.Helper()
	files := map[string]string{}
	for _, dir := range slices.Compact([]string{f.work, f.impl}) {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			text := info.Mode().String() + info.ModTime().String()
			if info.Mode().IsRegular() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				text += string(data)
			}
			files[path] = text
			return nil
		})
		if err != nil {
			f.t.Fatal(err)
		}
	}
	return files
}

// do runs a command that has to succeed and to leave both checkouts alone.
func (f *flow) do(who seat, v any, stdin string, args ...string) {
	f.t.Helper()
	before := f.files()
	who.must(f.t, v, stdin, args...)
	if !maps.Equal(before, f.files()) {
		f.t.Errorf("%q changed a checkout", args)
	}
}

// send brings the design to the implementer, who starts the work.
func (f *flow) send() {
	f.t.Helper()
	var saved struct{ Version handoff.DesignVersion }
	f.do(f.designer, &saved, flowDesign, "design", "save")
	// Nobody tells the designer that the user has approved: its wait ends.
	ready := make(chan reply, 1)
	go func() { ready <- f.designer.handoff("", "design", "wait", saved.Version.ID, "--timeout", "5m") }()
	f.do(f.user, nil, "", "design", "approve", saved.Version.ID)
	next := "agent9s handoff design preview " + saved.Version.ID
	if r := <-ready; r.Code != 0 || !strings.Contains(r.Stdout, next) {
		f.t.Fatalf("the wait for the approval: %+v", r)
	}
	f.do(f.designer, nil, "", "design", "preview", saved.Version.ID)
	waiting := f.wait()
	f.do(f.designer, nil, "", "design", "send", saved.Version.ID)
	var sent struct{ Tasks []struct{ ID string } }
	waiting(&sent)
	if len(sent.Tasks) != 1 {
		f.t.Fatalf("got %+v", sent)
	}
	f.task = sent.Tasks[0].ID
	f.do(f.implementer, nil, "", "task", "show", f.task)
	f.do(f.implementer, nil, "", "task", "accept", f.task)
}

// wait lets the implementer wait while the designer goes on. The function that it
// returns reads what the wait brought.
func (f *flow) wait(task ...string) func(v any) {
	f.t.Helper()
	args := append(append([]string{"--json", "task", "wait"}, task...), "--timeout", "5m")
	done := make(chan reply, 1)
	go func() { done <- f.implementer.handoff("", args...) }()
	return func(v any) {
		f.t.Helper()
		r := <-done
		answer := struct{ Data any }{v}
		if err := json.Unmarshal([]byte(r.Stdout), &answer); r.Code != 0 || err != nil {
			f.t.Fatalf("%q: exit %d, %v\n%s%s", args, r.Code, err, r.Stdout, r.Stderr)
		}
	}
}

// next is step 4 of the designer: wait, look at each record and mark it as read,
// until one of this kind is there, which has to have this text.
func (f *flow) next(kind, text string) string {
	f.t.Helper()
	for {
		var inbox struct{ Records []struct{ ID, Kind string } }
		f.do(f.designer, &inbox, "", "inbox", "wait", "--timeout", "5m")
		for _, r := range inbox.Records {
			var shown struct{ Record handoff.Record }
			f.do(f.designer, &shown, "", "inbox", "show", r.ID)
			if r.Kind == kind {
				if !strings.Contains(shown.Record.Body, text) {
					f.t.Errorf("%s has not the text %q: %q", kind, text, shown.Record.Body)
				}
				return r.ID
			}
			f.do(f.designer, nil, "", "inbox", "ack", r.ID)
		}
	}
}

var (
	notRun     = regexp.MustCompile("(`go run main.go`): not run")
	noSummary  = "## Summary\n"
	noEvidence = "- c1:"
)

// submit hands in the work with the form, and returns what the designer finds.
func (f *flow) submit(summary string) string {
	f.t.Helper()
	form := f.implementer.handoff("", "task", "template", f.task).Stdout
	text := notRun.ReplaceAllString(form, "$1: exit 0, "+time.Now().UTC().Format(time.RFC3339))
	text = strings.Replace(text, noSummary, noSummary+"\n"+summary+"\n", 1)
	text = strings.Replace(text, noEvidence, noEvidence+" `go run main.go` prints it", 1)
	if text == form || !strings.Contains(text, summary) || notRun.MatchString(text) {
		f.t.Fatalf("the form is different:\n%s", form)
	}
	f.do(f.implementer, nil, text, "task", "submit", f.task)
	id := f.next(handoff.KindTaskSubmit, summary)
	var open struct{ Reviews []struct{ Result string } }
	f.do(f.designer, &open, "", "task", "reviews")
	if len(open.Reviews) != 1 || open.Reviews[0].Result != id {
		f.t.Errorf("result %s is not the one to review: %+v", id, open)
	}
	return id
}

type shown struct {
	Task struct {
		State     handoff.TaskState
		Questions []handoff.Question
		Progress  []handoff.Progress
	}
	Version  handoff.DesignVersion
	Results  []handoff.Result
	Requests []handoff.ChangeRequest `json:"change_requests"`
	Approved *handoff.ResultApproval
	Events   []handoff.Event
}

// finish checks that both sides show the same end and the same history, and that
// nothing went into a pane.
func (f *flow) finish(result string) shown {
	f.t.Helper()
	var sides [2]shown
	for i, who := range []seat{f.designer, f.implementer} {
		f.do(who, &sides[i], "", "task", "show", f.task)
		f.do(who, &sides[i], "", "task", "history", f.task)
		texts := who.handoff("", "task", "show", f.task).Stdout
		if !strings.Contains(texts, "The designer approved result "+result) {
			f.t.Errorf("side %d:\n%s", i, texts)
		}
	}
	a, b := sides[0], sides[1]
	one, _ := json.Marshal(a)
	two, _ := json.Marshal(b)
	if string(one) != string(two) {
		f.t.Errorf("the sides differ:\n%s\n%s", one, two)
	}
	if a.Task.State != handoff.StateDone || a.Approved == nil || a.Approved.Result != result || a.Approved.Version != a.Version.ID || len(a.Events) == 0 {
		f.t.Fatalf("got %s", one)
	}
	if last := a.Events[len(a.Events)-1]; last.ID == "" || last.Kind != handoff.KindTaskApprove || last.After != handoff.StateDone {
		f.t.Errorf("the last event is %+v", last)
	}

	calls := strings.TrimPrefix(f.log(), f.tmuxLog)
	for _, verb := range []string{"send-keys", "paste-buffer", "set-buffer", "load-buffer", "respawn", "pipe-pane", "display-popup"} {
		if strings.Contains(calls, "["+verb) {
			f.t.Errorf("tmux %s was called:\n%s", verb, calls)
		}
	}
	if calls == "" || f.panes() != f.screens {
		f.t.Errorf("a pane changed, or no command asked tmux:\n%s", f.panes())
	}
	return a
}

func kinds(events []handoff.Event) []string {
	var out []string
	for _, e := range events {
		out = append(out, strings.TrimPrefix(e.Kind, "task."))
	}
	return out
}

// From the design to the approval, in one directory.
func TestFlowFromDesignToApproval(t *testing.T) {
	t.Parallel()
	f := newFlow(t, false)
	f.send()
	f.edit(f.impl, "package main\n\nfunc main() { println(\"hello\") }\n")
	result := f.submit("Prints hello.")
	waiting := f.wait(f.task)
	f.do(f.designer, nil, "", "task", "show", f.task)
	f.do(f.designer, nil, "", "task", "approve", result)
	waiting(nil)
	end := f.finish(result)
	if got := kinds(end.Events); !slices.Equal(got, []string{"task", "accept", "submit", "approve"}) || len(end.Results) != 1 || end.Results[0].Summary != "Prints hello." {
		t.Errorf("got %q, %+v", got, end.Results)
	}

	// The last step of the implementer: only what told it that this task is done is read.
	guide := f.implementer.handoff("", "guide", "implementer").Stdout
	_, over, _ := strings.Cut(guide, "## 6. After the review")
	over, _, _ = strings.Cut(over, "\n## ")
	for _, want := range []string{"handoff inbox list", "`task.approve`", "handoff inbox show", "handoff inbox ack", "Leave every other record"} {
		if !strings.Contains(over, want) {
			t.Errorf("the guide lacks %q:\n%s", want, over)
		}
	}
	// Another task comes in meanwhile.
	var saved struct{ Version handoff.DesignVersion }
	var sent struct{ Task struct{ ID string } }
	f.do(f.designer, &saved, flowDesign, "design", "save")
	f.do(f.user, nil, "", "design", "approve", saved.Version.ID)
	f.do(f.designer, &sent, "", "design", "send", saved.Version.ID)
	unread := func() (out []string) {
		var inbox struct {
			Records []struct{ ID, Kind, Task string }
		}
		f.do(f.implementer, &inbox, "", "inbox", "list")
		for _, r := range inbox.Records {
			out = append(out, r.Kind+" "+r.Task)
			if r.Kind == handoff.KindTaskApprove && r.Task == f.task {
				f.do(f.implementer, nil, "", "inbox", "show", r.ID)
				f.do(f.implementer, nil, "", "inbox", "ack", r.ID)
			}
		}
		return out
	}
	next := handoff.KindTask + " " + sent.Task.ID
	if got := unread(); !slices.Equal(got, []string{handoff.KindTaskApprove + " " + f.task, next}) {
		t.Errorf("unread before: %q", got)
	}
	if got := unread(); !slices.Equal(got, []string{next}) {
		t.Errorf("unread after: %q", got)
	}
}

// A question, a result that is sent back and a second one that is approved, with a
// worktree for each session.
func TestFlowWithAQuestionAndRework(t *testing.T) {
	t.Parallel()
	f := newFlow(t, true)
	f.send()
	f.do(f.implementer, nil, "hello or Hello?", "task", "ask", f.task)
	waiting := f.wait(f.task)
	question := f.next(handoff.KindTaskQuestion, "hello or Hello?")
	f.do(f.designer, nil, "hello", "task", "answer", question)
	var answered struct{ Replies []handoff.Reply }
	waiting(&answered)
	if len(answered.Replies) != 1 || answered.Replies[0].Text != "hello" || answered.Replies[0].ReplyTo != question {
		t.Errorf("got %+v", answered)
	}

	f.edit(f.impl, "package main\n\nfunc main() { println(\"hello\") }\n")
	f.git(f.impl, "commit", "-q", "-a", "-m", "greeting")
	first := f.submit("Prints hello.")
	waiting = f.wait(f.task)
	const rework = "- `main.go`: say what main does\n"
	f.do(f.designer, nil, rework, "task", "revise", first)
	var sentBack struct{ Replies []handoff.Reply }
	waiting(&sentBack)
	if len(sentBack.Replies) != 1 || sentBack.Replies[0].ReplyTo != first || sentBack.Replies[0].Text != rework {
		t.Errorf("got %+v", sentBack)
	}

	f.do(f.implementer, nil, "going on\n\n- the comment", "task", "progress", f.task)
	f.edit(f.impl, "package main\n\n// main greets.\nfunc main() { println(\"hello\") }\n")
	f.git(f.impl, "commit", "-q", "-a", "-m", "comment")
	second := f.submit("Says what main does.")
	var compared struct{ Diff handoff.ResultDiff }
	f.do(f.designer, &compared, "", "task", "compare", second)
	if d := compared.Diff; d.From != first || d.To != second || len(d.Files) != 1 || d.Files[0].Path != "main.go" {
		t.Errorf("got %+v", d)
	}
	waiting = f.wait(f.task)
	f.do(f.designer, nil, "", "task", "approve", second)
	waiting(nil)

	end := f.finish(second)
	if got := kinds(end.Events); !slices.Equal(got, []string{"task", "accept", "question", "answer", "submit", "changes", "progress", "submit", "approve"}) {
		t.Errorf("got %q", got)
	}
	if len(end.Results) != 2 || end.Results[0].ID != first || end.Results[1].ID != second || len(end.Requests) != 1 || end.Requests[0].Result != first {
		t.Fatalf("got %+v, %+v", end.Results, end.Requests)
	}
	if r := end.Requests[0]; r.Body != rework || !slices.Equal(r.Files, []handoff.RequestedChange{{Path: "main.go", Reason: "say what main does"}}) {
		t.Errorf("the change request is %+v", r)
	}
	if q := end.Task.Questions; len(q) != 1 || q[0].ID != question || q[0].Text != "hello or Hello?" || q[0].Answer == nil || q[0].Answer.Text != "hello" {
		t.Errorf("the questions are %+v", q)
	}
	if p := end.Task.Progress; len(p) != 1 || p[0].Step != "going on" || p[0].Left != "- the comment" {
		t.Errorf("the progress is %+v", p)
	}
	for i, summary := range []string{"Prints hello.", "Says what main does."} {
		if r := end.Results[i]; r.Summary != summary || len(r.Evidence) != 1 || r.Evidence[0].Text != "`go run main.go` prints it" {
			t.Errorf("result %d is %+v", i+1, r)
		}
	}
	for _, r := range end.Results {
		if r.Version != end.Version.ID || r.Git == nil || r.Git.Commit == f.git(f.work, "rev-parse", "HEAD") {
			t.Errorf("got %+v", r)
		}
	}
	if end.Approved.Commit != f.git(f.impl, "rev-parse", "HEAD") {
		t.Errorf("approved %+v", end.Approved)
	}
}
