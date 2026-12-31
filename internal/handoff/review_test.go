package handoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// submittedTask returns a store with a task that has a result.
func submittedTask(t *testing.T) (*Store, Link, DesignInput, Task, Result) {
	t.Helper()
	s, l, in, task := startedTask(t)
	r, task, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	return s, l, in, task, r
}

func approve(s *Store, result string, by Party, head string) (Task, error) {
	t, _, err := s.ApproveResult(context.Background(), ApproveInput{Result: result, By: by, Head: head})
	return t, err
}

const changesText = "Please:\n\n- `a`: handle an\n  empty list\n- `.` - run gofmt\n"

func TestReadChangeRequest(t *testing.T) {
	got, err := readChangeRequest(changesText)
	if err != nil || !slices.Equal(got, []RequestedChange{{"a", "handle an empty list"}, {".", "run gofmt"}}) {
		t.Errorf("got %+v, %v", got, err)
	}
	for body, want := range map[string]string{
		"":                             "write a list item",
		"secret":                       "write a list item",
		"- secret":                     "backticks",
		"- `a`":                        "reason is missing",
		"- `a`: ":                      "reason is missing",
		"- `../secret`: x":             "leaves the repository",
		"- `/secret`: x":               "not relative",
		"- `a`: secret\n- `.git/x`: x": "line 2: the path is inside .git",
		"\xff":                         "UTF-8",
		strings.Repeat("x", maxForm+1): "larger",
	} {
		if _, err := readChangeRequest(body); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%.20q: %v, want %q", body, err, want)
		}
	}
}

func TestRequestChanges(t *testing.T) {
	s, l, in, task, first := submittedTask(t)
	ask := func(result string, by Party) error {
		_, err := s.RequestChanges(result, l.Server, by, changesText)
		return err
	}
	for name, tc := range map[string]struct {
		result string
		by     Party
		want   error
	}{
		"implementer":   {first.ID, l.Implementer, ErrRefused},
		"user":          {first.ID, user, ErrRefused},
		"not a result":  {task.ID, l.Designer, ErrNotFound},
		"not a record":  {NewID(), l.Designer, ErrNotFound},
		"other session": {first.ID, Party{ID: NewID(), Role: RoleDesigner}, ErrRefused},
	} {
		if err := ask(tc.result, tc.by); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	unread := func(id string) bool {
		return slices.ContainsFunc(mustState(t, s).Unread(l.Designer.ID), func(r Record) bool { return r.ID == id })
	}
	if !unread(first.ID) {
		t.Error("the result is not among the unread records")
	}
	if err := ask(first.ID, l.Designer); err != nil {
		t.Fatal(err)
	}
	if unread(first.ID) {
		t.Error("the result is unread after the answer to it")
	}
	st := mustState(t, s)
	got := st.ChangeRequests(task.ID)
	if now, _ := st.Task(task.ID); now.State != StateChangesRequested || len(got) != 1 || got[0].Result != first.ID || len(got[0].Files) != 2 || got[0].Body != changesText {
		t.Errorf("%s, %+v", now.State, got)
	}
	if err := ask(first.ID, l.Designer); !errors.Is(err, ErrConflict) {
		t.Errorf("asked twice: %v", err)
	}
	if _, err := approve(s, first.ID, l.Designer, ""); !errors.Is(err, ErrConflict) {
		t.Errorf("approved after the request: %v", err)
	}

	// The next report takes up the work, and only that one changes the state.
	for _, want := range []TaskState{StateAccepted, StateAccepted} {
		if got, err := s.ReportProgress(task.ID, l.Server, l.Implementer, "gofmt\ntests"); err != nil || got.State != want {
			t.Errorf("progress: %s, %v", got.State, err)
		}
	}
	second, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	// A late answer to the first result must not hit the second one.
	if err := ask(first.ID, l.Designer); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), second.ID) {
		t.Errorf("changes for an old result: %v", err)
	}
	if _, err := approve(s, first.ID, l.Designer, ""); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), second.ID) {
		t.Errorf("approval of an old result: %v", err)
	}
	if now, _ := mustState(t, s).Task(task.ID); now.State != StateSubmitted || now.Result != second.ID || !unread(second.ID) {
		t.Errorf("got %+v", now)
	}
}

