package handoffcli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

type waitReply struct {
	Tasks []waitingInfo `json:"tasks"`
}

// background runs one command of a session in a process of its own.
type background struct {
	t        *testing.T
	cmd      *exec.Cmd
	out, err bytes.Buffer
}

func (s *testServer) start(session string, args ...string) *background {
	s.t.Helper()
	b := s.prepare(args...)
	s.launch(session, b)
	return b
}

func (s *testServer) prepare(args ...string) *background {
	s.t.Helper()
	self, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	b := &background{t: s.t, cmd: exec.Command(self, args...)}
	b.cmd.Stdout, b.cmd.Stderr = &b.out, &b.err
	return b
}

func (s *testServer) launch(session string, b *background) {
	s.t.Helper()
	var err error
	s.as(session, func() {
		b.cmd.Env = append(os.Environ(), runEnv+"=1")
		err = b.cmd.Start()
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = b.cmd.Process.Kill() })
}

// end returns the exit code and the --json answer.
func (b *background) end() (int, reply) {
	b.t.Helper()
	_ = b.cmd.Wait()
	return b.cmd.ProcessState.ExitCode(), parseReply(b.t, b.out.String())
}

// running fails the test when the process has ended.
func (b *background) running() {
	b.t.Helper()
	if err := b.cmd.Process.Signal(syscall.Signal(0)); err != nil {
		b.t.Fatalf("the command has ended: %v, %s%s", err, b.out.String(), b.err.String())
	}
}

// approved saves and approves a design as the user and returns its version.
func approved(t *testing.T, body string) handoff.DesignVersion {
	t.Helper()
	v := mustSave(t, body)
	return must[versionReply](t, "design", "approve", v.ID).Version
}

// newTask returns a task that the designer sent to the implementer.
func (s *testServer) newTask(body string) (task sentInfo) {
	s.t.Helper()
	v := approved(s.t, body)
	s.as("design", func() { task = must[taskReply](s.t, "design", "send", v.ID, "impl").Task })
	return task
}

func TestWaitForATask(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	s.as("impl", func() { refuse(t, 4, "not the implementer of an open link", "task", "wait") })
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	refuse(t, 4, "only an implementer session", "task", "wait")
	s.as("design", func() { refuse(t, 4, "not the implementer", "task", "wait") })
	s.as("impl", func() {
		refuse(t, 3, "within 0s", "task", "wait", "--timeout", "0s")
		for _, args := range [][]string{{"--timeout"}, {"--timeout", "soon"}, {"--timeout", "-1s"}, {"--timeout", "1s", "--timeout", "1s"}, {"x"}, {"--x"}} {
			refuse(t, 2, "", append([]string{"task", "wait"}, args...)...)
		}
	})

	size := logSize(t)
	wait := s.start("impl", "task", "wait", "--timeout", "60s", "--json")
	time.Sleep(time.Second)
	wait.running()
	task := s.newTask(designText)
	code, r := wait.end()
	var got waitReply
	if code != 0 || json.Unmarshal(r.Data, &got) != nil || len(got.Tasks) != 1 {
		t.Fatalf("exit %d, %s, %+v", code, r.Data, r.Error)
	}
	if w := got.Tasks[0]; w.ID != task.ID || w.Version != task.Version || w.Link != l.ID || w.Designer.ID != l.Designer.Instance {
		t.Errorf("got %+v", w)
	}
	if n := logSize(t); n != size+3 { // the design, its approval and the task
		t.Errorf("waiting wrote records: %d, then %d", size, n)
	}

	// Until it is accepted or rejected it is there for every wait, but not while
	// accept would refuse it.
	s.as("impl", func() {
		if text := plain(t, "task", "wait"); !strings.Contains(text, "task show "+task.ID) {
			t.Errorf("got %s", text)
		}
	})
	must[linkReply](t, "link", "pause", l.ID)
	s.as("impl", func() { refuse(t, 3, "task "+task.ID+" waits, but", "task", "wait", "--timeout", "0s") })
	wait = s.start("impl", "task", "wait", "--timeout", "60s", "--json")
	time.Sleep(2 * waitStep)
	wait.running()
	must[linkReply](t, "link", "resume", l.ID)
	if code, r := wait.end(); code != 0 || !strings.Contains(string(r.Data), task.ID) {
		t.Errorf("resumed: exit %d, %s, %+v", code, r.Data, r.Error)
	}
	must[linkReply](t, "link", "pause", l.ID)
	must[taskReply](t, "task", "cancel", task.ID)
	s.as("impl", func() { refuse(t, 3, "paused by the user", "task", "wait", "--timeout", "0s") })
}

