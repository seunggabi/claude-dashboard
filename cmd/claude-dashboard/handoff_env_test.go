package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/session"
)

// This file is the environment for tests of whole handoff procedures:
//
//	p := newPair(t)
//	var saved struct{ Version handoff.DesignVersion }
//	p.designer.must(t, &saved, "the design", "design", "save")
//	p.user.must(t, nil, "", "design", "approve", saved.Version.ID)
//	r := p.implementer.handoff("", "task", "wait", "--timeout", "1s") // r.Code, r.Stdout, r.Stderr
//
// The two sessions are real tmux sessions, started with "new". Their agents are
// this test binary, which runs what a seat sends it as a child, in its pane.

// isolate takes everything out of the sandbox that is not its own: PATH has only
// the fakes, git and tmux, tmux reads no configuration and knows no other server,
// and ps shows no process from outside, where a real agent may be running.
func (s *sandbox) isolate() {
	s.t.Helper()
	write := func(name, text string) {
		s.t.Helper()
		if err := os.WriteFile(filepath.Join(s.bin, name), []byte("#!/bin/sh\n"+text+"\n"), 0o755); err != nil {
			s.t.Fatal(err)
		}
	}
	q := session.ShellQuote
	// One line in tmux.log for each command. A single write keeps them whole.
	write("tmux", `line=tmux; for a; do line="$line [$a]"; done
printf '%s\n' "$line" >> `+q(filepath.Join(s.home, "tmux.log"))+`
TMUX_TMPDIR=`+q(filepath.Dir(filepath.Dir(s.socket)))+` exec `+q(requireTool(s.t, "tmux"))+` -f /dev/null "$@"`)
	write("git", "exec "+q(requireTool(s.t, "git"))+` "$@"`)
	self, err := os.Executable()
	if err == nil {
		err = os.Symlink(self, filepath.Join(s.bin, "ps"))
	}
	if err != nil {
		s.t.Fatal(err)
	}
	s.env = append(s.env, "PATH="+s.bin, "GIT_CONFIG_NOSYSTEM=1",
		"CDT_PS="+requireTool(s.t, "ps"), "CDT_TMUX="+requireTool(s.t, "tmux"), "CDT_SOCKET="+s.socket)
}

// fakePS is ps without the processes that neither the test nor its tmux server
// started.
func fakePS() {
	out, err := exec.Command(os.Getenv("CDT_PS"), os.Args[1:]...).Output()
	if err != nil {
		os.Exit(1)
	}
	// Without a server there is nothing of it to show.
	server, _ := exec.Command(os.Getenv("CDT_TMUX"), "-S", os.Getenv("CDT_SOCKET"), "display-message", "-p", "#{pid}").Output()
	ours := map[string]bool{os.Getenv("CDT_PID"): true, strings.TrimSpace(string(server)): true}
	lines := strings.SplitAfter(string(out), "\n")
	parent := map[string]string{}
	for _, line := range lines {
		if f := strings.Fields(line); len(f) > 1 {
			parent[f[0]] = f[1]
		}
	}
	fmt.Print(lines[0])
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		for pid, depth := f[0], 0; pid != "" && depth < 64; pid, depth = parent[pid], depth+1 {
			if ours[pid] {
				fmt.Print(line)
				break
			}
		}
	}
}

// pair is a project with handoff turned on and a linked session for each role.
type pair struct {
	*sandbox
	user, designer, implementer seat
	link                        string // ID
}

func newPair(t *testing.T) *pair {
	t.Helper()
	return newSandbox(t).pair()
}

// pair starts the pair. The options are for the "new" of the implementer.
func (s *sandbox) pair(options ...string) *pair {
	t := s.t
	t.Helper()
	s.isolate()
	s.run("new", "--cli", "codex", "design")
	s.waitForAgents("codex []")
	s.run(append([]string{"new", "--cli", "claude", "impl"}, options...)...)
	s.waitForAgents("codex []", "claude []")

	p := &pair{sandbox: s, user: func(c command) (reply, error) {
		cmd := exec.Command(filepath.Join(s.bin, "claude-dashboard"), c.Args...)
		cmd.Env, cmd.Dir = s.env, s.work
		return c.run(cmd)
	}, designer: s.seat("cd-design"), implementer: s.seat("cd-impl")}
	p.user.must(t, nil, "", "enable")
	var made struct{ Link struct{ ID string } }
	p.user.must(t, &made, "", "link", "create", "cd-design", "cd-impl")
	p.link = made.Link.ID
	return p
}

// seat runs a claude-dashboard command as the user or as one of the sessions.
type seat func(command) (reply, error)

type command struct {
	Stdin string
	Args  []string
}

type reply struct {
	Stdout, Stderr string
	Code           int
}

func (c command) run(cmd *exec.Cmd) (reply, error) {
	var out, errOut strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(c.Stdin), &out, &errOut
	err := cmd.Run()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) {
		err = nil
	}
	return reply{out.String(), errOut.String(), cmd.ProcessState.ExitCode()}, err
}

// handoff runs "claude-dashboard handoff". A code of -1 says that it did not run.
func (s seat) handoff(stdin string, args ...string) reply {
	r, err := s(command{stdin, append([]string{"handoff"}, args...)})
	if err != nil {
		return reply{Stderr: err.Error(), Code: -1}
	}
	return r
}