func TestApproveAResult(t *testing.T) {
	s, l, in, task, r := submittedTask(t)
	for _, by := range []Party{l.Implementer, user, {ID: NewID(), Role: RoleDesigner}, {ID: l.Designer.ID, Role: RoleImplementer}} {
		if _, err := approve(s, r.ID, by, ""); !errors.Is(err, ErrRefused) {
			t.Errorf("by %+v: %v", by, err)
		}
	}
	// The implementer is not needed any more, and so the link neither.
	if _, err := s.CloseLink(l.ID, l.Server, user); err != nil {
		t.Fatal(err)
	}
	before := files(t, in.Dir)
	for range 2 {
		got, err := approve(s, r.ID, l.Designer, "")
		if err != nil || got.State != StateDone {
			t.Fatalf("%s, %v", got.State, err)
		}
	}
	if files(t, in.Dir) != before {
		t.Error("the approval changed the checkout or the repository")
	}
	st := mustState(t, s)
	if st.Approved(task.ID) == nil || *st.Approved(task.ID) != (ResultApproval{Result: r.ID, Version: r.Version, Commit: headOf(t, in.Dir), Submitted: headOf(t, in.Dir)}) || len(st.Reviews("")) != 0 || slices.ContainsFunc(st.Unread(l.Designer.ID), func(u Record) bool { return u.ID == r.ID }) {
		t.Errorf("approved %+v, %+v", st.Approved(task.ID), st.Reviews(""))
	}
	if n := len(st.Records); st.Records[n-1].Kind != KindTaskApprove || st.Records[n-2].Kind == KindTaskApprove || st.Records[n-1].To != l.Implementer {
		t.Errorf("got %+v", st.Records[n-1])
	}
	if _, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID)); !errors.Is(err, ErrConflict) {
		t.Errorf("a late result: %v", err)
	}
}

// An approval is for what was submitted and nothing later.
func TestApproveWhatWasSubmitted(t *testing.T) {
	s, l, in, task := startedTask(t)
	write(t, "1", in.Dir, "a")
	write(t, "1", in.Dir, "x.key")
	r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	old := headOf(t, in.Dir)
	submitted := old
	refused := func(head string, kind error, want ...string) {
		t.Helper()
		_, err := approve(s, r.ID, l.Designer, head)
		if !errors.Is(err, kind) {
			t.Fatalf("got %v, want %v", err, kind)
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%v lacks %q", err, w)
			}
		}
	}
	write(t, "2", in.Dir, "a")
	write(t, "2", in.Dir, "later")
	refused("", ErrRefused, `"a", "later"`, "ask for changes")
	refused(old, ErrRefused, `"a", "later"`)
	if err := os.Remove(filepath.Join(in.Dir, "later")); err != nil {
		t.Fatal(err)
	}
	git(t, in.Dir, "add", "a")
	git(t, in.Dir, "commit", "-q", "-m", "other content")
	head := headOf(t, in.Dir)
	refused("", ErrRefused, old, head, `different: "a"`, "--head "+head)
	refused(old, ErrConflict)
	write(t, "3", in.Dir, "a")
	refused(head, ErrRefused, `"a"`)
	write(t, "1", in.Dir, "a")
	git(t, in.Dir, "commit", "-q", "-a", "-m", "what was submitted")
	head = headOf(t, in.Dir)
	refused("", ErrRefused, "with the same files")
	if _, err := approve(s, r.ID, l.Designer, head); err != nil {
		t.Fatal(err)
	}
	if got := mustState(t, s).Approved(task.ID); got == nil || *got != (ResultApproval{Result: r.ID, Version: r.Version, Commit: head, Submitted: submitted, Confirmed: true, NoHash: true}) {
		t.Errorf("got %+v", got)
	}
}

// A list that has no room for all files still notices a change of the others.
func TestApproveWithFilesThatAreNotListed(t *testing.T) {
	s, l, in, task := startedTask(t)
	last := ""
	for i := range 1500 {
		last = fmt.Sprintf("%04d%s", i, strings.Repeat("x", 200))
		write(t, "1", in.Dir, last)
	}
	give := func() Result {
		t.Helper()
		r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
		if err != nil {
			t.Fatal(err)
		}
		if r.Files.NotListed == 0 {
			t.Fatal("all files are listed")
		}
		return r
	}
	r := give()
	write(t, "2", in.Dir, last)
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "so: \"a file that is not listed\";") {
		t.Errorf("got %v", err)
	}
	write(t, "1", in.Dir, last)
	if _, err := approve(s, r.ID, l.Designer, ""); err != nil {
		t.Error(err)
	}
}