func TestWaitEnds(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	args := []string{"task", "wait", "--timeout", "60s", "--json"}

	wait := s.start("impl", args...)
	time.Sleep(time.Second)
	wait.running()
	if err := wait.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if code, r := wait.end(); code != 130 || r.Error == nil || r.Error.Code != "interrupted" {
		t.Errorf("interrupted: exit %d, %+v", code, r.Error)
	}

	// Also while another process holds the mailbox.
	wait = s.start("impl", args...)
	time.Sleep(time.Second)
	lock, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", projectStore(t).ProjectID(), "lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	wait.running()
	from := time.Now()
	_ = wait.cmd.Process.Signal(os.Interrupt)
	if code, _ := wait.end(); code != 130 || time.Since(from) > 5*time.Second {
		t.Errorf("interrupted while the mailbox is locked: exit %d after %s", code, time.Since(from))
	}
	// The timeout holds as well.
	from = time.Now()
	wait = s.start("impl", "task", "wait", "--timeout", "2s", "--json")
	if code, r := wait.end(); code != 3 || time.Since(from) > 10*time.Second || !strings.Contains(r.Error.Message, "lock") {
		t.Errorf("a locked mailbox: exit %d after %s, %+v", code, time.Since(from), r.Error)
	}
	lock.Close()

	closed, off := s.start("impl", args...), s.start("impl", args...)
	time.Sleep(time.Second)
	closed.running()
	must[linkReply](t, "link", "close", l.ID)
	if code, r := closed.end(); code != 4 || !strings.Contains(r.Error.Message, "open link") {
		t.Errorf("closed: exit %d, %+v", code, r.Error)
	}
	off.end()

	must[linkReply](t, "link", "create", "design", "impl")
	off = s.start("impl", args...)
	time.Sleep(time.Second)
	off.running()
	must[struct{}](t, "disable")
	if code, r := off.end(); code != 4 || !strings.Contains(r.Error.Message, "not enabled") {
		t.Errorf("turned off: exit %d, %+v", code, r.Error)
	}
}

