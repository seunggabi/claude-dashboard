package handoffcli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/tmux"
)

// fakeAgent is an executable that waits, or runs the command it is given as an
// agent would. Sessions are told apart by the name of the process, so it is
// built under each agent name.
const fakeAgent = `package main

import (
	"os"
	"os/exec"
	"strconv"
	"time"
)

func main() {
	if len(os.Args) == 1 {
		// Tells the test that this process has replaced the shell that started it.
		_ = os.WriteFile(os.Getenv("HOME")+"/ready."+strconv.Itoa(os.Getpid()), nil, 0o600)
		time.Sleep(10 * time.Minute)
	}
	cmd := exec.Command(os.Args[1], os.Args[2:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if cmd.Run() != nil {
		os.Exit(1)
	}
}
`

// runEnv makes the test binary run one handoff command and exit, for tests that
// need a real process. It is the pid that the command takes for its own, or 1 for its real one.
const runEnv = "HANDOFFCLI_TEST_RUN"

// aloneEnv holds the directory of the fake agents in a process started by alone.
const aloneEnv = "HANDOFFCLI_TEST_ALONE"

// Few at once: each of them runs a tmux server and many short programs.
var aloneSlots = make(chan struct{}, 4)

// alone runs the calling test in a process of its own, next to other tests, and
// reports true when that is done. In that process it reports false, and the test goes
// on. The tests change HOME, TMUX and the current directory, which a process has only
// once, so they could not run at the same time otherwise.
func alone(t *testing.T) bool {
	t.Helper()
	if os.Getenv(aloneEnv) != "" || testing.CoverMode() != "" {
		return false
	}
	t.Parallel()
	agents, err := buildAgents()
	if err != nil {
		t.Fatalf("build fake agents: %v", err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := "^" + t.Name() + "$"
	if _, sub, ok := strings.Cut(flag.Lookup("test.run").Value.String(), "/"); ok {
		run += "/" + sub
	}
	cmd := exec.Command(self, "-test.v", "-test.run="+run, "-test.timeout="+flag.Lookup("test.timeout").Value.String())
	cmd.Env = append(os.Environ(), aloneEnv+"="+agents)
	aloneSlots <- struct{}{}
	out, err := cmd.CombinedOutput()
	<-aloneSlots
	switch ended := func(how string) bool { return bytes.Contains(out, []byte("--- "+how+": "+t.Name()+" (")) }; {
	case err == nil && ended("SKIP"):
		t.Skipf("%s", out)
	case err != nil || !ended("PASS"):
		t.Errorf("%v\n%s", err, out)
	case testing.Verbose():
		t.Logf("%s", out)
	}
	return true
}

// TestMain removes what buildAgents left behind.
func TestMain(m *testing.M) {
	if pid, _ := strconv.Atoi(os.Getenv(runEnv)); pid != 0 {
		if pid > 1 {
			ownPID = func() int { return pid }
		}
		os.Exit(Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	code := m.Run()
	if agentDir != "" {
		_ = os.RemoveAll(agentDir)
	}
	os.Exit(code)
}

var agentDir string

// buildAgents compiles the fake agent once per test run. It has to happen
// before HOME is replaced, which would hide the Go build cache.
var buildAgents = sync.OnceValues(func() (string, error) {
	if dir := os.Getenv(aloneEnv); dir != "" {
		return dir, nil
	}
	dir, err := os.MkdirTemp("/tmp", "cd-agents-")
	if err != nil {
		return "", err
	}
	agentDir = dir
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(fakeAgent), 0o600); err != nil {
		return "", err
	}
	for _, name := range tmux.AgentNames {
		cmd := exec.Command("go", "build", "-o", filepath.Join(dir, name), src)
		cmd.Env = append(os.Environ(), "GO111MODULE=off", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, out)
		}
	}
	return dir, nil
})

type testServer struct {
	t      *testing.T
	agents string
}

// newServer points tmux at a private server that is killed after the test.
func newServer(t *testing.T) *testServer {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("tmux is required in CI")
		}
		t.Skip("tmux not installed")
	}
	agents, err := buildAgents()
	if err != nil {
		t.Fatalf("build fake agents: %v", err)
	}
	// Short paths: a socket path has a small limit.
	dir, err := os.MkdirTemp("/tmp", "cd-ho-")
	if err != nil {
		t.Fatal(err)
	}
	// Registered first, so it runs after the server is killed.
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	// Nor may the git configuration of whoever runs the tests matter.
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("SHELL", "/bin/sh")
	// TMUX wins over TMUX_TMPDIR: left set, these tests would use a live server.
	// Whoever runs the tests may be an agent.
	real := startedBy
	startedBy = func() (string, error) { return "", nil }
	realPID := ownPID
	// The test stands for a process in the pane that it sets.
	tmuxPath, _ := exec.LookPath("tmux") // a test may put its own before it
	ownPID = func() int {
		env := strings.Split(os.Getenv("TMUX"), ",")
		if len(env) < 3 {
			return realPID()
		}
		out, _ := exec.Command(tmuxPath, "-S", strings.Join(env[:len(env)-2], ","), "list-panes", "-a", "-F", "#{pane_id} #{pane_pid}").Output()
		for _, line := range strings.Split(string(out), "\n") {
			if pane, pid, _ := strings.Cut(line, " "); pane == os.Getenv("TMUX_PANE") {
				n, _ := strconv.Atoi(pid)
				return n
			}
		}
		return realPID()
	}
	t.Cleanup(func() { startedBy, ownPID = real, realPID })
	for _, name := range []string{"TMUX", "TMUX_PANE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	s := &testServer{t: t, agents: agents}
	t.Cleanup(func() { _ = exec.Command("tmux", "kill-server").Run() })
	return s
}

func (s *testServer) tmux(args ...string) string {
	s.t.Helper()
	ready := func() int {
		files, _ := filepath.Glob(os.Getenv("HOME") + "/ready.*")
		return len(files)
	}
	before, pid := ready(), 0
	if args[0] == "kill-server" {
		pid, _ = strconv.Atoi(s.tmux("display-message", "-p", "#{pid}"))
	}
	out, err := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null"}, args...)...).CombinedOutput()
	if err != nil {
		s.t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	// The server answers this command before it has closed its socket, and drops
	// whoever connects in between.
	if args[0] == "kill-server" {
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			text, err := exec.Command("tmux", "list-sessions").CombinedOutput()
			if err != nil && !bytes.Contains(text, []byte("server exited")) && !bytes.Contains(text, []byte("lost server")) && errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				break
			}
			if time.Now().After(deadline) {
				s.t.Fatalf("the tmux server did not end: %s", text)
			}
		}
	}
	// An agent is only seen once it runs under its own name.
	if strings.HasPrefix(args[len(args)-1], s.agents) {
		for deadline := time.Now().Add(10 * time.Second); ready() == before; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				s.t.Fatalf("tmux %v: the agent did not start", args)
			}
		}
	}
	return strings.TrimSuffix(string(out), "\n")
}