// Whatever cannot be compared is never approved without a word.
func TestApproveWhatCannotBeCompared(t *testing.T) {
	type state struct {
		s     *Store
		l     Link
		in    DesignInput
		r     Result
		first string // the commit of the result
	}
	const other = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	drop := func(t *testing.T, st state) { // the commit of the start
		git(t, st.in.Dir, "checkout", "-q", "--orphan", "new")
		git(t, st.in.Dir, "commit", "-q", "--allow-empty", "-m", "new")
		git(t, st.in.Dir, "branch", "-D", "-q", "main")
		git(t, st.in.Dir, "reflog", "expire", "--expire=now", "--all")
		git(t, st.in.Dir, "gc", "-q", "--prune=now")
	}
	for name, c := range map[string]struct {
		change func(*testing.T, state)
		same   bool // the commit
		why    string
		code   string
	}{
		"start is gone": {drop, false, "the commit of the start", NoFilesNoCommit},
		"no checkout": {func(t *testing.T, st state) {
			if err := os.Rename(st.in.Dir, st.in.Dir+".gone"); err != nil {
				t.Fatal(err)
			}
		}, true, "gone or cannot be read", "no_checkout"},
		"no repository": {func(t *testing.T, st state) {
			if err := os.Rename(filepath.Join(st.in.Dir, ".git"), st.in.Dir+".git.gone"); err != nil {
				t.Fatal(err)
			}
		}, true, "gone or cannot be read", "no_checkout"},
		"other files hidden": {func(t *testing.T, st state) {
			git(t, st.in.Dir, "update-index", "--no-skip-worktree", "hidden")
			git(t, st.in.Dir, "update-index", "--skip-worktree", "tracked")
			write(t, "2", st.in.Dir, "tracked")
		}, true, "assume-unchanged", "hidden_files"},
		"hidden file changed": {func(t *testing.T, st state) {
			write(t, "2", st.in.Dir, "hidden")
		}, true, "assume-unchanged", "hidden_files"},
		"hidden since": {func(t *testing.T, st state) {
			git(t, st.in.Dir, "update-index", "--assume-unchanged", "tracked")
		}, true, "assume-unchanged", "hidden_files"},
	} {
		t.Run(name, func(t *testing.T) {
			s, l, in, task := sentDesign(t)
			write(t, "1", in.Dir, "tracked")
			git(t, in.Dir, "branch", "-M", "main")
			write(t, "1", in.Dir, "hidden")
			git(t, in.Dir, "add", "tracked", "hidden")
			git(t, in.Dir, "commit", "-q", "-m", "x")
			git(t, in.Dir, "update-index", "--skip-worktree", "hidden")
			// Both are from before the start, so they are in no list.
			_, err := s.AcceptTask(context.Background(), AcceptInput{Task: task.ID, Server: l.Server, By: l.Implementer, Dir: in.Dir, Head: headOf(t, in.Dir)})
			if err != nil {
				t.Fatal(err)
			}
			r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
			if err != nil {
				t.Fatal(err)
			}
			st := state{s, l, in, r, headOf(t, in.Dir)}
			c.change(t, st)
			shown := st.first
			if !c.same {
				shown = headOf(t, in.Dir)
			}
			_, err = approve(s, r.ID, l.Designer, "")
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), c.why) || !strings.Contains(err.Error(), "--head "+shown) {
				t.Errorf("without --head: %v", err)
			}
			if _, err := approve(s, r.ID, l.Designer, other); !errors.Is(err, ErrConflict) {
				t.Errorf("another --head: %v", err)
			}
			if _, err := approve(s, r.ID, l.Designer, shown); err != nil {
				t.Fatal(err)
			}
			want := ResultApproval{Result: r.ID, Version: r.Version, Commit: shown, Submitted: st.first, Confirmed: !c.same, Unknown: c.code, ConfirmedUnknown: true}
			if got := mustState(t, s).Approved(task.ID); got == nil || *got != want {
				t.Errorf("got %+v", got)
			}
		})
	}
}