// A task that accept refuses whatever happens must not be returned, or an agent
// would ask for it for ever.
func TestWaitDoesNotReturnAStuckTask(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	stuck := s.newTask(designText).ID
	const junk = "000000000099-junk.json.bak"
	log := filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", projectStore(t).ProjectID(), "log")
	if err := os.WriteFile(filepath.Join(log, junk), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cancel := "claude-dashboard handoff task cancel " + stuck
	s.as("impl", func() {
		from := time.Now()
		for _, want := range []string{stuck, junk, cancel} {
			refuse(t, 7, want, "task", "wait", "--timeout", "60s")
			refuse(t, 7, want, "task", "accept", stuck)
		}
		if time.Since(from) > 20*time.Second {
			t.Errorf("waited %s for the timeout", time.Since(from))
		}
	})
	// A task that was sent after that file is not in doubt and comes first.
	next := s.newTask(strings.Replace(designText, "- B", "- C", 1)).ID
	s.as("impl", func() {
		if got := must[waitReply](t, "task", "wait").Tasks; len(got) != 1 || got[0].ID != next {
			t.Errorf("got %+v", got)
		}
		must[acceptReply](t, "task", "accept", next)
	})
	// The way out that the message names.
	must[taskReply](t, "task", "cancel", stuck)
	again := s.newTask(designText).ID
	s.as("impl", func() {
		if got := must[waitReply](t, "task", "wait").Tasks; len(got) != 1 || got[0].ID != again {
			t.Errorf("got %+v", got)
		}
		must[acceptReply](t, "task", "accept", again)
	})

	// Also for a design that cannot be read any more.
	last := s.newTask(strings.Replace(designText, "- B", "- D", 1))
	damage(t, last.Version)
	s.as("impl", func() {
		refuse(t, 7, "-"+last.Version+"-", "task", "wait", "--timeout", "60s")
		refuse(t, 7, "task cancel "+last.ID, "task", "accept", last.ID)
	})
	must[taskReply](t, "task", "cancel", last.ID)
	s.as("impl", func() { refuse(t, 3, "", "task", "wait", "--timeout", "0s") })
}

func TestWaitNamesDamagedTasks(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.newTask(designText)
	damage(t, task.ID)
	s.as("impl", func() { refuse(t, 3, "task "+task.ID+" is damaged", "task", "wait", "--timeout", "0s") })
}

type showReply struct {
	Task    taskDetail            `json:"task"`
	Version handoff.DesignVersion `json:"version"`
	Newest  string                `json:"newest"`
	Count   int                   `json:"condition_count"`
}

func TestShowTheVersionThatWasSent(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	if err := os.WriteFile("note.md", []byte("attached \x1b[1m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	v1 := mustSave(t, designText, "--attach", "note.md")
	must[versionReply](t, "design", "approve", v1.ID)
	var task sentInfo
	s.as("design", func() { task = must[taskReply](t, "design", "send", v1.ID).Task })
	v2 := mustSave(t, strings.Replace(designText, "- B", "- C", 1), v1.ID)
	must[versionReply](t, "design", "approve", v2.ID)
	must[linkReply](t, "link", "close", l.ID) // history stays readable

	size := logSize(t)
	for _, session := range []string{"impl", "design", ""} {
		s.as(session, func() {
			got := must[showReply](t, "task", "show", task.ID)
			if got.Version.ID != v1.ID || got.Version.Body != designText || got.Newest != v2.ID || got.Count != 2 || got.Version.Approval == nil ||
				got.Version.Conditions[1].Text != "B" || got.Task.State != handoff.StateSent || len(got.Task.Events) != 1 {
				t.Errorf("%q: got %+v", session, got)
			}
		})
	}
	text := plain(t, "task", "show", task.ID)
	for _, want := range []string{"is sent, from design to impl", "Approved: by the user", "c2  B", "not part of this task: " + v2.ID, "| attached \\x1b[1m"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in %s", want, text)
		}
	}
	if strings.Contains(text, "\x1b") {
		t.Errorf("control characters: %q", text)
	}
	if n := logSize(t); n != size {
		t.Errorf("reading wrote %d records", n-size)
	}

	refuse(t, 2, "one task", "task", "show")
	for _, args := range [][]string{{"show", ""}, {"accept", ""}, {"accept", task.ID, "--head", ""}, {"reject", ""}, {"wait", ""}, {"wait", "--timeout", ""}} {
		refuse(t, 2, "an argument is empty", append([]string{"task"}, args...)...)
	}
	refuse(t, 2, "ID", "task", "show", "../x")
	unknown := handoff.NewID()
	refuse(t, 5, unknown, "task", "show", unknown)
	refuse(t, 5, v1.ID, "task", "show", v1.ID) // not a task
	damage(t, v1.ID)
	refuse(t, 7, v1.ID, "task", "show", task.ID)
	damage(t, task.ID)
	refuse(t, 7, task.ID, "task", "show", task.ID)
}

func TestAcceptATask(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	s.session("other", "claude", repo)
	must[linkReply](t, "link", "create", "design", "other")
	task := s.newTask(designText)

	refuse(t, 4, "only the implementer session", "task", "accept", task.ID)
	for _, session := range []string{"design", "other"} {
		s.as(session, func() { refuse(t, 4, "only its implementer", "task", "accept", task.ID) })
	}
	must[linkReply](t, "link", "pause", l.ID)
	s.as("impl", func() {
		refuse(t, 4, "paused by the user", "task", "accept", task.ID)
		refuse(t, 2, "one task", "task", "accept")
		unknown := handoff.NewID()
		refuse(t, 5, unknown, "task", "accept", unknown)
	})
	must[linkReply](t, "link", "resume", l.ID)

	// Two processes of one session: one starts.
	runs := []*background{s.start("impl", "task", "accept", task.ID, "--json"), s.start("impl", "task", "accept", task.ID, "--json")}
	codes := map[int]int{}
	for _, run := range runs {
		code, _ := run.end()
		codes[code]++
	}
	if codes[0] != 1 || codes[6] != 1 {
		t.Errorf("exit codes: %v", codes)
	}
	s.as("impl", func() {
		refuse(t, 6, "this session has task "+task.ID+" already, which is accepted: see \"claude-dashboard handoff task show", "task", "accept", task.ID)
		refuse(t, 3, "", "task", "wait", "--timeout", "0s")
	})
	if n := unread(t, l.Designer.Instance); n != 1 {
		t.Errorf("the designer has %d messages", n)
	}

	next := s.newTask(strings.Replace(designText, "- B", "- next", 1))
	damaged := s.newTask(strings.Replace(designText, "- B", "- damaged", 1))
	damage(t, damaged.ID)
	s.as("impl", func() { refuse(t, 7, damaged.ID, "task", "accept", damaged.ID) })
	s.tmux("kill-session", "-t", "=design")
	s.as("impl", func() {
		refuse(t, 4, "session design has ended", "task", "accept", next.ID)
		refuse(t, 3, "session design has ended", "task", "wait", "--timeout", "0s")
	})
	must[linkReply](t, "link", "close", l.ID)
	s.as("impl", func() { refuse(t, 4, "", "task", "accept", next.ID) })
}

type acceptReply struct {
	Task  sentInfo      `json:"task"`
	Start handoff.Start `json:"start"`
}

func TestAcceptOnAnotherCommit(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.newTask(designText)
	gitRun(t, repo, "commit", "-q", "--allow-empty", "-m", "later")
	out, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(out))
	size := logSize(t)
	s.as("impl", func() {
		refuse(t, 4, "bring this checkout to the commit of the design or, if the user agrees to start here, repeat the command with --head "+head, "task", "accept", task.ID)
		refuse(t, 6, head, "task", "accept", task.ID, "--head", strings.Repeat("a", 40))
		for _, args := range [][]string{{"--head"}, {"--head", ""}, {"--x"}} {
			refuse(t, 2, "", append([]string{"task", "accept", task.ID}, args...)...)
		}
		if n := logSize(t); n != size {
			t.Errorf("a refused start wrote %d records", n-size)
		}
		if got := must[acceptReply](t, "task", "accept", task.ID, "--head", head); !got.Start.OtherBase || got.Start.Git.Commit != head || got.Start.Checkout != repo {
			t.Errorf("got %+v", got)
		}
	})
	if text := plain(t, "task", "show", task.ID); !strings.Contains(text, "on "+head) || !strings.Contains(text, "was confirmed") {
		t.Errorf("got %s", text)
	}
}

func TestFilesChangedBeforeTheStart(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.newTask(designText)
	const private = "hunter2"
	for name, body := range map[string]string{"draft\x1b[1m\n.go": private, ".env": private} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := tree(t, repo)
	var got acceptReply
	s.as("impl", func() { got = must[acceptReply](t, "task", "accept", task.ID) })
	if after := tree(t, repo); !reflect.DeepEqual(before, after) {
		t.Error("the start changed the checkout")
	}
	if c := got.Start.Changes; c == nil || len(c.Files) != 2 || !c.Files[0].Secret || c.Files[0].Hash != "" || c.Files[1].Hash == "" {
		t.Fatalf("got %+v", got.Start)
	}
	text := plain(t, "task", "show", task.ID)
	if !strings.Contains(text, "changed before the start: 2") || !strings.Contains(text, `untracked  draft\x1b[1m\x0a.go`) {
		t.Errorf("got %s", text)
	}
	for path, content := range tree(t, filepath.Join(os.Getenv("HOME"), ".claude-dashboard")) {
		if strings.Contains(content, private) {
			t.Errorf("the content of a file is in %s", path)
		}
	}
}

func TestNoticeOfFilters(t *testing.T) {
	if alone(t) {
		return
	}
	for name, attributes := range map[string]string{"not used": "", "used": "a filter=lfs\n"} {
		t.Run(name, func(t *testing.T) {
			s, repo := newProject(t)
			must[linkReply](t, "link", "create", "design", "impl")
			for path, body := range map[string]string{
				filepath.Join(os.Getenv("HOME"), ".gitconfig"): "[filter \"lfs\"]\n\tclean = false\n\trequired = true\n",
				filepath.Join(repo, ".gitattributes"):          attributes,
				filepath.Join(repo, "a"):                       "x",
			} {
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			task := s.newTask(designText)
			s.as("impl", func() { must[acceptReply](t, "task", "accept", task.ID) })
			text := plain(t, "task", "show", task.ID)
			if !strings.Contains(text, "changed before the start: 2") || strings.Contains(text, "Git filters are not run here") != (attributes != "") {
				t.Errorf("got %s", text)
			}
		})
	}
}

// The way of one task between two real sessions, each command in a process of
// its own.
func TestTwoSessionsUpToTheStart(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	first := approved(t, designText)
	second := approved(t, strings.Replace(designText, "- B", "- C", 1))
	run := func(session string, data any, args ...string) {
		t.Helper()
		b := s.start(session, append(args, "--json")...)
		code, r := b.end()
		if code != 0 || json.Unmarshal(r.Data, data) != nil {
			t.Fatalf("%s %v: exit %d, %+v", session, args, code, r.Error)
		}
	}
	open := func() int { return len(must[statusReply](t, "link", "status").Links[0].OpenTasks) }

	wait := s.start("impl", "task", "wait", "--timeout", "60s", "--json")
	var sent taskReply
	run("design", &sent, "design", "send", first.ID)
	if code, r := wait.end(); code != 0 || !strings.Contains(string(r.Data), sent.Task.ID) {
		t.Fatalf("wait: exit %d, %s", code, r.Data)
	}
	var shown showReply
	run("impl", &shown, "task", "show", sent.Task.ID)
	if shown.Version.ID != first.ID || shown.Count != 2 {
		t.Errorf("got %+v", shown)
	}
	s.as("impl", func() {
		if code, r := reject(t, "not now", sent.Task.ID); code != 0 {
			t.Fatalf("exit %d, %+v", code, r.Error)
		}
	})
	run("design", &shown, "task", "show", sent.Task.ID)
	if shown.Task.Reason != "not now" || open() != 0 {
		t.Errorf("%+v, %d open", shown.Task, open())
	}

	run("design", &sent, "design", "send", second.ID)
	var waiting waitReply
	run("impl", &waiting, "task", "wait")
	var started acceptReply
	run("impl", &started, "task", "accept", waiting.Tasks[0].ID)
	if started.Task.ID != sent.Task.ID || started.Task.State != handoff.StateAccepted || started.Start.Git == nil || open() != 1 {
		t.Errorf("got %+v, %d open", started, open())
	}
	if n := unread(t, l.Designer.Instance); n != 2 { // the rejection and the start
		t.Errorf("the designer has %d messages", n)
	}
}

func reject(t *testing.T, reason, task string) (int, reply) {
	t.Helper()
	return say(t, reason, "task", "reject", task)
}

// say runs a command with this text on stdin.
func say(t *testing.T, text string, args ...string) (int, reply) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append(args, "--json"), strings.NewReader(text), &out, &errOut)
	return code, parseReply(t, out.String())
}

