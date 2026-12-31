package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

func (o *office) git(args ...string) string {
	o.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", o.dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgSign=false"}, args...)...).CombinedOutput()
	if err != nil {
		o.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (o *office) write(name, text string) {
	o.t.Helper()
	check(o.t, os.MkdirAll(filepath.Dir(filepath.Join(o.dir, name)), 0o700))
	check(o.t, os.WriteFile(filepath.Join(o.dir, name), []byte(text), 0o600))
}

// repository is an office whose directory is in git.
func repository(t *testing.T) *office {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	o := newOffice(t)
	o.git("init", "-q", "-b", "main")
	for _, name := range []string{"a.go", "hidden.go", "notes.txt"} {
		o.write(name, "1\n")
	}
	o.git("add", ".")
	o.git("commit", "-qm", "first")
	o.write("a.go", "1b\n")
	o.git("commit", "-qam", "second")
	var err error
	o.store, err = handoff.Open(o.root, o.dir) // another project than without git
	check(t, err)
	check(t, o.store.Enable())
	return o
}

const reviewDesign = "# 결제 화면\n## Goal\n목표\n## Out of scope\nNone\n## Files to change\n- `a.go`\n- `many/`\n## Done conditions\n- 금액이 보인다\n- 오류가 보인다\n## Verification commands\n```\ngo test\ngo vet\nmake lint\n```\n"

// result submits a filled in form.
func (o *office) result(t handoff.Task, summary, tests, evidence string) handoff.Result {
	o.t.Helper()
	st, err := o.store.State()
	check(o.t, err)
	version, err := st.TaskVersion(t.ID)
	check(o.t, err)
	text := fmt.Sprintf("## Task\n- task: %s\n- design version: %s\n## Summary\n%s\n## Tests\n%s\n## Evidence\n%s\n", t.ID, version, summary, tests, evidence)
	form, err := st.ResultForm(t.ID)
	check(o.t, err)
	if head, _, ok := strings.Cut(form, "## Summary"); ok {
		text = head + text[strings.Index(text, "## Summary"):]
	}
	r, _, err := o.store.SubmitResult(context.Background(), handoff.SubmitInput{Task: t.ID, Server: testServer, By: t.Assignee, Dir: o.dir, Text: text})
	check(o.t, err)
	return r
}

// open shows the review of the only task of the designer.
func (o *office) open(width, height int) tea.Model {
	return press(o.model(width, height), "d", "w")
}

// all is the whole text of the document, without the breaks of its lines.
func all(m tea.Model) string {
	big, _ := m.Update(tea.WindowSizeMsg{Width: 400, Height: 2000})
	return screen(big)
}

func TestReviewShowsWhatNeedsALookBeforeAnApproval(t *testing.T) {
	o := repository(t)
	designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	task := o.task(o.link(designer, implementer), reviewDesign)
	lacks(t, screen(press(o.model(100, 30), "d")), "w:result")
	if m := o.open(100, 30); m.(Model).view != ViewDetail {
		t.Error("a review without a result was opened")
	}

	long := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	o.write("a.go", "2\n")
	o.write("notes.txt", "2\n")
	o.git("update-index", "--assume-unchanged", "hidden.go")
	o.write("hidden.go", "2\n")
	first := o.result(task, "금액을 보여 준다.\x1b]52;c;ZXZpbA==\x07", "- `go test`: exit 1, "+long+", two fail\n- `go vet`: not run", "- c1: `go test` shows it\n- c2: None")

	m := o.open(100, 34)
	contains(t, screen(m), "Result: 결제 화면", "It waits for the designer",
		"claude-dashboard handoff task approve "+first.ID, "claude-dashboard handoff task revise "+first.ID, "Look at this first",
		"! 1 command failed, as reported", "! 2 commands were not run or not reported", "! 1 test run is older than the last change of a file",
		"! 1 done condition has no evidence", "! 1 file is outside the paths of the design", "! 1 file is hidden")
	contains(t, all(m), "! go test: exit 1", "OLDER THAN THE LAST CHANGE OF A FILE (two fail)", "! go vet: not run", "! make lint: not reported",
		"c1  금액이 보인다", "evidence: `go test` shows it", "! c2  오류가 보인다: NO EVIDENCE",
		"Files changed since the start: 2", "! modified  notes.txt, OUTSIDE THE DESIGN", "  modified  a.go", "No other commit since", "The files are as submitted", "press r to compare again")
	lacks(t, all(m), "NOTHING HAS CHANGED", "later", "not compared:")
	safe(t, m)

	// A narrow terminal shows the same, on more lines.
	for _, width := range []int{20, 40} {
		narrow := o.open(width, 200)
		contains(t, strings.Join(strings.Fields(screen(narrow)), ""), "!1fileishidden", "OUTSIDETHEDESIGN", first.ID)
	}

	// Something new in the log is read again, without a key and once.
	_, err := o.store.RequestChanges(first.ID, testServer, designer, "- `a.go`: 통화가 없다\n")
	check(t, err)
	m, again := m.Update(o.loader.load(context.Background(), o.sessions))
	if again == nil {
		t.Fatal("the review was not read again")
	}
	if _, more := m.Update(o.loader.load(context.Background(), o.sessions)); more != nil {
		t.Error("it is read with every look")
	}
	m, _ = m.Update(again())
	contains(t, all(m), "does not wait for a review", "The task: changes")

	// The same files again, and then commits that the result does not have.
	second := o.result(task, "설명만 덧붙인다.", "- `go test`: exit 0, "+time.Now().UTC().Format(time.RFC3339)+"\n- `go vet`: not run\n- `make lint`: not run", "- c1: shown\n- c2: shown")
	o.git("commit", "-qam", "later \x1b[2J one")
	m = o.open(100, 34)
	contains(t, all(m), "NOTHING HAS CHANGED since the result before", "Compared with the result before, "+first.ID, "go test: exit 1", "What the designer asked for then", "통화가 없다",
		"1 later commit is not in the result", "! Now on commit "+o.git("rev-parse", "--short=12", "HEAD"), "! later: ")
	lacks(t, all(m), "command failed", "although the design names it")
	safe(t, m)
	for i := range laterCommits {
		o.git("commit", "-q", "--allow-empty", "-m", fmt.Sprint("more ", i))
	}
	contains(t, all(o.open(100, 34)), "There are more than 20 later commits", "later: ", "! and more")

	// Another version of the design was approved meanwhile.
	st, err := o.store.State()
	check(t, err)
	old, err := st.TaskVersion(task.ID)
	check(t, err)
	v, err := o.store.SaveDesign(handoff.DesignInput{Previous: old, From: designer, Dir: o.dir, Body: reviewDesign + "\n더\n"})
	check(t, err)
	_, err = o.store.ApproveDesign(v.ID, handoff.Party{Role: handoff.RoleUser}, false)
	check(t, err)
	contains(t, all(o.open(100, 34)), "so this result cannot be approved", second.ID)
}

func TestReviewOfAnApprovedResult(t *testing.T) {
	o := repository(t)
	designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	task := o.task(o.link(designer, implementer), reviewDesign)
	o.write("a.go", "2\n")
	now := time.Now().Add(time.Second).UTC().Format(time.RFC3339)
	r := o.result(task, "done", "- `go test`: exit 0, "+now+"\n- `go vet`: exit 0, "+now+"\n- `make lint`: exit 0, "+now, "- c1: shown\n- c2: shown")
	contains(t, screen(o.open(100, 34)), "Nothing stands out. What the implementer reports was not checked.")
	_, _, err := o.store.ApproveResult(context.Background(), handoff.ApproveInput{Result: r.ID, By: designer})
	check(t, err)
	text := all(o.open(100, 34))
	contains(t, text, "The designer approved result "+r.ID)
	lacks(t, text, "task approve", "task revise")
}

func TestReviewOutsideGitAndOfAResultThatCannotBeRead(t *testing.T) {
	o := newOffice(t)
	designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	task := o.task(o.link(designer, implementer), reviewDesign)
	o.result(task, "done", "None", "- c1: shown\n- c2: shown")
	m := o.open(100, 34)
	contains(t, screen(m), "! The changed files are not known: the work was started or submitted outside git")
	contains(t, all(m), "--head none")
	lacks(t, all(m), "Submitted on")

	o = newOffice(t)
	designer, implementer = o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	o.submit(o.task(o.link(designer, implementer), reviewDesign)) // without data
	m = o.open(100, 34)
	contains(t, screen(m), "cannot be read")
	lacks(t, screen(m), "secret text", "task approve")
}

func TestLongReviewScrollsAndIsNotReadInTheUpdate(t *testing.T) {
	o := repository(t)
	designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	task := o.task(o.link(designer, implementer), reviewDesign)
	for i := range 300 {
		o.write(fmt.Sprintf("many/파일-%03d.go", i), "x")
	}
	o.result(task, "many", "None", "- c1: None\n- c2: None")

	var m tea.Model = press(o.model(60, 20), "d")
	m, read := m.Update(key("w"))
	contains(t, screen(m), "Reading the result...")
	late := read()
	m = press(m, "esc")
	m, _ = m.Update(late)
	if m.(Model).view != ViewDetail {
		t.Error("a result that came late opened the view again")
	}
	m = press(m, "v")
	m, _ = m.Update(late)
	if got := m.(Model).doc.Doc.Name; got != "design" {
		t.Errorf("a result that came late replaced the design with the %s", got)
	}
	m = press(m, "esc", "w")
	lacks(t, screen(m), "파일-000.go")
	if !strings.Contains(all(m), "파일-000.go") || !strings.Contains(all(m), "파일-299.go") {
		t.Error("files are missing")
	}
	contains(t, screen(press(m, "end")), "The checkout since the result")
}

func TestCommitsSince(t *testing.T) {
	o := repository(t)
	head := o.git("rev-parse", "HEAD")
	if got, _, err := commitsSince(context.Background(), o.dir, "", head); err != nil || len(got) != 2 {
		t.Errorf("without a commit before: %q, %v", got, err)
	}
	for _, since := range []string{"--output=x", strings.Repeat("a", 40)} {
		if got, _, err := commitsSince(context.Background(), o.dir, since, head); err == nil {
			t.Errorf("%s: %q", since, got)
		}
	}
}

// What the view says about an approval is what the approval then does.
func TestReviewAgreesWithTheApproval(t *testing.T) {
	const ok, confirm, refused = "ok", "confirm", "refused"
	for name, c := range map[string]struct {
		change func(*office)
		want   string
		says   []string
	}{
		"nothing changed": {func(*office) {}, ok, []string{"The files are as submitted"}},
		"uncommitted change": {func(o *office) { o.write("a.go", "3\n"); o.write("new\x1b.go", "1\n") }, refused,
			[]string{"! 2 files changed since the result and not in a new commit", "! changed since: a.go", `! changed since: new\x1b.go`}},
		"later commit": {func(o *office) { o.git("commit", "-qam", "as submitted") }, confirm, []string{"! 1 later commit is not in the result", "The files are as submitted"}},
		"later commit with another content": {func(o *office) { o.write("a.go", "3\n"); o.git("commit", "-qam", "other") }, confirm,
			[]string{"! 1 later commit", "! differs on the commit that is checked out now: a.go", "! 1 file differs from the result"}},
		"reset back": {func(o *office) { o.git("reset", "-q", "--hard", "HEAD~1") }, confirm,
			[]string{"! The checkout is on another commit than the result", "! differs on the commit that is checked out now: a.go"}},
		"later commit and uncommitted change": {func(o *office) { o.git("commit", "-qam", "x"); o.write("a.go", "4\n") }, refused, []string{"! changed since: a.go", "! 1 later commit"}},
		"hidden file": {func(o *office) { o.git("update-index", "--assume-unchanged", "hidden.go"); o.write("hidden.go", "2\n") }, confirm,
			[]string{"! Files cannot be compared with the result: files that git is told not to look at"}},
		"no repository": {func(o *office) { check(o.t, os.Rename(filepath.Join(o.dir, ".git"), filepath.Join(o.dir, "gone"))) }, confirm,
			[]string{"! Files cannot be compared with the result: the checkout is gone or cannot be read"}},
		"git fails": {func(o *office) { o.write(".git/index", "broken") }, "", []string{"! It is not known what changed since the result", "Whether it can be approved now is not known"}},
		"newer design": {func(o *office) {
			st, err := o.store.State()
			check(o.t, err)
			old, err := st.TaskVersion(st.Tasks()[0].ID)
			check(o.t, err)
			v, err := o.store.SaveDesign(handoff.DesignInput{Previous: old, From: st.Tasks()[0].Designer, Dir: o.dir, Body: reviewDesign + "\nx\n"})
			check(o.t, err)
			_, err = o.store.ApproveDesign(v.ID, handoff.Party{Role: handoff.RoleUser}, false)
			check(o.t, err)
		}, refused, []string{"An approval is refused now", "! A newer version of the design was approved since", "claude-dashboard handoff design diff "}},
	} {
		t.Run(name, func(t *testing.T) {
			o := repository(t)
			designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
			task := o.task(o.link(designer, implementer), reviewDesign)
			o.write("a.go", "2\n")
			r := o.result(task, "done", "None", "- c1: shown\n- c2: shown")
			m := o.model(100, 40) // it knows the log, so a checkout that is gone does no harm
			c.change(o)
			before, err := o.store.State()
			check(t, err)
			m = o.lookIfThere(m)
			text := all(press(m, "d", "w"))
			contains(t, text, append(c.says, "task revise "+r.ID)...)
			safe(t, m)
			if name == "reset back" {
				lacks(t, text, "later")
			}
			if after, err := o.store.State(); err != nil || len(after.Records) != len(before.Records) {
				t.Errorf("the view wrote something: %v", err)
			}

			command, head := "", ""
			for _, line := range strings.Split(text, "\n") {
				if line = strings.TrimSpace(line); strings.HasPrefix(line, "claude-dashboard handoff task approve ") {
					command = line
					_, head, _ = strings.Cut(line, " --head ")
				}
			}
			approve := func(head string) error {
				_, _, err := o.store.ApproveResult(context.Background(), handoff.ApproveInput{Result: r.ID, By: designer, Head: head})
				return err
			}
			plain := approve("")
			switch c.want {
			case ok:
				if command == "" || head != "" || plain != nil {
					t.Errorf("%q, but the approval says %v", command, plain)
				}
			case confirm:
				if head == "" || plain == nil || approve(head) != nil {
					t.Errorf("%q, but the approval says %v", command, plain)
				}
			case refused:
				if command != "" || plain == nil || approve(o.git("rev-parse", "HEAD")) == nil {
					t.Errorf("%q, but the approval says %v", command, plain)
				}
			default:
				if plain == nil {
					t.Error("the approval worked")
				}
			}
		})
	}
}

// lookIfThere is look, unless the repository is gone: then nothing new can be read.
func (o *office) lookIfThere(m tea.Model) tea.Model {
	if _, err := os.Stat(filepath.Join(o.dir, ".git")); err != nil {
		return m
	}
	return o.look(m)
}

func TestReviewIsComparedAgainOnAKeyOnly(t *testing.T) {
	o := repository(t)
	designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
	link := o.link(designer, implementer)
	task := o.task(link, reviewDesign)
	o.write("a.go", "2\n")
	o.result(task, "done", "None", "- c1: shown\n- c2: shown")
	m := o.open(100, 40)
	contains(t, screen(m), "r:compare again")
	o.write("a.go", "3\n")
	o.message(link, designer, implementer, "about something else")
	m, cmd := m.Update(o.loader.load(context.Background(), o.sessions))
	if cmd != nil {
		t.Error("a look at the log started a comparison")
	}
	lacks(t, all(m), "changed since: a.go")

	m, first := m.Update(key("r"))
	if _, second := m.Update(key("r")); first == nil || second != nil {
		t.Fatal("not one comparison at a time")
	}
	m, _ = m.Update(first())
	contains(t, all(m), "changed since: a.go")
	if _, again := m.Update(key("r")); again == nil {
		t.Error("the key works only once")
	}
}

// twoResults is a designer with two tasks that both wait for a review. It returns
// slices, since Go 1.24 and 1.25 on arm64 lose an array of links that is indexed with
// a variable: it shares its place on the stack with a temporary value, as in
// https://go.dev/issue/84367.
func twoResults(t *testing.T) (o *office, links []handoff.Link, results []handoff.Result) {
	o = repository(t)
	designer := o.hire("cd-design", handoff.RoleDesigner)
	for i := range 2 {
		l := o.link(designer, o.hire(fmt.Sprint("cd-impl", i), handoff.RoleImplementer))
		links = append(links, l)
		results = append(results, o.result(o.task(l, reviewDesign), "done", "None", "- c1: shown\n- c2: shown"))
	}
	return o, links, results
}

func TestReviewNeverSwitchesToAnotherTask(t *testing.T) {
	o, links, results := twoResults(t)
	m := o.open(120, 40)
	mine, other := 0, 1
	if strings.Contains(all(m), results[1].ID) {
		mine, other = 1, 0
	}
	contains(t, all(m), "task approve "+results[mine].ID)
	m, running := m.Update(key("r"))
	_, err := o.store.CloseLink(links[mine].ID, testServer, handoff.Party{Role: handoff.RoleUser})
	check(t, err)

	ended := func(m tea.Model) {
		t.Helper()
		contains(t, all(m), "This is no longer up to date", "Result "+results[mine].ID, "The checkout since the result")
		lacks(t, all(m), "handoff task", results[other].ID)
	}
	m, again := m.Update(o.loader.load(context.Background(), o.sessions))
	if again != nil {
		t.Error("another result is read")
	}
	ended(m)
	m, _ = m.Update(running())
	ended(m) // the answer came late
	m, again = m.Update(key("r"))
	if again != nil {
		t.Error("the key reads another result")
	}
	ended(m)

	// The detail view does not choose another task either.
	m = press(m, "esc")
	contains(t, screen(m), "the chosen task or link is gone", "↑/↓:choose")
	for _, k := range []string{"v", "a", "w", "p"} {
		if got := press(m, k).(Model); got.view != ViewDetail || got.viewed != "cd-design" {
			t.Errorf("%s acts on another task", k)
		}
	}
	contains(t, all(press(m, "j", "w")), "task approve "+results[other].ID)
}

func TestViewsOfASessionThatEndedShowNoOtherOne(t *testing.T) {
	o, _, _ := twoResults(t)
	rest := SessionsMsg{Sessions: o.sessions[1:]}

	m, _ := press(o.model(120, 40), "d").Update(rest)
	if m.(Model).view != ViewDashboard {
		t.Errorf("the detail view shows another session:\n%s", screen(m))
	}
	contains(t, screen(m), `session "cd-design" has ended`)

	m, _ = o.open(120, 40).Update(rest)
	m, again := m.Update(key("r")) // before the next look at the log
	if again != nil {
		t.Error("the key reads the result of another session")
	}
	contains(t, all(m), "This is no longer up to date")
	lacks(t, all(m), "handoff task")
	if m = press(m, "esc"); m.(Model).view != ViewDashboard {
		t.Errorf("the way back leads to another session:\n%s", screen(m))
	}

	// It is read again when the session is back.
	m, _ = o.open(120, 40).Update(rest)
	m, _ = m.Update(key("r"))
	m, _ = m.Update(SessionsMsg{Sessions: o.sessions})
	m, back := m.Update(o.loader.load(context.Background(), o.sessions))
	if back == nil {
		t.Fatal("not read again")
	}
	m, _ = m.Update(back())
	contains(t, all(m), "handoff task approve")
}
