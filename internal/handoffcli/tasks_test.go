package handoffcli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
	self, err := os.Executable()
	if err != nil {
		s.t.Fatal(err)
	}
	b := &background{t: s.t, cmd: exec.Command(self, args...)}
	b.cmd.Stdout, b.cmd.Stderr = &b.out, &b.err
	s.as(session, func() {
		b.cmd.Env = append(os.Environ(), runEnv+"=1")
		err = b.cmd.Start()
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = b.cmd.Process.Kill() })
	return b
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
	if w := got.Tasks[0]; w.ID != task.ID || w.Version != task.Version || w.Link != l.ID || w.Blocked != "" || w.Designer.ID != l.Designer.Instance {
		t.Errorf("got %+v", w)
	}
	if n := logSize(t); n != size+3 { // the design, its approval and the task
		t.Errorf("waiting wrote records: %d, then %d", size, n)
	}

	// Until it is accepted or rejected it is there for every wait. What came
	// before a pause can be read, with the reason why it cannot be answered.
	must[linkReply](t, "link", "pause", l.ID)
	s.as("impl", func() {
		if got := must[waitReply](t, "task", "wait").Tasks; len(got) != 1 || !strings.Contains(got[0].Blocked, "paused by the user") {
			t.Errorf("got %+v", got)
		}
		if text := plain(t, "task", "wait"); !strings.Contains(text, "task show "+task.ID) || !strings.Contains(text, "paused by the user") {
			t.Errorf("got %s", text)
		}
	})
	must[taskReply](t, "task", "cancel", task.ID)
	s.as("impl", func() { refuse(t, 3, "paused by the user", "task", "wait", "--timeout", "0s") })
}

func TestWaitEnds(t *testing.T) {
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

func TestWaitNamesDamagedTasks(t *testing.T) {
	s, _ := newProject(t)
	must[linkReply](t, "link", "create", "design", "impl")
	task := s.newTask(designText)
	damage(t, task.ID)
	s.as("impl", func() { refuse(t, 3, "task "+task.ID+" is damaged", "task", "wait", "--timeout", "0s") })
}

// damage overwrites the record with this ID.
func damage(t *testing.T, id string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", "*", "log", "*-"+id+"-*"))
	if err != nil || len(files) != 1 {
		t.Fatalf("%v, %v", files, err)
	}
	if err := os.WriteFile(files[0], []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
}