// refuseText is refuse for a command that reads a text, which must not come back.
func refuseText(t *testing.T, exit int, want string, args ...string) {
	t.Helper()
	const text = "secret step\nsecret rest"
	code, r := say(t, text, args...)
	if code != exit || r.Error == nil || !strings.Contains(r.Error.Message, want) || strings.Contains(r.Error.Message, "secret") {
		t.Errorf("%v: exit %d, %+v; want exit %d with %q", args, code, r.Error, exit, want)
	}
}

func mustSay(t *testing.T, text string, args ...string) reply {
	t.Helper()
	code, r := say(t, text, args...)
	if code != 0 {
		t.Fatalf("%v: exit %d, %+v", args, code, r.Error)
	}
	return r
}

// started returns a task that the implementer has accepted.
func (s *testServer) started(body string) string {
	s.t.Helper()
	id := s.newTask(body).ID
	s.as("impl", func() { must[acceptReply](s.t, "task", "accept", id) })
	return id
}

func TestProgressOfATask(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	cmd := []string{"task", "progress", task}
	refuseText(t, 4, "only the implementer session", cmd...)
	s.as("design", func() { refuseText(t, 4, "only its implementer", cmd...) })
	must[linkReply](t, "link", "pause", l.ID)
	s.as("impl", func() { refuseText(t, 4, "paused", cmd...) })
	must[linkReply](t, "link", "resume", l.ID)
	s.as("impl", func() {
		refuseText(t, 2, "empty", "task", "progress", "")
		refuseText(t, 5, "", "task", "progress", handoff.NewID())
		if code, _ := say(t, "only a step", cmd...); code != 2 {
			t.Errorf("exit %d", code)
		}
		mustSay(t, "parser\x1b[1m\ntests\nTask is done", cmd...)
	})
	s.as("design", func() {
		got := must[showReply](t, "task", "show", task).Task
		if len(got.Progress) != 1 || got.Progress[0].Step != "parser\x1b[1m" || got.Progress[0].Left != "tests\nTask is done" {
			t.Errorf("got %+v", got.Progress)
		}
		if text := plain(t, "task", "show", task); !strings.Contains(text, `: parser\x1b[1m`+"\nLeft:\n| tests\n| Task is done\n") {
			t.Errorf("got %s", text)
		}
	})
}

