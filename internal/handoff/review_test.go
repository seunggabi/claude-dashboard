package handoff

import (
	"errors"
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
	if _, err := s.ApproveResult(first.ID, l.Designer); !errors.Is(err, ErrConflict) {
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
	if _, err := s.ApproveResult(first.ID, l.Designer); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), second.ID) {
		t.Errorf("approval of an old result: %v", err)
	}
	if now, _ := mustState(t, s).Task(task.ID); now.State != StateSubmitted || now.Result != second.ID || !unread(second.ID) {
		t.Errorf("got %+v", now)
	}
}

func TestApproveAResult(t *testing.T) {
	s, l, in, task, r := submittedTask(t)
	for _, by := range []Party{l.Implementer, user, {ID: NewID(), Role: RoleDesigner}, {ID: l.Designer.ID, Role: RoleImplementer}} {
		if _, err := s.ApproveResult(r.ID, by); !errors.Is(err, ErrRefused) {
			t.Errorf("by %+v: %v", by, err)
		}
	}
	// The implementer is not needed any more, and so the link neither.
	if _, err := s.CloseLink(l.ID, l.Server, user); err != nil {
		t.Fatal(err)
	}
	before := files(t, in.Dir)
	for range 2 {
		got, err := s.ApproveResult(r.ID, l.Designer)
		if err != nil || got.State != StateDone {
			t.Fatalf("%s, %v", got.State, err)
		}
	}
	if files(t, in.Dir) != before {
		t.Error("the approval changed the checkout or the repository")
	}
	st := mustState(t, s)
	if st.Approved(task.ID) != r.ID || len(st.Reviews("")) != 0 || slices.ContainsFunc(st.Unread(l.Designer.ID), func(u Record) bool { return u.ID == r.ID }) {
		t.Errorf("approved %q, %+v", st.Approved(task.ID), st.Reviews(""))
	}
	if n := len(st.Records); st.Records[n-1].Kind != KindTaskApprove || st.Records[n-2].Kind == KindTaskApprove || st.Records[n-1].To != l.Implementer {
		t.Errorf("got %+v", st.Records[n-1])
	}
	if _, _, err := submit(s, l, l.Implementer, task.ID, in.Dir, filledForm(t, s, task.ID)); !errors.Is(err, ErrConflict) {
		t.Errorf("a late result: %v", err)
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
	if _, err := s.ApproveResult(r.ID, l.Designer); !errors.Is(err, ErrRefused) {
		t.Errorf("the old designer: %v", err)
	}
	if got, err := s.ApproveResult(r.ID, next.Designer); err != nil || got.State != StateDone {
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
	_, err := s.ApproveResult(r.ID, l.Designer)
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
	if _, err := s.ApproveResult(r.ID, l.Designer); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "as a new design") {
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
	if _, err := s.ApproveResult(r.ID, l.Designer); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), newer.ID) {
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