// must is handoff for a command that has to succeed. It reads the data of the
// answer into v, unless that is nil.
func (s seat) must(t *testing.T, v any, stdin string, args ...string) {
	t.Helper()
	r := s.handoff(stdin, append([]string{"--json"}, args...)...)
	var answer struct{ Data json.RawMessage }
	err := json.Unmarshal([]byte(r.Stdout), &answer)
	if err == nil && v != nil {
		err = json.Unmarshal(answer.Data, v)
	}
	if r.Code != 0 || err != nil {
		t.Fatalf("handoff %q: exit %d, %v\n%s%s", args, r.Code, err, r.Stdout, r.Stderr)
	}
}

// seatSocket is where the agent in a pane takes commands.
func seatSocket(tmuxDir, pane string) string { return filepath.Join(tmuxDir, "seat"+pane) }

// seat returns the seat of the agent in a session.
func (s *sandbox) seat(name string) seat {
	s.t.Helper()
	pane, err := s.tmux("display-message", "-p", "-t", "="+name+":", "#{pane_id}")
	if err != nil || pane == "" { // tmux does not mind a session that is not there
		s.t.Fatalf("no pane of session %s: %v: %s", name, err, pane)
	}
	socket := seatSocket(filepath.Dir(filepath.Dir(s.socket)), pane)
	return func(c command) (r reply, err error) {
		var conn net.Conn
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if conn, err = net.Dial("unix", socket); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return r, fmt.Errorf("the agent in %s does not answer: %w", name, err)
			}
		}
		defer conn.Close()
		if err = json.NewEncoder(conn).Encode(c); err == nil {
			err = json.NewDecoder(conn).Decode(&r)
		}
		return r, err
	}
}

// serveCommands is the other end of a seat, in the fake agent.
func serveCommands(socket string) {
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return // the seat reports it
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			var c command
			if json.NewDecoder(conn).Decode(&c) != nil {
				return
			}
			if r, err := c.run(exec.Command("claude-dashboard", c.Args...)); err == nil {
				_ = json.NewEncoder(conn).Encode(r)
			}
		}()
	}
}

func TestPair(t *testing.T) {
	p := newPair(t)
	for _, tt := range []struct {
		seat      seat
		name, cli string
	}{{p.designer, "cd-design", "codex"}, {p.implementer, "cd-impl", "claude"}} {
		var who struct {
			Name, Instance string
			CLIs           []string
		}
		tt.seat.must(t, &who, "", "whoami")
		if who.Name != tt.name || len(who.CLIs) != 1 || who.CLIs[0] != tt.cli || who.Instance == "" {
			t.Errorf("%s is %+v", tt.name, who)
		}
	}
	if r := p.user.handoff("", "whoami"); r.Stdout != "external\n" {
		t.Errorf("the user is %+v", r)
	}
	// Both the text on stdin and the exit code get through.
	if r := p.designer.handoff("not a design", "design", "save"); r.Code != 2 || r.Stderr == "" {
		t.Errorf("a design without sections: %+v", r)
	}

	// Only the fakes are there, whoever else runs an agent on this computer.
	entries, err := os.ReadDir(p.bin)
	if err != nil || len(entries) != 6 {
		t.Errorf("programs: %v, %v", entries, err)
	}
	cmd := exec.Command(filepath.Join(p.bin, "ps"), "-eo", "pid,ppid,tty,%cpu,%mem,args")
	cmd.Env = p.env
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	agents := 0
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) > 5 && (filepath.Base(f[5]) == "claude" || filepath.Base(f[5]) == "codex") {
			agents++
		}
	}
	if agents != 2 {
		t.Errorf("%d agents, want 2:\n%s", agents, out)
	}
}

// The test runs itself in a new process, where it fails, or is killed, with a pair
// in use.
func TestPairLeavesNothingAfterAFailure(t *testing.T) {
	if os.Getenv("CDT_FAIL") != "" {
		p := newPair(t)
		server, _ := p.tmux("display-message", "-p", "#{pid}")
		fmt.Println("LEFT", filepath.Dir(filepath.Dir(p.socket)), server, p.sessions()["cd-design"], p.sessions()["cd-impl"])
		if os.Getenv("CDT_FAIL") == "killed" {
			_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
		t.Fatal("on purpose")
	}
	child := func(env ...string) string {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestPairLeavesNothingAfterAFailure$")
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("it did not fail:\n%s", out)
		}
		return string(out)
	}

	requireTool(t, "tmux")
	for _, how := range []string{"fails", "killed"} {
		out := child("CDT_FAIL="+how, "TMPDIR="+t.TempDir())
		_, left, _ := strings.Cut(out, "LEFT ")
		left, _, _ = strings.Cut(left, "\n")
		f := strings.Fields(left)
		if len(f) != 4 {
			t.Fatalf("%s: no pair was started:\n%s", how, out)
		}
		for _, text := range f[1:] {
			pid, err := strconv.Atoi(text)
			if err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(20 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Errorf("%s: process %d still runs", how, pid)
					break
				}
			}
		}
		if how == "killed" { // nothing could remove its folder in /tmp
			if err := os.RemoveAll(f[0]); err != nil {
				t.Error(err)
			}
		} else if _, err := os.Lstat(f[0]); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there: %v", f[0], err)
		}
	}

	if out := child("CDT_FAIL=fails", "CI=1", "PATH="+t.TempDir()); !strings.Contains(out, "tmux is required in CI") {
		t.Errorf("without tmux in CI:\n%s", out)
	}
}