func TestRejectATask(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.newTask(designText)
	open := func() int { return len(must[statusReply](t, "link", "status").Links[0].OpenTasks) }
	if open() != 1 {
		t.Fatalf("%d open tasks", open())
	}
	const reason = "a.go is generated\x1b[1m"
	for session, want := range map[string]string{"": "only the implementer session", "design": "only its implementer"} {
		s.as(session, func() {
			if code, r := reject(t, reason, task.ID); code != 4 || !strings.Contains(r.Error.Message, want) {
				t.Errorf("%q: exit %d, %+v", session, code, r.Error)
			}
		})
	}
	must[linkReply](t, "link", "pause", l.ID)
	s.as("impl", func() {
		if code, r := reject(t, reason, task.ID); code != 4 || !strings.Contains(r.Error.Message, "paused") || strings.Contains(r.Error.Message, "generated") {
			t.Errorf("paused: exit %d, %+v", code, r.Error)
		}
	})
	must[linkReply](t, "link", "resume", l.ID)
	s.as("impl", func() {
		if code, _ := reject(t, "\n", task.ID); code != 2 {
			t.Errorf("no reason: exit %d", code)
		}
		if code, _ := reject(t, reason, handoff.NewID()); code != 5 {
			t.Errorf("unknown task: exit %d", code)
		}
		if code, r := reject(t, reason, task.ID); code != 0 {
			t.Fatalf("exit %d, %+v", code, r.Error)
		}
		if code, _ := reject(t, reason, task.ID); code != 6 {
			t.Errorf("rejected twice: exit %d", code)
		}
	})
	if unread(t, l.Designer.Instance) != 1 || unread(t, l.Implementer.Instance) != 0 || open() != 0 {
		t.Errorf("%d and %d messages, %d open tasks", unread(t, l.Designer.Instance), unread(t, l.Implementer.Instance), open())
	}
	s.as("design", func() {
		if got := must[showReply](t, "task", "show", task.ID).Task; got.State != handoff.StateRejected || got.Reason != reason {
			t.Errorf("got %+v", got)
		}
		if text := plain(t, "task", "show", task.ID); !strings.Contains(text, "Reason:\n| a.go is generated\\x1b[1m\n") {
			t.Errorf("got %s", text)
		}
	})
}

type askReply struct {
	Task     sentInfo `json:"task"`
	Question string   `json:"question"`
}