// The names and contents say nothing about a hidden file without a hash.
func TestApproveWithAHiddenSecret(t *testing.T) {
	s, l, in, task := startedTask(t)
	write(t, "1", in.Dir, "x.key")
	git(t, in.Dir, "add", "x.key")
	git(t, in.Dir, "commit", "-q", "-m", "x")
	git(t, in.Dir, "update-index", "--skip-worktree", "x.key")
	r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrRefused) {
		t.Errorf("got %v", err)
	}
	if _, err := approve(s, r.ID, l.Designer, headOf(t, in.Dir)); err != nil {
		t.Error(err)
	}
}

// Git calls the file deleted and ignores it, but it is there and changes.
func TestApproveWithAFileOnlyOutOfTheIndex(t *testing.T) {
	s, l, in, task := startedTask(t)
	write(t, "1", in.Dir, "a")
	git(t, in.Dir, "add", "a")
	git(t, in.Dir, "commit", "-q", "-m", "x")
	git(t, in.Dir, "rm", "-q", "--cached", "a")
	write(t, "a\n", in.Dir, ".git", "info", "exclude")
	r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(r.Files.Changed); n != 1 || !r.Files.Changed[0].Kept || r.Files.Changed[0].Hash != hashOf("1") {
		t.Fatalf("got %+v", r.Files.Changed)
	}
	write(t, "2", in.Dir, "a")
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `"a"`) || strings.Contains(err.Error(), "moved away") {
		t.Errorf("got %v", err)
	}
	write(t, "1", in.Dir, "a")
	write(t, "x", in.Dir, "build.out")
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `moved away or ignored in git instead: "build.out"`) {
		t.Errorf("got %v", err)
	}
	if err := os.Remove(filepath.Join(in.Dir, "build.out")); err != nil {
		t.Fatal(err)
	}
	if _, err := approve(s, r.ID, l.Designer, ""); err != nil {
		t.Error(err)
	}
}

func TestApproveWhenGitFails(t *testing.T) {
	s, l, in, task, r := submittedTask(t)
	write(t, "broken", in.Dir, ".git", "index")
	for _, head := range []string{"", headOf(t, in.Dir)} {
		if _, err := approve(s, r.ID, l.Designer, head); err == nil {
			t.Errorf("approved with %q", head)
		}
	}
	if got, _ := mustState(t, s).Task(task.ID); got.State != StateSubmitted {
		t.Errorf("got %s", got.State)
	}
}

