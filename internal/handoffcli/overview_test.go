package handoffcli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type nextReply struct {
	Yours    []nextItem `json:"your_turn"`
	Working  []nextItem `json:"in_progress"`
	Finished []nextItem `json:"finished"`
}

// reviewWith runs "design review" with this input, as the user on a terminal unless the
// test says otherwise. before is called when the design is shown.
func reviewWith(t *testing.T, stdin string, before func()) (int, string) {
	t.Helper()
	onTerminal = func(invocation) bool { return true }
	defer func() { onTerminal = hasTerminal }()
	out := &prompted{before: before}
	code := Run([]string{"design", "review"}, strings.NewReader(stdin), out, out)
	return code, out.String()
}

type prompted struct {
	bytes.Buffer
	before func()
}

func (p *prompted) Write(b []byte) (int, error) {
	n, err := p.Buffer.Write(b)
	if p.before != nil && bytes.Contains(b, []byte("[y/N]")) {
		p.before()
	}
	return n, err
}

func TestDesignReview(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	isApproved := func(id string) bool {
		return must[versionReply](t, "design", "show", id).Version.Approval != nil
	}
	review := func(want int, stdin string, before func(), texts ...string) {
		t.Helper()
		code, out := reviewWith(t, stdin, before)
		for _, text := range texts {
			if !strings.Contains(out, text) {
				t.Errorf("%q lacks %q:\n%s", stdin, text, out)
			}
		}
		if code != want {
			t.Errorf("%q: exit %d, want %d:\n%s", stdin, code, want, out)
		}
	}
	review(0, "y\n", nil, "No design waits")
	old := mustSave(t, designText)
	size := logSize(t)

	// Only the user, on a terminal.
	refuse(t, 2, "no --json", "design", "review")
	var out, errOut bytes.Buffer
	if code := Run([]string{"design", "review"}, strings.NewReader("y\n"), &out, &errOut); code != 4 || !strings.Contains(errOut.String(), "there is none") {
		t.Errorf("without a terminal: exit %d, %s%s", code, out.String(), errOut.String())
	}
	for _, session := range []string{"design", "impl"} {
		s.as(session, func() { review(4, "y\n", nil, "only the user can review") })
	}
	was := startedBy
	startedBy = func() (string, error) { return "codex", nil }
	review(4, "y\n", nil, "started by codex")
	startedBy = was

	for _, no := range []string{"", "\n", "n\n", "y", "yess\n"} {
		review(0, no, nil, old.ID+": end of the design", "Nothing was approved.")
	}
	fullDisk(t, func() { review(7, "y\n", nil) })
	if logSize(t) != size || isApproved(old.ID) {
		t.Error("something was stored without a yes")
	}

	// A newer version that arrives while the user reads.
	var v string
	review(6, "y\n", func() { v = mustSave(t, other("new"), old.ID).ID }, "nothing was approved", "design review")
	if isApproved(old.ID) || isApproved(v) {
		t.Error("a version was approved that the user has not seen")
	}

	// The same version, with another text or another file than the one that was shown.
	if err := os.WriteFile("note.md", []byte("harmless"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed := mustSave(t, designText, "--attach", "note.md").ID
	files, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".agent9s", "handoff", "*", "log", "*-"+changed+"-*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("%v, %v", files, err)
	}
	stored, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"한글", "harmless"} {
		review(6, "2\ny\n", func() {
			edited := bytes.ReplaceAll(stored, []byte(word), []byte("EDITED"))
			if bytes.Equal(edited, stored) {
				t.Fatalf("%q is not in the record", word)
			}
			if err := os.WriteFile(files[0], edited, 0o600); err != nil {
				t.Fatal(err)
			}
		}, word, "not what was shown", "nothing was approved")
		if isApproved(changed) {
			t.Errorf("%q was changed after it was shown, and approved", word)
		}
		if err := os.WriteFile(files[0], stored, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	review(0, "2\ny\n", nil, "Approved: "+changed)

	second := mustSave(t, other("second")).ID
	for _, none := range []string{"q\ny\n", "\ny\n", "3\ny\n", "0\ny\n"} {
		review(0, none, nil, "[1-2, q]", "Nothing was approved.")
	}
	review(0, "2\nY\n", nil, "Approve version "+second, "Approved: "+second, "agent9s handoff next")
	if !isApproved(second) || isApproved(v) {
		t.Error("not exactly the chosen version was approved")
	}
}

func TestNextTellsTheStatesApart(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	if text := plain(t, "next"); !strings.Contains(text, "Nothing here yet") {
		t.Errorf("got %s", text)
	}
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	// find wants the item under one heading only, with this step.
	find := func(id, where, step string) nextItem {
		t.Helper()
		size, unseen := logSize(t), unread(t, l.Implementer.Instance)
		r := must[nextReply](t, "next")
		if logSize(t) != size || unread(t, l.Implementer.Instance) != unseen {
			t.Error("next wrote something")
		}
		var found nextItem
		for name, items := range map[string][]nextItem{"YOUR TURN": r.Yours, "IN PROGRESS": r.Working, "LAST FINISHED": r.Finished} {
			for _, item := range items {
				if item.ID != id {
					continue
				}
				if found = item; name != where || !strings.Contains(item.Step, step) {
					t.Errorf("%s: got %+v under %s, want %q under %s", id, item, name, step, where)
				}
			}
		}
		if text := plain(t, "next"); found.ID == "" || !strings.Contains(text, where) || !strings.Contains(text, found.Step) {
			t.Errorf("%s is not shown under %s:\n%s", id, where, text)
		}
		return found
	}

	v := mustSave(t, checkedDesign).ID
	if item := find(v, "YOUR TURN", "approve it"); item.Command != "agent9s handoff design review" {
		t.Errorf("got %+v", item)
	}
	s.as("design", func() {
		if text := plain(t, "next"); strings.Contains(text, "design review") {
			t.Errorf("a session cannot review:\n%s", text)
		}
	})
	must[versionReply](t, "design", "approve", v)
	find(v, "IN PROGRESS", "Codex sends it")
	must[linkReply](t, "link", "pause", l.ID)
	find(v, "YOUR TURN", "before a link delivers")
	must[linkReply](t, "link", "resume", l.ID)
	s.session("two", "claude", repo)
	l2 := must[linkReply](t, "link", "create", "design", "two").Link
	find(v, "YOUR TURN", "which session it is for")
	must[linkReply](t, "link", "close", l2.ID)
	s.tmux("kill-session", "-t", "=two")
	var task string
	s.as("design", func() { task = must[taskReply](t, "design", "send", v).Task.ID })
	find(task, "IN PROGRESS", "Claude accepts it, waiting for")
	s.as("impl", func() { must[acceptReply](t, "task", "accept", task) })
	find(task, "IN PROGRESS", "Claude works on it")
	s.as("impl", func() { mustSay(t, "which?", "task", "ask", task) })
	find(task, "IN PROGRESS", "Codex answers a question")
	question := must[showReply](t, "task", "show", task).Task.Questions[0].ID
	s.as("design", func() { mustSay(t, "this", "task", "answer", question) })
	s.as("impl", func() { mustSay(t, "step\nneeded", "task", "block", task) })
	find(task, "YOUR TURN", "look at what Claude needs")
	s.as("impl", func() { mustSay(t, "done", "task", "resolve", task) })
	result := s.submitted(task).ID
	find(task, "IN PROGRESS", "Codex reviews the result")
	s.as("design", func() { must[struct{}](t, "task", "approve", result) })
	find(task, "LAST FINISHED", "commit them yourself")
	done := task
	must[linkReply](t, "link", "close", l.ID)
	unsent := approved(t, other("unsent")).ID
	if item := find(unsent, "YOUR TURN", "no sessions are linked"); item.Command != "agent9s pair" {
		t.Errorf("got %+v", item)
	}
	l = must[linkReply](t, "link", "create", "design", "impl").Link
	s.as("design", func() { task = must[taskReply](t, "design", "send", unsent).Task.ID })
	must[taskReply](t, "task", "cancel", task)
	if r := must[nextReply](t, "next"); len(r.Yours)+len(r.Working) != 0 {
		t.Errorf("the design that is done still waits: %+v", r)
	}

	// Newest first, and not more than three.
	var last string
	for _, name := range []string{"a", "b", "c"} {
		last = s.newTask(other(name)).ID
		must[taskReply](t, "task", "cancel", last)
	}
	if r := must[nextReply](t, "next"); len(r.Finished) != recent || r.Finished[0].ID != last || len(r.Working) != 0 {
		t.Errorf("got %+v", r)
	}

	going := s.started(other("going"))
	must[linkReply](t, "link", "pause", l.ID)
	find(l.ID, "YOUR TURN", "paused by the user")
	must[linkReply](t, "link", "resume", l.ID)
	s.tmux("kill-session", "-t", "=impl")
	find(going, "YOUR TURN", "session impl has ended")
	find(l.ID, "YOUR TURN", "session impl has ended")

	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	finished, _ := st.Task(done)
	damage(t, finished.Events[2].ID) // between the start and the end, which can be read
	if item := find(done, "YOUR TURN", "damaged"); item.State != "done" || !strings.Contains(item.Command, "task history") || strings.Contains(item.Step, "commit") {
		t.Errorf("got %+v", item)
	}
	version, err := st.TaskVersion(done)
	if err != nil {
		t.Fatal(err)
	}
	text := plain(t, "design", "show", version)
	if _, step, _ := strings.Cut(text, ": end of the design\n"); !strings.Contains(step, "a record is damaged") || !strings.Contains(step, "agent9s handoff task history "+done) || strings.Contains(step, "is done") {
		t.Errorf("design show hides the damage:\n%s", step)
	}
}

// The project is shown as the directory that the user knows. Its key and JSON stay.
func TestProjectIsShownAsADirectory(t *testing.T) {
	if alone(t) {
		return
	}
	_, repo := newProject(t)
	repo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(repo)
	worktree, bare := filepath.Join(dir, "linked"), filepath.Join(dir, "bare.git")
	gitRun(t, repo, "worktree", "add", "-q", worktree)
	gitRun(t, dir, "clone", "-q", "--bare", repo, bare)
	fromBare := filepath.Join(dir, "from-bare")
	// Bare ones with the name that a checkout gives its git directory.
	for _, name := range []string{"repos", "moved", "commented", "leftover"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		gitRun(t, dir, "clone", "-q", "--bare", repo, filepath.Join(dir, name, ".git"))
	}
	dotBare, moved := filepath.Join(dir, "repos", ".git"), filepath.Join(dir, "moved", ".git")
	gitRun(t, dotBare, "worktree", "add", "-q", filepath.Join(dir, "from-dot"), "-b", "other")
	// Git moves core.bare there when worktrees get a configuration of their own.
	gitRun(t, moved, "config", "--unset", "core.bare")
	if err := os.WriteFile(filepath.Join(moved, "config.worktree"), []byte("[core]\n\tbare = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, moved, "config", "core.repositoryformatversion", "1")
	gitRun(t, moved, "config", "extensions.worktreeConfig", "true")
	gitRun(t, moved, "worktree", "add", "-q", filepath.Join(dir, "from-moved"), "-b", "other")
	gitRun(t, bare, "worktree", "add", "-q", fromBare, "-b", "other")
	// A comment behind the value, and a config.worktree that git does not read since
	// extensions.worktreeConfig is off. Git calls both bare.
	commented, leftover := filepath.Join(dir, "commented", ".git"), filepath.Join(dir, "leftover", ".git")
	gitRun(t, commented, "config", "--unset", "core.bare")
	config, err := os.ReadFile(filepath.Join(commented, "config"))
	if err == nil {
		err = os.WriteFile(filepath.Join(commented, "config"), append(config, "[core]\n\tbare = true # kept\n"...), 0o600)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(leftover, "config.worktree"), []byte("[core]\n\tbare = false\n"), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, commented, "worktree", "add", "-q", filepath.Join(dir, "from-commented"), "-b", "other")
	gitRun(t, leftover, "worktree", "add", "-q", filepath.Join(dir, "from-leftover"), "-b", "other")
	for _, tt := range []struct{ in, shown, stored string }{
		{repo, repo, filepath.Join(repo, ".git")},
		{worktree, repo, filepath.Join(repo, ".git")},
		{fromBare, bare, bare},
		{filepath.Join(dir, "from-dot"), dotBare, dotBare},
		{filepath.Join(dir, "from-moved"), moved, moved},
		{filepath.Join(dir, "from-commented"), commented, commented},
		{filepath.Join(dir, "from-leftover"), leftover, leftover},
		{dir, dir, dir},
	} {
		t.Chdir(tt.in)
		must[any](t, "enable")
		if text := plain(t, "next"); !strings.HasPrefix(text, "Project: "+tt.shown+"\n") {
			t.Errorf("%s: want %s:\n%s", tt.in, tt.shown, text)
		}
		if got := must[struct{ Project string }](t, "next").Project; got != tt.stored {
			t.Errorf("%s: JSON has %s, want %s", tt.in, got, tt.stored)
		}
		if path, _, err := Project(); err != nil || path != tt.shown {
			t.Errorf("%s: pair shows %s, %v, want %s", tt.in, path, err, tt.shown)
		}
	}
}