// ask sends a question of the implementer and returns its ID.
func (s *testServer) ask(task, text string) string {
	s.t.Helper()
	var got askReply
	s.as("impl", func() {
		if err := json.Unmarshal(mustSay(s.t, text, "task", "ask", task).Data, &got); err != nil {
			s.t.Fatal(err)
		}
	})
	if got.Task.State != handoff.StateWaitingAnswer || got.Question == "" {
		s.t.Errorf("got %+v", got)
	}
	return got.Question
}

func TestAskAboutATask(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	sent := s.newTask(designText).ID
	task := s.started(strings.Replace(designText, "- B", "- C", 1))
	cmd := []string{"task", "ask", task}
	refuseText(t, 4, "only the implementer session", cmd...)
	s.as("design", func() { refuseText(t, 4, "only its implementer", cmd...) })
	must[linkReply](t, "link", "pause", l.ID)
	s.as("impl", func() { refuseText(t, 4, "paused", cmd...) })
	must[linkReply](t, "link", "resume", l.ID)
	s.as("impl", func() {
		refuseText(t, 2, "empty", "task", "ask", "")
		refuseText(t, 5, "", "task", "ask", handoff.NewID())
		refuseText(t, 6, "is sent", "task", "ask", sent)
		if code, _ := say(t, "", cmd...); code != 2 {
			t.Errorf("exit %d", code)
		}
	})
	first, second := s.ask(task, "Which port?\x1b[1m"), s.ask(task, "And TLS?")
	s.as("impl", func() { refuseText(t, 6, "waiting_answer", "task", "progress", task) })
	s.as("design", func() {
		if got := must[showReply](t, "task", "show", task).Task; len(got.Questions) != 2 || got.Questions[0].ID != first || got.Questions[1].ID != second {
			t.Errorf("got %+v", got.Questions)
		}
		if text := plain(t, "task", "show", task); !strings.Contains(text, "Question "+first+":\n| Which port?\\x1b[1m\n") {
			t.Errorf("got %s", text)
		}
	})
	if got := must[showReply](t, "task", "show", sent).Task; got.State != handoff.StateSent {
		t.Errorf("another task was paused: %+v", got)
	}
}

func TestAnswerAndGoOn(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	task := s.started(designText)
	first, second := s.ask(task, "Which port?"), s.ask(task, "And TLS?")
	cmd := []string{"task", "answer", first}
	refuseText(t, 4, "only the designer session", cmd...)
	s.as("impl", func() {
		refuseText(t, 4, "only its designer", cmd...)
		refuse(t, 3, "task "+task+" is still waiting_answer", "task", "wait", task, "--timeout", "0s")
	})
	s.as("design", func() {
		refuseText(t, 2, "empty", "task", "answer", "")
		refuseText(t, 2, "one question", "task", "answer")
		refuseText(t, 5, "", "task", "answer", handoff.NewID())
		refuseText(t, 5, task, "task", "answer", task)
		refuse(t, 4, "not the implementer of task", "task", "wait", task)
	})
	refuse(t, 4, "only an implementer", "task", "wait", task)
	must[linkReply](t, "link", "pause", l.ID)
	s.as("design", func() { refuseText(t, 4, "paused", cmd...) })
	s.as("impl", func() { refuse(t, 3, "paused by the user", "task", "wait", task, "--timeout", "0s") })
	must[linkReply](t, "link", "resume", l.ID)

	wait := s.start("impl", "task", "wait", task, "--timeout", "60s", "--json")
	s.as("design", func() { mustSay(t, "8080\x1b[1m", cmd...) })
	time.Sleep(2 * waitStep)
	wait.running() // one is still open
	s.as("design", func() {
		refuseText(t, 6, "is not open", cmd...)
		mustSay(t, "yes", "task", "answer", second)
	})
	code, r := wait.end()
	if code != 0 || !strings.Contains(string(r.Data), `"state":"accepted"`) {
		t.Errorf("exit %d, %s, %+v", code, r.Data, r.Error)
	}
	s.as("impl", func() {
		if text := plain(t, "task", "show", task); !strings.Contains(text, "Question "+first+":\n| Which port?\nAnswer:\n| 8080\\x1b[1m\n") {
			t.Errorf("got %s", text)
		}
		mustSay(t, "server\nclient", "task", "progress", task)
		refuse(t, 5, "", "task", "wait", handoff.NewID())
	})

	question := s.ask(task, "One more?")
	closed := s.start("impl", "task", "wait", task, "--timeout", "60s", "--json")
	time.Sleep(2 * waitStep)
	closed.running()
	must[linkReply](t, "link", "close", l.ID)
	if code, r := closed.end(); code != 4 || !strings.Contains(r.Error.Message, "is closed") {
		t.Errorf("exit %d, %+v", code, r.Error)
	}
	s.as("design", func() { refuseText(t, 4, "closed", "task", "answer", question) })
	damage(t, question)
	s.as("design", func() { refuseText(t, 7, question, "task", "answer", question) })
	s.as("impl", func() { refuse(t, 7, task, "task", "wait", task) })
}