// A project without git has no commit to name.
func TestApproveOutsideGit(t *testing.T) {
	dir := t.TempDir()
	s := openAt(t, filepath.Join(t.TempDir(), "handoff"), dir)
	if err := s.Enable(); err != nil {
		t.Fatal(err)
	}
	v := mustSave(t, s, DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"A"})})
	if _, err := s.ApproveDesign(v.ID, user, false); err != nil {
		t.Fatal(err)
	}
	l := mustLink(t, s)
	task, _, err := s.SendDesign(v.ID, l.ID, l.Server, l.Designer, l.Implementer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accept(s, task.ID, l.Server, l.Implementer, dir); err != nil {
		t.Fatal(err)
	}
	r, _, err := submit(s, l, l.Implementer, task.ID, dir, filledForm(t, s, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "--head none") {
		t.Errorf("got %v", err)
	}
	if _, err := approve(s, r.ID, l.Designer, NoCommit); err != nil {
		t.Error(err)
	}
	if got := mustState(t, s).Approved(task.ID); got == nil || *got != (ResultApproval{Result: r.ID, Version: r.Version, Unknown: NoFilesOutsideGit, ConfirmedUnknown: true}) {
		t.Errorf("got %+v", got)
	}
}

// A result that cannot be read is not passed over.
func TestCompareNextToADamagedResult(t *testing.T) {
	s, l, in, task, one := submittedTask(t)
	again := func() Result {
		t.Helper()
		enter(t, s, l, task.ID, StateChangesRequested, l.Designer, l.Implementer)
		r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	two, three := again(), again()
	for _, c := range []struct{ damaged, compared, fine string }{{one.ID, two.ID, three.ID}, {two.ID, three.ID, ""}} {
		files, err := filepath.Glob(filepath.Join(s.dir, "log", "*"+c.damaged+"*"))
		if err != nil || len(files) != 1 {
			t.Fatalf("%q, %v", files, err)
		}
		old, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(files[0], []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		st := mustState(t, s)
		if _, err := st.CompareResult(c.compared); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), filepath.Base(files[0])) {
			t.Errorf("got %v", err)
		}
		if c.fine != "" {
			if _, err := st.CompareResult(c.fine); err != nil {
				t.Error(err)
			}
		}
		if err := os.WriteFile(files[0], old, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReasonKeepsItsDash(t *testing.T) {
	if got, err := readChangeRequest("- `a`: --json prints twice"); err != nil || len(got) != 1 || got[0].Reason != "--json prints twice" {
		t.Errorf("got %+v, %v", got, err)
	}
	for rest, want := range map[string]string{": --json prints twice": "--json prints twice", " - --json": "--json", " --json twice": "--json twice", " — why": "why", ":": "", " -": "", ": - x": "- x"} {
		if got := withoutSeparator(rest); got != want {
			t.Errorf("%q: got %q", rest, got)
		}
	}
}

func TestApproveWithHiddenFiles(t *testing.T) {
	s, l, in, task := startedTask(t)
	write(t, "1", in.Dir, "hidden")
	git(t, in.Dir, "add", "hidden")
	git(t, in.Dir, "commit", "-q", "-m", "x")
	git(t, in.Dir, "update-index", "--skip-worktree", "hidden")
	r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := approve(s, r.ID, l.Designer, ""); err != nil {
		t.Fatal(err)
	}
	if got := mustState(t, s).Approved(task.ID); got == nil || got.Unknown != "" {
		t.Errorf("got %+v", got)
	}
}

func TestApproveWithoutTheCheckout(t *testing.T) {
	s, l, in, _, r := submittedTask(t)
	head := headOf(t, in.Dir)
	if err := os.Rename(in.Dir, in.Dir+".gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "--head "+head) {
		t.Errorf("got %v", err)
	}
	if got, err := approve(s, r.ID, l.Designer, head); err != nil || got.State != StateDone {
		t.Errorf("%s, %v", got.State, err)
	}
}

func TestUnchangedResultAndOldTests(t *testing.T) {
	s, l, in, task := startedTask(t)
	write(t, "1", in.Dir, "a")
	give := func(when time.Time) Result {
		t.Helper()
		text := strings.Replace(filledForm(t, s, task.ID), "`go test ./...`: not run", "`go test ./...`: exit 0, "+when.UTC().Format(time.RFC3339), 1)
		r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, text)
		if err != nil {
			t.Fatal(err)
		}
		if all := mustState(t, s).Results(task.ID); !reflect.DeepEqual(all[len(all)-1], r) {
			t.Errorf("read again: %+v", all)
		}
		enter(t, s, l, task.ID, StateChangesRequested, l.Designer, l.Implementer)
		return r
	}
	now := time.Now()
	if r := give(now); r.Unchanged || r.Tests[0].Older {
		t.Errorf("got %+v", r)
	}
	if r := give(now.Add(-time.Hour)); !r.Unchanged || !r.Tests[0].Older {
		t.Errorf("the same again: %+v", r)
	}
	write(t, "2", in.Dir, "a")
	if r := give(now); r.Unchanged {
		t.Errorf("another file: %+v", r)
	}
	git(t, in.Dir, "commit", "-q", "--allow-empty", "-m", "x")
	if r := give(now); r.Unchanged {
		t.Errorf("another commit: %+v", r)
	}
}

func TestAnsweredRecordsAreRead(t *testing.T) {
	s, l, _, task := startedTask(t)
	unread := func() (kinds []string) {
		for _, r := range mustState(t, s).Unread(l.Designer.ID) {
			if r.Kind != KindTaskAccept {
				kinds = append(kinds, r.Kind)
			}
		}
		return kinds
	}
	ask := func(text string) string {
		t.Helper()
		id, _, err := s.AskQuestion(task.ID, l.Server, l.Implementer, text)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	one, two := ask("one"), ask("two")
	for i, q := range []string{one, two} {
		if n := len(unread()); n != 2-i {
			t.Errorf("%d unread questions", n)
		}
		if _, err := s.AnswerQuestion(q, l.Server, l.Designer, "yes"); err != nil {
			t.Fatal(err)
		}
	}
	if got := mustState(t, s).Replies(task.ID); len(got) != 2 || got[0].ReplyTo != one || got[1].Text != "yes" {
		t.Errorf("replies: %+v", got)
	}
	if _, err := s.ReportBlocker(task.ID, l.Server, l.Implementer, "a\nb"); err != nil {
		t.Fatal(err)
	}
	if got := unread(); !slices.Equal(got, []string{KindTaskBlock}) || len(mustState(t, s).Replies(task.ID)) != 0 {
		t.Errorf("got %q", got)
	}
	if _, err := s.ResolveBlocker(task.ID, l.Server, l.Designer, "done"); err != nil {
		t.Fatal(err)
	}
	if got := mustState(t, s).Replies(task.ID); len(unread()) != 0 || len(got) != 1 || got[0].Text != "done" {
		t.Errorf("got %q, %+v", unread(), got)
	}
}

// The task belongs to whoever has it now, not to the sessions of its first link.
func TestReviewByANewDesigner(t *testing.T) {
	s, l, _, task, r := submittedTask(t)
	ends := testEnds()
	ends.Designer.ID, ends.Implementer = NewID(), l.Implementer
	next, _, err := s.CreateLink(user, ends)
	if err != nil {
		t.Fatal(err)
	}
	mustAppend(t, s, assign(task.ID, next.ID, next.Designer))
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrRefused) {
		t.Errorf("the old designer: %v", err)
	}
	if got, err := approve(s, r.ID, next.Designer, ""); err != nil || got.State != StateDone {
		t.Errorf("the new designer: %s, %v", got.State, err)
	}
}

func TestResultForAnOutdatedDesign(t *testing.T) {
	s, l, in, task, r := submittedTask(t)
	in.Previous = r.Version
	in.Body = designBody("secret goal", []string{"a", "secret path"}, []string{"secret condition"})
	draft := mustSave(t, s, in)
	if d, err := mustState(t, s).Outdated(r.Version); d != nil || err != nil {
		t.Errorf("a draft counts: %+v, %v", d, err)
	}
	if _, err := s.ApproveDesign(draft.ID, user, false); err != nil {
		t.Fatal(err)
	}
	_, err := approve(s, r.ID, l.Designer, "")
	if !errors.Is(err, ErrRefused) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("got %v", err)
	}
	for _, want := range []string{r.Version, draft.ID, "another goal", "new conditions c2", "removed conditions c1", "1 paths added and 0 removed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	st := mustState(t, s)
	if d, err := st.Outdated(r.Version); err != nil || d == nil || d.To != draft.ID || d.Goal == nil {
		t.Errorf("got %+v, %v", d, err)
	}
	if now, _ := st.Task(task.ID); now.State != StateSubmitted {
		t.Errorf("the task is %s", now.State)
	}

	// What approved the newer version cannot be read.
	corrupt(t, s, st.Records[len(st.Records)-1].ID)
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "as a new design") {
		t.Errorf("a damaged approval: %v", err)
	}
}

// A newer version was approved, but this program reads its text in another way.
func TestResultWhenTheNewerDesignCannotBeUsed(t *testing.T) {
	s, l, _, _, r := submittedTask(t)
	newer := mustAppend(t, s, Draft{Kind: KindDesign, From: l.Designer, ReplyTo: r.Version, Body: "x", Data: []byte(`{"version":2,"digest":"x"}`)})
	if d, err := mustState(t, s).Outdated(r.Version); d != nil || err != nil {
		t.Errorf("not approved: %+v, %v", d, err)
	}
	mustAppend(t, s, Draft{Kind: KindApproval, From: user, ReplyTo: newer.ID, Data: []byte("{}")})
	if _, err := approve(s, r.ID, l.Designer, ""); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), newer.ID) {
		t.Errorf("got %v", err)
	}
}