func (s *testServer) agent(name string) string { return filepath.Join(s.agents, name) }

func client(t *testing.T) *tmux.Client {
	t.Helper()
	c, err := tmux.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (s *testServer) instanceOption(session string) string {
	return s.tmux("show-options", "-qv", "-t", "="+session+":", "@cd_instance")
}

func TestInstanceID(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	ctx := context.Background()
	c := client(t)
	s.tmux("new-session", "-d", "-s", "k22", s.agent("claude"))

	target := func(name string) string {
		got, err := c.Target(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// k2 is a prefix of k22 and must not reach it.
	if id, err := c.InstanceID(ctx, target("k2")); err == nil {
		t.Fatalf("missing session got ID %q", id)
	}
	if got := s.instanceOption("k22"); got != "" {
		t.Fatalf("k22 was given %q through k2", got)
	}
	if id, err := c.ReadInstanceID(ctx, target("k22")); err != nil || id != "" {
		t.Fatalf("read before set = %q, %v", id, err)
	}

	ids := make([]string, 8)
	k22 := target("k22")
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if ids[i], err = c.InstanceID(ctx, k22); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for _, id := range ids {
		// internal/handoff refuses any other form.
		if !regexp.MustCompile(`^[a-z0-9]{16}$`).MatchString(id) || id != ids[0] {
			t.Fatalf("racing callers got %q", ids)
		}
	}

	s.tmux("new-session", "-d", "-s", "keep", s.agent("claude"))
	s.tmux("kill-session", "-t", "=k22")
	s.tmux("new-session", "-d", "-s", "k22", s.agent("claude"))
	again, err := c.InstanceID(ctx, target("k22"))
	if err != nil || again == ids[0] || len(again) != 16 {
		t.Fatalf("re-created session: ID %q (was %q), %v", again, ids[0], err)
	}

	s.tmux("set-option", "-t", "=keep:", "@cd_instance", "../../etc")
	if id, err := c.InstanceID(ctx, target("keep")); err == nil {
		t.Fatalf("invalid stored ID accepted: %q", id)
	}
}

func TestServerID(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	ctx := context.Background()
	c := client(t)
	s.tmux("new-session", "-d", "-s", "a", s.agent("claude"))
	first, err := c.ServerID(ctx)
	want := s.tmux("display-message", "-p", "#{pid}-#{start_time}")
	if err != nil || first != want || !strings.Contains(first, "-") {
		t.Fatalf("ServerID = %q, %v; want %q", first, err, want)
	}
	s.tmux("kill-server")
	s.tmux("new-session", "-d", "-s", "a", s.agent("claude"))
	if second, err := c.ServerID(ctx); err != nil || second == first {
		t.Fatalf("restarted server = %q, %v; first was %q", second, err, first)
	}
}