func TestBlockAndResolve(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	s.session("other", "claude", repo)
	must[linkReply](t, "link", "create", "design", "other")
	task := s.started(designText)
	block, resolve := []string{"task", "block", task}, []string{"task", "resolve", task}
	refuseText(t, 4, "only the implementer session", block...)
	refuseText(t, 4, "only a session of task", resolve...)
	s.as("design", func() {
		refuseText(t, 4, "only its implementer", block...)
		refuseText(t, 6, "is accepted", resolve...)
	})
	s.as("impl", func() {
		for _, verb := range []string{"block", "resolve"} {
			refuseText(t, 2, "empty", "task", verb, "")
			refuseText(t, 5, "", "task", verb, handoff.NewID())
		}
		if code, _ := say(t, "only a step", block...); code != 2 {
			t.Errorf("exit %d", code)
		}
		mustSay(t, "npm install\x1b[1m\nopen the proxy", block...)
		refuse(t, 3, "is still blocked", "task", "wait", task, "--timeout", "0s")
	})
	s.as("other", func() { refuseText(t, 4, "only its implementer", resolve...) })
	if text := plain(t, "task", "show", task); !strings.Contains(text, `Blocked at: npm install\x1b[1m`+"\nNeeded:\n| open the proxy\nNot resolved.\n") {
		t.Errorf("got %s", text)
	}
	must[linkReply](t, "link", "pause", l.ID)
	s.as("design", func() { refuseText(t, 4, "paused", resolve...) })
	must[linkReply](t, "link", "resume", l.ID)
	s.as("design", func() { mustSay(t, "it is open", resolve...) })
	s.as("impl", func() {
		if text := plain(t, "task", "wait", task); !strings.Contains(text, "is accepted") {
			t.Errorf("got %s", text)
		}
	})
	got := must[showReply](t, "task", "show", task).Task
	if len(got.Blockers) != 1 || got.Blockers[0].Resolved == nil || got.Blockers[0].Resolved.By != handoff.RoleDesigner {
		t.Errorf("got %+v", got.Blockers)
	}
	s.tmux("kill-session", "-t", "=design")
	s.as("impl", func() {
		for _, verb := range []string{"block", "ask", "progress"} {
			refuseText(t, 4, "session design has ended", "task", verb, task)
		}
	})
}

// A damaged record stops every command that adds to its task.
func TestDamagedTaskTakesNoReports(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.started(designText)
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	damage(t, st.Records[len(st.Records)-1].ID)
	s.as("impl", func() {
		for _, verb := range []string{"block", "resolve", "ask", "progress", "submit"} {
			refuseText(t, 7, task, "task", verb, task)
		}
	})
	if got := must[showReply](t, "task", "show", task).Task; !got.Damaged {
		t.Errorf("got %+v", got)
	}
}

// The designer sends and takes back while the implementer accepts, all as real
// processes: one version is never worked on twice.
func TestSendCancelAndAcceptAtOnce(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	v := approved(t, designText)
	seen := map[handoff.TaskState]int{}
	for i := range 8 {
		sends := []*background{s.start("design", "design", "send", v.ID, "--json"), s.start("design", "design", "send", v.ID, "--json")}
		ids := map[string]bool{}
		made := 0
		for _, b := range sends {
			code, r := b.end()
			var got taskReply
			if code != 0 || json.Unmarshal(r.Data, &got) != nil {
				t.Fatalf("send: exit %d, %+v", code, r.Error)
			}
			ids[got.Task.ID] = true
			if got.Created {
				made++
			}
		}
		if len(ids) != 1 || made != 1 {
			t.Fatalf("%d tasks, %d made", len(ids), made)
		}
		var id string
		for id = range ids {
		}
		run := []*background{s.start("impl", "task", "accept", id, "--json"), s.start("impl", "task", "accept", id, "--json")}
		// Accepting asks git first: without a delay the cancel always wins.
		time.Sleep(time.Duration(i) * 40 * time.Millisecond)
		run = append(run, s.start("design", "task", "cancel", id, "--json"))
		accepts, cancels := 0, 0
		for i, b := range run {
			switch code, r := b.end(); code {
			case 0:
				if i < 2 {
					accepts++
				} else {
					cancels++
				}
			case 6:
			default:
				t.Errorf("exit %d, %+v", code, r.Error)
			}
		}
		got := must[showReply](t, "task", "show", id).Task
		seen[got.State]++
		// A cancel that comes after the start only asks for the end.
		want := handoff.StateCancelled
		if accepts == 1 {
			want = handoff.StateAccepted
			if cancels == 1 {
				want = handoff.StateCancelRequested
			}
		}
		if accepts > 1 || accepts+cancels == 0 || len(got.Events) != 1+accepts+cancels || got.State != want {
			t.Fatalf("%d accepted, %d cancelled, %+v", accepts, cancels, got)
		}
		if accepts == 1 {
			s.as("design", func() {
				if again := must[taskReply](t, "design", "send", v.ID); again.Created || again.Task.ID != id {
					t.Errorf("sent again: %+v", again)
				}
			})
			break
		}
	}
	t.Log(seen)
}