// The rules hold for the log too, whoever wrote it.
func TestReviewRecords(t *testing.T) {
	s, l, _, task, r := submittedTask(t)
	for name, tc := range map[string]struct {
		kind, result string
		state        TaskState
		want         error
	}{
		"approval without the end": {KindTaskApprove, r.ID, StateChangesRequested, ErrRefused},
		"request that ends it":     {KindTaskChanges, r.ID, StateDone, ErrRefused},
		"approval of the task":     {KindTaskApprove, task.ID, StateDone, ErrConflict},
	} {
		d := Draft{Kind: tc.kind, Link: l.ID, Task: task.ID, State: tc.state, From: l.Designer, To: l.Implementer, ReplyTo: tc.result}
		if _, err := s.Append(d, nil); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCompareResults(t *testing.T) {
	at := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	run := func(command string, code int, h int) TestRun {
		return TestRun{Command: command, Run: &ExitedAt{code, at.Add(time.Duration(h) * time.Hour)}}
	}
	file := func(path string, state ChangeState, hash string) ResultFile {
		return ResultFile{Path: path, State: state, Hash: hash}
	}
	a, b := Result{ID: "a"}, Result{ID: "b"}
	a.Tests = []TestRun{run("same", 0, 0), run("fixed", 1, 0), {Command: "now run"}, {Command: "never"}, run("gone", 0, 0)}
	b.Tests = []TestRun{run("same", 0, 1), run("fixed", 0, 1), run("now run", 0, 1), {Command: "never"}, run("new", 0, 1)}
	a.Files = &ResultFiles{Changed: []ResultFile{file("same", ChangeModified, "1"), file("more", ChangeModified, "1"), file("undone", ChangeModified, "1"),
		file("deleted", ChangeDeleted, ""), file("back", ChangeDeleted, ""), file("secret", ChangeModified, "")}, Earlier: []ResultFile{file("old", ChangeModified, "1"), file("old same", ChangeUntracked, "1")}}
	b.Files = &ResultFiles{Changed: []ResultFile{file("same", ChangeModified, "1"), file("more", ChangeModified, "2"), file("new", ChangeAdded, "1"),
		file("deleted", ChangeDeleted, ""), file("back", ChangeModified, "1"), file("secret", ChangeModified, ""), file("old", ChangeModified, "2")}, Earlier: []ResultFile{file("old same", ChangeUntracked, "1")}}
	d := diffResults(a, b)
	var names, commands []string
	for _, f := range d.Files {
		names = append(names, f.Path)
		if f.Unknown != (f.Path == "secret") || (f.Before == nil) != (f.Path == "new") || (f.After == nil) != (f.Path == "undone") {
			t.Errorf("got %+v", f)
		}
	}
	for _, c := range d.Tests {
		commands = append(commands, c.Command)
	}
	if !slices.Equal(names, []string{"back", "more", "new", "old", "secret", "undone"}) || !slices.Equal(commands, []string{"fixed", "now run", "new", "gone"}) {
		t.Errorf("got %q and %q", names, commands)
	}
	if d.NotListed || d.OtherStart || d.NoFiles != "" {
		t.Errorf("got %+v", d)
	}
	b.Files.NotListed, b.Start = 1, "other"
	if d := diffResults(a, b); !d.NotListed || !d.OtherStart {
		t.Errorf("got %+v", d)
	}
	b.Files, b.NoFiles = nil, NoFilesOutsideGit
	if d := diffResults(a, b); d.NoFiles != NoFilesOutsideGit || len(d.Files) != 0 {
		t.Errorf("got %+v", d)
	}
}

// The implementer that has started goes on with progress or a result, and does not
// start a second time.
func TestAcceptAgainAfterAChangeRequest(t *testing.T) {
	s, l, in, task, r := submittedTask(t)
	if _, err := s.RequestChanges(r.ID, l.Server, l.Designer, changesText); err != nil {
		t.Fatal(err)
	}
	if _, err := accept(s, task.ID, l.Server, l.Implementer, in.Dir); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "has task") {
		t.Errorf("got %v", err)
	}
	if _, err := s.Append(Draft{Kind: KindTaskAccept, Link: l.ID, Task: task.ID, State: StateAccepted, From: l.Implementer, To: l.Designer}, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("got %v", err)
	}
}

// Each field of the lists takes part in the comparison, or is named here with the
// reason why it does not. A new field fails until one of the two is decided.
func TestEveryFieldIsCompared(t *testing.T) {
	ignored := map[string]string{
		"ResultFiles.Base":           "comes from the start, which is compared",
		"ResultFiles.Changed":        "Digest stands for it",
		"ResultFiles.Earlier":        "Digest stands for it",
		"ResultFiles.NotListed":      "depends on the room only",
		"ResultFiles.Outside":        "comes from the names and the design",
		"ResultFiles.EarlierUnknown": "comes from the start",
		"ResultFiles.LastChange":     "a time without a change is none",
		"ResultFiles.Filters":        "comes from the settings and the names",
		"ResultFiles.hiddenNoHash":   "is not stored; the approval asks for it",
		"ResultFile.Secret":          "comes from the name",
		"ResultFile.Committed":       "the commit is compared",
		"ResultFile.Uncommitted":     "the commit is compared",
		"ResultFile.Before":          "comes from the start",
		"ResultFile.Unknown":         "comes from the hashes",
		"ResultFile.Outside":         "comes from the name and the design",
	}
	other := func(t *testing.T, v reflect.Value) {
		t.Helper()
		switch v.Kind() {
		case reflect.String:
			v.SetString(string(ChangeDeleted))
		case reflect.Bool:
			v.SetBool(!v.Bool())
		case reflect.Int:
			v.SetInt(v.Int() + 1)
		case reflect.Slice:
			v.SetBytes([]byte("other"))
		default:
			t.Fatalf("no other value for %s", v.Type())
		}
	}
	list := func(f ResultFile) *ResultFiles {
		return &ResultFiles{Digest: digestOf([]ResultFile{f}), Hidden: 1, HiddenDigest: "x"}
	}
	file := ResultFile{Path: "a", State: ChangeModified, Hash: "h"}
	if !list(file).same(list(file)) {
		t.Fatal("the same lists differ")
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[ResultFiles](), reflect.TypeFor[ResultFile]()} {
		for i := range typ.NumField() {
			name := typ.Name() + "." + typ.Field(i).Name
			if ignored[name] != "" {
				delete(ignored, name)
				continue
			}
			before, after := list(file), list(file)
			if typ == reflect.TypeFor[ResultFile]() {
				changed := file
				other(t, reflect.ValueOf(&changed).Elem().Field(i))
				after = list(changed)
			} else {
				other(t, reflect.ValueOf(after).Elem().Field(i))
			}
			if before.same(after) {
				t.Errorf("a change of %s is not seen", name)
			}
		}
	}
	if len(ignored) > 0 {
		t.Errorf("there is no field %v", ignored)
	}
	conflict := file
	conflict.State = ChangeConflict
	if list(file).same(list(conflict)) {
		t.Error("a conflict is not seen")
	}
}

func TestHiddenFilesInComparisons(t *testing.T) {
	number := &ResultFiles{Digest: "d", Hidden: 1}
	for _, other := range []*ResultFiles{number, {Digest: "d"}} {
		if number.sameHidden(other) || other.sameHidden(number) {
			t.Errorf("a number without a digest equals %+v", other)
		}
	}
	s, l, in, task := sentDesign(t)
	write(t, "1", in.Dir, "hidden")
	git(t, in.Dir, "add", "hidden")
	git(t, in.Dir, "commit", "-q", "-m", "x")
	git(t, in.Dir, "update-index", "--skip-worktree", "hidden")
	_, err := s.AcceptTask(context.Background(), AcceptInput{Task: task.ID, Server: l.Server, By: l.Implementer, Dir: in.Dir, Head: headOf(t, in.Dir)})
	if err != nil {
		t.Fatal(err)
	}
	give := func() Result {
		t.Helper()
		r, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := give()
	// As a record without a digest would have it.
	st := mustState(t, s)
	r, _ := st.Record(first.ID)
	var data resultData
	if err := json.Unmarshal(r.Data, &data); err != nil {
		t.Fatal(err)
	}
	data.Files.HiddenDigest = ""
	for i := range st.Records {
		if st.Records[i].ID == first.ID {
			if st.Records[i].Data, err = json.Marshal(data); err != nil {
				t.Fatal(err)
			}
		}
	}
	git(t, in.Dir, "update-index", "--no-skip-worktree", "hidden")
	if _, err := s.asSubmitted(context.Background(), st, ApproveInput{Result: first.ID, By: l.Designer}); !errors.Is(err, ErrRefused) {
		t.Errorf("without a digest: %v", err)
	}
	git(t, in.Dir, "update-index", "--skip-worktree", "hidden")

	enter(t, s, l, task.ID, StateChangesRequested, l.Designer, l.Implementer)
	write(t, "2", in.Dir, "hidden")
	second := give()
	if second.Unchanged {
		t.Error("a hidden change is called unchanged")
	}
	if d, err := mustState(t, s).CompareResult(second.ID); err != nil || d.Unchanged || !d.HiddenChanged {
		t.Errorf("got %+v, %v", d, err)
	}
}