// The way of a task from the sender to the work after an answer, each command in
// a process of its own.
func TestTwoSessionsFromSendToResume(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	v := approved(t, designText)
	run := func(session, text string, data any, args ...string) {
		t.Helper()
		b := s.prepare(args...)
		b.cmd.Stdin = strings.NewReader(text)
		s.launch(session, b)
		if code, r := b.end(); code != 0 || json.Unmarshal(r.Data, data) != nil {
			t.Fatalf("%s %v: exit %d, %+v", session, args, code, r.Error)
		}
	}
	var sent taskReply
	var waiting waitReply
	var started acceptReply
	var asked askReply
	var shown showReply
	wait := s.start("impl", "task", "wait", "--timeout", "60s", "--json")
	run("design", "", &sent, "design", "send", v.ID, "--json")
	if code, r := wait.end(); code != 0 || json.Unmarshal(r.Data, &waiting) != nil {
		t.Fatalf("wait: exit %d, %+v", code, r.Error)
	}
	id := waiting.Tasks[0].ID
	run("impl", "", &started, "task", "accept", id, "--json")
	run("impl", "parser\ntests", &started, "task", "progress", id, "--json")
	run("impl", "Which port?", &asked, "task", "ask", id, "--json")
	wait = s.start("impl", "task", "wait", id, "--timeout", "60s", "--json")
	run("design", "", &shown, "task", "show", id, "--json")
	if shown.Task.State != handoff.StateWaitingAnswer || len(shown.Task.Questions) != 1 || shown.Task.Questions[0].ID != asked.Question || shown.Task.Progress[0].Left != "tests" {
		t.Errorf("got %+v", shown.Task)
	}
	run("design", "8080", &started, "task", "answer", asked.Question, "--json")
	if code, r := wait.end(); code != 0 || !strings.Contains(string(r.Data), `"state":"accepted"`) {
		t.Errorf("wait: exit %d, %+v", code, r.Error)
	}
	run("impl", "", &shown, "task", "show", id, "--json")
	if a := shown.Task.Questions[0].Answer; shown.Task.State != handoff.StateAccepted || a == nil || a.Text != "8080" || shown.Task.Damaged {
		t.Errorf("got %+v", shown.Task)
	}
	run("impl", "tests\nNone", &started, "task", "progress", id, "--json")
}

// refuseAnswers tries to accept and to reject a task.
func (s *testServer) refuseAnswers(exit int, text, task string) {
	s.t.Helper()
	s.as("impl", func() {
		s.t.Helper()
		refuse(s.t, exit, text, "task", "accept", task)
		if code, r := reject(s.t, "reason", task); code != exit || !strings.Contains(r.Error.Message, text) {
			s.t.Errorf("reject: exit %d, %+v; want exit %d with %q", code, r.Error, exit, text)
		}
	})
}

func TestNoAnswerOverALinkThatDoesNotDeliver(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	link := func() string { return must[linkReply](t, "link", "create", "design", "impl").Link.ID }
	readable := func(task string) {
		t.Helper()
		if got := must[showReply](t, "task", "show", task); got.Task.State != handoff.StateSent {
			t.Errorf("got %+v", got.Task)
		}
	}
	design := func(condition string) string { return strings.Replace(designText, "- B", "- "+condition, 1) }

	// The end of a damaged pause is not known.
	l, task := link(), s.newTask(designText).ID
	must[linkReply](t, "link", "pause", l)
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	must[linkReply](t, "link", "resume", l)
	damage(t, st.Records[len(st.Records)-1].ID)
	s.refuseAnswers(4, "suspended", task)
	readable(task)
	s.as("impl", func() {
		refuse(t, 3, "suspended", "task", "wait", "--timeout", "0s")
	})

	must[linkReply](t, "link", "close", l)
	s.refuseAnswers(4, "closed", task)
	readable(task)

	// Without its first record a link is not known at all.
	l, task = link(), s.newTask(design("C")).ID
	damage(t, l)
	s.refuseAnswers(7, l, task)
	readable(task)
	s.as("impl", func() { refuse(t, 4, "not the implementer of an open link", "task", "wait") })

	link()
	task = s.newTask(design("D")).ID
	damaged := s.newTask(design("E")).ID
	damage(t, damaged)
	s.refuseAnswers(7, damaged, damaged)
	started := s.newTask(design("F")).ID
	s.as("impl", func() { must[acceptReply](t, "task", "accept", started) })
	s.refuseAnswers(6, "is accepted", started)
	s.tmux("kill-session", "-t", "=design")
	s.refuseAnswers(4, "session design has ended", task)
	readable(task)
}

// damage overwrites the record with this ID.
func damage(t *testing.T, id string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", "*", "log", strings.Repeat("[0-9]", 12)+"-"+id+"-*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("%v, %v", files, err)
	}
	if err := os.WriteFile(files[0], []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
}
